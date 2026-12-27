package control

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// SetupRollback puts a server back on a saved setup in one job: it unpacks and checks everything while the
// server may still run, stops it, restores the setup, its game and a world backup as one change, and starts the server
// again if asked. The stop, the restore and the start are each the job that does it alone.
type SetupRollback struct {
	Engine   *jobs.Engine
	Chainer  *Chainer
	Setups   *SetupJobs
	Restorer *Restorer
}

// RollbackPayload is what a setup rollback job records.
type RollbackPayload struct {
	SetupID string `json:"setup_id"`
	// ETag is the fingerprint of the stopped server's state the caller previewed the restore
	// against; empty, the restore takes the server as it finds it.
	ETag string `json:"etag,omitempty"`
	RollbackChoice
	// OneChange says the setup and the world are restored as one change. A job of an earlier panel version,
	// which restored one after the other, lacks it.
	OneChange bool `json:"one_change,omitempty"`
}

// RollbackSubmission is one rollback to queue.
type RollbackSubmission struct {
	Instance *store.Instance
	// Runs is what SetupRollback.Runs said when the right to stop the instance was checked.
	Runs        bool
	Payload     RollbackPayload
	RequestedBy string
	Audit       *store.AuditEntry
}

// Submit queues sub's rollback under the instance's chain lock, so each step's job can still
// take the instance lock.
func (r *SetupRollback) Submit(ctx context.Context, sub *RollbackSubmission) (*store.Job, error) {
	id := sub.Instance.ID
	payload := sub.Payload
	payload.OneChange = true
	job, err := r.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindSetupRollback, LockKey: jobs.ChainLockKey(id),
		InstanceID: &id, InstanceName: sub.Instance.Name, RequestedBy: sub.RequestedBy,
		Payload: payload, Audit: sub.Audit,
	}, r.run(id, sub.Runs, &payload, sub.RequestedBy))
	if err != nil {
		return nil, fmt.Errorf("submit setup rollback for instance %s: %w", id, err)
	}
	return job, nil
}

// Runs reports whether inst counts as running for a rollback: it runs, or is about to be started again after its
// queued mod changes. The rollback then stops it.
func (r *SetupRollback) Runs(ctx context.Context, inst *store.Instance) (bool, error) {
	if instance.State(inst.State) != instance.StateStopped {
		return instance.State(inst.State) == instance.StateRunning, nil
	}
	owed, _, err := r.Setups.DB.QueuedModStart(ctx, inst.ID)
	return owed, err
}

// rollbackPrepared is the checkpoint of a rollback that has prepared everything and has the server to itself. It can't
// be cancelled from there on.
const rollbackPrepared = "prepared"

// ready prepares the rollback p and waits until the server is free, which a person can cancel. A cancelled rollback
// returns jobs.ErrCancelRequested and, as after any error, has left nothing.
func (r *SetupRollback) ready(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, p *RollbackPayload, requestedBy string,
) (*SetupRestoreSubmission, *instance.SpaceReservation, error) {
	preparing, done := cancelOnRequest(ctx, jh)
	defer done()
	sub, space, err := r.prepare(preparing, jh, inst, p, requestedBy)
	if err == nil {
		if err = r.awaitFree(preparing, jh, inst.ID); err != nil {
			space.Release()
			err = joinUndo(err, restoreFiles{inst})
		}
	}
	if err != nil {
		if ctx.Err() == nil && jh.CancelRequested(ctx) {
			err = jobs.ErrCancelRequested
		}
		return nil, nil, err
	}
	// Closed first, so a cancel is either refused or seen here.
	err = jh.Checkpoint(ctx, rollbackPrepared)
	if err == nil && jh.CancelRequested(ctx) {
		err = jobs.ErrCancelRequested
	}
	if err != nil {
		space.Release()
		return nil, nil, joinUndo(err, restoreFiles{inst})
	}
	return sub, space, nil
}

