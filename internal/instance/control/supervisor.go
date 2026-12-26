package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/export"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// observeInterval is how often the observer asks Docker what happened. Polling beats an
// event bus for a handful of containers: one labelled List every ten seconds costs less
// than reconnect handling, and is well inside the time anyone takes to notice an outage.
const observeInterval = 10 * time.Second

// Supervisor owns crash recovery and reconciliation of observed container state.
type Supervisor struct {
	DB           *store.DB
	Engine       *jobs.Engine
	Runtime      runtime.Runtime
	Keeper       *crypto.Keeper
	Streams      *instance.Streams
	Logs         *instance.ContainerLogs
	DataRoot     string
	HostRoot     string
	StopTimeout  time.Duration
	PublishState func(instanceID, state string, restartRequired, pendingRestart bool)
	// states wakes the waits on an instance's state.
	states        *stateWatch
	Notifier      Notifier
	Starter       *Starter
	Provisioner   *Provisioner
	Deleter       *Deleter
	UpdateChecker *UpdateChecker
	// GameUpdater rebuilds the game installation of servers restored from an export.
	GameUpdater *GameUpdater
	// Stopper submits the stops auto-stop owes.
	Stopper *Stopper
	// Restarter submits the restarts the watchdog owes.
	Restarter *Restarter
	// ModQueue may be nil, in which case queued mod changes wait.
	ModQueue  *ModQueue
	idle      idleClock
	hang      hangWatch
	crash     *instance.CrashLoop
	owedStops map[string]string
	// orphans holds the container ids the last pass reported as orphaned, so each is logged
	// once rather than on every pass.
	orphans map[string]bool

	// stops runs protective stops off the observer's goroutine; stopping holds the containers
	// with one in flight, so a slow stop is not started twice.
	stops      sync.WaitGroup
	stoppingMu sync.Mutex
	stopping   map[string]bool
	// recovery and modRecovery clean up after interrupted jobs; control.New builds them.
	recovery    *Recovery
	modRecovery *manager.Recovery
}

// Recover runs the sweep, then the reconcile, then the resume intents, in that order and no
// other: sweeping first is what leaves the reconciler only unlocked instances to judge (C6).
//
// The startup gate and the daemon lease are the caller's. Log streams re-open as a side effect
// of the reconcile pass, which opens a reader for every running container it finds.
func (s *Supervisor) Recover(ctx context.Context) error {
	s.sweepThrowaways(ctx)
	resume, err := s.Sweep(ctx)
	if err != nil {
		return err
	}
	if referenced, err := s.DB.ReferencedSetupArtifacts(ctx); err != nil {
		slog.WarnContext(ctx, "list setup artifacts for cleanup", slog.Any("error", err))
	} else if _, err := setupblob.New(s.DataRoot).GC(referenced, time.Now()); err != nil {
		slog.WarnContext(ctx, "clean up unused setup artifacts", slog.Any("error", err))
	}
	s.recordInstalledBuilds(ctx)
	if err := s.Reconcile(ctx); err != nil {
		return err
	}
	s.resumeIntents(ctx, resume)
	s.interruptOperations(ctx)
	s.rebuildRestored(ctx)
	return nil
}

// recordInstalledBuilds corrects the build recorded for each server that has one to the build that is in
// place, which an interrupted or failed game update can leave behind. A server with an unfinished rollback is left
// alone, since its recorded build is the one still to be put in place.
func (s *Supervisor) recordInstalledBuilds(ctx context.Context) {
	instances, err := s.DB.ListInstances(ctx, nil)
	if err != nil {
		slog.ErrorContext(ctx, "list servers to check their game builds", slog.Any("error", err))
		return
	}
	for i := range instances {
		inst := &instances[i]
		record := recordInstalledBuild(inst)
		if inst.GameBuildID == nil || record == nil || inst.UnfinishedRollback != "" {
			continue
		}
		if err := s.DB.InTx(ctx, record); err != nil {
			slog.ErrorContext(ctx, "the installed game build could not be recorded",
				slog.String("instance_id", inst.ID), slog.Any("error", err))
			continue
		}
		slog.InfoContext(ctx, "corrected the recorded game build",
			slog.String("instance_id", inst.ID), slog.String("was", *inst.GameBuildID))
	}
}

