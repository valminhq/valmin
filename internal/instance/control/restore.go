package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

const (
	restorePreBackupTaken = "pre_backup_taken"
	restoreStaged         = "staged"
	restoreSwapped        = "swapped"
)

// Restorer replaces an instance's world with a backup archive.
type Restorer struct {
	Worlds *Worlds
	Engine *jobs.Engine
	// GameBuilds refuses a world the installed game cannot read.
	GameBuilds *GameBuilds
	// Space is where its jobs reserve the disk space they are going to use.
	Space *JobSpace
}

// Submit queues the restore of backup b over inst's world for requestedBy, claiming inst from
// stopped into restoring. audit is the request's entry, nil for a restore another job runs, whose reservation is
// within.
func (r *Restorer) Submit(
	ctx context.Context, inst *store.Instance, b *store.Backup, requestedBy string, audit *store.AuditEntry,
	within *instance.SpaceReservation,
) (*store.Job, error) {
	id := inst.ID
	space, err := r.Plan(inst, b)
	if err != nil {
		return nil, err
	}
	return r.Engine.Submit(ctx, &jobs.Spec{
		Space: space.Within(within), Admitted: within != nil,
		Kind: jobs.KindRestore, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: requestedBy,
		Payload: RestorePayload{BackupID: b.ID}, Audit: audit,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			ok, err := instance.SetStateTx(ctx, tx, id, instance.StateStopped, instance.StateRestoring)
			if err != nil {
				return fmt.Errorf("claim restore for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s is no longer stopped", id)
			}
			return nil
		},
	}, r.Run(inst, b))
}

// Check returns a WorldTooNewError or an InTheWayError when b cannot be restored to inst as things are. It
// changes nothing, so it also runs before a server is stopped for the restore.
func (r *Restorer) Check(ctx context.Context, inst *store.Instance, b *store.Backup) error {
	if err := r.GameBuilds.CheckRestore(ctx, inst, b); err != nil {
		return err
	}
	return checkNotSetAside(inst, worldsLocalDir(inst))
}

// Run is the restore job: prove the archive, snapshot what is there, stage the archive
// beside the world, swap it in.
//
// What Check refuses is refused before anything is written, which returns the instance to stopped. Every
// other failure parks it in `error`: for the one job that replaces a world, "it did not work and nothing is
// running" is the state a human should have to acknowledge.
func (r *Restorer) Run(inst *store.Instance, b *store.Backup) jobs.Runner {
	replace := r.replaceWorld(inst, b)
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		if err := r.Check(ctx, inst, b); err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(), Error: err.Error(),
				OnFinish: finishTo(inst.ID, instance.StateRestoring, instance.StateStopped),
			}
		}
		return replace(ctx, jh)
	}
}

// replaceWorld is the part of Run that writes: it puts the world of b in place of inst's own.
func (r *Restorer) replaceWorld(inst *store.Instance, b *store.Backup) jobs.Runner {
	live := worldsLocalDir(inst)
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		fail := func(code errcode.Code, err error) jobs.Outcome {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: code.String(), Error: err.Error(),
				OnFinish: finishToError(inst.ID, instance.StateRestoring),
			}
		}
		if code, err := r.prepare(ctx, jh, inst, b, live); err != nil {
			return fail(code, err)
		}

		jh.Progress(ctx, 85, "swapping the world into place")
		err := backup.SwapKeeping(live, backup.IsAutoSave)
		leftover := errors.Is(err, backup.ErrSupersededLeft)
		if err != nil && !leftover {
			return fail(errcode.Internal, err)
		}
		msg := "world restored"
		if leftover {
			slog.WarnContext(ctx, "restore: the replaced worlds were not deleted",
				slog.String("instance_id", inst.ID), slog.Any("error", err))
			msg += fmt.Sprintf("; the worlds it replaced could not be deleted, so delete %s before the next restore",
				inWorlds(inst, live+backup.SupersededSuffix))
		}
		// The restored world is in place, so a panel that is shutting down still records that.
		if err := recordRestored(context.WithoutCancel(ctx), r.Worlds.DB, inst.ID, b); err != nil {
			return fail(errcode.Internal, err)
		}
		if err := jh.Checkpoint(ctx, restoreSwapped); err != nil {
			return fail(errcode.Internal, err)
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: finishRestore(inst.ID)}
	}
}