// awaitFree waits until no job works on the server id and it has had the start it is owed after its queued mod
// changes. One that does not come is given up once nothing has worked on the server for as long as a sequence waits
// for one.
func (r *SetupRollback) awaitFree(ctx context.Context, jh *jobs.Handle, id string) error {
	jh.Progress(ctx, 34, "waiting until the server is free")
	changed, stop := r.Chainer.states.subscribe(id)
	defer stop()
	idle := time.NewTimer(r.Chainer.settle())
	defer idle.Stop()
	recheck := time.NewTicker(stateRecheck)
	defer recheck.Stop()
	for {
		waited, err := jh.WaitUnlocked(ctx, jobs.InstanceLockKey(id))
		if err != nil {
			return err
		}
		if waited {
			idle.Reset(r.Chainer.settle())
		}
		inst, err := r.Chainer.fresh(ctx, id)
		if err != nil {
			return err
		}
		if runs, err := r.Runs(ctx, inst); err != nil || !runs || inst.State != string(instance.StateStopped) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the server to start: %w", ctx.Err())
		case <-idle.C:
			jh.Log("warning: the start this server is owed after its queued mod changes did not come; " +
				"going on without it")
			return nil
		case <-changed:
		case <-recheck.C:
		}
	}
}

// joinUndo undoes files after err and returns both errors, or err itself when that worked.
func joinUndo(err error, files restoreFiles) error {
	if undoErr := files.undo(); undoErr != nil {
		return errors.Join(err, undoErr)
	}
	return err
}

// run is the rollback job for the server id, which ran when the rollback was asked for if ran says so. No step runs
// after one that failed.
func (r *SetupRollback) run(id string, ran bool, p *RollbackPayload, requestedBy string) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		inst, err := r.Chainer.fresh(ctx, id)
		if err != nil {
			return jobs.Failed(errcode.Internal, err)
		}
		sub, space, err := r.ready(ctx, jh, inst, p, requestedBy)
		if errors.Is(err, jobs.ErrCancelRequested) {
			jh.Progress(ctx, 100, "cancelled; nothing was changed")
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		if err != nil {
			return r.unchanged(ctx, id, err)
		}
		defer space.Release()

		stopped, err := r.stop(ctx, jh, inst, ran, requestedBy)
		if err != nil {
			// The restore never began, so its folder is only the unpacked version.
			return r.unchanged(ctx, id, errors.Join(err, restoreFiles{inst}.undo()))
		}
		jh.Progress(ctx, 50, "restoring the version")
		message, err := r.restore(ctx, jh, sub, p)
		if err != nil {
			return r.restoreFailure(ctx, id, err)
		}
		space.Release()
		r.Setups.reached(RollbackRestored)
		switch {
		case !p.Start:
			message += "; the server is stopped"
		case ran && !stopped:
			message += "; the server was stopped meanwhile, so it was not started"
		default:
			jh.Progress(ctx, 85, "starting the server")
			if err := r.start(ctx, jh, inst, p.AllowNewWorld, requestedBy); err != nil {
				return trialFailure(ctx, err, "The version is restored, but the server did not start")
			}
			message += "; the server is running"
		}
		jh.Progress(ctx, 100, message)
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}
}

// prepare checks that the rollback p can be done and unpacks its version, while the server may run or another job may
// work on it. It returns the restore to submit, which checks the server itself, and the disk space reserved for it.
// On an error nothing is left of it.
func (r *SetupRollback) prepare(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, p *RollbackPayload, requestedBy string,
) (*SetupRestoreSubmission, *instance.SpaceReservation, error) {
	jh.Progress(ctx, 2, "checking the version")
	row, refs, err := r.Setups.DB.SetupByID(ctx, inst.ID, p.SetupID)
	if err != nil {
		return nil, nil, fmt.Errorf("read the version: %w", err)
	}
	if row == nil {
		return nil, nil, errors.New("the version no longer exists")
	}
	plan, err := r.planVersion(ctx, inst, row, refs, &p.RollbackChoice)
	if err != nil {
		return nil, nil, err
	}
	if err := refuse(plan.Notices, p.AllowNewWorld); err != nil {
		return nil, nil, err
	}
	sub := &plan.Restore
	sub.ETag, sub.RequestedBy, sub.Rollback = p.ETag, requestedBy, jh.ID()
	space, err := r.Setups.StageRestore(ctx, jh, sub)
	if err != nil {
		if !errors.Is(err, errUnsettled) {
			err = errors.Join(err, restoreFiles{inst}.undo())
		}
		return nil, nil, err
	}
	return sub, space, nil
}