// rebuildRestored submits a game update for every stopped server restored from an
// installation export that has not been rebuilt yet. The update downloads the game and the
// mods the export left out and lays the kept files over them. A failure is logged and the
// server left for an operator, whose next game update finishes the restore.
func (s *Supervisor) rebuildRestored(ctx context.Context) {
	if s.GameUpdater == nil {
		return
	}
	instances, err := s.DB.ListInstances(ctx, nil)
	if err != nil {
		slog.ErrorContext(ctx, "list servers to rebuild after a restore", slog.Any("error", err))
		return
	}
	for i := range instances {
		inst := &instances[i]
		if !instance.RestorePending(inst.DataDir) || instance.State(inst.State) != instance.StateStopped {
			continue
		}
		if _, err := s.GameUpdater.Submit(ctx, &GameUpdateSubmission{Instance: inst, Confirmed: true}); err != nil {
			slog.WarnContext(ctx, "restored server not rebuilt",
				slog.String("instance_id", inst.ID), slog.Any("error", err))
			continue
		}
		slog.InfoContext(ctx, "rebuilding a restored server", slog.String("instance_id", inst.ID))
	}
}

// sweepThrowaways removes the one-shot helpers a killed panel left behind. Nothing reads a
// throwaway's result but the call that created it, and that call's process is gone, so a
// survivor is at best a stopped container nobody will ever look at and at worst a SteamCMD
// still writing into a bind mount this panel is about to write itself (08 §3.2).
//
// A failure here is logged, never fatal: leftover containers are untidy, and refusing to start
// the panel over them would be worse than the leak.
func (s *Supervisor) sweepThrowaways(ctx context.Context) {
	n, err := runtime.RemovePanelThrowaways(ctx, s.Runtime, s.HostRoot)
	if err != nil {
		slog.ErrorContext(ctx, "could not remove leftover throwaway containers", slog.Any("error", err))
		return
	}
	if n > 0 {
		slog.InfoContext(ctx, "removed throwaway containers left by an earlier run", slog.Int("count", n))
	}
}

// interruptOperations marks every definition chain the crash cut as interrupted. It runs last,
// so a chain whose provision job reconciliation just resubmitted stays running; everything
// else is left for an operator to resume or abandon explicitly, never replayed here (Q52).
func (s *Supervisor) interruptOperations(ctx context.Context) {
	n, err := s.DB.InterruptIdleOperations(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "mark interrupted definition operations", slog.Any("error", err))
		return
	}
	if n > 0 {
		slog.InfoContext(ctx, "definition operations interrupted by the last shutdown",
			slog.Int("count", n))
	}
}

// Run is the observer loop: the same reconciliation pass, then the auto-stop and watchdog
// checks, on a timer, for the life of the process. It returns when ctx is cancelled.
func (s *Supervisor) Run(ctx context.Context) {
	ticker := time.NewTicker(observeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// The readers outlive any one request context by design, so shutdown is the one
			// place that has to end them.
			s.Streams.Shutdown()
			s.stops.Wait()
			return
		case <-ticker.C:
			reconciled := true
			if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "observer pass failed, will retry", slog.Any("error", err))
				reconciled = false
			}
			if s.ModQueue != nil {
				s.ModQueue.Drain(ctx)
			}
			now := time.Now()
			s.autoStop(ctx, now)
			// A pass that could not see Docker says nothing about whether a server is quiet.
			if reconciled {
				s.watchdog(ctx, now)
			}
		}
	}
}

