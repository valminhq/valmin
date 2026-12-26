package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

// restoreCommitted is the checkpoint of a restore, and of the rollback it is a step of, once the version is
// recorded. From there on the restore is only ever finished.
const restoreCommitted = "committed"

// StageRestore unpacks the version row, and proves the world backup world unless it is nil, in inst's rollback
// folder. It changes nothing the server uses, so the server may run. It reserves the space the whole restore
// takes first, and returns that reservation, which the caller releases.
func (s *SetupJobs) StageRestore(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, row *store.SavedSetup,
	refs []store.SetupArtifactRef, world *store.Backup,
) (*instance.SpaceReservation, error) {
	snap, err := DecodeSetupSnapshot(row)
	if err != nil {
		return nil, err
	}
	need, err := s.spaceFor(inst, &snap, refs, world)
	if err != nil {
		return nil, err
	}
	space, err := s.Space.Reserve(inst.DataDir, need)
	if err != nil {
		return nil, err
	}
	if err := s.stageRestore(ctx, jh, inst, &snap, refs, world, space); err != nil {
		space.Release()
		return nil, err
	}
	return space, nil
}

// stageRestore is StageRestore once the space is reserved. It leaves reserved what is still to be written.
func (s *SetupJobs) stageRestore(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, snap *SetupSnapshot,
	refs []store.SetupArtifactRef, world *store.Backup, space *instance.SpaceReservation,
) error {
	files := restoreFiles{inst}
	if err := files.begin(); err != nil {
		return err
	}
	left, err := copiesSize(inst)
	if err != nil {
		return err
	}
	if world != nil {
		jh.Progress(ctx, 10, "checking the world backup")
		found, err := backup.Verify(world.Path, world.WorldName)
		if err != nil {
			return fmt.Errorf("check the world backup: %w", err)
		}
		left += found.WorldBytes
	}
	message := "unpacking the version"
	if snap.Light {
		message = "unpacking the version, and downloading the mods it does not keep"
	}
	jh.Progress(ctx, 20, message)
	artifacts := &setupArtifacts{DataRoot: s.DataRoot, Archives: s.Archives}
	if err := artifacts.stage(ctx, snap, refs, files.dir()); err != nil {
		return err
	}
	if err := stageSetupConfigs(s.DataRoot, files.dir(), snap); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(files.dir(), "extracted")); err != nil {
		return fmt.Errorf("remove the extracted packages: %w", err)
	}
	unpacked, err := instance.DirSize(files.targetDir())
	if err != nil {
		return fmt.Errorf("measure the unpacked version: %w", err)
	}
	if err := space.Resize(left + unpacked); err != nil {
		return err
	}
	s.reached("unpacked")
	return nil
}

// reached tells a test that the restore has got to step.
func (s *SetupJobs) reached(step string) {
	if s.Reached != nil {
		s.Reached(step)
	}
}

// setupRestore is one run of a restore job.
type setupRestore struct {
	s       *SetupJobs
	sub     *SetupRestoreSubmission
	payload *SetupJobPayload
	jh      *jobs.Handle
	files   restoreFiles
	plan    setupRestorePlan
	// written are the config revisions, and saved the version of the server as it was, that the commit records.
	written []store.ConfigRevision
	saved   func(context.Context, *sql.Tx) error
}

// RunRestore restores sub's version onto its stopped server, and the world in sub.World with it. Everything is
// written beside or with a copy of what it replaces, recorded in one transaction, and then put in place. A
// restore that fails before that transaction changes nothing, and one cut short after it is finished by
// Recovery.SettleRollback.
func (s *SetupJobs) RunRestore(sub *SetupRestoreSubmission, payload *SetupJobPayload) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		run := &setupRestore{s: s, sub: sub, payload: payload, jh: jh, files: restoreFiles{sub.Instance}}
		if err := run.protect(ctx); err != nil {
			return run.undone(ctx, err)
		}
		jh.Progress(ctx, 85, "recording the version")
		if err := run.commit(ctx); err != nil {
			// The transaction may be on the disk although it reported an error.
			inst, readErr := s.DB.InstanceByID(context.WithoutCancel(ctx), sub.Instance.ID)
			if readErr != nil || inst == nil {
				return run.parked("It is not known whether the version was recorded.", err)
			}
			if inst.UnfinishedRollback != jh.ID() {
				return run.undone(ctx, err)
			}
		}
		s.reached(restoreCommitted)
		return run.complete(ctx)
	}
}

