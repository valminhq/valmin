package control

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// runTest is a chain run's update test: whether it passed, the copy it left for the update step to
// apply, and what is announced when the run ends.
type runTest struct {
	passed bool
	// reason says why the test did not pass.
	reason string
	copyID string
	// modsAtClone is the server's enabled mods when the copy was made, so an apply can tell they
	// have not changed since.
	modsAtClone map[string]string
	// result is announced when the run ends; nil when no trial ran, which is not announced.
	result *UpdateTestResult
	// applied is set once the update step installed the copy's updates; notApplied says why it
	// did not.
	applied    bool
	notApplied string
}

// runChainStep carries out one step of a chain's run. It skips a step whose only_if conditions do
// not all hold, runs the update test step and a scheduled update step, keeps a scheduled start
// from waking a server that was stopped before the run began, refuses to stop a running server on a
// schedule as stopLeadsSomewhere does, and leaves every other step to runStep.
func (c *Chainer) runChainStep(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, run *chainRun, step *ChainStep,
) error {
	if step.Type == StepStop {
		run.stopSeen = true
	}
	inst, err := c.fresh(ctx, in.Instance.ID)
	if err != nil {
		return err
	}
	if err := c.requireOnlyIf(ctx, in, run, inst, step); err != nil {
		return err
	}
	scheduled := in.ScheduleID != ""
	stopped := instance.State(inst.State) == instance.StateStopped
	switch {
	case step.Type == StepTestUpdate:
		return c.testStep(ctx, jh, in, run, step)
	case step.Type == StepGameUpdate && scheduled:
		return c.testedUpdateStep(ctx, jh, in, run, inst)
	case step.Type == StepStart && scheduled && run.stopSeen && run.stoppedBefore && stopped:
		return fmt.Errorf("%w: the server was stopped before this run began, so it stays stopped", errStepSkipped)
	case step.Type == StepStop && scheduled:
		if err := c.stopLeadsSomewhere(ctx, in, inst, run); err != nil {
			return err
		}
	}
	job, err := c.runStep(ctx, jh, in, step)
	run.note(jh, job)
	return err
}

// stopLeadsSomewhere refuses to stop the running inst for steps that cannot run: with a WorldTooNewError
// when a step after the stop is to start it again and cannot, which would take it down for good, with an
// InTheWayError when one is to update the game and updateBlocked refuses it, and when the disk has no room for
// all that the steps after it write. What they write is then reserved for in.
func (c *Chainer) stopLeadsSomewhere(
	ctx context.Context, in *ChainSubmission, inst *store.Instance, run *chainRun,
) error {
	if instance.State(inst.State) != instance.StateRunning {
		return nil
	}
	has := func(typ string) bool {
		return slices.ContainsFunc(run.after, func(s ChainStep) bool { return s.Type == typ })
	}
	if has(StepGameUpdate) {
		if err := c.updateBlocked(ctx, inst, run); err != nil {
			return err
		}
	}
	if has(StepStart) {
		if err := c.Starter.GameBuilds.CheckStart(ctx, inst); err != nil {
			return err
		}
	}
	if !has(StepBackup) && !has(StepGameUpdate) && !has(StepTestUpdate) {
		return nil
	}
	space, err := c.planAfterStop(ctx, inst, run)
	if err != nil {
		return err
	}
	if err := space.Within(in.Space).Reserve(); err != nil {
		return err
	}
	in.Space.Release()
	in.Space = space
	return nil
}

// updateBlocked returns an InTheWayError when run's scheduled game update is due and GameUpdater.Check refuses it.
func (c *Chainer) updateBlocked(ctx context.Context, inst *store.Instance, run *chainRun) error {
	due, err := c.updateDue(ctx, inst, run)
	if err != nil || !due {
		return err
	}
	return c.GameUpdater.Check(inst)
}

// updateDue reports whether run's scheduled game update has something to install on inst. It has once its test
// passed or, before any test, while a newer build is out.
func (c *Chainer) updateDue(ctx context.Context, inst *store.Instance, run *chainRun) (bool, error) {
	if run.test != nil {
		return run.test.passed, nil
	}
	status, err := ObserveGame(ctx, c.DB, inst)
	return err == nil && NoGameUpdate(&status) == "", err
}