// Sweep closes out every row still marked `running` whose lease_owner is not this boot's,
// those belonging to a dead process. It returns the instance ids whose swept job carried a
// resume intent this build is allowed to honour.
//
// No kind is continued in place: every swept row is closed with its lock released, once the files
// the job left are repaired, so a sweep that is cut short repairs them again at the next start. It
// is closed as `interrupted`, except for a rollback whose version was recorded, which succeeded.
// Read-only update checks are resubmitted; instance jobs defer to reconciliation.
func (s *Supervisor) Sweep(ctx context.Context) (resume []string, err error) {
	stale, err := s.DB.StaleJobs(ctx, s.Engine.Owner())
	if err != nil {
		return nil, fmt.Errorf("sweep dead jobs: %w", err)
	}
	if err := fsutil.RemoveDiscarded(filepath.Join(s.DataRoot, "staging")); err != nil {
		slog.WarnContext(ctx, "leftover staging folders not removed", slog.Any("error", err))
	}
	unsettled, err := s.settleRollbacks(ctx)
	if err != nil {
		return nil, fmt.Errorf("sweep dead jobs: %w", err)
	}
	for i := range stale {
		j := &stale[i]
		message := s.repair(ctx, j)
		if err := s.closeInterrupted(ctx, j, message, unsettled[deref(j.InstanceID)]); err != nil {
			return nil, err
		}
		slog.InfoContext(ctx, "swept dead job",
			slog.String("job_id", j.ID), slog.String("kind", j.Kind),
			slog.String("instance_id", deref(j.InstanceID)), slog.Any("checkpoint", j.Checkpoint))

		kind, known := jobs.ByName(j.Kind)
		if kind == jobs.KindUpdateCheck && j.InstanceID == nil {
			if _, err := s.UpdateChecker.Submit(ctx, deref(j.ScheduleID)); err != nil {
				return nil, fmt.Errorf("resume interrupted update check: %w", err)
			}
		}
		if j.ResumeAfter && j.InstanceID != nil && known && jobs.ResumeIntentHonoured(kind) {
			resume = append(resume, *j.InstanceID)
		}
	}
	return resume, nil
}

