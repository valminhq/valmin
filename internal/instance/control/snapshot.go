package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// Worlds runs the jobs that replace, import or delete a world, each after archiving the worlds
// already there.
type Worlds struct {
	DataRoot string
	Runtime  runtime.Runtime
	// DB reads the installed mods and records them as those a world is played with.
	DB *store.DB
}

// Snapshot archives an instance's worlds/ under trigger and returns the OnFinish that records
// it, so the catalogue row lands in the job's own Finish transaction from data already in memory,
// and never before the archive file itself exists. A backup already holding the same world is
// kept instead, as keepArchive does. A nil callback means there was nothing to archive.
// snapshotRow says what it guarantees.
func (h *Worlds) Snapshot(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, trigger string,
) (func(context.Context, *sql.Tx) error, error) {
	row, err := h.snapshotRow(ctx, inst, trigger)
	if err != nil || row == nil {
		return nil, err
	}
	return keepArchive(ctx, jh, h.DB, inst, row), nil
}

// snapshotRow archives an instance's worlds/ under trigger and returns the catalogue row to
// record, nil when there was nothing to archive.
//
// It returns without error only once Docker has shown the server down, after the copy when
// there was one, so a caller that writes worlds/ straight after it writes under a stopped
// server. A running server fails the supplied stop check.
//
// It does not verify what it captured, unlike the backup job: the worlds it protects are the
// ones about to be replaced, and a world worth restoring away from is often one that would
// fail verification. The archive is still recorded consistent, which is 02 §4.4's claim about
// a stopped server rather than about the bytes.
func (h *Worlds) snapshotRow(ctx context.Context, inst *store.Instance, trigger string) (*store.Backup, error) {
	return h.snapshotTo(ctx, inst, trigger, planArchive(h.DataRoot, inst))
}

// planArchive names a new archive of inst's worlds.
func planArchive(dataRoot string, inst *store.Instance) ArchivePlan {
	id := store.NewID()
	return ArchivePlan{ArchiveID: id, ArchivePath: ArchivePath(dataRoot, inst, id)}
}

// snapshotTo is snapshotRow for the archive plan names, which a job records before it runs, so that recovery
// finds an archive no row names.
func (h *Worlds) snapshotTo(
	ctx context.Context, inst *store.Instance, trigger string, plan ArchivePlan,
) (*store.Backup, error) {
	empty, err := instance.SavesEmpty(inst.DataDir)
	if err != nil {
		return nil, fmt.Errorf("inspect the worlds of %s: %w", inst.ID, err)
	}
	if empty {
		// Nothing to lose yet — a first import into a fresh instance, which is still a write.
		return nil, AssertStopped(ctx, h.Runtime, inst)
	}

	res, err := h.archiveStoppedWorlds(ctx, inst, plan.ArchivePath)
	if err != nil {
		return nil, err
	}
	return &store.Backup{
		ID: plan.ArchiveID, InstanceID: inst.ID, Path: res.Path,
		SizeBytes: res.SizeBytes, SHA256: res.SHA256, ContentsSHA256: res.ContentsSHA256,
		WorldName: inst.WorldName, Trigger: trigger,
		// ArchiveStoppedWorlds saw the server down on both sides of the copy.
		Consistent:   true,
		WorldVersion: savedWorldVersion(ctx, inst.ID, inst.DataDir, inst.WorldName),
	}, nil
}

// keepArchive returns the finish step that records row, an archive of inst's worlds just taken,
// or keeps the backup heldArchive finds already holding its files, as keepHeld does. It is the
// job's snapshot only when inst's save directory, unchanged since the archive was taken, holds
// the server's world as a restore would accept it. A nil row has no step.
func keepArchive(
	ctx context.Context, jh *jobs.Handle, db *store.DB, inst *store.Instance, row *store.Backup,
) func(context.Context, *sql.Tx) error {
	if row == nil {
		return nil
	}
	snapshot := store.SnapshotTrigger(row.Trigger) && holdsWorld(jh, inst)
	return keepHeld(jh, row, heldArchive(ctx, jh, db, row), snapshot)
}

// holdsWorld reports whether inst's save directory holds its world as a restore verifies it, so
// an archive of it can be restored. A scan that fails counts as no and is logged on jh.
func holdsWorld(jh *jobs.Handle, inst *store.Instance) bool {
	scan, err := backup.ScanWorlds(instance.WorldsDir(inst.DataDir))
	if err != nil {
		jh.Log("could not look for the server's world: " + err.Error())
		return false
	}
	return backup.Restorable(scan, inst.WorldName)
}

