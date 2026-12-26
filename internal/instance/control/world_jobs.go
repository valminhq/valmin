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

// InTheWayError refuses to replace a world or the game while something has a name the panel uses for its
// own folders during that, which it would delete.
type InTheWayError struct {
	// Folder says where it is.
	Folder string
	// Replacing is what the panel would replace, "a world" or "the game".
	Replacing string
	// Advice is what to do with it, as the start of a sentence.
	Advice string
}

func (e *InTheWayError) Error() string {
	return fmt.Sprintf("%s is in the way: the panel uses that name while it replaces %s, and deletes "+
		"what has it. %s, then try again", e.Folder, e.Replacing, e.Advice)
}

// failureCode identifies a failed stop check, a world the game cannot read, a disk without room, a skipped build
// and a folder in the way in job outcomes.
func failureCode(err error) errcode.Code {
	var coded interface{ Code() errcode.Code }
	if errors.As(err, &coded) {
		return coded.Code()
	}
	var inTheWay *InTheWayError
	var skipped *BuildSkippedError
	if errors.As(err, &inTheWay) || errors.As(err, &skipped) {
		return errcode.InvalidState
	}
	if errors.Is(err, instance.ErrServerRunning) {
		return errcode.InstanceMustBeStopped
	}
	return errcode.Internal
}

// RunWorldDelete removes a named world after a stopped-world snapshot, which is recorded before anything is
// removed. Without the server's own world, the next start generates a new one.
func (h *Worlds) RunWorldDelete(inst *store.Instance, world *instance.World) jobs.Runner {
	return func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		jh.Progress(ctx, 25, "backing up the worlds already there")
		snapshot, err := h.Snapshot(ctx, jh, inst, store.TriggerPreImport)
		if err != nil {
			return worldJobFailed("could not back up the existing world: ", err)
		}
		if jh.CancelRequested(ctx) {
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		if err := h.recordSnapshot(ctx, snapshot); err != nil {
			return worldJobFailed("", err)
		}
		jh.Progress(ctx, 75, "removing "+world.Name)
		if world.Name == inst.WorldName {
			// Before the files go: a panel that dies in between must not report the next, new world as a loss.
			if err := h.DB.ExpectNewWorld(ctx, inst.ID); err != nil {
				return worldJobFailed("", err)
			}
		}
		if err := instance.RemoveWorld(inst.DataDir, world); err != nil {
			return worldJobFailed("could not remove the world: ", err)
		}
		msg := world.Name + " removed"
		if world.Name == inst.WorldName {
			// The world is gone, so a panel that is shutting down still records that.
			if err := recordUnplayed(context.WithoutCancel(ctx), h.DB, inst.ID); err != nil {
				return worldJobFailed("the world was removed, but the panel could not record that the next one "+
					"is new: ", err)
			}
			msg += "; the server will generate a new world on its next start"
		}
		jh.Progress(ctx, 100, msg)
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}
}

// RunWorldImport validates and publishes a staged world after a stopped-world snapshot, which is
// recorded before anything is replaced. A world the installed game cannot read, and one a kept copy is
// in the way of, are refused before the snapshot.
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
			return worldJobFailed("", err)
		}
		if err := CheckNothingInTheWay(inst, world.Directory); err != nil {
			return worldJobFailed("", err)
		}
		if jh.CancelRequested(ctx) {
			return jobs.Outcome{Status: jobs.StatusCancelled}
		}
		return h.replaceWorld(ctx, jh, inst, world, staging)
	}
}