// settleRollbacks settles the files of every rollback that was cut short, and parks each server where that
// failed, unless its state cannot be started from anyway. It returns those failures by server, and an error when
// it could not read or park every server.
func (s *Supervisor) settleRollbacks(ctx context.Context) (map[string]error, error) {
	instances, err := s.DB.ListInstances(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list servers to settle their rollbacks: %w", err)
	}
	unsettled := map[string]error{}
	for i := range instances {
		inst := &instances[i]
		err := s.recovery.SettleRollback(ctx, inst)
		if err == nil {
			continue
		}
		unsettled[inst.ID] = err
		slog.ErrorContext(ctx, "a rollback could not be settled",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		if state := instance.State(inst.State); instance.Valid(state, instance.StateError) {
			if _, err := instance.SetState(ctx, s.DB, inst.ID, state, instance.StateError); err != nil {
				return nil, fmt.Errorf("park server %s with an unsettled rollback: %w", inst.ID, err)
			}
		}
	}
	return unsettled, nil
}

// closeInterrupted closes the row of the interrupted job j as failed with message, or as a rollback's when it is
// one: a recorded version counts as restored. unsettled is the error that kept its files from being settled.
func (s *Supervisor) closeInterrupted(ctx context.Context, j *store.Job, message string, unsettled error) error {
	status, code, progress := jobs.StatusFailed, errcode.Interrupted.String(), j.Progress
	codePtr, messagePtr := &code, &message
	rollback := j.Kind == jobs.KindSetupRestore.String() || j.Kind == jobs.KindSetupRollback.String()
	committed := deref(j.Checkpoint) == restoreCommitted
	switch {
	case !rollback || !settledWhole(j):
		if message == "" {
			message = "The panel stopped while this job was running."
		}
	case unsettled != nil:
		message = "The panel stopped during this job, and its files are not settled yet. " +
			"Choose Check this server to try again." + reason(unsettled)
	case committed:
		status, progress, codePtr, messagePtr = jobs.StatusSucceeded, 100, nil, nil
		if err := s.DB.UpdateJobProgress(ctx, j.ID, progress, "version restored; the panel stopped meanwhile and "+
			"finished this when it started again, so check whether the server runs"); err != nil {
			return fmt.Errorf("sweep dead job %s: %w", j.ID, err)
		}
	default:
		message = "The panel stopped during this job. No game, mods, config files or world were changed. " +
			"If the server was stopped for it, start it yourself."
	}
	if err := s.DB.FinishJob(
		ctx, j.ID, status, progress, codePtr, messagePtr, j.Log, j.Clean, time.Now(), nil,
	); err != nil {
		return fmt.Errorf("sweep dead job %s: %w", j.ID, err)
	}
	return nil
}

// settledWhole reports whether what the job j, a rollback or a restore of a saved version, left is settled as a
// whole. One of an earlier panel version may have changed the mods and not the world.
func settledWhole(j *store.Job) bool {
	var payload struct {
		StagingDir string `json:"staging_dir"`
		OneChange  bool   `json:"one_change"`
	}
	if err := json.Unmarshal([]byte(j.Payload), &payload); err != nil {
		return false
	}
	return payload.StagingDir == "" && (payload.OneChange || j.Kind == jobs.KindSetupRestore.String())
}

// repair settles the files of a job the panel was killed in the middle of, per kind, from the paths on the
// job's payload. It returns what the job's row should say when a person has to act, else "". It runs again
// when the panel dies before the row is closed, so every kind's repair is safe to repeat.
func (s *Supervisor) repair(ctx context.Context, j *store.Job) string {
	recovery, modRecovery := s.recovery, s.modRecovery
	switch j.Kind {
	case jobs.KindWorldImport.String():
		recovery.sweepImportStaging(ctx, j)
		return recovery.sweepImportSwap(ctx, j)
	case jobs.KindModInstall.String():
		modRecovery.SweepModInstall(ctx, j)
	case jobs.KindModUninstall.String():
		modRecovery.SweepModUninstall(ctx, j)
	case jobs.KindModToggle.String():
		modRecovery.SweepModToggle(ctx, j)
	case jobs.KindBackup.String():
		recovery.sweepBackupPart(ctx, j)
	case jobs.KindStop.String(), jobs.KindRestart.String():
		recovery.sweepPlannedArchive(ctx, j)
	case jobs.KindRestore.String():
		return recovery.sweepRestoreSwap(ctx, j)
	case jobs.KindGameUpdate.String():
		recovery.sweepUpdateSwap(ctx, j)
	case jobs.KindClone.String():
		recovery.sweepCloneStaging(ctx, j)
	case jobs.KindSetupSave.String():
		recovery.sweepSetupSave(ctx, j)
	case jobs.KindSetupRestore.String():
		recovery.sweepSetupRestore(ctx, j)
		recovery.sweepPlannedArchive(ctx, j)
	case jobs.KindExport.String():
		if err := export.Sweep(s.DataRoot); err != nil {
			slog.WarnContext(ctx, "interrupted export: leftovers not removed",
				slog.String("job_id", j.ID), slog.Any("error", err))
		}
	}
	return ""
}

// resumeIntents re-submits the starts a crash interrupted. It runs after reconciliation,
// not before: an instance owes the user a restart only once the matrix has resolved it to a
// state a start can be claimed from.
func (s *Supervisor) resumeIntents(ctx context.Context, instanceIDs []string) {
	for _, id := range instanceIDs {
		inst, err := s.DB.InstanceByID(ctx, id)
		if err != nil || inst == nil {
			slog.WarnContext(ctx, "resume intent: instance unreadable",
				slog.String("instance_id", id), slog.Any("error", err))
			continue
		}
		if instance.State(inst.State) != instance.StateStopped || inst.ContainerID == nil {
			slog.InfoContext(ctx, "resume intent skipped: instance is not startable",
				slog.String("instance_id", id), slog.String("state", inst.State))
			continue
		}
		start := &StartSubmission{Instance: inst, ContainerID: *inst.ContainerID}
		if _, err := s.Starter.Submit(ctx, start); err != nil {
			slog.WarnContext(ctx, "resume intent: start not submitted",
				slog.String("instance_id", id), slog.Any("error", err))
			continue
		}
		slog.InfoContext(ctx, "resumed a server that was running before the panel stopped",
			slog.String("instance_id", id))
	}
}

// Reconcile lists the panel's containers, joins them to the DB on the io.valmin.instance.id
// label, and resolves every disagreement. It is also the observer's steady-state pass,
// because those are the same question.
func (s *Supervisor) Reconcile(ctx context.Context) error {
	held, err := s.DB.HeldLockKeys(ctx)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	instances, err := s.DB.ListInstances(ctx, nil)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	byInstanceID, err := s.managedContainers(ctx)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}

	now := time.Now()
	seen := make(map[string]bool, len(instances))
	for i := range instances {
		inst := &instances[i]
		seen[inst.ID] = true
		// Before the lock check, deliberately: a reader is a stream lifecycle and not a
		// state write, so C14 has nothing to say about it, and a server started by a job
		// should have its console open while that job is still running.
		s.stream(ctx, inst.ID, byInstanceID[inst.ID])
		// A held lock means a job is making an intentional change, so the exit it causes must not
		// be observed as an unexpected one (C14).
		if held[jobs.InstanceLockKey(inst.ID)] {
			continue
		}
		s.reconcileOne(ctx, inst, byInstanceID[inst.ID], now)
	}

	// A deleted instance's streams have no row left to close them.
	for _, instanceID := range s.Streams.Instances() {
		if !seen[instanceID] {
			s.Streams.Remove(instanceID)
		}
	}

	s.reportOrphans(ctx, byInstanceID, seen)
	return nil
}