// GameToRestore is the game build a rollback of inst to the setup row puts in place, "" when inst runs it already.
func GameToRestore(inst *store.Instance, row *store.SavedSetup) string {
	if installed, err := instance.InstalledBuildID(inst.DataDir); err == nil && installed == row.GameBuildID {
		return ""
	}
	return row.GameBuildID
}

// stop stops the server when it still runs, once no other job works on it, and reports whether it did. A server that
// stopped by itself or was stopped meanwhile is as good. One that did not run when the rollback was asked for, which
// ran says, is not stopped, since nobody agreed to that, and one in any other state is an error.
func (r *SetupRollback) stop(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, ran bool, requestedBy string,
) (stopped bool, err error) {
	err = r.whenFree(ctx, jh, inst.ID, func() error {
		now, err := r.Chainer.fresh(ctx, inst.ID)
		if err != nil {
			return err
		}
		switch state := instance.State(now.State); {
		case state == instance.StateStopped:
			return nil
		case state != instance.StateRunning:
			return fmt.Errorf("%w: it is %s", errWrongState, state)
		case !ran:
			return fmt.Errorf("%w: it was started after the rollback was asked for", errWrongState)
		}
		jh.Progress(ctx, 35, "stopping the server")
		_, err = r.Chainer.runStep(ctx, jh, trialChain(now, requestedBy), &ChainStep{Type: StepStop})
		stopped = err == nil
		return err
	})
	return stopped, err
}

// start starts the server once no other job works on it, on a world its game cannot read only when allowNewWorld.
func (r *SetupRollback) start(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, allowNewWorld bool, requestedBy string,
) error {
	step := &ChainStep{Type: StepStart, AllowNewWorld: allowNewWorld}
	return r.whenFree(ctx, jh, inst.ID, func() error {
		_, err := r.Chainer.runStep(ctx, jh, trialChain(inst, requestedBy), step)
		return err
	})
}

// whenFree runs step once no other job works on the server id. When step fails because another job got in first, it
// waits for that one and runs step again.
func (r *SetupRollback) whenFree(ctx context.Context, jh *jobs.Handle, id string, step func() error) error {
	key := jobs.InstanceLockKey(id)
	_, err := jh.WaitUnlocked(ctx, key)
	for err == nil {
		err = step()
		if !busy(err) && !errors.Is(err, errWrongState) {
			return err
		}
		waited, waitErr := jh.WaitUnlocked(ctx, key)
		switch {
		case waitErr != nil:
			err = waitErr
		case waited || busy(err):
			err = nil
		}
	}
	return err
}

// restore runs sub on the stopped server as its own job and returns that job's result line. A failure is that
// job's own, a childJobError, or one of a restore that never ran, which leaves nothing.
func (r *SetupRollback) restore(
	ctx context.Context, jh *jobs.Handle, sub *SetupRestoreSubmission, p *RollbackPayload,
) (string, error) {
	inst, err := r.Chainer.fresh(ctx, sub.Instance.ID)
	var job *store.Job
	if err == nil {
		sub.Instance = inst
		sub.Check = func(ctx context.Context, inst *store.Instance) error {
			return r.recheck(ctx, inst, sub, &p.RollbackChoice)
		}
		job, err = submitStep(ctx, jh, func() (*store.Job, error) { return r.Setups.SubmitRestore(ctx, sub) })
	}
	if err != nil {
		return "", errors.Join(err, restoreFiles{sub.Instance}.undo())
	}
	row, err := r.awaitRestore(ctx, jh, job)
	if err != nil {
		return "", err
	}
	return deref(row.Message), nil
}

// awaitRestoreRetry is how long a rollback waits before it looks for its restore again after it could not read it.
const awaitRestoreRetry = time.Second

// awaitRestore waits until the restore job has ended and returns its row, or its failure as a childJobError. It
// goes on when that job cannot be read or this one is asked to cancel, since the restore works in the
// rollback's folder and under its lock.
func (r *SetupRollback) awaitRestore(ctx context.Context, jh *jobs.Handle, job *store.Job) (*store.Job, error) {
	for {
		row, err := r.Chainer.waitChildRow(ctx, jh, job)
		var child *childJobError
		if err == nil || errors.As(err, &child) || errors.Is(err, jobs.ErrJobNotFound) ||
			errors.Is(err, jobs.ErrJobAbandoned) {
			return row, err
		}
		if now, readErr := r.Engine.Get(ctx, job.ID); readErr == nil && now != nil && now.FinishedAt != nil {
			return r.Chainer.childResult(ctx, jh, now)
		}
		slog.WarnContext(ctx, "a rollback could not wait for its restore, will retry",
			slog.String("job_id", jh.ID()), slog.Any("error", err))
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(awaitRestoreRetry):
		}
	}
}

