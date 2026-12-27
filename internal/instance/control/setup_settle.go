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
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// stagedWorldMark names the file in a restore's folder that says the restore stages a world beside the live
// one. Without it a folder of that name is a person's, and left alone.
const stagedWorldMark = "world"

// errUnsettled refuses a restore while an earlier one is neither finished nor undone.
var errUnsettled = errors.New("an earlier rollback of this server is unfinished; restart the panel to settle it")

// ErrStillWorking refuses to settle files that a running job works with.
var ErrStillWorking = errors.New("a job of this server is still running; try again once it has ended")

// restoreFiles are the files a restore of a saved version works with on inst: its own folder, with the unpacked
// version and copies of what it replaces, and the world it stages beside the live one.
type restoreFiles struct{ inst *store.Instance }

func (f restoreFiles) dir() string { return instance.RollbackDir(f.inst.DataDir) }

// next is the server as a restore with another game builds it, whose folders replace f.inst's own whole.
func (f restoreFiles) next() *store.Instance {
	next := *f.inst
	next.DataDir = instance.NextDir(f.inst.DataDir)
	return &next
}

func (f restoreFiles) targetDir() string { return filepath.Join(f.dir(), "target") }

func (f restoreFiles) has(name string) (bool, error) { return present(filepath.Join(f.dir(), name)) }

// begin makes the folder anew. It refuses one whose files are still needed to undo a restore.
func (f restoreFiles) begin() error {
	if journal, err := f.has(setupJournalFile); err != nil || journal {
		return errors.Join(err, errUnsettled)
	}
	if err := f.discard(); err != nil {
		return err
	}
	if err := os.Mkdir(f.dir(), 0o750); err != nil {
		return fmt.Errorf("create the rollback folder: %w", err)
	}
	return nil
}

// stageWorld unpacks b's world beside the live one.
func (f restoreFiles) stageWorld(b *store.Backup) error {
	if err := fsutil.WriteFileAtomic(filepath.Join(f.dir(), stagedWorldMark), nil); err != nil {
		return fmt.Errorf("mark the staged world: %w", err)
	}
	live := worldsLocalDir(f.inst)
	if err := backup.DiscardStaged(live); err != nil {
		return fmt.Errorf("clear a previous staging: %w", err)
	}
	return stageRestore(b, live+backup.StagedSuffix)
}

// completeWorld flushes the staged world, if there is one, and marks it complete.
func (f restoreFiles) completeWorld() error {
	world, err := f.has(stagedWorldMark)
	if err != nil || !world {
		return err
	}
	if err := backup.MarkStaged(worldsLocalDir(f.inst)); err != nil {
		return fmt.Errorf("finish the staged world: %w", err)
	}
	return nil
}

// undo puts back every file the restore replaced and removes what it staged. It is safe to repeat.
func (f restoreFiles) undo() error {
	// The unpacked version goes first, since putting files back can need its space.
	for _, dir := range []string{f.targetDir(), instance.NextDir(f.inst.DataDir)} {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("remove the unpacked version: %w", err)
		}
	}
	world, err := f.has(stagedWorldMark)
	if err != nil {
		return err
	}
	if world {
		if err := backup.DiscardStaged(worldsLocalDir(f.inst)); err != nil {
			return fmt.Errorf("remove the staged world: %w", err)
		}
	}
	journal, err := readSetupJournal(f.dir())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return f.discard()
	case err != nil:
		return err
	case journal.Whole:
		return f.discard()
	}
	if err := rollbackSetupPaths(f.inst, f.dir(), journal); err != nil {
		return err
	}
	if err := fsutil.SyncFS(f.inst.DataDir); err != nil {
		return fmt.Errorf("flush the restored files: %w", err)
	}
	return f.discard()
}

// finish puts the staged world in place of the live one, and the new folders of a restore with another game in place
// of the server's, and drops the unsaved edits of the configs the restore replaced. It is safe to repeat. left names
// the folder of the replaced worlds when it could not be deleted.
func (f restoreFiles) finish() (left string, err error) {
	world, err := f.has(stagedWorldMark)
	if err != nil {
		return "", err
	}
	if world {
		live := worldsLocalDir(f.inst)
		err := backup.FinishSwap(live, backup.IsAutoSave)
		if errors.Is(err, backup.ErrSupersededLeft) {
			left = inWorlds(f.inst, live+backup.SupersededSuffix)
		} else if err != nil {
			return "", fmt.Errorf("put the world in place: %w", err)
		}
	}
	journal, err := readSetupJournal(f.dir())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return left, f.discard()
	case err != nil:
		return left, err
	case journal.Whole:
		if err := instance.SwapNext(f.inst.DataDir); err != nil {
			return left, err
		}
	}
	if err := dropPendingConfigs(f.inst, journal); err != nil {
		return left, err
	}
	return left, f.discard()
}