// reportOrphans logs each managed container no instance row claims, once per container
// rather than on every pass; one that leaves and returns is logged again.
func (s *Supervisor) reportOrphans(
	ctx context.Context,
	byInstanceID map[string]*runtime.Container,
	claimed map[string]bool,
) {
	orphans := make(map[string]bool)
	for instanceID, c := range byInstanceID {
		if claimed[instanceID] {
			continue
		}
		orphans[c.ID] = true
		if s.orphans[c.ID] {
			continue
		}
		// Do not delete. A container the panel made whose row is gone is what
		// io.valmin.managed is for: it is surfaced for adoption, and removing it would
		// destroy a running server to tidy a table.
		slog.WarnContext(ctx, "orphaned container: managed by this panel, no instance row",
			slog.String("container_id", c.ID), slog.String("instance_id", instanceID),
			slog.Bool("running", c.Running))
	}
	s.orphans = orphans
}

// stream ties a log reader and a stats sampler to the lifetime of a running container. The ring
// buffer outlives both, leaving a stopped server's console still showing why it stopped.
//
// ctx is taken and deliberately not passed on: the reader must outlive the reconcile pass that
// noticed the container.
func (s *Supervisor) stream(_ context.Context, instanceID string, c *runtime.Container) {
	if c != nil && c.Running {
		s.Streams.Open(instanceID, c.ID) //nolint:contextcheck // the reader outlives this pass
		return
	}
	s.Streams.Close(instanceID)
}

// publish announces a transition the observer made, after the write it announces. Nil-safe:
// a Supervisor built for a test without a hub simply announces nothing.
func (s *Supervisor) publish(instanceID, state string, restartRequired, pendingRestart bool) {
	s.states.notify(instanceID)
	if s.PublishState != nil {
		s.PublishState(instanceID, state, restartRequired, pendingRestart)
	}
}

// managedContainers is every container this panel created, keyed by the instance id its
// label carries. The join is on the label, never on instances.container_id, which is what
// lets the panel find its containers after the database is deleted and recreated (A2).
func (s *Supervisor) managedContainers(ctx context.Context) (map[string]*runtime.Container, error) {
	return managedContainers(ctx, s.Runtime)
}

