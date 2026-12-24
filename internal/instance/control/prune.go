package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// Pruner runs global archive retention without holding a transaction across file work.
type Pruner struct {
	DB     *store.DB
	Engine *jobs.Engine
}

// Submit enqueues retention under the global prune lock.
func (h *Pruner) Submit(ctx context.Context, scheduleID string) (*store.Job, error) {
	j, err := h.Engine.Submit(ctx, pruneSpec(scheduleID), h.Run)
	if err != nil {
		return nil, fmt.Errorf("submit prune: %w", err)
	}
	return j, nil
}

// SetupArtifactLock keeps archive pruning away from setup jobs using their source archives.
const SetupArtifactLock = "global:setup-artifacts"

// pruneSpec defines the global retention job and its shared setup lock.
func pruneSpec(scheduleID string) *jobs.Spec {
	return &jobs.Spec{
		Kind: jobs.KindPrune, LockKey: jobs.GlobalLockKey(jobs.KindPrune),
		LockKeys: []string{SetupArtifactLock}, Payload: struct{}{}, ScheduleID: scheduleID,
	}
}

// Run sweeps every instance through the same retention helper a backup job's step 7 uses.
// Idempotent: a second run over a catalogue already inside its policy deletes nothing, which is
// what makes it one of the kinds 12 §9.4 allows to simply re-run.
func (h *Pruner) Run(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
	instances, err := h.DB.ListInstances(ctx, nil)
	if err != nil {
		return jobs.Outcome{
			Status: jobs.StatusFailed, ErrorCode: errcode.Internal.String(),
			Error: fmt.Sprintf("read the instances: %v", err),
		}
	}

	// Collected across instances and deleted in one Finish transaction. File removal follows
	// that commit, so a crash can leave an orphan file but never a broken catalogue row.
	type pruned struct {
		instanceID string
		archives   []backup.Entry
	}
	var all []pruned
	total := 0
	busy, err := h.DB.HeldLockKeys(ctx)
	if err != nil {
		return jobs.Failed(errcode.Internal, fmt.Errorf("read which servers are busy: %w", err))
	}

	for i := range instances {
		inst := &instances[i]
		if ctx.Err() != nil {
			break
		}
		doomed := h.sweep(ctx, jh, inst, busy)
		if len(doomed) == 0 {
			continue
		}
		all = append(all, pruned{instanceID: inst.ID, archives: doomed})
		total += len(doomed)
		jh.Progress(ctx, 100*(i+1)/len(instances), fmt.Sprintf("pruned %d archives", total))
	}

	return jobs.Outcome{
		Status: jobs.StatusSucceeded,
		OnFinish: func(ctx context.Context, tx *sql.Tx) error {
			for _, p := range all {
				for i := range p.archives {
					if err := pruneBackupRow(ctx, tx, p.instanceID, &p.archives[i]); err != nil {
						return err
					}
				}
			}
			return nil
		},
		AfterFinish: func(ctx context.Context) {
			for _, p := range all {
				h.Cleanup(p.instanceID, p.archives)(ctx)
			}
		},
	}
}

// sweep is what retention removes from inst, nothing while a job holds one of the busy lock keys on it,
// since that job may be reading a backup. An unreadable catalogue is logged and removes nothing either, so
// that the other instances are still swept.
func (h *Pruner) sweep(
	ctx context.Context, jh *jobs.Handle, inst *store.Instance, busy map[string]bool,
) []backup.Entry {
	if busy[jobs.InstanceLockKey(inst.ID)] {
		jh.Log(inst.Name + ": busy with another job, so its backups are left for the next prune")
		return nil
	}
	doomed, err := h.Select(ctx, inst, nil)
	if err != nil {
		jh.Log(fmt.Sprintf("%s: %v", inst.Name, err))
		return nil
	}
	return doomed
}

const pruneScanLimit = 500

// Select applies retention to the complete catalogue, including a fresh archive when supplied.
func (h *Pruner) Select(
	ctx context.Context, inst *store.Instance, fresh *store.Backup,
) ([]backup.Entry, error) {
	catalogue, err := h.catalogue(ctx, inst)
	if err != nil {
		return nil, err
	}
	if fresh != nil {
		entry := pruneEntry(fresh)
		// The catalogue stamps the archive only when it records it.
		entry.At = time.Now()
		catalogue = append([]backup.Entry{entry}, catalogue...)
	}
	return backup.Prune(catalogue, policyOf(inst)), nil
}

// Retention is what retention removes from an instance's catalogue: on its next run, and once
// one more consistent or best-effort backup has been added.
type Retention struct {
	Now             []backup.Entry
	AfterConsistent []backup.Entry
	AfterBestEffort []backup.Entry
}

