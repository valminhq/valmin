package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

const (
	// maxTrialNameAttempts bounds how many names a copy tries before giving up.
	maxTrialNameAttempts = 20
	// applyStarted is the checkpoint of an update-apply job from which it can no longer be
	// cancelled.
	applyStarted = "apply_started"
)

// UpdateTestExistsError reports that a server already has an update-test copy.
type UpdateTestExistsError struct{ CopyID string }

func (e *UpdateTestExistsError) Error() string {
	return fmt.Sprintf("an update test copy %s already exists", e.CopyID)
}

// LowMemoryError reports that the host has less memory available than the copy would be
// allowed to use.
type LowMemoryError struct{ AvailableMB, NeededMB int }

func (e *LowMemoryError) Error() string {
	return fmt.Sprintf("the host has %d MB of memory available and the copy may use %d MB",
		e.AvailableMB, e.NeededMB)
}

// ErrNestedUpdateTest is a refusal to test an update on an update-test copy.
var ErrNestedUpdateTest = errors.New("an update test copy cannot itself be tested")

// UpdateTester runs the jobs that try an update on a copy of a server and then apply it to the
// server or leave it to be discarded.
type UpdateTester struct {
	DB          *store.DB
	Engine      *jobs.Engine
	Chainer     *Chainer
	Cloner      *Cloner
	GameUpdater *GameUpdater
	Deleter     *Deleter
	// Installer is the mod engine. Nil leaves mod updates untestable.
	Installer *manager.Installer
	Ports     *instance.Allocator
	Streams   *instance.Streams
	ReadMods  func(context.Context, *store.Instance) ([]store.InstanceMod, error)
	DataRoot  string
	// CPUs is the host's core count, the base of a copy's CPU limit when its server has none.
	CPUs int
	// AvailableMemoryMB reads the host's available memory.
	AvailableMemoryMB func() (int, error)
	// ReadyTimeout is how long a server may take to report ready. A test gives its copy, which
	// runs on half the CPU, twice as long.
	ReadyTimeout time.Duration
	// WorldWait is how long a copy that is ready may still take to log what became of its world.
	WorldWait time.Duration
	// Notify announces how a test ended. Nil announces nothing.
	Notify func(context.Context, *UpdateTestResult)
}

// worldWait is the WorldWait of the panel.
const worldWait = 15 * time.Second

// UpdateTestPayload is what an update-test job records.
type UpdateTestPayload struct {
	Game   bool   `json:"game"`
	Mods   bool   `json:"mods"`
	CopyID string `json:"copy_id"`
	// Apply asks for the tested updates to be applied when every mod loaded and nobody is on.
	Apply bool `json:"apply,omitempty"`
}

// UpdateTestSubmission carries the inputs recorded when an update test is queued. Game and Mods are the
// updates asked for, which Submit narrows to the pending ones.
type UpdateTestSubmission struct {
	Instance    *store.Instance
	Game, Mods  bool
	Apply       bool
	RequestedBy string
	// ScheduleID is the schedule that queued the test, "" for one a person started.
	ScheduleID string
	Audit      *store.AuditEntry
}

// UpdateTestResult is how an update test ended, for its announcement.
type UpdateTestResult struct {
	Instance *store.Instance
	// Error is why the test failed, "" when it ran to the end.
	Error string
	// Changes and Verdict are what the copy runs and how its mods loaded, nil when the test
	// failed or they could not be read.
	Changes *TestChanges
	Verdict *TestVerdict
	// Applying is whether the tested updates are being applied. NotApplied says why an apply
	// the test asked for is not, and is "" otherwise.
	Applying   bool
	NotApplied string
}

// Unchanged reports whether the copy runs nothing newer than its server, so an apply only
// deletes the copy.
func (r *UpdateTestResult) Unchanged() bool {
	return r.Changes != nil && !r.Changes.GameNewer() && len(r.Changes.Mods) == 0
}

// Submit queues an update test of sub.Instance. It refuses a server that has a copy already, a copy itself, a
// test with nothing pending with a NothingToTestError, and a host without the memory the copy may use.
func (t *UpdateTester) Submit(ctx context.Context, sub *UpdateTestSubmission) (*store.Job, error) {
	src := sub.Instance
	if src.TestOf != nil {
		return nil, ErrNestedUpdateTest
	}
	existing, err := t.DB.InstanceTestCopy(ctx, src.ID)
	if err != nil {
		return nil, fmt.Errorf("check for an existing update test copy: %w", err)
	}
	if existing != nil {
		return nil, &UpdateTestExistsError{CopyID: existing.ID}
	}
	if err := t.Narrow(ctx, sub); err != nil {
		return nil, err
	}
	if err := t.checkMemory(ctx, src); err != nil {
		return nil, err
	}
	space, err := t.plan(ctx, src, sub.Game)
	if err != nil {
		return nil, err
	}

	payload := UpdateTestPayload{Game: sub.Game, Mods: sub.Mods, Apply: sub.Apply, CopyID: store.NewID()}
	id := src.ID
	job, err := t.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindUpdateTest, LockKey: jobs.ChainLockKey(id),
		InstanceID: &id, InstanceName: src.Name, RequestedBy: sub.RequestedBy,
		ScheduleID: sub.ScheduleID, Payload: payload, Audit: sub.Audit, Space: space,
	}, t.runTest(src, &payload, StepOrigin{
		ScheduleID: sub.ScheduleID, RequestedBy: sub.RequestedBy, Within: space,
	}))
	if err != nil {
		return nil, fmt.Errorf("submit update test for instance %s: %w", id, err)
	}
	return job, nil
}

// checkMemory refuses a copy the host has no memory for. A host whose memory cannot be read is
// let through with a warning.
func (t *UpdateTester) checkMemory(ctx context.Context, src *store.Instance) error {
	available, err := t.AvailableMemoryMB()
	if err != nil {
		slog.WarnContext(ctx, "could not read the host's available memory for an update test",
			slog.String("instance_id", src.ID), slog.Any("error", err))
		return nil
	}
	if available < src.MemLimitMB {
		return &LowMemoryError{AvailableMB: available, NeededMB: src.MemLimitMB}
	}
	return nil
}