// requireOnlyIf skips step, with the first failing condition's reason, unless every condition of
// its only_if holds for inst. A skipped update records the reason for the run's announcement.
func (c *Chainer) requireOnlyIf(
	ctx context.Context, in *ChainSubmission, run *chainRun, inst *store.Instance, step *ChainStep,
) error {
	ok, reason, err := c.holds(ctx, &conditionEnv{chainer: c, in: in, run: run, inst: inst}, step.OnlyIf)
	if err != nil || ok {
		return err
	}
	if step.Type == StepGameUpdate && run.test != nil {
		run.test.notApplied = reason
	}
	return fmt.Errorf("%w: %s", errStepSkipped, reason)
}

// holds reports whether every condition named holds for env, with the first failing one's reason.
func (c *Chainer) holds(
	ctx context.Context, env *conditionEnv, names []string,
) (ok bool, reason string, err error) {
	for _, name := range names {
		check := conditions[name].check
		if check == nil {
			return false, "", fmt.Errorf("no condition %q to check", name)
		}
		ok, reason, err := check(ctx, env)
		if err != nil {
			return false, "", fmt.Errorf("check %s: %w", name, err)
		}
		if !ok {
			return false, reason, nil
		}
	}
	return true, "", nil
}

// testStep runs a test_update step: it tests the pending game update, with mod updates when the
// step asks for them, and records the result for the steps after it. A test that has nothing to
// try is skipped; one that ran and did not pass is done, with the reason logged.
func (c *Chainer) testStep(
	ctx context.Context,
	jh *jobs.Handle,
	in *ChainSubmission,
	run *chainRun,
	step *ChainStep,
) error {
	if run.test != nil {
		return fmt.Errorf("%w: the update was already tested in this run", errStepSkipped)
	}
	test, err := c.testUpdate(ctx, jh, in, step.UpdateMods)
	if err != nil {
		return err
	}
	run.test = test
	switch {
	case test.passed:
		jh.Log("the update test passed")
	case test.result == nil:
		return fmt.Errorf("%w: %s", errStepSkipped, test.reason)
	default:
		jh.Log("the update test did not pass: " + test.reason)
	}
	return nil
}

// testedUpdateStep runs a scheduled game update step on inst: it applies the copy of this run's passed
// test, testing the update first when no test step came before it. An update updateBlocked refuses is not
// tested.
func (c *Chainer) testedUpdateStep(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, run *chainRun, inst *store.Instance,
) error {
	if err := c.updateBlocked(ctx, inst, run); err != nil {
		return err
	}
	if run.test == nil {
		test, err := c.testUpdate(ctx, jh, in, false)
		if err != nil {
			return err
		}
		run.test = test
	}
	if !run.test.passed {
		return fmt.Errorf("%w: the update was not applied: %s", errStepSkipped, run.test.reason)
	}
	return c.applyTested(ctx, jh, in, run)
}

// testUpdate tests the game update pending for the chain's server on a copy, inside the chain's
// job. It returns a test that did not pass, with its reason and no copy, when there is nothing to
// try: the game is current or its newest build unknown, a copy is in the way, or the host has no
// memory or disk space for one. A copy that runs nothing newer than the server is deleted and not announced.
func (c *Chainer) testUpdate(
	ctx context.Context,
	jh *jobs.Handle,
	in *ChainSubmission,
	withMods bool,
) (*runTest, error) {
	t := c.Tester
	src, err := c.fresh(ctx, in.Instance.ID)
	if err != nil {
		return nil, err
	}
	if reason, err := c.nothingToTest(ctx, jh, in, src); err != nil || reason != "" {
		return &runTest{reason: reason}, err
	}
	space, reason, err := c.reserveTest(ctx, in, src)
	if err != nil || reason != "" {
		return &runTest{reason: reason}, err
	}
	defer space.Release()
	mods := false
	if withMods {
		targets, err := t.PendingMods(ctx, src.ID)
		if err != nil {
			return nil, err
		}
		mods = len(targets) > 0
	}
	atClone, err := enabledMods(ctx, c.DB, src.ID)
	if err != nil {
		return nil, err
	}
	copyID := store.NewID()
	copyInst, err := t.trial(ctx, jh, src, &trialSpec{
		CopyID: copyID, Game: true, Mods: mods,
		RequestedBy: in.RequestedBy, ScheduleID: in.ScheduleID, Unattended: true,
		Progress: func(_ int, msg string) { jh.Log(msg) }, Within: space,
	})
	if err != nil {
		return c.failedTrial(ctx, jh, in, src, copyID, err)
	}
	if err := c.DB.MarkTestPassed(ctx, copyInst.ID, copyInst.TestDoubt); err != nil {
		return nil, err
	}
	jh.Log(t.bootReport(ctx, jh, copyInst))
	res := &UpdateTestResult{Instance: src}
	t.readResult(ctx, src, copyInst.ID, res)
	if res.Unchanged() {
		if err := t.deleteCopy(ctx, jh, copyInst.ID, in.RequestedBy); err != nil {
			jh.Log("the copy runs nothing newer than the server, but it was not deleted: " + err.Error())
		}
		return &runTest{reason: "the copy runs nothing newer than the server"}, nil
	}
	test := &runTest{copyID: copyInst.ID, modsAtClone: atClone, result: res}
	if err := c.judge(ctx, test); err != nil {
		return nil, err
	}
	return test, nil
}