// replaceWorld backs up inst's worlds, records the backup and puts world in place of its own.
func (h *Worlds) replaceWorld(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, world *instance.UploadedWorld, staging string,
) jobs.Outcome {
	jh.Progress(ctx, 35, "backing up the world already there")
	snapshot, err := h.Snapshot(ctx, jh, inst, store.TriggerPreImport)
	if err != nil {
		return worldJobFailed("could not back up the existing world: ", err)
	}
	if jh.CancelRequested(ctx) {
		return jobs.Outcome{Status: jobs.StatusCancelled}
	}
	if err := h.recordSnapshot(ctx, snapshot); err != nil {
		return worldJobFailed("", err)
	}
	jh.Progress(ctx, 75, "installing the world")
	if world.Directory {
		if err := jh.CheckpointDurably(ctx, importReplacing); err != nil {
			return worldJobFailed("could not install the world: ", err)
		}
	}
	err = h.InstallWorld(ctx, inst, world, staging)
	leftover := errors.Is(err, backup.ErrSupersededLeft)
	if err != nil && !leftover {
		return worldJobFailed("could not install the world: ", err)
	}
	if leftover {
		slog.WarnContext(ctx, "import: the replaced world was not deleted",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	// The new world is in place, so a panel that is shutting down still records that.
	if err := recordUnplayed(context.WithoutCancel(ctx), h.DB, inst.ID); err != nil {
		return worldJobFailed("the world was imported, but the panel could not record that it is a new one: ", err)
	}
	if err := h.removeReplaced(ctx, inst, world); err != nil {
		return worldJobFailed("the world was imported, but any older copy of it could not be removed, "+
			"and the game may open that copy instead: ", err)
	}
	jh.Progress(ctx, 100, importedMessage(inst, world, leftover))
	return jobs.Outcome{Status: jobs.StatusSucceeded}
}

// recordSnapshot runs snapshot, the step that records the backup of a world about to be replaced or removed,
// and flushes it to the disk. A panel stopped or a power cut after the world is gone then leaves its backup
// in the list. A nil snapshot has nothing to record.
func (h *Worlds) recordSnapshot(ctx context.Context, snapshot func(context.Context, *sql.Tx) error) error {
	if snapshot == nil {
		return nil
	}
	if err := h.DB.InDurableTx(ctx, snapshot); err != nil {
		return fmt.Errorf("could not record the backup of the existing world: %w", err)
	}
	return nil
}

// worldJobFailed is the outcome of an import or a delete that failed with err, which what introduces.
func worldJobFailed(what string, err error) jobs.Outcome {
	return jobs.Outcome{
		Status: jobs.StatusFailed, ErrorCode: failureCode(err).String(), Error: what + err.Error(),
	}
}

// importedMessage says what an import of world into inst did; leftover is whether the world it replaced
// is still on disk.
func importedMessage(inst *store.Instance, world *instance.UploadedWorld, leftover bool) string {
	msg := "world imported"
	if world.Info.Name != inst.WorldName {
		msg = fmt.Sprintf("world imported (its internal name is %q, the instance loads %q)",
			world.Info.Name, inst.WorldName)
	}
	if leftover {
		msg += fmt.Sprintf("; the world it replaced could not be deleted, so delete %s before the next import",
			filepath.Join(instance.WorldsLocalDir, inst.WorldName+backup.SupersededSuffix))
	}
	return msg
}

// importSwapDir is the directory an import of a 1.0 world into inst publishes.
func importSwapDir(inst *store.Instance) string {
	return filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir, inst.WorldName)
}

// importReplacing is the checkpoint of an import that has begun to replace a 1.0 world's folder.
const importReplacing = "replacing"

// CheckNothingInTheWay returns an InTheWayError when an import into inst would delete a folder beside its
// world, which may be a copy somebody keeps. Only an import of a 1.0 world, a directory, uses such folders.
func CheckNothingInTheWay(inst *store.Instance, directory bool) error {
	if !directory {
		return nil
	}
	if err := instance.CheckWorldName(inst.WorldName); err != nil {
		return fmt.Errorf("the server's world name: %w", err)
	}
	live := importSwapDir(inst)
	if err := checkNotSetAside(inst, live); err != nil {
		return err
	}
	return refuseFolder(inst, live+backup.StagedSuffix, "Rename or delete it")
}

// checkNotSetAside refuses to replace the directory live of inst while something has the name the replaced
// one is set aside under.
func checkNotSetAside(inst *store.Instance, live string) error {
	return refuseFolder(inst, live+backup.SupersededSuffix, setAsideAdvice(live, "the server's world"))
}

// setAsideAdvice is what to do with a folder that has the name the directory live is set aside under, which
// may be all that is left of what live held.
func setAsideAdvice(live, held string) string {
	if there, err := present(live); err == nil && !there {
		return fmt.Sprintf("Rename it to %s if it holds %s, or move it away", filepath.Base(live), held)
	}
	return "Rename or delete it"
}

// refuseFolder returns an InTheWayError with advice when anything has the name path.
func refuseFolder(inst *store.Instance, path, advice string) error {
	found, err := present(path)
	if err != nil || !found {
		return err
	}
	return &InTheWayError{Folder: inWorlds(inst, path), Replacing: "a world", Advice: advice}
}

// inWorlds is path as a person finds it from inst's worlds folder.
func inWorlds(inst *store.Instance, path string) string {
	rel, err := filepath.Rel(instance.WorldsDir(inst.DataDir), path)
	if err != nil {
		return filepath.Base(path)
	}
	return rel
}

// present reports whether anything, a link included, has the name path.
func present(path string) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("look for %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// unplayedWorld returns the write for a world the panel did not see played: it records
// instanceID's installed mods, which the world will be played with, or none when they cannot be
// read, and no game build.
func unplayedWorld(ctx context.Context, db *store.DB, instanceID string) func(context.Context, *sql.Tx) error {
	fingerprint, err := (&SetupState{DB: db}).ModsFingerprint(ctx, instanceID)
	if err != nil {
		fingerprint = ""
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetWorldReplaced(ctx, tx, instanceID, store.WorldPlayed{ModsFingerprint: fingerprint})
	}
}

// recordUnplayed records that instanceID's world, an imported one or the one its next start generates, is one
// the panel did not see played. A power cut does not undo the record.
func recordUnplayed(ctx context.Context, db *store.DB, instanceID string) error {
	return db.InDurableTx(ctx, unplayedWorld(ctx, db, instanceID))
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
	live := importSwapDir(inst)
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
		// While a world is still set aside, the staged one is kept too: neither is in place.
		if aside, asideErr := present(live + backup.SupersededSuffix); asideErr == nil && !aside {
			discardStaged(ctx, live)
		}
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