// testCPULimit is half the server's CPU limit, or half the host's cores when it has none, and
// never below one core.
func (t *UpdateTester) testCPULimit(src *store.Instance) *float64 {
	cores := float64(t.CPUs)
	if src.CPULimit != nil {
		cores = *src.CPULimit
	}
	limit := max(1, cores/2)
	return &limit
}

// runTest is the update-test job: copy the server, put the updates on the copy, boot it and
// report which mods failed to load. The copy is left running. Once the job has finished, a test
// that was not cancelled applies the updates when it may and announces how it ended.
func (t *UpdateTester) runTest(src *store.Instance, p *UpdateTestPayload, origin StepOrigin) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		out := t.test(ctx, jh, src, p, origin)
		if out.Status != jobs.StatusCancelled {
			out.AfterFinish = func(ctx context.Context) { t.finishTest(ctx, src.ID, p, origin, out.Error) }
		}
		return out
	}
}

// test is the work of an update-test job, as runTest describes it.
func (t *UpdateTester) test(
	ctx context.Context, jh *jobs.Handle, src *store.Instance, p *UpdateTestPayload, origin StepOrigin,
) jobs.Outcome {
	copyInst, err := t.trial(ctx, jh, src, &trialSpec{
		CopyID: p.CopyID, Game: p.Game, Mods: p.Mods,
		RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID, Unattended: p.Apply, Within: origin.Within,
		Progress: func(pct int, msg string) { jh.Progress(ctx, pct, msg) },
	})
	if err != nil {
		return phaseFailure(ctx, err)
	}
	jh.Progress(ctx, 100, t.bootReport(ctx, jh, copyInst))
	return jobs.Outcome{
		Status: jobs.StatusSucceeded,
		OnFinish: func(ctx context.Context, tx *sql.Tx) error {
			return store.TxMarkTestPassed(ctx, tx, copyInst.ID, copyInst.TestDoubt)
		},
	}
}

// trialSpec is one trial of an update on a copy of a server.
type trialSpec struct {
	// CopyID is the id the copy is created under.
	CopyID string
	// Game and Mods say which pending updates go on the copy.
	Game, Mods  bool
	RequestedBy string
	// ScheduleID is the schedule running the trial, "" for a person's; the copy records it.
	ScheduleID string
	// Unattended is a test whose updates may be applied with nobody looking, which stops a copy
	// that came out clean to confirm that it saves its world.
	Unattended bool
	// Progress reports each phase as it begins. It must not be nil.
	Progress func(pct int, msg string)
	// Within is what the job running the trial has reserved, nil for none.
	Within *instance.SpaceReservation
}

// phaseError is the phase of a trial or an apply that failed, worded as what it was doing.
type phaseError struct {
	what string
	err  error
	// boot is set when the started copy failed to load its world, stay up or keep its mods.
	boot bool
}

// Error reads as the phase and its cause.
func (e *phaseError) Error() string { return e.what + ": " + e.err.Error() }

// Unwrap returns the cause, so callers can still test for cancellation and the like.
func (e *phaseError) Unwrap() error { return e.err }

// phaseFailure maps the error of a trial or an apply to the job's outcome, naming the phase that
// failed.
func phaseFailure(ctx context.Context, err error) jobs.Outcome {
	var failed *phaseError
	if errors.As(err, &failed) {
		return trialFailure(ctx, failed.err, failed.what)
	}
	return trialFailure(ctx, err, "run the update")
}

// trial copies src, puts the updates spec names on the copy, starts it and waits until it is ready,
// leaving it running, or stopped after an unattended test that came out clean. It runs inside the
// caller's job; a failed phase is returned as a *phaseError. The copy is returned with TestDoubt set
// to what the trial found, for the caller to record and to read its verdict.
func (t *UpdateTester) trial(
	ctx context.Context, jh *jobs.Handle, src *store.Instance, spec *trialSpec,
) (*store.Instance, error) {
	fail := func(what string, err error) (*store.Instance, error) {
		return nil, &phaseError{what: what, err: err}
	}
	// Read from the server, not the copy: an update can drop a framework placed by hand.
	modded, err := instance.HasDoorstop(src.DataDir)
	if err != nil {
		return fail("check whether the server is modded", err)
	}
	spec.Progress(5, "copying the server")
	copyInst, err := t.cloneForTest(ctx, jh, src, spec)
	if err != nil {
		return fail("copy the server", err)
	}
	jh.Log(fmt.Sprintf("the copy is %q, limited to %s", copyInst.Name, limitsText(copyInst)))
	got := copied{framework: modded}
	if got.worldBytes, err = worldBytes(copyInst); err != nil {
		return fail("measure the world of the copy", err)
	}
	if got.world, err = instance.HasWorldData(copyInst.DataDir, copyInst.WorldName); err != nil {
		return fail("look for the world of the copy", err)
	}

	if spec.Game {
		spec.Progress(30, "installing the new game build on the copy")
		if _, err := t.updateGame(
			ctx,
			jh,
			copyInst.ID,
			&GameUpdateSubmission{RequestedBy: spec.RequestedBy, Within: spec.Within},
		); err != nil {
			return fail("update the game on the copy", err)
		}
	}
	if spec.Mods {
		spec.Progress(55, "updating mods on the copy")
		if err := t.updateMods(ctx, jh, copyInst.ID, &manager.InstallPayload{}, spec.RequestedBy); err != nil {
			return fail("update the mods on the copy", err)
		}
	}

	spec.Progress(70, "starting the copy")
	chain := trialChain(copyInst, spec.RequestedBy)
	if _, err := t.Chainer.runStep(ctx, jh, chain, &ChainStep{Type: StepStart}); err != nil {
		return fail("start the copy", err)
	}
	spec.Progress(85, "waiting for the copy to be ready")
	doubt, failed := t.awaitCopy(ctx, jh, copyInst.ID, got)
	if failed != nil {
		return nil, failed
	}
	copyInst.TestDoubt = string(doubt)
	if !spec.Unattended {
		return copyInst, nil
	}
	if verdict, err := t.Verify(ctx, copyInst); err != nil || verdict.Result() != TestPassed {
		// What is wrong is reported from the verdict; the copy is left running for a person.
		return copyInst, nil //nolint:nilerr // a verdict that cannot be read is reported, not a failed trial
	}
	spec.Progress(95, "stopping the copy to check that it saves its world")
	if doubt, err = t.confirmSave(ctx, jh, copyInst, got); err != nil {
		return nil, &phaseError{what: "check the world the copy saved", err: err}
	}
	copyInst.TestDoubt = string(doubt)
	return copyInst, nil
}

