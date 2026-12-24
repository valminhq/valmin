package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// failureCode identifies a failed stop check and a world the game cannot read in job outcomes.
func failureCode(err error) errcode.Code {
	var tooNew *WorldTooNewError
	if errors.As(err, &tooNew) {
		return tooNew.Code()
	}
	if errors.Is(err, instance.ErrServerRunning) {
		return errcode.InstanceMustBeStopped
	}
	return errcode.Internal
}

// RunWorldDelete archives the savedir before removing a named world. The archive is recorded whether
// or not the world could be removed.
func (h *Worlds) RunWorldDelete(inst *store.Instance, world *instance.World) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		jh.Progress(ctx, 25, "backing up the worlds already there")
		snapshot, err := h.Snapshot(ctx, jh, inst, store.TriggerPreImport)
		if err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(),
				Error: fmt.Sprintf("could not back up the existing world: %v", err),
			}
		}
		if jh.CancelRequested(ctx) {
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		jh.Progress(ctx, 75, "removing "+world.Name)
		if err := instance.RemoveWorld(inst.DataDir, world); err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(),
				Error:    fmt.Sprintf("could not remove the world: %v", err),
				OnFinish: snapshot,
			}
		}
		msg := world.Name + " removed"
		finish := snapshot
		if world.Name == inst.WorldName {
			msg += "; the server will generate a new world on its next start"
			finish = chainFinish(snapshot, h.unplayedWorld(ctx, inst.ID))
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: finish}
	}
}

// RunWorldImport validates and publishes a staged world after a stopped-world snapshot, which is
// recorded whether or not the world could be installed. A world the installed game cannot read is
// refused before the snapshot.
func (h *Worlds) RunWorldImport(
	inst *store.Instance,
	staging string,
	variants instance.BackupVariants,
) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		defer func() { _ = os.RemoveAll(staging) }()
		jh.Progress(ctx, 10, "validating the upload")
		world, violations := instance.ValidateImport(staging, variants)
		if len(violations) > 0 {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: errcode.ValidationFailed.String(),
				Error: violations[0].Error(),
			}
		}
		if err := NewGameBuilds(h.DB, h.DataRoot).CheckImport(ctx, inst, int(world.Info.Version)); err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(), Error: err.Error(),
			}
		}
		if jh.CancelRequested(ctx) {
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		jh.Progress(ctx, 35, "backing up the world already there")
		snapshot, err := h.Snapshot(ctx, jh, inst, store.TriggerPreImport)
		if err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(),
				Error: fmt.Sprintf("could not back up the existing world: %v", err),
			}
		}
		if jh.CancelRequested(ctx) {
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		jh.Progress(ctx, 75, "installing the world")
		if err := h.InstallWorld(ctx, inst, world, staging); err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(),
				Error:    fmt.Sprintf("could not install the world: %v", err),
				OnFinish: snapshot,
			}
		}
		finish := chainFinish(snapshot, h.unplayedWorld(ctx, inst.ID))
		if err := h.removeReplaced(ctx, inst, world); err != nil {
			return jobs.Outcome{
				Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(),
				Error: fmt.Sprintf("the world was imported, but any older copy of it could not be removed, "+
					"and the game may open that copy instead: %v", err),
				OnFinish: finish,
			}
		}
		msg := "world imported"
		if world.Info.Name != inst.WorldName {
			msg = fmt.Sprintf("world imported (its internal name is %q, the instance loads %q)",
				world.Info.Name, inst.WorldName)
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: finish}
	}
}

// unplayedWorld returns the finish step for a world the panel did not see played: it records
// instanceID's installed mods, which the world will be played with, or none when they cannot be
// read, and no game build.
func (h *Worlds) unplayedWorld(ctx context.Context, instanceID string) func(context.Context, *sql.Tx) error {
	fingerprint, err := (&SetupState{DB: h.DB}).ModsFingerprint(ctx, instanceID)
	if err != nil {
		fingerprint = ""
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldPlayed(ctx, tx, instanceID, store.WorldPlayed{ModsFingerprint: fingerprint})
	}
}

// removeReplaced deletes what the world just installed leaves of the one before it: given both, the
// game may later open the replaced one. A server started meanwhile keeps its files.
func (h *Worlds) removeReplaced(ctx context.Context, inst *store.Instance, world *instance.UploadedWorld) error {
	if err := AssertStopped(ctx, h.Runtime, inst); err != nil {
		return err
	}
	if err := instance.RemoveReplacedWorld(inst.DataDir, inst.WorldName, world.Directory); err != nil {
		return fmt.Errorf("clean up after the import: %w", err)
	}
	return nil
}

// InstallWorld publishes a validated world under the instance's configured name.
func (h *Worlds) InstallWorld(
	ctx context.Context, inst *store.Instance, world *instance.UploadedWorld, staging string,
) error {
	if err := instance.CheckWorldName(inst.WorldName); err != nil {
		return fmt.Errorf("the server's world name: %w", err)
	}
	files := world.Install(staging, inst.WorldName)
	if !world.Directory {
		if err := AssertStopped(ctx, h.Runtime, inst); err != nil {
			return err
		}
		for _, f := range files {
			rel := filepath.Join(instance.WorldsLocalDir, f.Name)
			if err := installStagedWorldFile(inst.DataDir, rel, f.Path); err != nil {
				return fmt.Errorf("install %s: %w", rel, err)
			}
		}
		return nil
	}
	live := filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir, inst.WorldName)
	if err := backup.DiscardStaged(live); err != nil {
		return fmt.Errorf("clear a previous staging: %w", err)
	}
	staged := inst.WorldName + backup.StagedSuffix
	for _, f := range files {
		rel := filepath.Join(instance.WorldsLocalDir, staged, filepath.Base(f.Name))
		if err := installStagedWorldFile(inst.DataDir, rel, f.Path); err != nil {
			discardStaged(ctx, live)
			return fmt.Errorf("install %s: %w", rel, err)
		}
	}
	if err := backup.MarkStaged(live); err != nil {
		discardStaged(ctx, live)
		return fmt.Errorf("mark the staged world complete: %w", err)
	}
	if err := AssertStopped(ctx, h.Runtime, inst); err != nil {
		discardStaged(ctx, live)
		return err
	}
	if err := backup.Swap(live); err != nil {
		return fmt.Errorf("publish the imported world: %w", err)
	}
	return nil
}

func installStagedWorldFile(dataDir, name, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open staged file: %w", err)
	}
	defer func() { _ = in.Close() }()
	if err := instance.WriteWorldFileFromReader(dataDir, name, in); err != nil {
		return fmt.Errorf("write staged file: %w", err)
	}
	return nil
}

// discardStaged removes a staging the job is abandoning. A failure is logged: the job already
// has its own error, and the crash sweep removes what is left.
func discardStaged(ctx context.Context, live string) {
	if err := backup.DiscardStaged(live); err != nil {
		slog.WarnContext(ctx, "staged world left behind", slog.String("path", live), slog.Any("error", err))
	}
}