// judge records in test whether its verdict passed and why not. A failed one is also recorded on
// the copy, so later runs wait for something newer; a test that needs a look is tried again.
func (c *Chainer) judge(ctx context.Context, test *runTest) error {
	test.reason = strings.Join(test.result.Verdict.Problems(), "; ")
	switch test.result.Verdict.Result() {
	case TestPassed:
		test.passed = true
	case TestFailed:
		return c.DB.MarkTestFailed(ctx, test.copyID)
	case TestNeedsLook:
	}
	return nil
}

// failedTrial is the test of a trial that failed with err. A cancel or a shutdown is returned as
// it is. Otherwise the failure is announced; a copy that failed to boot is kept for inspection
// and marked failed, and one left by any other failure is deleted so the next run tries again.
func (c *Chainer) failedTrial(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, src *store.Instance, copyID string, err error,
) (*runTest, error) {
	var failed *phaseError
	if ctx.Err() != nil || errors.Is(err, jobs.ErrCancelRequested) || errors.Is(err, jobs.ErrShuttingDown) ||
		!errors.As(err, &failed) {
		return nil, err
	}
	test := &runTest{reason: err.Error(), result: &UpdateTestResult{Instance: src, Error: err.Error()}}
	testCopy, readErr := c.DB.InstanceByID(ctx, copyID)
	switch {
	case readErr != nil:
		return nil, readErr
	case testCopy == nil:
	case failed.boot:
		if err := c.DB.MarkTestFailed(ctx, copyID); err != nil {
			return nil, err
		}
		jh.Log(fmt.Sprintf("the copy %q is kept for inspection", testCopy.Name))
	default:
		if err := c.Tester.deleteCopy(ctx, jh, copyID, in.RequestedBy); err != nil {
			jh.Log("the copy of the failed test was not deleted: " + err.Error())
		}
	}
	return test, nil
}

// nothingToTest says why src has no game update to test now, "" when it has one: its branch's
// newest build is unknown, skipped or already installed, a copy is in the way, or the host has no memory
// for another. A copy an earlier scheduled run made is deleted to make room.
func (c *Chainer) nothingToTest(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, src *store.Instance,
) (string, error) {
	status, err := ObserveGame(ctx, c.DB, src)
	if err != nil {
		return "", err
	}
	if reason := NoGameUpdate(&status); reason != "" {
		return reason, nil
	}
	if reason, err := c.clearLeftoverCopy(ctx, jh, in, src); err != nil || reason != "" {
		return reason, err
	}
	var lowMemory *LowMemoryError
	if err := c.Tester.checkMemory(ctx, src); errors.As(err, &lowMemory) {
		return lowMemory.Error(), nil
	} else if err != nil {
		return "", err
	}
	return "", nil
}

// clearLeftoverCopy makes room for a new test copy of src by deleting the one leftoverCopy names, whose space the
// chain in keeps for the new one. It returns the reason when the copy has to stay.
func (c *Chainer) clearLeftoverCopy(
	ctx context.Context, jh *jobs.Handle, in *ChainSubmission, src *store.Instance,
) (string, error) {
	testCopy, reason, err := c.leftoverCopy(ctx, src)
	if err != nil || testCopy == nil {
		return reason, err
	}
	freed, err := c.Tester.Cloner.Space.freedBy(testCopy)
	if err != nil {
		return "", err
	}
	in.Space.Grow(freed)
	jh.Log(fmt.Sprintf("replacing the update test copy %q an earlier scheduled run made", testCopy.Name))
	if err := c.Tester.deleteCopy(ctx, jh, testCopy.ID, in.RequestedBy); err != nil {
		return "", fmt.Errorf("replace the earlier update test copy: %w", err)
	}
	return "", nil
}