// copied is what a copy got from its server and has to keep through the update.
type copied struct {
	// framework is the mod framework, and world a world with saved data.
	framework, world bool
	// worldBytes is the size of all files of the world.
	worldBytes int64
}

// awaitCopy waits for the started copy copyID to report ready, and fails it unless it is still
// running and still carries the mod framework it got. A copy that is only late, or that started a
// new world, is doubted instead.
func (t *UpdateTester) awaitCopy(
	ctx context.Context, jh *jobs.Handle, copyID string, got copied,
) (TestDoubt, *phaseError) {
	copyInst, err := t.Chainer.fresh(ctx, copyID)
	if err != nil {
		return "", &phaseError{what: "read the copy", err: err}
	}
	ready, err := t.awaitReady(ctx, jh, copyInst)
	if err != nil {
		return "", &phaseError{what: "wait for the copy to be ready", err: err, boot: true}
	}
	if err := t.Chainer.requireState(ctx, copyID, instance.StateRunning); err != nil {
		return "", &phaseError{what: "check the copy is still running", err: err, boot: true}
	}
	if got.framework {
		kept, err := instance.HasDoorstop(copyInst.DataDir)
		switch {
		case err != nil:
			return "", &phaseError{what: "check the copy is still modded", err: err}
		case !kept:
			return "", &phaseError{
				what: "check the copy is still modded",
				err:  errors.New("the update removed the mod framework from the copy"),
				boot: true,
			}
		}
	}
	wait := t.WorldWait
	if !ready {
		wait = 0
	}
	switch isNew, err := t.startedNewWorld(ctx, jh, copyInst, got, wait); {
	case err != nil:
		return "", &phaseError{
			what: "check which world the copy opened", err: err, boot: errors.Is(err, instance.ErrStoppedWaiting),
		}
	case isNew:
		return DoubtNewWorld, nil
	case !ready:
		return DoubtNotReady, nil
	}
	return "", nil
}

// startedNewWorld reports whether copyInst logged that it found no data for the world it got,
// waiting up to wait for its log to say. A log that never does proves nothing and is noted. A cancel
// request ends the wait.
func (t *UpdateTester) startedNewWorld(
	ctx context.Context, jh *jobs.Handle, copyInst *store.Instance, got copied, wait time.Duration,
) (bool, error) {
	if !got.world || copyInst.ContainerID == nil {
		return false, nil
	}
	waitCtx, release := cancelOnRequest(ctx, jh)
	defer release()
	loaded, err := t.Streams.AwaitWorld(waitCtx, *copyInst.ContainerID, wait)
	switch {
	case ctx.Err() == nil && waitCtx.Err() != nil:
		return false, jobs.ErrCancelRequested
	case err != nil:
		return false, err
	case loaded == nil:
		jh.Log("the copy's log does not say whether its world loaded")
		return false, nil
	case !*loaded:
		jh.Log("warning: " + DoubtNewWorld.Reason())
	}
	return !*loaded, nil
}

// awaitReady waits up to twice ReadyTimeout for copyInst to log that it is ready, and reports
// whether it did. A copy that exits first is an error, and a cancel request ends the wait.
func (t *UpdateTester) awaitReady(ctx context.Context, jh *jobs.Handle, copyInst *store.Instance) (bool, error) {
	if copyInst.ContainerID == nil {
		return false, errors.New("the copy has no container")
	}
	limit := 2 * t.ReadyTimeout
	waitCtx, release := cancelOnRequest(ctx, jh)
	defer release()
	ready, err := t.Streams.AwaitReady(waitCtx, *copyInst.ContainerID, limit)
	switch {
	case ctx.Err() == nil && waitCtx.Err() != nil:
		return false, jobs.ErrCancelRequested
	case err != nil:
		return false, err
	case ready:
		jh.Log("the copy is ready")
	default:
		jh.Log(fmt.Sprintf("warning: the copy did not report ready within %s", limit))
	}
	return ready, nil
}

// finishTest runs once an update test of the server srcID started by origin has finished, with
// the failure it recorded or "": it applies the tested updates when p asked for that and
// applyDecision allows it, then announces the result.
func (t *UpdateTester) finishTest(
	ctx context.Context, srcID string, p *UpdateTestPayload, origin StepOrigin, failure string,
) {
	src, err := t.Chainer.fresh(ctx, srcID)
	if err != nil {
		slog.WarnContext(ctx, "read the server after its update test",
			slog.String("instance_id", srcID), slog.Any("error", err))
		return
	}
	res := &UpdateTestResult{Instance: src, Error: failure}
	if failure == "" {
		t.readResult(ctx, src, p.CopyID, res)
	}
	if p.Apply && failure == "" {
		t.applyTested(ctx, srcID, origin, res)
	}
	if t.Notify != nil {
		t.Notify(ctx, res)
	}
}

// applyTested queues the apply of the server srcID's passed test, on behalf of origin, when
// applyDecision allows it for the server as it is now and the server skips none of it, and records in res
// whether it did and why not.
func (t *UpdateTester) applyTested(ctx context.Context, srcID string, origin StepOrigin, res *UpdateTestResult) {
	src, err := t.Chainer.fresh(ctx, srcID)
	if err != nil {
		res.NotApplied = "the server could not be read: " + err.Error()
		return
	}
	apply, why := applyDecision(res.Verdict, instance.State(src.State), t.players(src.ID))
	if !apply {
		res.NotApplied = why
		return
	}
	skipped, err := skippedChange(ctx, t.DB, src.ID, res.Changes)
	if err != nil {
		skipped = "what the server skips could not be read: " + err.Error()
	}
	if skipped != "" {
		res.NotApplied = skipped
		return
	}
	if _, err := t.SubmitApply(ctx, &UpdateApplySubmission{
		Instance: src, RequestedBy: origin.RequestedBy, ScheduleID: origin.ScheduleID,
	}); err != nil {
		res.NotApplied = "the apply could not be queued: " + err.Error()
		return
	}
	res.Applying = true
}