// discard removes the folder. Only a folder still under its own name is an error: the journal in it would undo
// a restore again.
func (f restoreFiles) discard() error {
	err := fsutil.Discard(f.dir())
	if err == nil {
		return nil
	}
	if there, statErr := present(f.dir()); there || statErr != nil {
		return fmt.Errorf("remove the rollback folder: %w", err)
	}
	slog.Warn("a rollback folder was not fully removed",
		slog.String("instance_id", f.inst.ID), slog.Any("error", err))
	return nil
}

// left reports whether the folder, or a part of it that was being removed, is there.
func (f restoreFiles) left() (bool, error) {
	there, err := present(f.dir())
	if there || err != nil {
		return there, err
	}
	return present(fsutil.Discarded(f.dir()))
}

// committed reports whether the folder's version is the one recorded on the server. The mark of an earlier
// restore does not count, since a power cut can take back its removal.
func (f restoreFiles) committed() (bool, error) {
	journal, err := readSetupJournal(f.dir())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && journal.Job != "" && journal.Job == f.inst.UnfinishedRollback, err
}

// moves reports whether settling the restore changes files the server uses. A restore with another game replaces
// none before it is committed.
func (f restoreFiles) moves(committed bool) (bool, error) {
	journal, err := readSetupJournal(f.dir())
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	case !committed:
		return !journal.Whole, nil
	case journal.Whole:
		return true, nil
	}
	return f.has(stagedWorldMark)
}

// mayMove refuses to settle the restore when that changes files a server running in Docker uses.
func (f restoreFiles) mayMove(ctx context.Context, rt runtime.Runtime, committed bool) error {
	if moves, err := f.moves(committed); err != nil || !moves {
		return err
	}
	err := AssertStopped(ctx, rt, f.inst)
	if errors.Is(err, instance.ErrServerRunning) {
		return fmt.Errorf("%w; stop it on the host with docker stop %s", err, instance.ContainerName(f.inst.ID))
	}
	return err
}

// SettleOnCheck is SettleRollback for a person's check of inst. It returns ErrStillWorking while a job may still
// work with the files.
func (s *Recovery) SettleOnCheck(ctx context.Context, inst *store.Instance) error {
	left, err := restoreFiles{inst}.left()
	if err != nil {
		return err
	}
	if left || inst.UnfinishedRollback != "" {
		_, held, err := s.DB.LockHolder(ctx, jobs.ChainLockKey(inst.ID))
		if err != nil {
			return err
		}
		if held {
			return ErrStillWorking
		}
	}
	return s.SettleRollback(ctx, inst)
}

// SettleRollback resolves what a restore of a saved version that was cut short left on inst. A recorded one is
// finished, and any other is undone, so the server is wholly the new version or wholly the old one. It is safe
// to repeat and does nothing when there is nothing to settle. After an error the files may be of both, and the
// server must not start.
func (s *Recovery) SettleRollback(ctx context.Context, inst *store.Instance) error {
	s.settling.Lock()
	defer s.settling.Unlock()
	files := restoreFiles{inst}
	left, err := files.left()
	if err != nil || (!left && inst.UnfinishedRollback == "") {
		return err
	}
	committed, err := files.committed()
	if err != nil {
		return err
	}
	if err := files.mayMove(ctx, s.Runtime, committed); err != nil {
		return fmt.Errorf("a rollback is unfinished, and only a stopped server can be settled: %w", err)
	}
	world := ""
	if committed {
		world, err = files.finish()
	} else {
		err = files.undo()
	}
	if err != nil {
		return fmt.Errorf("settle an unfinished rollback: %w", err)
	}
	slog.InfoContext(ctx, "settled an unfinished rollback", slog.String("instance_id", inst.ID),
		slog.Bool("finished", committed), slog.String("replaced_worlds_left", world))
	if inst.UnfinishedRollback == "" {
		return nil
	}
	return s.DB.InTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetUnfinishedRollback(ctx, tx, inst.ID, "")
	})
}