// restoreFailure is the outcome of a rollback whose restore failed with err. A restore that ran says itself what
// it left of the server, and one that did not changed nothing. What one that broke off left is settled when the panel
// starts.
func (r *SetupRollback) restoreFailure(ctx context.Context, id string, err error) jobs.Outcome {
	var child *childJobError
	if errors.As(err, &child) && child.message != "" {
		return jobs.Outcome{Status: jobs.StatusFailed, ErrorCode: chainFailureCode(err), Error: child.message}
	}
	if errors.Is(err, jobs.ErrJobAbandoned) {
		return jobs.Outcome{
			Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(),
			Error: "It is not known whether the version was recorded." + reason(err),
		}
	}
	return r.unchanged(ctx, id, err)
}

// unchanged is the outcome of a rollback that failed with err before it restored anything.
func (r *SetupRollback) unchanged(ctx context.Context, id string, err error) jobs.Outcome {
	what, code := unchanged, chainFailureCode(err)
	if own := failureCode(err); own != errcode.Internal {
		code = own.String()
	}
	if inst, readErr := r.Chainer.fresh(context.WithoutCancel(ctx), id); readErr == nil {
		switch inst.State {
		case string(instance.StateRunning):
			what = unchangedRunning
		case string(instance.StateStopped):
			what = unchangedStopped
		}
	}
	return jobs.Outcome{Status: jobs.StatusFailed, ErrorCode: code, Error: what + reason(err)}
}

// checkGame returns a GameNotRestorableError when the panel cannot put the game of the setup row on inst.
func (r *SetupRollback) checkGame(ctx context.Context, inst *store.Instance, row *store.SavedSetup) error {
	const without = " Roll back without the game, which keeps the installed one."
	switch build := GameToRestore(inst, row); {
	case !instance.KnownBuildID(row.GameBuildID):
		return &GameNotRestorableError{Reason: "It is not known which game this version was saved with." + without}
	case build == "":
		return nil
	case instance.RestorePending(inst.DataDir):
		return &GameNotRestorableError{
			Reason: "This server came from an installation export and its game is not installed " +
				"yet. Update the game first.",
		}
	case !instance.BuildCached(instance.CacheDir(r.Setups.DataRoot), build):
		game := r.Setups.GameBuilds.builtFrom(ctx, build)
		return &GameNotRestorableError{
			Reason: "The panel no longer has the files of " + gameName(&game) + "." + without,
		}
	}
	err := instance.CanSwapNext(inst.DataDir)
	if errors.Is(err, instance.ErrNotSwappable) {
		return &GameNotRestorableError{Reason: "In this server's folder, " + err.Error() + "." + without}
	}
	return err
}

// world returns the backup choice restores with the setup row: the one it names, or the one the setup links.
func (r *SetupRollback) world(
	ctx context.Context, row *store.SavedSetup, choice *RollbackChoice,
) (*store.Backup, error) {
	id := cmp.Or(choice.WorldBackupID, row.BackupID)
	if id == "" {
		return nil, errors.New("the setup links no world backup")
	}
	b, err := r.Setups.DB.BackupByID(ctx, row.InstanceID, id)
	if err != nil {
		return nil, fmt.Errorf("read the world backup: %w", err)
	}
	if b == nil {
		return nil, errors.New("the chosen world backup no longer exists")
	}
	return b, nil
}

// submitStep submits a step's job through submit. When another job holds a lock it needs, it waits until that one is
// done and submits again.
func submitStep(ctx context.Context, jh *jobs.Handle, submit func() (*store.Job, error)) (*store.Job, error) {
	for {
		job, err := submit()
		var conflict *store.JobConflict
		if !errors.As(err, &conflict) {
			return job, err
		}
		jh.Log("waiting for a " + conflict.Kind + " job to finish")
		if _, err := jh.WaitDone(ctx, conflict.JobID); err != nil {
			return nil, err
		}
	}
}