// readResult fills res with what the copy copyID runs and how its mods loaded. What cannot be
// read is left nil and logged.
func (t *UpdateTester) readResult(ctx context.Context, src *store.Instance, copyID string, res *UpdateTestResult) {
	testCopy, err := t.Chainer.fresh(ctx, copyID)
	if err != nil {
		slog.WarnContext(ctx, "read the update test copy",
			slog.String("instance_id", copyID), slog.Any("error", err))
		return
	}
	if changes, err := t.Changes(ctx, src, testCopy); err == nil {
		res.Changes = &changes
	} else {
		slog.WarnContext(ctx, "compare the update test copy with its server",
			slog.String("instance_id", copyID), slog.Any("error", err))
	}
	if verdict, err := t.Verify(ctx, testCopy); err == nil {
		res.Verdict = verdict
	} else {
		slog.WarnContext(ctx, "read the update test copy's mod load",
			slog.String("instance_id", copyID), slog.Any("error", err))
	}
}

// players is the server id's player count from its log, nil while unknown or without a reader.
func (t *UpdateTester) players(id string) *int {
	if reader := t.Streams.Reader(id); reader != nil {
		return reader.Players()
	}
	return nil
}

// applyDecision says whether a passed test's updates may be applied unattended to a server in
// state with players on it, and why not when they may not: nothing may speak against the test, and
// the server must be stopped or running with nobody on it.
func applyDecision(verdict *TestVerdict, state instance.State, players *int) (apply bool, why string) {
	if problems := verdict.Problems(); len(problems) > 0 {
		return false, strings.Join(problems, "; ")
	}
	switch {
	case state == instance.StateStopped:
		return true, ""
	case state != instance.StateRunning:
		return false, fmt.Sprintf("the server was %s", state)
	case players == nil:
		return false, "the server's player count was unknown"
	case *players == 1:
		return false, "a player was on the server"
	case *players > 1:
		return false, fmt.Sprintf("%d players were on the server", *players)
	}
	return true, ""
}

// PendingMods lists the mod updates pending on the server id. A panel without a mod engine has
// none.
func (t *UpdateTester) PendingMods(ctx context.Context, id string) ([]manager.UpdateTarget, error) {
	if t.Installer == nil {
		return nil, nil
	}
	targets, err := t.Installer.Planner().PendingUpdates(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("find the pending mod updates: %w", err)
	}
	return targets, nil
}

// limitsText describes a copy's memory and CPU limits for the job log.
func limitsText(inst *store.Instance) string {
	cpu := "all cores"
	if inst.CPULimit != nil {
		cpu = fmt.Sprintf("%.1f cores", *inst.CPULimit)
	}
	return fmt.Sprintf("%d MB of memory and %s", inst.MemLimitMB, cpu)
}

// trialChain is the submission runStep needs to run a step against inst.
func trialChain(inst *store.Instance, requestedBy string) *ChainSubmission {
	return &ChainSubmission{Instance: inst, RequestedBy: requestedBy}
}

// trialFailure maps the error of one step to the job's outcome.
func trialFailure(ctx context.Context, err error, what string) jobs.Outcome {
	switch {
	case errors.Is(err, jobs.ErrCancelRequested):
		return jobs.Outcome{Status: jobs.StatusCancelled}
	case ctx.Err() != nil, errors.Is(err, jobs.ErrShuttingDown):
		return jobs.Failed(errcode.Interrupted, fmt.Errorf("%s: %w", what, err))
	default:
		return jobs.Outcome{
			Status: jobs.StatusFailed, ErrorCode: chainFailureCode(err),
			Error: fmt.Sprintf("%s: %v", what, err),
		}
	}
}

// cloneForTest submits the copy's clone job, waits for it and returns the copy's row.
func (t *UpdateTester) cloneForTest(
	ctx context.Context, jh *jobs.Handle, src *store.Instance, spec *trialSpec,
) (*store.Instance, error) {
	copyID := spec.CopyID
	name := src.Name + " update test"
	archiveID := store.NewID()
	run := &CloneRun{
		Source: src,
		Destination: &store.Instance{
			ID: copyID, Name: name, DataDir: instance.DataDir(t.DataRoot, copyID),
			CPULimit: t.testCPULimit(src),
		},
		ArchiveID: archiveID, RequestedBy: spec.RequestedBy, ScheduleID: spec.ScheduleID, UpdateTest: true,
		ArchivePath: filepath.Join(instance.BackupsDir(t.DataRoot), copyID,
			backup.Name(name, "clone", archiveID)),
		Within: spec.Within,
	}
	fresh, err := t.Chainer.fresh(ctx, src.ID)
	if err != nil {
		return nil, err
	}
	run.Source = fresh
	if run.liveSource() {
		jh.Log("the server is running, so its world is copied as of the game's last save")
	}
	job, err := t.submitClone(ctx, run)
	if err != nil {
		return nil, err
	}
	if err := t.Chainer.waitChild(ctx, jh, job); err != nil {
		return nil, err
	}
	return t.Chainer.fresh(ctx, copyID)
}

// submitClone queues the clone under the first free name: the one in run, then that name with
// 2, 3 and so on appended, since a server may already hold the first.
func (t *UpdateTester) submitClone(ctx context.Context, run *CloneRun) (*store.Job, error) {
	base := run.Destination.Name
	for n := 1; ; n++ {
		if n > 1 {
			run.Destination.Name = fmt.Sprintf("%s %d", base, n)
		}
		job, err := t.Cloner.SubmitOnFreePort(ctx, t.Ports, run)
		if !errors.Is(err, store.ErrInstanceNameTaken) || n == maxTrialNameAttempts {
			return job, err
		}
	}
}