// leftoverCopy returns the test copy of src that a new one replaces, nil when there is none, or the reason why
// there can be no new one. A copy a person made is left alone; a copy an earlier scheduled run made is replaced,
// unless its test failed and nothing newer has come out and no update was skipped since it was made.
func (c *Chainer) leftoverCopy(
	ctx context.Context, src *store.Instance,
) (testCopy *store.Instance, reason string, err error) {
	testCopy, err = c.DB.InstanceTestCopy(ctx, src.ID)
	if err != nil || testCopy == nil {
		return nil, "", err
	}
	if !testCopy.TestScheduled {
		return nil, "a person's update test copy exists; apply or discard it", nil
	}
	if testCopy.TestFailed {
		newer, err := c.Tester.changedSince(ctx, src, testCopy.CreatedAt)
		if err != nil {
			return nil, "", err
		}
		if !newer {
			return nil, "waiting for a newer game build or mod release than the last failed test", nil
		}
	}
	return testCopy, "", nil
}

// applyTested installs what the copy of run's test runs onto the chain's server under applyCopy's rule: a
// running server is stopped and started again, a stopped one stays stopped. It is skipped, with
// the reason recorded for the announcement, when the copy is gone, the server's mods changed after
// the copy was made, applyBlocked finds a reason or the server skips an update on the copy. The chain cannot
// be cancelled while the copy is applied.
func (c *Chainer) applyTested(ctx context.Context, jh *jobs.Handle, in *ChainSubmission, run *chainRun) error {
	test := run.test
	skip := func(reason string) error {
		test.notApplied = reason
		return fmt.Errorf("%w: %s", errStepSkipped, reason)
	}
	src, err := c.fresh(ctx, in.Instance.ID)
	if err != nil {
		return err
	}
	testCopy, err := c.DB.InstanceByID(ctx, test.copyID)
	if err != nil {
		return err
	}
	if testCopy == nil {
		return skip("the update test copy is gone")
	}
	now, err := enabledMods(ctx, c.DB, src.ID)
	if err != nil {
		return err
	}
	if !maps.Equal(now, test.modsAtClone) {
		return skip("the server's mods changed after the copy was made")
	}
	if reason, err := c.applyBlocked(ctx, src.ID); err != nil {
		return err
	} else if reason != "" {
		return skip(reason)
	}
	if src, err = c.Tester.beginApply(ctx, jh, src.ID); err != nil {
		return err
	}
	defer func() {
		if err := jh.Checkpoint(context.WithoutCancel(ctx), ""); err != nil {
			jh.Log("the chain could not be made cancellable again: " + err.Error())
		}
	}()
	changes, err := c.Tester.Changes(ctx, src, testCopy)
	if err != nil {
		return err
	}
	if reason, err := skippedChange(ctx, c.DB, src.ID, &changes); err != nil {
		return err
	} else if reason != "" {
		return skip(reason)
	}
	payload := newApplyPayload(testCopy.ID, changes)
	applied, err := c.Tester.applyCopy(ctx, jh, src, &payload, in,
		func(_ int, msg string) { jh.Log(msg) })
	if err != nil {
		test.notApplied = err.Error()
		return err
	}
	run.gameUpdate = applied.gameUpdate
	test.applied = true
	return nil
}

// applyBlocked says why nothing may be applied to the server srcID now, "" when it may: mod changes are
// queued for it, or a planned power cut is near.
func (c *Chainer) applyBlocked(ctx context.Context, srcID string) (string, error) {
	queued, err := c.DB.QueuedModInstalls(ctx, srcID)
	if err != nil {
		return "", err
	}
	if len(queued) > 0 {
		return "mod changes are queued for this server", nil
	}
	soon, err := c.DB.PowerCutWithin(ctx, time.Now().UTC(), scheduler.ShutdownQuietLead)
	if err != nil {
		return "", err
	}
	if soon {
		return "a power cut is planned within minutes", nil
	}
	return "", nil
}

