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

// failureCode identifies a failed stop check in job outcomes.
func failureCode(err error) errcode.Code {
	if errors.Is(err, instance.ErrServerRunning) {
		return errcode.InstanceMustBeStopped
	}
	return errcode.Internal
}

// RunWorldDelete archives the savedir before removing a named world.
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
				Error: fmt.Sprintf("could not remove the world: %v", err),
			}
		}
		msg := world.Name + " removed"
		finish := snapshot
		if world.Name == inst.WorldName {
			msg += "; the server will generate a new world on its next start"
			finish = chainFinish(snapshot, h.installedWorldMods(ctx, inst.ID))
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{Status: jobs.StatusSucceeded, OnFinish: finish}
	}
}

// RunWorldImport validates and publishes a staged world after a stopped-world snapshot.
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
				Error: fmt.Sprintf("could not install the world: %v", err),
			}
		}
		msg := "world imported"
		if world.Info.Name != inst.WorldName {
			msg = fmt.Sprintf("world imported (its internal name is %q, the instance loads %q)",
				world.Info.Name, inst.WorldName)
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{
			Status:   jobs.StatusSucceeded,
			OnFinish: chainFinish(snapshot, h.installedWorldMods(ctx, inst.ID)),
		}
	}
}

// installedWorldMods returns the finish step recording instanceID's installed mods as those its
// world was played with, for a world the panel did not see played: it will be played with them.
// They are recorded as unknown when they cannot be read.
func (h *Worlds) installedWorldMods(ctx context.Context, instanceID string) func(context.Context, *sql.Tx) error {
	fingerprint, err := (&SetupState{DB: h.DB}).ModsFingerprint(ctx, instanceID)
	if err != nil {
		fingerprint = ""
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldMods(ctx, tx, instanceID, fingerprint)
	}
}

// InstallWorld publishes a validated world under the instance's configured name.
func (h *Worlds) InstallWorld(
	ctx context.Context, inst *store.Instance, world *instance.UploadedWorld, staging string,
) error {
	files := world.Install(staging, inst.WorldName)
	if !world.Directory {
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