// protect does everything up to the commit: it backs up what the restore replaces, stages the world and
// replaces the files of mods and configs, with a journal to undo it.
func (r *setupRestore) protect(ctx context.Context) error {
	s, inst := r.s, r.sub.Instance
	if r.sub.Rollback == "" {
		space, err := s.StageRestore(ctx, r.jh, inst, r.sub.Setup, r.sub.Refs, r.sub.World)
		if err != nil {
			return err
		}
		defer space.Release()
	}
	plan, err := s.planRestore(ctx, inst, r.sub.Setup, r.sub.ETag, r.sub.ModsOnly)
	if err != nil {
		return err
	}
	r.plan = plan
	if err := r.saveCurrent(ctx); err != nil {
		return err
	}
	if r.sub.World != nil {
		r.jh.Progress(ctx, 60, "unpacking the world")
		if err := r.files.stageWorld(r.sub.World); err != nil {
			return err
		}
		s.reached("world unpacked")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore interrupted: %w", err)
	}
	return r.replaceFiles(ctx)
}

// saveCurrent backs up the world when the mods or the world change, and captures the current setup as the
// version to go back to. The backup is recorded at once, the version by the commit. A version that cannot be
// captured is logged, and only a failed backup is an error.
func (r *setupRestore) saveCurrent(ctx context.Context) error {
	s, plan := r.s, &r.plan
	before := automaticSetup{
		name: "Before rolling back", createdBy: r.sub.RequestedBy, spare: r.sub.Setup.ID,
		staging: filepath.Join(r.files.dir(), "before"), before: "restore",
	}
	if plan.ModsChanged || r.sub.World != nil {
		world, err := r.backUpWorld(ctx)
		if err != nil {
			return err
		}
		before.world = world
	}
	r.jh.Progress(ctx, 55, "saving the current version")
	saved, err := s.saveAutomatic(ctx, r.jh, plan.Instance, &plan.Current, &before)
	if err != nil {
		before.warn(ctx, r.jh, plan.Instance, err)
	}
	r.saved = saved.finish
	s.reached("current version saved")
	return nil
}

// backUpWorld archives the world and records the backup, nil for a server without a world.
func (r *setupRestore) backUpWorld(ctx context.Context) (*store.Backup, error) {
	s, inst := r.s, r.plan.Instance
	// Flushes the job's payload, which names the archive, before the archive is written.
	if err := r.jh.CheckpointDurably(ctx, "backing_up"); err != nil {
		return nil, err
	}
	s.reached("archive planned")
	r.jh.Progress(ctx, 45, "backing up the world")
	trigger := store.TriggerPreRestore
	if r.plan.ModsChanged {
		trigger = store.TriggerPreUpdate
	}
	world, err := s.Worlds.snapshotTo(ctx, inst, trigger, r.payload.ArchivePlan)
	if err != nil {
		return nil, fmt.Errorf("back up the current world: %w", err)
	}
	s.reached("world archived")
	if world == nil {
		return nil, nil
	}
	record := joinFinish(keepArchive(ctx, r.jh, s.DB, inst, world), s.linkPending(ctx, r.jh, inst, world))
	if err := s.DB.InTx(ctx, record); err != nil {
		(&Recovery{DB: s.DB, DataRoot: s.DataRoot}).dropPlannedArchive(
			context.WithoutCancel(ctx), r.jh.ID(), inst.ID, r.payload.ArchivePlan)
		return nil, err
	}
	return world, nil
}

// flush puts everything the restore has written so far on the disk.
func (r *setupRestore) flush() error {
	flush := r.s.Flush
	if flush == nil {
		flush = fsutil.SyncFS
	}
	return flush(r.files.inst.DataDir)
}

// replaceFiles copies the files the restore replaces, records them in the journal once the copies are on the
// disk, puts the version's own in their place, and flushes those too.
func (r *setupRestore) replaceFiles(ctx context.Context) error {
	inst, dir, plan := r.plan.Instance, r.files.dir(), &r.plan
	r.jh.Progress(ctx, 65, "saving the current files")
	if err := BackupSetupPaths(inst, dir, plan.Journal); err != nil {
		return err
	}
	written, err := r.s.trackReplacedConfigs(ctx, inst, dir, plan.Journal, plan.Snapshot.ConfigPaths())
	if err != nil {
		return err
	}
	r.written = written
	if err := r.flush(); err != nil {
		return err
	}
	r.s.reached("files copied")
	// Without a journal nothing is undone, so a server found running keeps its files.
	if err := AssertStopped(ctx, r.s.Runtime, inst); err != nil {
		return err
	}
	plan.Journal.Job = r.jh.ID()
	if err := WriteSetupJournal(dir, plan.Journal); err != nil {
		return err
	}
	r.s.reached("journal written")
	r.jh.Progress(ctx, 80, "replacing mods and config files")
	apply := r.s.Apply
	if apply == nil {
		apply = ApplySetupPaths
	}
	if err := apply(inst, dir, plan.CurrentPaths, plan.TargetPaths); err != nil {
		return err
	}
	r.s.reached("files replaced")
	if err := r.files.completeWorld(); err != nil {
		return err
	}
	if err := r.flush(); err != nil {
		return err
	}
	r.s.reached("files flushed")
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("restore interrupted: %w", err)
	}
	return AssertStopped(ctx, r.s.Runtime, inst)
}