// heldArchive returns the backup of row's instance that already holds row's files and whose own
// archive is on disk with the bytes it was catalogued with, naming it on jh. It returns nil when
// there is none, when that archive is missing or changed, or when either cannot be read, so that
// row is recorded.
func heldArchive(ctx context.Context, jh *jobs.Handle, db *store.DB, row *store.Backup) *store.Backup {
	held, err := db.BackupHoldingWorld(ctx, row)
	if err != nil {
		jh.Log("could not look for a backup already holding this world: " + err.Error())
		return nil
	}
	if held == nil {
		return nil
	}
	taken := held.CreatedAt.UTC().Format(time.RFC3339)
	if err := checkArchive(held); err != nil {
		jh.Log("the backup taken " + taken + " holds the same world, but " + err.Error() +
			", so this archive is recorded")
		return nil
	}
	jh.Log("the world is unchanged since the backup taken " + taken + ", which is kept instead of this archive")
	return held
}

// checkArchive confirms b's archive is on disk with the bytes its catalogue row records.
func checkArchive(b *store.Backup) error {
	// b.Path comes from the catalogue, which only the panel writes.
	f, err := os.Open(b.Path)
	if err != nil {
		return fmt.Errorf("its archive cannot be read: %w", err)
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return fmt.Errorf("its archive cannot be read: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != b.SHA256 {
		return errors.New("its archive no longer matches what was recorded")
	}
	return nil
}

// keepHeld returns the finish step that records row, or keeps held when it is not nil and still
// catalogued, and leaves row.ID naming whichever holds the world for the steps after it. With
// snapshot set, that backup is also recorded on the job as the one that puts its world back. The
// archive row names is removed once the finish has committed, when it was not recorded.
func keepHeld(jh *jobs.Handle, row, held *store.Backup, snapshot bool) func(context.Context, *sql.Tx) error {
	heldID := ""
	if held != nil {
		heldID = held.ID
	}
	written := row.ID
	jh.AfterFinish(func(ctx context.Context) { dropUnrecorded(ctx, row, written) })
	return func(ctx context.Context, tx *sql.Tx) error {
		archive := *row
		archive.ID = written
		kept, err := store.TxRecordArchive(ctx, tx, &archive, heldID)
		if err != nil {
			return fmt.Errorf("record the %s backup: %w", row.Trigger, err)
		}
		row.ID = kept
		if snapshot {
			return store.TxSetJobSnapshot(ctx, tx, jh.ID(), kept)
		}
		return nil
	}
}

// dropUnrecorded removes the archive of row, written under the ID written, once keepHeld's finish step has
// committed and kept another backup instead.
func dropUnrecorded(ctx context.Context, row *store.Backup, written string) {
	if row.ID != written {
		removeArchive(ctx, row)
	}
}

// removeArchive deletes row's archive, which no catalogue row names. A failure is logged.
func removeArchive(ctx context.Context, row *store.Backup) {
	// The path is panel-built from data.root, the instance id and the archive's own id.
	if err := os.Remove(row.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.WarnContext(ctx, "could not remove a world archive that is not in the list",
			slog.String("instance_id", row.InstanceID), slog.Any("error", err))
	}
}

// archiveStoppedWorlds archives inst's worlds/ to dest, checking before and after the copy
// whether the server is running. Only an archive the server was down for the whole of may be
// catalogued as consistent; one it started during is removed and the stop check's error is returned.
func (h *Worlds) archiveStoppedWorlds(
	ctx context.Context, inst *store.Instance, dest string,
) (backup.Result, error) {
	if err := AssertStopped(ctx, h.Runtime, inst); err != nil {
		return backup.Result{}, err
	}
	// worldsDir is data_dir + "worlds"; data_dir is panel-generated and no user string
	// reaches the column (checked again by the delete job's own root guard).
	worldsDir := filepath.Clean(instance.WorldsDir(inst.DataDir))
	res, err := backup.Archive(worldsDir, dest)
	if err != nil {
		return backup.Result{}, fmt.Errorf("archive %s: %w", worldsDir, err)
	}
	if err := AssertStopped(ctx, h.Runtime, inst); err != nil {
		_ = os.Remove(res.Path)
		return backup.Result{}, err
	}
	return res, nil
}