// Preview reads the catalogue once and applies retention to it as it stands and with each kind
// of new backup in front. It removes nothing.
func (h *Pruner) Preview(ctx context.Context, inst *store.Instance) (*Retention, error) {
	catalogue, err := h.catalogue(ctx, inst)
	if err != nil {
		return nil, err
	}
	policy := policyOf(inst)
	after := func(consistent bool) []backup.Entry {
		next := backup.Entry{
			Consistent: consistent, Unchecked: newestUnchecked(catalogue, consistent), At: time.Now(),
		}
		return backup.Prune(append([]backup.Entry{next}, catalogue...), policy)
	}
	return &Retention{
		Now:             backup.Prune(catalogue, policy),
		AfterConsistent: after(true),
		AfterBestEffort: after(false),
	}, nil
}

// newestUnchecked reports whether the newest backup of a kind in catalogue went unchecked, which is
// what to expect of the next one. Snapshots are never checked and say nothing about it.
func newestUnchecked(catalogue []backup.Entry, consistent bool) bool {
	for _, e := range catalogue {
		if !e.Snapshot && e.Consistent == consistent {
			return e.Unchecked
		}
	}
	return false
}

// policyOf is the retention policy stored on inst.
func policyOf(inst *store.Instance) backup.Policy {
	return backup.Policy{
		KeepCold: inst.BackupKeepCold, KeepHot: inst.BackupKeepHot,
		KeepDaily: inst.BackupKeepDaily, KeepWeekly: inst.BackupKeepWeekly,
	}
}

// catalogue is every archive of inst as retention judges it, freshest first, so a backup a later
// archive found still current ranks as recent; those the operator keeps, linked to a saved setup or
// protected by a remote copy are marked pinned.
func (h *Pruner) catalogue(ctx context.Context, inst *store.Instance) ([]backup.Entry, error) {
	entries := make([]backup.Entry, 0, pruneScanLimit)
	var beforeCreatedAt, beforeID string
	for {
		rows, err := h.DB.ListBackups(ctx, inst.ID, beforeCreatedAt, beforeID, pruneScanLimit)
		if err != nil {
			return nil, fmt.Errorf("read the catalogue: %w", err)
		}
		for i := range rows {
			pinned, err := h.DB.BackupPinned(ctx, inst.ID, rows[i].ID)
			if err != nil {
				return nil, fmt.Errorf("check backup %s links: %w", rows[i].ID, err)
			}
			entry := pruneEntry(&rows[i])
			protected, err := h.DB.RemoteBackupProtected(ctx, inst.ID, rows[i].ID)
			if err != nil {
				return nil, fmt.Errorf("check remote protection: %w", err)
			}
			entry.Pinned = entry.Pinned || pinned || protected
			entries = append(entries, entry)
		}
		if len(rows) < pruneScanLimit {
			break
		}
		last := rows[len(rows)-1]
		beforeCreatedAt, beforeID = store.FormatTime(last.CreatedAt), last.ID
	}
	slices.SortStableFunc(entries, func(a, b backup.Entry) int { return b.At.Compare(a.At) })
	return entries, nil
}

// pruneEntry is b as retention judges it, apart from what protects it outside its own row.
func pruneEntry(b *store.Backup) backup.Entry {
	e := backup.Entry{
		ID: b.ID, Path: b.Path, Consistent: b.Consistent, Pinned: b.Kept, At: b.FreshAt(),
		Snapshot: store.SnapshotTrigger(b.Trigger),
		Flagged:  len(b.WorldAttention) > 0, Unchecked: b.WorldUnchecked != "",
	}
	if b.ConfirmedAt != nil {
		e.Confirmed = store.FormatTime(*b.ConfirmedAt)
	}
	return e
}

// Cleanup removes pruned files only after their catalogue rows are gone.
func (h *Pruner) Cleanup(instanceID string, entries []backup.Entry) func(context.Context) {
	if len(entries) == 0 {
		return nil
	}
	return func(ctx context.Context) {
		for i := range entries {
			entry := &entries[i]
			remaining, err := h.DB.BackupByID(ctx, instanceID, entry.ID)
			if err != nil || remaining != nil {
				continue
			}
			if err := backup.Remove(entry); err != nil {
				slog.WarnContext(ctx, "remove pruned archive",
					slog.String("instance_id", instanceID),
					slog.String("backup_id", entry.ID),
					slog.Any("error", err))
			}
		}
	}
}

// pruneBackupRow removes one archive retention selected, leaving it when a remote copy protects
// it, the operator has kept it since, or a backup job, which holds only its instance's lock, has
// since kept it in place of a new one.
func pruneBackupRow(ctx context.Context, tx *sql.Tx, instanceID string, a *backup.Entry) error {
	if err := store.TxPruneBackup(ctx, tx, instanceID, a.ID, a.Confirmed); err != nil &&
		!errors.Is(err, store.ErrBackupProtected) {
		return fmt.Errorf("prune archive %s: %w", a.ID, err)
	}
	return nil
}