// commit records the restored version in one transaction that a power cut does not undo: the mods, settings and
// skips, what the restored world was played with, the version to go back to, and the mark that tells recovery
// to finish the restore rather than undo it.
func (r *setupRestore) commit(ctx context.Context) error {
	id := r.plan.Instance.ID
	mods, launch, policy, err := setupStateRows(id, &r.plan.Snapshot)
	if err != nil {
		return err
	}
	settings := &store.SetupSettings{Launch: launch, Backup: policy}
	if r.sub.ModsOnly {
		settings = nil
	}
	manager.LogSkips(r.jh, r.plan.Moves)
	r.s.logUnqueued(ctx, r.jh, &r.plan)
	steps := joinFinish(
		func(ctx context.Context, tx *sql.Tx) error { return txRestoreRows(ctx, tx, &r.plan, mods, settings) },
		func(ctx context.Context, tx *sql.Tx) error { return store.TxRecordConfigRevisions(ctx, tx, r.written) },
		r.recordWorld(),
		r.saved,
		func(ctx context.Context, tx *sql.Tx) error {
			for _, job := range []string{r.jh.ID(), r.sub.Rollback} {
				if err := store.TxUpdateJobCheckpoint(ctx, tx, job, restoreCommitted); err != nil {
					return err
				}
			}
			return store.TxSetUnfinishedRollback(ctx, tx, id, r.jh.ID())
		},
	)
	return r.s.DB.InDurableTx(ctx, steps)
}

// recordWorld returns the commit's step that records what the restored world was played with, nil without one.
// Mods the backup does not name are taken to be the version's, which the world will be played with.
func (r *setupRestore) recordWorld() func(context.Context, *sql.Tx) error {
	b := r.sub.World
	if b == nil {
		return nil
	}
	played := store.WorldPlayed{ModsFingerprint: b.ModsFingerprint, GameBuild: b.GameBuild}
	if played.ModsFingerprint == "" {
		played.ModsFingerprint = ModsFingerprint(r.plan.Snapshot.Mods)
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldPlayed(ctx, tx, r.sub.Instance.ID, played)
	}
}

// complete puts the recorded version in place, whatever happens to the panel's own shutdown meanwhile.
func (r *setupRestore) complete(ctx context.Context) jobs.Outcome {
	ctx = context.WithoutCancel(ctx)
	r.jh.Progress(ctx, 90, "putting the version in place")
	left, err := "", r.files.mayMove(ctx, r.s.Runtime, true)
	if err == nil {
		left, err = r.files.finish()
	}
	if err != nil {
		return r.parked("The version is restored, but its files are not all in place.", err)
	}
	r.s.reached("files in place")
	message := "version restored"
	if r.sub.World != nil {
		message = "version and world restored"
	}
	if left != "" {
		message += "; the worlds it replaced could not be deleted, so delete " + left + " before the next restore"
	}
	r.jh.Progress(ctx, 100, message)
	return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetUnfinishedRollback(ctx, tx, r.sub.Instance.ID, "")
	}}
}

// undone puts back what the restore replaced and reports cause.
func (r *setupRestore) undone(ctx context.Context, cause error) jobs.Outcome {
	// An unfinished earlier restore is not this one's to undo.
	if !errors.Is(cause, errUnsettled) {
		err := r.files.mayMove(context.WithoutCancel(ctx), r.s.Runtime, false)
		if err == nil {
			err = r.files.undo()
		}
		if err != nil {
			return r.parked("The restore failed, and the files it had replaced could not be put back.",
				errors.Join(cause, err))
		}
	}
	what := unchangedStopped
	if errors.Is(cause, instance.ErrServerRunning) {
		what = unchanged
	}
	r.jh.Progress(context.WithoutCancel(ctx), 100, "nothing was changed")
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: failureCode(cause).String(),
		Error: what + reason(cause),
	}
}

// parked leaves the server in error until its files are settled, which the panel's check does.
func (r *setupRestore) parked(what string, cause error) jobs.Outcome {
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(),
		Error:    what + " Choose Check this server to try again." + reason(cause),
		OnFinish: finishToError(r.sub.Instance.ID, instance.StateStopped),
	}
}

// How a restore that changed nothing leaves the server.
const (
	unchanged        = "Nothing was changed."
	unchangedStopped = "Nothing was changed, and the server is stopped."
	unchangedRunning = "Nothing was changed, and the server keeps running."
)

// reason is the end of a message that gives err as the reason for what it says.
func reason(err error) string { return " Reason: " + err.Error() }