// prepare does all of a restore that leaves live as it is: it backs up and records the worlds there,
// proves the archive and stages it beside them. On an error nothing is staged, and the code says why.
func (r *Restorer) prepare(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, b *store.Backup, live string,
) (errcode.Code, error) {
	// A previous attempt's staging, if the crash sweep never ran. Removed before anything
	// is written, never merged into.
	if err := backup.DiscardStaged(live); err != nil {
		return errcode.Internal, fmt.Errorf("clear a previous staging: %w", err)
	}

	// The snapshot is unconditional and first, as 12 §9.4's first checkpoint. Even a
	// restore that turns out to be impossible has already displaced nothing and cost one
	// archive, which is the cheap side of the trade.
	// No prune runs with it: retention is the backup job's step 7, and pruning here could
	// delete the very archive this job is about to read (02 §4.4). The snapshot asks
	// Docker rather than the state column whether the server is down.
	jh.Progress(ctx, 15, "backing up the world already there")
	snapshot, err := r.Worlds.Snapshot(ctx, jh, inst, store.TriggerPreRestore)
	if err == nil && snapshot != nil {
		// Recorded now, not when the job ends: it is the world the operator had, and a failure or a
		// panel that stops is when they need it most.
		err = r.Worlds.DB.InTx(ctx, snapshot)
	}
	if err != nil {
		return failureCode(err), fmt.Errorf("could not back up the current world: %w", err)
	}
	if err := jh.Checkpoint(ctx, restorePreBackupTaken); err != nil {
		return errcode.Internal, fmt.Errorf("record the backup step: %w", err)
	}

	jh.Progress(ctx, 45, "checking the archive")
	if _, err := backup.Verify(b.Path, b.WorldName); err != nil {
		return errcode.BackupUnverifiable, fmt.Errorf("check the archive: %w", err)
	}
	jh.Progress(ctx, 65, "unpacking the archive")
	if err := stageRestore(b, live+backup.StagedSuffix); err != nil {
		discardStaged(ctx, live)
		return errcode.BackupUnverifiable, err
	}
	if err := r.confirmStaged(ctx, jh, inst, live); err != nil {
		discardStaged(ctx, live)
		return failureCode(err), err
	}
	return errcode.Code{}, nil
}

// confirmStaged marks the verified staging complete, so that recovery may publish it rather than throw it
// away, and flushes the job's records to the disk before the swap. It then asks Docker again whether the
// server is down: unpacking is the long part, and a server started during it would have the world renamed
// out from under it.
func (r *Restorer) confirmStaged(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, live string,
) error {
	if err := backup.MarkStaged(live); err != nil {
		return fmt.Errorf("mark the staged world complete: %w", err)
	}
	if err := jh.CheckpointDurably(ctx, restoreStaged); err != nil {
		return fmt.Errorf("record the staging step: %w", err)
	}
	return AssertStopped(ctx, r.Worlds.Runtime, inst)
}

// stageRestore unpacks the archive's world directory alongside the live one, on the same
// filesystem so the swap is a rename rather than a second copy of a multi-gigabyte world.
//
// The world is checked again in the staged tree, because Verify matched it by name anywhere
// in the archive: an archive whose world sits somewhere the server never looks would otherwise
// swap in an empty world. Both of 03 §4's layouts are accepted, since the archive holds
// whichever one the build that wrote it uses (ADR-179).
func stageRestore(b *store.Backup, staged string) error {
	if err := backup.Extract(b.Path, instance.WorldsLocalDir, staged); err != nil {
		return fmt.Errorf("unpack the archive: %w", err)
	}
	// Base, not the raw column: world_name is validated at creation and immutable, and a path
	// join over a database value has no business trusting that twice.
	name := filepath.Base(b.WorldName)
	scan, err := backup.ScanWorlds(staged)
	if err != nil {
		return fmt.Errorf("inspect the staged world: %w", err)
	}
	if !scan.Complete(name) {
		return fmt.Errorf("%w: the archive has no %s under %s/",
			backup.ErrWorldMissing, name, instance.WorldsLocalDir)
	}
	return nil
}

// recordRestored records what b's world, now the one in place, was last played with. Mods b did not record
// are taken to be the instance's installed ones, which the world will be played with. With b nil, a backup
// no longer listed, nothing else is known of it. A power cut does not undo the record.
func recordRestored(ctx context.Context, db *store.DB, instanceID string, b *store.Backup) error {
	var played store.WorldPlayed
	if b != nil {
		played = store.WorldPlayed{ModsFingerprint: b.ModsFingerprint, GameBuild: b.GameBuild}
	}
	if played.ModsFingerprint == "" {
		if fingerprint, err := (&SetupState{DB: db}).ModsFingerprint(ctx, instanceID); err == nil {
			played.ModsFingerprint = fingerprint
		}
	}
	return db.InDurableTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldReplaced(ctx, tx, instanceID, played)
	})
}

// finishRestore is the successful exit: `restoring` back to `stopped`. The server is not started: the
// operator starts it once they have looked at the world that came back.
func finishRestore(instanceID string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		ok, err := instance.SetStateTx(ctx, tx, instanceID, instance.StateRestoring, instance.StateStopped)
		if err != nil {
			return fmt.Errorf("finish restore for instance %s: %w", instanceID, err)
		}
		if !ok {
			return fmt.Errorf("finish restore for instance %s: not in restoring state", instanceID)
		}
		return nil
	}
}

// worldsLocalDir is the directory the game keeps saves in, and the one the swap renames.
// Derived from the instance's own data_dir, never from a request or a job payload.
func worldsLocalDir(inst *store.Instance) string {
	return filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir)
}

func chainFinish(first, second func(context.Context, *sql.Tx) error) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if first != nil {
			if err := first(ctx, tx); err != nil {
				return err
			}
		}
		return second(ctx, tx)
	}
}

func finishToError(instanceID string, from instance.State) func(context.Context, *sql.Tx) error {
	return finishTo(instanceID, from, instance.StateError)
}

// finishTo returns the finish step that moves an instance still in from to the state to.
func finishTo(instanceID string, from, to instance.State) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if _, err := instance.SetStateTx(ctx, tx, instanceID, from, to); err != nil {
			return fmt.Errorf("move instance %s to %s: %w", instanceID, to, err)
		}
		return nil
	}
}