// updateGame runs the game update sub describes on the stopped server id, which it fills in, and
// waits for it.
func (t *UpdateTester) updateGame(
	ctx context.Context, jh *jobs.Handle, id string, sub *GameUpdateSubmission,
) (result string, err error) {
	inst, err := t.Chainer.fresh(ctx, id)
	if err != nil {
		return "", err
	}
	sub.Instance, sub.Confirmed = inst, true
	job, err := t.GameUpdater.Submit(ctx, sub)
	if err != nil {
		return "", err
	}
	row, err := t.Chainer.waitChildRow(ctx, jh, job)
	if err != nil {
		return "", err
	}
	result = deref(row.Message)
	jh.Log(result)
	return result, nil
}

// updateMods runs the mod updates payload names on the stopped server id and waits for them. Nil
// updates mean every pending one. No updates to run is not an error.
func (t *UpdateTester) updateMods(
	ctx context.Context, jh *jobs.Handle, id string, payload *manager.InstallPayload, requestedBy string,
) error {
	if t.Installer == nil {
		return errors.New("this panel has no mod engine")
	}
	if payload.Updates == nil {
		var err error
		if payload.Updates, err = t.PendingMods(ctx, id); err != nil {
			return err
		}
	}
	if len(payload.Updates) == 0 {
		jh.Log("no mod updates are pending")
		return nil
	}
	inst, err := t.Chainer.fresh(ctx, id)
	if err != nil {
		return err
	}
	payload.Backup, payload.Unowned = true, installer.UnownedKeep
	job, err := t.Installer.Submit(ctx, &manager.InstallSubmission{
		Instance: inst, RequestedBy: requestedBy, Payload: payload, Admitted: true,
	})
	if err != nil {
		return err
	}
	return t.Chainer.waitChild(ctx, jh, job)
}

// waitSeconds is d as a wait step's seconds, within the bounds a step accepts.
func waitSeconds(d time.Duration) int {
	return min(max(int(d/time.Second), 1), MaxWaitSeconds)
}

// bootReport logs what the copy's loader said about each plugin and returns the job's result
// line. A copy whose loader log says nothing, or had not finished, is reported as such rather
// than as a success.
func (t *UpdateTester) bootReport(ctx context.Context, jh *jobs.Handle, copyInst *store.Instance) string {
	verdict, err := t.Verify(ctx, copyInst)
	started := "the copy started; "
	if verdict != nil && verdict.Doubt == DoubtNewWorld {
		// The first problem says how it started.
		started = ""
	}
	switch {
	case err != nil:
		return started + "its mods could not be checked: " + err.Error()
	case verdict.Result() == TestPassed && verdict.NoMods:
		return "the copy started and reported ready; it has no mods to check"
	case verdict.Load == nil:
		return started + strings.Join(verdict.Problems(), "; ")
	}
	for _, f := range verdict.Load.Failed {
		jh.Log(fmt.Sprintf("%s %s did not load: %s", f.Name, f.Version, f.Reason))
	}
	for _, c := range verdict.Crashed {
		jh.Log(fmt.Sprintf("%s %s crashed while loading: %s", c.Name, c.Version, c.Reason))
	}
	loaded := fmt.Sprintf("%s%d mods loaded", started, verdict.Load.LoadedCount())
	if problems := verdict.Problems(); len(problems) > 0 {
		return loaded + "; " + strings.Join(problems, "; ")
	}
	if names := verdict.CrashedNames(instance.CrashBeforeCrashed); len(names) > 0 {
		return loaded + " and none newly failed; crashing while loading, as on the server: " +
			strings.Join(names, ", ")
	}
	return loaded + " and none failed"
}

// TestVerdict is what a test copy's mod loader said about the copy's enabled mods.
type TestVerdict struct {
	// NoMods is a copy without the mod framework: there is no mod load to check, and its test is
	// judged by the copy reporting ready and staying up.
	NoMods bool
	// Load is the loader's last run, nil when the copy wrote no loader log.
	Load *instance.PluginLoad
	// Failed are the enabled packages the loader said it could not load.
	Failed []FailedMod
	// NotSeen are the enabled plugin packages the loader did not name.
	NotSeen []string
	// Crashed are the plugins that threw while loading, each with what the server's own last start
	// said about it. The loader counts them as loaded.
	Crashed []instance.ComparedCrash
	// Doubt is what the test itself gives cause to doubt, whatever the loader said.
	Doubt TestDoubt
}

// FailedMod is an installed package the mod loader could not load, with the loader's line.
type FailedMod struct {
	FullName, Reason string
}

// Problems lists, as phrases, everything that keeps the test from passing: the test's own doubt,
// then what loadProblems finds. Empty means the test passed. Nil is a verdict that could not be
// read.
func (v *TestVerdict) Problems() []string {
	return v.ProblemsNaming(func(names []string) string { return strings.Join(names, ", ") })
}

// ProblemsNaming is Problems with each list of mod names written by list, for a reader that needs
// them quoted.
func (v *TestVerdict) ProblemsNaming(list func(names []string) string) []string {
	if v == nil {
		return []string{"the copy's mods could not be checked"}
	}
	problems := v.loadProblems(list)
	if reason := v.Doubt.Reason(); reason != "" {
		problems = append([]string{reason}, problems...)
	}
	return problems
}

// CrashedNames lists the plugins that crashed on the copy with the given history on the server, each
// once.
func (v *TestVerdict) CrashedNames(before instance.CrashBefore) []string {
	var names []string
	for _, c := range v.Crashed {
		if c.Before == before && !slices.Contains(names, c.Name) {
			names = append(names, c.Name)
		}
	}
	return names
}

// loadProblems lists what keeps the loader's log from saying every mod loaded: no log, a loader
// that had not finished, failed plugins, crashes the server's last start did not have, packages it
// never named and a count it did not keep. An unfinished run leaves out the last two, since the
// rest of its plugins are still to come.
func (v *TestVerdict) loadProblems(list func(names []string) string) []string {
	if v.NoMods {
		return nil
	}
	if v.Load == nil {
		return []string{"the mod loader left no log that could be read, so no mod was checked"}
	}
	var problems []string
	if !v.Load.Complete {
		problems = append(problems, "the mod loader had not finished when the copy was checked")
	}
	if n := len(v.Load.Failed); n > 0 {
		names := make([]string, 0, n)
		for _, f := range v.Load.Failed {
			names = append(names, f.Name)
		}
		problems = append(problems, fmt.Sprintf("%d failed: %s", n, list(names)))
	}
	if names := v.CrashedNames(instance.CrashBeforeLoaded); len(names) > 0 {
		problems = append(problems, fmt.Sprintf("%d newly crashed while loading: %s", len(names), list(names)))
	}
	if names := v.CrashedNames(instance.CrashBeforeUnknown); len(names) > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d crashed while loading, and the server's last start does not say whether it did there: %s",
			len(names), list(names)))
	}
	if !v.Load.Complete {
		return problems
	}
	if len(v.NotSeen) > 0 {
		problems = append(problems, "the loader said nothing about "+list(v.NotSeen))
	}
	if d := v.Load.Discrepancy(); d != "" {
		problems = append(problems, d)
	}
	return problems
}