// reconcileOne applies one Verdict. Every write here is the observer's, the second of
// instances.state's two permitted writers, and it only ever runs for an instance whose lock
// is free.
func (s *Supervisor) reconcileOne(ctx context.Context, inst *store.Instance, c *runtime.Container, now time.Time) {
	reality := instance.Reality{}
	containerID := ""
	if c != nil {
		containerID = c.ID
		reality = instance.Reality{
			Found: true, Running: c.Running, OOMKilled: c.OOMKilled, RestartCount: c.RestartCount,
			CrashLooping: s.crash.Looping(c.ID, c.RestartCount, now),
		}
	}
	if c != nil && (inst.ContainerID == nil || *inst.ContainerID != c.ID) {
		// Docker wins. The label join already found the truth; the column is what is stale,
		// and leaving it stale leaves every later start pointed at nothing.
		if err := s.DB.SetInstanceContainerID(ctx, inst.ID, c.ID); err != nil {
			slog.WarnContext(ctx, "repointing instance at its real container",
				slog.String("instance_id", inst.ID), slog.Any("error", err))
		}
	}

	verdict := s.stillOwed(containerID, reality, instance.Observe(instance.State(inst.State), reality))
	s.noticeRestart(ctx, inst, c, verdict == (instance.Verdict{}))
	if verdict == (instance.Verdict{}) {
		return
	}

	if verdict.Rerun != (jobs.Kind{}) {
		err := s.rerun(ctx, inst, verdict.Rerun)
		if err == nil {
			slog.InfoContext(ctx, "re-submitted an interrupted job",
				slog.String("instance_id", inst.ID), slog.String("kind", verdict.Rerun.String()))
			return
		}
		slog.WarnContext(ctx, "interrupted job could not be re-submitted",
			slog.String("instance_id", inst.ID), slog.String("kind", verdict.Rerun.String()),
			slog.Any("error", err))
		if verdict.To == "" {
			return
		}
	}

	to := verdict.To
	if verdict.Recheck {
		to = s.recheckReadiness(ctx, inst.ID, containerID)
	}
	if !s.park(ctx, inst, containerID, &verdict) {
		return
	}

	// The compare-and-swap result, not just the error. HeldLockKeys was read at the top of the
	// pass, so a job can have taken the lock and moved the row since: the update then matches
	// nothing, and announcing a transition that did not commit tells every console a server
	// changed state when it did not (C13).
	written, err := instance.SetState(ctx, s.DB, inst.ID, instance.State(inst.State), to)
	if err != nil {
		slog.WarnContext(ctx, "observer could not write instance state",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return
	}
	if !written {
		slog.InfoContext(ctx, "instance moved under the observer; leaving it to the next pass",
			slog.String("instance_id", inst.ID), slog.String("from", inst.State))
		return
	}
	s.publish(inst.ID, string(to), inst.RestartRequired, inst.PendingRestart)
	s.notifyIfDown(ctx, inst, string(to), verdict.Reason)
	slog.InfoContext(ctx, "reconciled instance",
		slog.String("instance_id", inst.ID), slog.String("from", inst.State),
		slog.String("to", string(to)), slog.String("reason", verdict.Reason))
}

// stillOwed re-raises a protective stop an earlier pass decided on and could not carry out.
//
// The obligation cannot be re-derived from reality, which is what it looked like it could be:
// the evidence expires and the container does not. CrashLoop rebases its baseline once the
// window has elapsed, so a stop that failed at minute one is, at minute eleven, a container
// still restarting that nothing asks about any more. It is therefore remembered against the
// container until the container is no longer running — by this panel's stop, by the operator,
// or by the server exiting on its own (08 §6).
func (s *Supervisor) stillOwed(
	containerID string, reality instance.Reality, verdict instance.Verdict,
) instance.Verdict {
	if containerID == "" {
		return verdict
	}
	reason, owed := s.owedStops[containerID]
	if !owed {
		return verdict
	}
	if !reality.Found || !reality.Running {
		// The owed stop is done: the server is parked for the reason that owed it.
		delete(s.owedStops, containerID)
		verdict.Stop = false
		verdict.To, verdict.Reason = instance.StateError, reason
		return verdict
	}
	verdict.Stop = true
	if verdict.To == "" {
		verdict.To, verdict.Reason = instance.StateError, reason
	}
	return verdict
}

// park starts a verdict's protective stop and reports whether the caller may go on to write
// the new state: only when there is nothing to stop.
//
// `unless-stopped` would resurrect a container the panel wants parked, so parking it is only
// half the job. An OOM-kill is a SIGKILL and therefore probable world damage; restarting into
// the same limit would repeat it, so this is never auto-healed.
//
// The stop runs off the observer's goroutine, since it may take the whole stop timeout. Until
// the container is down the stop is recorded as owed, which stillOwed re-raises on every pass,
// and the state is written by the pass that finds the container stopped. A stop that fails is
// tried again on the next pass.
func (s *Supervisor) park(
	ctx context.Context, inst *store.Instance, containerID string, verdict *instance.Verdict,
) bool {
	if !verdict.Stop || containerID == "" {
		return true
	}
	s.owedStops[containerID] = verdict.Reason
	s.stopInBackground(ctx, inst.ID, containerID, verdict.Reason)
	return false
}

// stopInBackground sends one protective stop, unless one is already in flight for containerID.
func (s *Supervisor) stopInBackground(ctx context.Context, instanceID, containerID, reason string) {
	s.stoppingMu.Lock()
	if s.stopping == nil {
		s.stopping = map[string]bool{}
	}
	if s.stopping[containerID] {
		s.stoppingMu.Unlock()
		return
	}
	s.stopping[containerID] = true
	s.stoppingMu.Unlock()

	s.stops.Go(func() {
		defer func() {
			s.stoppingMu.Lock()
			delete(s.stopping, containerID)
			s.stoppingMu.Unlock()
		}()
		if err := s.Runtime.Stop(ctx, containerID, "SIGINT", s.StopTimeout); err != nil {
			slog.WarnContext(ctx, "protective stop failed; the stop stays owed until the container is down",
				slog.String("instance_id", instanceID), slog.String("container_id", containerID),
				slog.String("reason", reason), slog.Any("error", err))
		}
	})
}

// notifyIfDown owes a notification when a server the operator expects to be live is not. A
// transition out of a live state, observed with no job holding the instance lock, is a server
// that went down on its own (C14) — an operator's own stop holds that lock and never reaches
// the observer, which is what keeps an expected stop quiet.
func (s *Supervisor) notifyIfDown(ctx context.Context, inst *store.Instance, to, reason string) {
	if !wasUp(inst.State) || wasUp(to) {
		return
	}
	s.reportDown(ctx, inst, to, reason)
}

// noticeRestart records when the instance's container last started, and reports a running
// server whose container started again while no panel job ran on it: Docker's restart policy, a
// host reboot or a docker CLI brought it back, and nobody saw it go down. report is false when
// this pass moves the row anyway.
func (s *Supervisor) noticeRestart(ctx context.Context, inst *store.Instance, c *runtime.Container, report bool) {
	if c == nil || !c.Running || c.StartedAt.IsZero() {
		return
	}
	prev := inst.ContainerStartedAt
	if prev != nil && prev.Equal(c.StartedAt) {
		return
	}
	if err := s.DB.SetContainerStartedAt(ctx, inst.ID, c.StartedAt); err != nil {
		slog.WarnContext(ctx, "record container start",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return
	}
	if prev == nil || !report || inst.State != string(instance.StateRunning) {
		return
	}
	ran, err := s.DB.JobRanAt(ctx, inst.ID, c.StartedAt)
	if err != nil {
		slog.WarnContext(ctx, "check for the job behind a container start",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
		return
	}
	if ran {
		return
	}
	reason := "it restarted outside the panel at " + c.StartedAt.UTC().Format("2006-01-02 15:04 MST") +
		", after a host reboot, a Docker restart or a crash Docker recovered it from"
	slog.InfoContext(ctx, "container restarted outside the panel",
		slog.String("instance_id", inst.ID), slog.Time("started_at", c.StartedAt))
	s.reportDown(ctx, inst, inst.State, reason)
}

// reportDown records an incident and notifies that a server went down on its own; to is the
// state it is in now.
func (s *Supervisor) reportDown(ctx context.Context, inst *store.Instance, to, reason string) {
	// Recorded as well as announced: a crash loop is a rate, and an instance that crashes and
	// restarts between two condition scans is never observed down.
	if err := s.DB.RecordIncident(ctx, inst.ID, reason, time.Now().UTC()); err != nil {
		slog.WarnContext(ctx, "record unexpected stop",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	if s.Notifier == nil {
		return
	}
	s.Notifier.NotifyUnexpectedStop(ctx, inst, to, reason)
}

// wasUp reports whether a state is one the operator expects a live server in.
func wasUp(state string) bool {
	return state == string(instance.StateRunning) || state == string(instance.StateStarting)
}

// recheckReadiness reports whether readiness can be re-established for a container that
// outlived the process that started it. Settle is zero rather than jobs.ready_settle: the
// container predates the crash, so its log has already answered the question. A missing line is
// still not a failure, only an exited container is (E6).
func (s *Supervisor) recheckReadiness(ctx context.Context, instanceID, containerID string) instance.State {
	confirmed, err := s.Logs.CheckReady(ctx, containerID)
	if err != nil {
		slog.WarnContext(ctx, "readiness could not be re-established after a crash",
			slog.String("instance_id", instanceID), slog.Any("error", err))
		return instance.StateError
	}
	if !confirmed {
		slog.InfoContext(ctx, "instance is running with its backend registration unconfirmed",
			slog.String("instance_id", instanceID))
	}
	return instance.StateRunning
}

// errNoResume reports that no checkpoint exists, so the verdict's fallback state applies
// instead.
var errNoResume = errors.New("no resumable job")

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s *Supervisor) rerun(ctx context.Context, inst *store.Instance, kind jobs.Kind) error {
	last, err := s.DB.LastJobForInstance(ctx, inst.ID)
	if err != nil {
		return fmt.Errorf("read last job for instance %s: %w", inst.ID, err)
	}
	switch kind {
	case jobs.KindProvision:
		if last != nil && last.Kind == jobs.KindClone.String() {
			return errNoResume
		}
		return s.resumeProvision(ctx, inst, last)
	case jobs.KindDelete:
		return s.resumeDelete(ctx, inst, last)
	default:
		return fmt.Errorf("no re-run defined for kind %s", kind)
	}
}

// resumeProvision replays idempotent phases only after the old job reached a checkpoint.
func (s *Supervisor) resumeProvision(ctx context.Context, inst *store.Instance, last *store.Job) error {
	if last == nil || last.Kind != jobs.KindProvision.String() || last.Checkpoint == nil {
		return errNoResume
	}
	password, err := DecryptPassword(ctx, s.DB, s.Keeper, inst.ID)
	if err != nil {
		return err
	}
	branchPassword, err := DecryptBranchPassword(ctx, s.DB, s.Keeper, inst.ID)
	if err != nil {
		return err
	}
	var payload ProvisionPayload
	if err := json.Unmarshal([]byte(last.Payload), &payload); err != nil {
		return fmt.Errorf("decode provision payload of job %s: %w", last.ID, err)
	}
	run := provisionRunFor(inst, provisionPasswords{World: password, Branch: branchPassword})
	run.StartAfterProvision = payload.StartAfterProvision
	if _, err := s.Provisioner.Submit(ctx, run, instance.StateProvisioning); err != nil {
		return fmt.Errorf("resume provision for instance %s: %w", inst.ID, err)
	}
	return nil
}

// resumeDelete keeps worlds unless the interrupted job explicitly requested their removal.
func (s *Supervisor) resumeDelete(ctx context.Context, inst *store.Instance, last *store.Job) error {
	keepWorlds := true
	if last != nil && last.Kind == jobs.KindDelete.String() {
		var payload DeletePayload
		if err := json.Unmarshal([]byte(last.Payload), &payload); err != nil {
			slog.WarnContext(ctx, "delete payload unreadable, keeping worlds",
				slog.String("job_id", last.ID), slog.Any("error", err))
		} else {
			keepWorlds = payload.KeepWorlds
		}
	}
	if _, err := s.Deleter.Submit(ctx, &DeleteSubmission{Instance: inst, KeepWorlds: keepWorlds}); err != nil {
		return fmt.Errorf("re-run delete for instance %s: %w", inst.ID, err)
	}
	return nil
}