// announceTest announces how the run's update test ended, once, when a trial ran.
func (c *Chainer) announceTest(ctx context.Context, run *chainRun) {
	test := run.test
	if test == nil || test.result == nil || c.Tester == nil || c.Tester.Notify == nil {
		return
	}
	res := test.result
	res.Applying = test.applied
	if test.passed && !test.applied {
		res.NotApplied = test.notApplied
		if res.NotApplied == "" {
			res.NotApplied = "no update step applied it"
		}
	}
	c.Tester.Notify(context.WithoutCancel(ctx), res)
}

// enabledMods is the server id's enabled mods, each name with its version and registry.
func enabledMods(ctx context.Context, db *store.DB, id string) (map[string]string, error) {
	mods, err := db.InstanceMods(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the mods of %s: %w", id, err)
	}
	out := map[string]string{}
	for i := range mods {
		if mods[i].Enabled {
			out[mods[i].FullName] = mods[i].Version + "@" + mods[i].Source.String()
		}
	}
	return out, nil
}

// lastObservedBuild is the last successful update check, nil when there has been none.
func lastObservedBuild(ctx context.Context, db *store.DB) (*instance.PublicBuild, error) {
	var observed instance.PublicBuild
	found, err := db.KVGet(ctx, instance.PublicBuildKey, &observed)
	if err != nil {
		return nil, fmt.Errorf("read the observed builds: %w", err)
	}
	if !found {
		return nil, nil
	}
	return &observed, nil
}

// ModReleasedSince reports whether one of inst's mods has a release published after its branch's
// game build went live, with the reason when not. A server without the mod framework has nothing
// to wait for.
func (t *UpdateTester) ModReleasedSince(
	ctx context.Context, inst *store.Instance,
) (ok bool, reason string, err error) {
	modded, err := instance.HasDoorstop(inst.DataDir)
	if err != nil {
		return false, "", fmt.Errorf("check whether %s is modded: %w", inst.ID, err)
	}
	if !modded {
		return true, "", nil
	}
	observed, err := lastObservedBuild(ctx, t.DB)
	if err != nil {
		return false, "", err
	}
	var live time.Time
	if observed != nil {
		live = observed.BuildUpdatedAt(inst.GameBranch)
	}
	if live.IsZero() {
		return false, "when this branch's game build went live is not known yet", nil
	}
	latest, dated, err := t.latestModRelease(ctx, inst.ID)
	if err != nil {
		return false, "", err
	}
	if !dated {
		return false, "none of this server's mods has a known release date", nil
	}
	if !latest.After(live) {
		return false, fmt.Sprintf("no mod of this server has a release since the game build went live on %s",
			live.Format("2006-01-02 15:04 UTC")), nil
	}
	return true, "", nil
}

// latestModRelease is when the newest release an update could bring to the server id came out.
func (t *UpdateTester) latestModRelease(ctx context.Context, id string) (at time.Time, ok bool, err error) {
	var offered manager.OfferedUpdates
	if t.Installer != nil {
		if offered, err = t.Installer.Planner().OfferedUpdates(ctx, id); err != nil {
			return time.Time{}, false, fmt.Errorf("find the pending mod updates: %w", err)
		}
	}
	at, ok, err = t.DB.LatestModRelease(ctx, id, func(fullName string) bool {
		_, held := offered.HeldBack[fullName]
		return held
	})
	if err != nil {
		return time.Time{}, false, fmt.Errorf("find the newest mod release: %w", err)
	}
	return at, ok, nil
}

// changedSince reports whether there is something new to test on inst after since: a game build of its branch
// went live, one of its mods was released, or it skips one more update.
func (t *UpdateTester) changedSince(ctx context.Context, inst *store.Instance, since time.Time) (bool, error) {
	skips, err := t.DB.UpdateSkips(ctx, inst.ID)
	if err != nil {
		return false, fmt.Errorf("read what %s skips: %w", inst.ID, err)
	}
	if skips.AddedAfter(since) {
		return true, nil
	}
	observed, err := lastObservedBuild(ctx, t.DB)
	if err != nil {
		return false, err
	}
	if observed != nil && observed.BuildUpdatedAt(inst.GameBranch).After(since) {
		return true, nil
	}
	latest, dated, err := t.latestModRelease(ctx, inst.ID)
	if err != nil {
		return false, err
	}
	return dated && latest.After(since), nil
}