// Verify reads what testCopy's mod loader said about each of its enabled mods, with the doubt its
// test left. A copy without the mod framework has no log to read and gets a NoMods verdict. A copy
// that started a new world has failed whether or not that can be read.
func (t *UpdateTester) Verify(ctx context.Context, testCopy *store.Instance) (*TestVerdict, error) {
	verdict, err := t.readVerdict(ctx, testCopy)
	if err != nil && TestDoubt(testCopy.TestDoubt) == DoubtNewWorld {
		slog.WarnContext(ctx, "the mods of a copy that started a new world could not be checked",
			slog.String("instance_id", testCopy.ID), slog.Any("error", err))
		return &TestVerdict{Doubt: DoubtNewWorld}, nil
	}
	return verdict, err
}

// readVerdict is Verify without its exception for a new world.
func (t *UpdateTester) readVerdict(ctx context.Context, testCopy *store.Instance) (*TestVerdict, error) {
	doubt := TestDoubt(testCopy.TestDoubt)
	modded, err := instance.HasDoorstop(testCopy.DataDir)
	if err != nil {
		return nil, fmt.Errorf("check whether %s is modded: %w", testCopy.Name, err)
	}
	if !modded {
		return &TestVerdict{NoMods: true, Doubt: doubt}, nil
	}
	load, err := instance.ReadPluginLoad(testCopy.DataDir, t.Streams.Patterns())
	if err != nil {
		return nil, fmt.Errorf("read the mod loader log of %s: %w", testCopy.Name, err)
	}
	verdict := &TestVerdict{Load: load, Doubt: doubt}
	if load == nil {
		return verdict, nil
	}
	before, err := instance.ReadKeptPluginLoad(testCopy.DataDir, t.Streams.Patterns())
	if err != nil {
		return nil, fmt.Errorf("read the mod loader log %s was copied with: %w", testCopy.Name, err)
	}
	verdict.Crashed = load.CompareCrashes(before)
	mods, err := t.DB.InstanceMods(ctx, testCopy.ID)
	if err != nil {
		return nil, fmt.Errorf("read the mods of %s: %w", testCopy.Name, err)
	}
	for i := range mods {
		if !mods[i].Enabled {
			continue
		}
		var manifest []installer.ManifestEntry
		// A manifest that will not decode places no plugin, so the mod has no status.
		_ = json.Unmarshal([]byte(mods[i].FileManifest), &manifest)
		switch status, reason := load.ModStatus(mods[i].FullName, installer.Paths(manifest)); status {
		case instance.ModFailed:
			verdict.Failed = append(verdict.Failed, FailedMod{FullName: mods[i].FullName, Reason: reason})
		case instance.ModNotSeen:
			verdict.NotSeen = append(verdict.NotSeen, mods[i].FullName)
		case instance.ModLoaded, instance.ModCrashed:
		}
	}
	return verdict, nil
}

// TestChanges is what an update-test copy runs that its source does not.
type TestChanges struct {
	// SourceBuildID and CopyBuildID are the game builds the two servers have installed.
	SourceBuildID, CopyBuildID string
	// Mods are the packages the copy runs at a newer version than its source, at the copy's
	// version.
	Mods []manager.UpdateTarget
}

// GameChanged reports whether the copy runs another game build than its source.
func (c *TestChanges) GameChanged() bool { return c.CopyBuildID != c.SourceBuildID }

// GameNewer reports whether the copy runs a newer game build than its source. Build ids are
// numbers that grow; ids that are not numbers count as newer when they differ.
func (c *TestChanges) GameNewer() bool {
	copyID, copyErr := strconv.ParseUint(c.CopyBuildID, 10, 64)
	sourceID, sourceErr := strconv.ParseUint(c.SourceBuildID, 10, 64)
	if copyErr != nil || sourceErr != nil {
		return c.GameChanged()
	}
	return copyID > sourceID
}

// Changes compares the game build and the installed mod versions of src and its test copy.
func (t *UpdateTester) Changes(ctx context.Context, src, testCopy *store.Instance) (TestChanges, error) {
	var c TestChanges
	var err error
	if c.SourceBuildID, err = instance.InstalledBuildID(src.DataDir); err != nil {
		return c, fmt.Errorf("read the game build of %s: %w", src.Name, err)
	}
	if c.CopyBuildID, err = instance.InstalledBuildID(testCopy.DataDir); err != nil {
		return c, fmt.Errorf("read the game build of %s: %w", testCopy.Name, err)
	}
	srcMods, err := t.ReadMods(ctx, src)
	if err != nil {
		return c, fmt.Errorf("read the mods of %s: %w", src.Name, err)
	}
	copyMods, err := t.ReadMods(ctx, testCopy)
	if err != nil {
		return c, fmt.Errorf("read the mods of %s: %w", testCopy.Name, err)
	}
	c.Mods = diffMods(srcMods, copyMods)
	return c, nil
}

// diffMods lists the packages installed in both sets that are newer in the second, at the
// version of the second. A package only one set has is not an update of the other, and a
// package that is older in the second, because the first moved on, is not applied.
func diffMods(from, to []store.InstanceMod) []manager.UpdateTarget {
	installed := make(map[string]string, len(from))
	for i := range from {
		installed[from[i].FullName] = from[i].Version
	}
	var targets []manager.UpdateTarget
	for i := range to {
		m := &to[i]
		if was, ok := installed[m.FullName]; ok && manager.Newer(m.Version, was) {
			targets = append(targets, manager.UpdateTarget{
				FullName: m.FullName, Source: m.Source.String(), FromVersion: was, Version: m.Version,
			})
		}
	}
	return targets
}

// UpdateApplyPayload is what an update-apply job records.
type UpdateApplyPayload struct {
	CopyID string `json:"copy_id"`
	// BuildID is the game build to install, empty when the server already runs it.
	BuildID string                 `json:"build_id,omitempty"`
	Mods    []manager.UpdateTarget `json:"mods,omitempty"`
}

// newApplyPayload is the apply of the copy copyID given what it runs that its server does not: the
// mod versions that are newer, and its game build when that is newer too.
func newApplyPayload(copyID string, changes TestChanges) UpdateApplyPayload {
	payload := UpdateApplyPayload{CopyID: copyID, Mods: changes.Mods}
	if changes.GameNewer() {
		payload.BuildID = changes.CopyBuildID
	}
	return payload
}

// UpdateApplySubmission carries the inputs recorded when an apply is queued.
type UpdateApplySubmission struct {
	Instance    *store.Instance
	RequestedBy string
	// ScheduleID is the schedule whose test queued the apply, "" for one a person started.
	ScheduleID string
	Audit      *store.AuditEntry
}

// ErrNoUpdateTest is a refusal to apply a test that has no copy.
var ErrNoUpdateTest = errors.New("this server has no update test copy")

// ErrUpdateTestUnsettled is a refusal to apply a copy that is still being created or changed,
// or that failed and was parked.
var ErrUpdateTestUnsettled = errors.New("the update test copy is not ready to be applied")

// ApplyBlocker says why testCopy's updates cannot be applied to src, or returns nil. A copy
// can be applied once it is stopped or running and its test ran to the end: a test that failed
// or was cancelled may have left it with only part of the update, and never booted.
// The error reads as a sentence the panel shows beside the disabled apply.
func (t *UpdateTester) ApplyBlocker(ctx context.Context, src, testCopy *store.Instance) error {
	switch state := instance.State(testCopy.State); {
	case state == instance.StateError:
		return fmt.Errorf("%w: it is in error, so a step of its test or its run failed; "+
			"check its jobs, then discard it and test again", ErrUpdateTestUnsettled)
	case state != instance.StateStopped && state != instance.StateRunning:
		return fmt.Errorf("%w: it is %s", ErrUpdateTestUnsettled, state)
	case !testCopy.TestPassed:
		return fmt.Errorf("%w: its test did not run to the end; check the update test job, "+
			"then discard the copy and test again", ErrUpdateTestUnsettled)
	}
	return nil
}

// SubmitApply queues the installation of what sub.Instance's test copy runs onto the server.
func (t *UpdateTester) SubmitApply(ctx context.Context, sub *UpdateApplySubmission) (*store.Job, error) {
	src := sub.Instance
	testCopy, err := t.DB.InstanceTestCopy(ctx, src.ID)
	if err != nil {
		return nil, fmt.Errorf("find the update test copy: %w", err)
	}
	if testCopy == nil {
		return nil, ErrNoUpdateTest
	}
	if err := t.ApplyBlocker(ctx, src, testCopy); err != nil {
		return nil, err
	}
	changes, err := t.Changes(ctx, src, testCopy)
	if err != nil {
		return nil, err
	}
	payload := newApplyPayload(testCopy.ID, changes)
	id := src.ID
	job, err := t.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindUpdateApply, LockKey: jobs.ChainLockKey(id),
		InstanceID: &id, InstanceName: src.Name, RequestedBy: sub.RequestedBy,
		ScheduleID: sub.ScheduleID, Payload: payload, Audit: sub.Audit,
	}, t.runApply(src.ID, &payload, sub.RequestedBy))
	if err != nil {
		return nil, fmt.Errorf("submit update apply for instance %s: %w", id, err)
	}
	return job, nil
}

// runApply is the update-apply job: stop the server if it runs, install the tested game build
// and mod versions, start it again if it was running and delete the copy. A failure leaves the
// copy in place. The job can be cancelled until it records applyStarted.
func (t *UpdateTester) runApply(srcID string, p *UpdateApplyPayload, requestedBy string) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		src, err := t.beginApply(ctx, jh, srcID)
		if err != nil {
			return trialFailure(ctx, err, "begin the apply")
		}
		applied, err := t.applyCopy(ctx, jh, src, p, trialChain(src, requestedBy),
			func(pct int, msg string) { jh.Progress(ctx, pct, msg) })
		if err != nil {
			return phaseFailure(ctx, err)
		}
		jh.Progress(ctx, 100, applyReport(p, &applied))
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}
}

// appliedUpdate is what an apply did.
type appliedUpdate struct {
	// running is whether the server was running before it, and so runs again.
	running bool
	// gameUpdate is the result line of the game update it ran, "" for none.
	gameUpdate string
}

// applyCopy installs the game build and mod versions p records onto src and deletes the test copy
// p names. src is stopped first only when it runs and something is to be installed, and started
// again only then, so a stopped server stays stopped. It runs inside the caller's job; a failed phase is
// returned as a *phaseError, and a copy that could not be deleted after a successful install is only
// logged. An update that GameUpdater.Check refuses, or that the disk has no room for, fails before src is
// stopped. in is the caller's own chain, whose reservation, if any, was made for the update too.
func (t *UpdateTester) applyCopy(
	ctx context.Context, jh *jobs.Handle, src *store.Instance, p *UpdateApplyPayload, in *ChainSubmission,
	progress func(pct int, msg string),
) (applied appliedUpdate, err error) {
	applied.running = instance.State(src.State) == instance.StateRunning
	installs := p.BuildID != "" || len(p.Mods) > 0
	stops := applied.running && installs
	if installs && in.Space == nil {
		if err := t.Engine.CheckDiskRoom(jobs.KindUpdateApply); err != nil {
			return applied, &phaseError{what: "apply the update", err: err}
		}
	}
	if p.BuildID != "" {
		space, err := t.reserveUpdate(ctx, src, p.BuildID, in.Space)
		if err != nil {
			return applied, &phaseError{what: "update the game", err: err}
		}
		defer space.Release()
		in = &ChainSubmission{Instance: src, RequestedBy: in.RequestedBy, Space: space}
	}
	for i, step := range t.applySteps(src, p, in, stops, &applied) {
		progress(step.progress, step.message)
		if err := step.run(ctx, jh); err != nil {
			// The stop is the first step, so a later one failing means it succeeded.
			if stops && i > 0 {
				jh.Log("the server was stopped for the update and has not been started again")
			}
			return applied, &phaseError{what: step.failure, err: err}
		}
	}

	progress(90, "deleting the copy")
	if err := t.deleteCopy(ctx, jh, p.CopyID, in.RequestedBy); err != nil {
		if ctx.Err() != nil {
			return applied, &phaseError{what: "delete the copy", err: err}
		}
		jh.Log("the update is applied, but the copy was not deleted: " + err.Error())
	}
	return applied, nil
}

// beginApply reads the server and closes cancellation. A cancel requested before that is
// returned as jobs.ErrCancelRequested, with nothing changed.
func (t *UpdateTester) beginApply(ctx context.Context, jh *jobs.Handle, srcID string) (*store.Instance, error) {
	src, err := t.Chainer.fresh(ctx, srcID)
	if err != nil {
		return nil, err
	}
	// Closed first, so a cancel is either refused or seen here.
	if err := jh.Checkpoint(ctx, applyStarted); err != nil {
		return nil, fmt.Errorf("record the start: %w", err)
	}
	if jh.CancelRequested(ctx) {
		return nil, jobs.ErrCancelRequested
	}
	return src, nil
}

// trialStep is one step of an apply: the progress and message shown while it runs, how its
// failure is described and what it does.
type trialStep struct {
	progress         int
	message, failure string
	run              func(context.Context, *jobs.Handle) error
}

// reserveUpdate checks that src can be updated to build and sets the space for it aside, out of within first.
func (t *UpdateTester) reserveUpdate(
	ctx context.Context, src *store.Instance, build string, within *instance.SpaceReservation,
) (*instance.SpaceReservation, error) {
	if err := t.GameUpdater.Check(src); err != nil {
		return nil, err
	}
	space, err := t.GameUpdater.Plan(ctx, src, build)
	if err != nil {
		return nil, err
	}
	return space, space.Within(within).Reserve()
}

// applySteps is the work of an apply on src, in order: stop it if it runs, install the tested
// game build and mod versions where they differ, and start it again if it was running. When both
// differ, the game update saves the one setup that goes back before the apply. Its result line is
// recorded in applied.
func (t *UpdateTester) applySteps(
	src *store.Instance, p *UpdateApplyPayload, in *ChainSubmission, stops bool, applied *appliedUpdate,
) []trialStep {
	chain := trialChain(src, in.RequestedBy)
	requestedBy := in.RequestedBy
	runChainStep := func(typ string) func(context.Context, *jobs.Handle) error {
		return func(ctx context.Context, jh *jobs.Handle) error {
			_, err := t.Chainer.runStep(ctx, jh, chain, &ChainStep{Type: typ})
			return err
		}
	}
	var steps []trialStep
	if stops {
		steps = append(steps, trialStep{5, "stopping the server", "stop the server", runChainStep(StepStop)})
	}
	setupName := setupNameBefore(p)
	if p.BuildID != "" {
		steps = append(steps, trialStep{
			20, "installing game build " + p.BuildID, "update the game",
			func(ctx context.Context, jh *jobs.Handle) (err error) {
				applied.gameUpdate, err = t.updateGame(ctx, jh, src.ID, &GameUpdateSubmission{
					BuildID: p.BuildID, SetupName: setupName, RequestedBy: requestedBy, AllowSkipped: true,
					Within: in.Space,
				})
				return err
			},
		})
	}
	if len(p.Mods) > 0 {
		steps = append(steps, trialStep{
			50, "updating mods", "update the mods",
			func(ctx context.Context, jh *jobs.Handle) error {
				return t.updateMods(ctx, jh, src.ID, &manager.InstallPayload{
					Updates: p.Mods, SetupSaved: setupName != "",
				}, requestedBy)
			},
		})
	}
	if stops {
		steps = append(steps, trialStep{75, "starting the server", "start the server", runChainStep(StepStart)})
	}
	return steps
}

// setupNameBefore names the setup saved before an apply that changes both the game and the mods,
// "" for one that changes only one of them, whose update names its own.
func setupNameBefore(p *UpdateApplyPayload) string {
	switch n := len(p.Mods); {
	case p.BuildID == "" || n == 0:
		return ""
	case n == 1:
		return "Before updating the game and " + p.Mods[0].FullName
	default:
		return fmt.Sprintf("Before updating the game and %d mods", n)
	}
}

// deleteCopy stops the copy if it runs and deletes it with its world and backups.
func (t *UpdateTester) deleteCopy(ctx context.Context, jh *jobs.Handle, copyID, requestedBy string) error {
	testCopy, err := t.Chainer.fresh(ctx, copyID)
	if err != nil {
		return err
	}
	if instance.State(testCopy.State) == instance.StateRunning {
		if _, err := t.Chainer.runStep(
			ctx,
			jh,
			trialChain(testCopy, requestedBy),
			&ChainStep{Type: StepStop},
		); err != nil {
			return fmt.Errorf("stop the copy: %w", err)
		}
		if testCopy, err = t.Chainer.fresh(ctx, copyID); err != nil {
			return err
		}
	}
	job, err := t.Deleter.Submit(ctx, &DeleteSubmission{Instance: testCopy, RequestedBy: requestedBy})
	if err != nil {
		return err
	}
	return t.Chainer.waitChild(ctx, jh, job)
}

// applyReport is the job's result line: what the apply changed and whether the server runs afterwards.
func applyReport(p *UpdateApplyPayload, applied *appliedUpdate) string {
	var parts []string
	if applied.gameUpdate != "" {
		parts = append(parts, applied.gameUpdate)
	}
	if n := len(p.Mods); n == 1 {
		parts = append(parts, "1 mod updated.")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d mods updated.", n))
	}
	if len(parts) == 0 {
		parts = append(parts, "No changes were needed.")
	}
	if applied.running {
		return strings.Join(append(parts, "The server is running."), " ")
	}
	return strings.Join(append(parts, "The server is stopped."), " ")
}
