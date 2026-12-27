package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Job is a row of 12 §4.1 — the operational record for one long-running operation.
// job_locks is not modelled here: it is write-only from this package's point of view,
// visible only through the conflict ClaimJob reports.
type Job struct {
	ID           string
	Kind         string
	Status       string // queued|running|succeeded|failed|cancelled (12 §4.1)
	LockKey      string
	InstanceID   *string
	InstanceName string
	// ScheduleID names the scheduled_jobs row whose tick enqueued this, nil for a job a
	// person asked for (12 §11).
	ScheduleID *string
	// Scheduled is true for every job a schedule enqueued, and stays true after that schedule
	// is deleted and ScheduleID is cleared.
	Scheduled         bool
	Payload           string // JSON, kind-specific (12 §4.1)
	Checkpoint        *string
	ResumeAfter       bool
	Progress          int
	Message           *string
	LeaseOwner        *string
	LeaseUntil        *time.Time
	CancelRequestedAt *time.Time
	// Clean is 12 §3.4's clean-completion signal (nil where the kind has no such concept).
	Clean       *bool
	RequestedBy *string
	Attempt     int
	ErrorCode   *string
	Error       *string
	Log         *string
	// SnapshotBackupID is the backup the job took of the world before changing it, nil when it
	// took none.
	SnapshotBackupID *string
	// ParentID is the job this one is a step of, nil for one of its own. The history may no longer hold it.
	ParentID   *string
	CreatedAt  time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// JobConflict reports that lock_key is already held. ADR-030: reject, don't queue — the
// caller subscribes to the active job instead of retrying (12 §4.3, 11 §2.5's
// job_in_progress).
type JobConflict struct {
	JobID string
	Kind  string
}

func (e *JobConflict) Error() string {
	return fmt.Sprintf("job %s (kind %s) already holds this lock", e.JobID, e.Kind)
}

// ClaimJob is 12 §6's complete Claim phase: acquire the lock, let onClaim make the
// kind-specific database change, and insert the leased `running` job row in one transaction.
// The hook receives the transaction so it cannot call Docker, the filesystem, or the network
// without violating C1.
//
// A lock_key collision is returned as *JobConflict rather than an error, so the caller can hand
// the client the active job's id (ADR-030).
func (db *DB) ClaimJob(
	ctx context.Context, j *Job, owner string, leaseUntil time.Time, onClaim func(context.Context, *sql.Tx) error,
) error {
	return db.ClaimJobWithLocks(ctx, j, nil, owner, leaseUntil, onClaim)
}

// ClaimJobWithLocks is ClaimJob with supplemental lock keys. All locks and the job row are
// inserted in one transaction, so a conflict on any key acquires none of them.
func (db *DB) ClaimJobWithLocks(
	ctx context.Context, j *Job, supplemental []string, owner string, leaseUntil time.Time,
	onClaim func(context.Context, *sql.Tx) error,
) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("claim job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := Now()
	keys := append([]string{j.LockKey}, supplemental...)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if key == "" {
			return errors.New("claim job: empty lock key")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO job_locks (lock_key, job_id, acquired_at) VALUES (?, ?, ?)`,
			key, j.ID, now,
		); err != nil {
			if isUniqueViolation(err) {
				var conflict JobConflict
				row := tx.QueryRowContext(ctx, `
				SELECT jr.id, jr.kind FROM job_locks jl JOIN job_runs jr ON jr.id = jl.job_id
				WHERE jl.lock_key = ?`, key)
				if scanErr := row.Scan(&conflict.JobID, &conflict.Kind); scanErr != nil {
					return fmt.Errorf("look up holder of lock %s: %w", key, scanErr)
				}
				return &conflict
			}
			return fmt.Errorf("acquire lock %s: %w", key, err)
		}
	}
	// The hook runs after every lock is held and before the job row is inserted. This permits
	// a create-style job to insert the instance referenced by job_runs.instance_id while the
	// whole claim still commits or rolls back as one unit.
	if onClaim != nil {
		if err := onClaim(ctx, tx); err != nil {
			return err
		}
	}

	nowT, err := ParseTime(now)
	if err != nil {
		return fmt.Errorf("claim job: parse timestamp: %w", err)
	}
	j.Status = "running"
	j.LeaseOwner = &owner
	j.LeaseUntil = &leaseUntil
	j.CreatedAt = nowT
	j.StartedAt = &nowT
	j.Attempt = 1
	j.Scheduled = j.ScheduleID != nil
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO job_runs (
			id, kind, status, lock_key, instance_id, instance_name, schedule_id, scheduled, payload,
			resume_after, progress, lease_owner, lease_until, requested_by, attempt, parent_job_id,
			created_at, started_at
		) VALUES (?, ?, 'running', ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, 1, ?, ?, ?)`,
		j.ID, j.Kind, j.LockKey, j.InstanceID, j.InstanceName, j.ScheduleID, j.Scheduled, j.Payload,
		j.ResumeAfter, owner, FormatTime(leaseUntil), j.RequestedBy, j.ParentID, now, now,
	); err != nil {
		return fmt.Errorf("insert job run %s: %w", j.ID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("claim job: commit: %w", err)
	}
	return nil
}

// RenewJobLease is the single autocommit UPDATE of 12 §5.2, run outside any transaction.
// It reports false when no row matched — the row's lease_owner is no longer ours, which
// C17 makes fatal to the job, never to the panel.
func (db *DB) RenewJobLease(ctx context.Context, jobID, owner string, until time.Time) (bool, error) {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE job_runs SET lease_until = ?
		WHERE id = ? AND lease_owner = ? AND status = 'running'`,
		FormatTime(until), jobID, owner)
	if err != nil {
		return false, fmt.Errorf("renew lease for job %s: %w", jobID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("renew lease for job %s: %w", jobID, err)
	}
	return n == 1, nil
}

// UpdateJobProgress is the throttled, single-statement write of 12 §7. Throttling by time
// and by change is the caller's job (jobs.Handle) — this always writes.
func (db *DB) UpdateJobProgress(ctx context.Context, jobID string, progress int, message string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE job_runs SET progress = ?, message = ? WHERE id = ?`, progress, message, jobID,
	); err != nil {
		return fmt.Errorf("update progress for job %s: %w", jobID, err)
	}
	return nil
}

// UpdateJobCheckpoint writes 12 §9.4's resume marker in one statement, unthrottled: a job
// crosses a handful of checkpoints, where progress is continuous.
func (db *DB) UpdateJobCheckpoint(ctx context.Context, jobID, checkpoint string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE job_runs SET checkpoint = ? WHERE id = ?`, checkpoint, jobID,
	); err != nil {
		return fmt.Errorf("update checkpoint for job %s: %w", jobID, err)
	}
	return nil
}

// UpdateJobCheckpointDurably is UpdateJobCheckpoint that a power cut cannot undo, nor any write
// committed before it.
func (db *DB) UpdateJobCheckpointDurably(ctx context.Context, jobID, checkpoint string) error {
	return db.InDurableTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return TxUpdateJobCheckpoint(ctx, tx, jobID, checkpoint)
	})
}

// TxUpdateJobCheckpoint is UpdateJobCheckpoint inside tx.
func TxUpdateJobCheckpoint(ctx context.Context, tx *sql.Tx, jobID, checkpoint string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE job_runs SET checkpoint = ? WHERE id = ?`, checkpoint, jobID,
	); err != nil {
		return fmt.Errorf("update checkpoint for job %s: %w", jobID, err)
	}
	return nil
}

// FinishJob is 12 §6's Finish phase: terminal status, lock release and onFinish's
// side-effect rows, in one transaction, from data already in memory (12 §6's corollary —
// this never reads to decide what to write).
func (db *DB) FinishJob(
	ctx context.Context, jobID, status string, progress int, errorCode, errMsg, log *string, clean *bool,
	finishedAt time.Time, onFinish func(context.Context, *sql.Tx) error,
) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("finish job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		UPDATE job_runs SET status = ?, progress = ?, error_code = ?, error = ?, log = ?, clean = ?,
			lease_owner = NULL, lease_until = NULL, finished_at = ?
		WHERE id = ?`,
		status, progress, errorCode, errMsg, log, clean, FormatTime(finishedAt), jobID,
	); err != nil {
		return fmt.Errorf("finish job %s: %w", jobID, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM job_locks WHERE job_id = ?`, jobID); err != nil {
		return fmt.Errorf("release lock for job %s: %w", jobID, err)
	}
	if onFinish != nil {
		if err := onFinish(ctx, tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("finish job: commit: %w", err)
	}
	return nil
}

// CancelQueuedJob is 12 §8's queued row: cancel and release the lock immediately, in one
// transaction, with no worker to notify. It reports false if the row was not (or is no
// longer) queued.
func (db *DB) CancelQueuedJob(ctx context.Context, jobID string, now time.Time) (bool, error) {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("cancel queued job: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE job_runs SET status = 'cancelled', finished_at = ? WHERE id = ? AND status = 'queued'`,
		FormatTime(now), jobID)
	if err != nil {
		return false, fmt.Errorf("cancel queued job %s: %w", jobID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("cancel queued job %s: %w", jobID, err)
	}
	if n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM job_locks WHERE job_id = ?`, jobID); err != nil {
		return false, fmt.Errorf("release lock for job %s: %w", jobID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("cancel queued job: commit: %w", err)
	}
	return true, nil
}

// RequestJobCancel records that the running job is asked to cancel, which it notices at its next boundary. It
// reports false, and records nothing, when the job has ended or is no longer at checkpoint, "" for none.
func (db *DB) RequestJobCancel(ctx context.Context, jobID, checkpoint string, now time.Time) (bool, error) {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE job_runs SET cancel_requested_at = COALESCE(cancel_requested_at, ?)
		WHERE id = ? AND status = 'running' AND COALESCE(checkpoint, '') = ?`,
		FormatTime(now), jobID, checkpoint,
	)
	if err != nil {
		return false, fmt.Errorf("request cancel for job %s: %w", jobID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("request cancel for job %s: %w", jobID, err)
	}
	return n == 1, nil
}

const jobColumns = `id, kind, status, lock_key, instance_id, instance_name, schedule_id, scheduled, payload,
	checkpoint, resume_after, progress, message, lease_owner, lease_until, cancel_requested_at,
	clean, requested_by, attempt, error_code, error, log, snapshot_backup_id, parent_job_id, created_at,
	started_at, finished_at`

// jobListColumns is jobColumns with NULL in place of the log, for lists that never show it: the
// log is the widest column and only one job's detail reads it.
const jobListColumns = `id, kind, status, lock_key, instance_id, instance_name, schedule_id, scheduled, payload,
	checkpoint, resume_after, progress, message, lease_owner, lease_until, cancel_requested_at,
	clean, requested_by, attempt, error_code, error, NULL, snapshot_backup_id, parent_job_id, created_at,
	started_at, finished_at`

func scanJob(s scanner) (Job, error) {
	var j Job
	var instanceID, scheduleID, checkpoint, message, leaseOwner, leaseUntil, cancelAt sql.NullString
	var requestedBy, errorCode, errMsg, logVal, snapshot, parent, startedAt, finishedAt sql.NullString
	var clean sql.NullBool
	var createdAt string

	if err := s.Scan(
		&j.ID, &j.Kind, &j.Status, &j.LockKey, &instanceID, &j.InstanceName, &scheduleID, &j.Scheduled, &j.Payload,
		&checkpoint, &j.ResumeAfter, &j.Progress, &message, &leaseOwner, &leaseUntil, &cancelAt,
		&clean, &requestedBy, &j.Attempt, &errorCode, &errMsg, &logVal, &snapshot, &parent, &createdAt,
		&startedAt, &finishedAt,
	); err != nil {
		return Job{}, fmt.Errorf("scan job row: %w", err)
	}
	if clean.Valid {
		j.Clean = &clean.Bool
	}

	var err error
	if j.CreatedAt, err = ParseTime(createdAt); err != nil {
		return Job{}, fmt.Errorf("created_at: %w", err)
	}
	for _, f := range []struct {
		ns  sql.NullString
		dst **string
	}{
		{instanceID, &j.InstanceID},
		{scheduleID, &j.ScheduleID},
		{checkpoint, &j.Checkpoint},
		{message, &j.Message},
		{leaseOwner, &j.LeaseOwner},
		{requestedBy, &j.RequestedBy},
		{errorCode, &j.ErrorCode},
		{errMsg, &j.Error},
		{logVal, &j.Log},
		{snapshot, &j.SnapshotBackupID},
		{parent, &j.ParentID},
	} {
		if f.ns.Valid {
			v := f.ns.String
			*f.dst = &v
		}
	}
	for _, f := range []struct {
		ns  sql.NullString
		dst **time.Time
	}{{leaseUntil, &j.LeaseUntil}, {cancelAt, &j.CancelRequestedAt}, {startedAt, &j.StartedAt}, {finishedAt, &j.FinishedAt}} {
		if f.ns.Valid {
			t, err := ParseTime(f.ns.String)
			if err != nil {
				return Job{}, fmt.Errorf("parse timestamp: %w", err)
			}
			*f.dst = &t
		}
	}
	return j, nil
}

// TxSetJobSnapshot records backupID as the backup job took of the world before changing it, in
// the caller's transaction.
func TxSetJobSnapshot(ctx context.Context, tx *sql.Tx, jobID, backupID string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE job_runs SET snapshot_backup_id = ? WHERE id = ?`, backupID, jobID); err != nil {
		return fmt.Errorf("record the snapshot of job %s: %w", jobID, err)
	}
	return nil
}

// SetJobSnapshot records backupID as the backup job took of the world before changing it.
func (db *DB) SetJobSnapshot(ctx context.Context, jobID, backupID string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE job_runs SET snapshot_backup_id = ? WHERE id = ?`, backupID, jobID); err != nil {
		return fmt.Errorf("record the snapshot of job %s: %w", jobID, err)
	}
	return nil
}

// JobByID reads one job row, for GET /jobs/{id} and for cancellation. A missing job is
// (nil, nil), the same "not found is not a failure" shape as every other lookup.
func (db *DB) JobByID(ctx context.Context, id string) (*Job, error) {
	row := db.Reader.QueryRowContext(ctx, fmt.Sprintf(`SELECT %s FROM job_runs WHERE id = ?`, jobColumns), id)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up job %s: %w", id, err)
	}
	return &j, nil
}

// StaleJobs is 12 §9.1 step 2's input: every job still marked `running` whose lease_owner is not
// this boot's. The owner carries a per-process boot id and there is one daemon per database
// (C7, ADR-031), so any other owner names a process that no longer exists.
//
// Oldest first, so the sweep's log reads in the order the jobs were claimed.
func (db *DB) StaleJobs(ctx context.Context, owner string) ([]Job, error) {
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(`
		SELECT %s FROM job_runs
		WHERE status = 'running' AND (lease_owner IS NULL OR lease_owner <> ?)
		ORDER BY created_at`, jobColumns), owner)
	if err != nil {
		return nil, fmt.Errorf("list stale jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var stale []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan stale job: %w", err)
		}
		stale = append(stale, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list stale jobs: %w", err)
	}
	return stale, nil
}

// LockHolder reports the job holding key, if any.
func (db *DB) LockHolder(ctx context.Context, key string) (jobID string, held bool, err error) {
	err = db.Reader.QueryRowContext(ctx, `SELECT job_id FROM job_locks WHERE lock_key = ?`, key).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read lock %s: %w", key, err)
	}
	return jobID, true, nil
}

// HeldLockKeys is read once per observer pass: an instance whose lock is held has a job making
// an intentional change, and the observer stays silent until it releases (C14, 12 §1). Read from
// job_locks rather than the engine's in-process map, the lock being the durable fact.
func (db *DB) HeldLockKeys(ctx context.Context) (map[string]bool, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT lock_key FROM job_locks`)
	if err != nil {
		return nil, fmt.Errorf("list held locks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	held := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan held lock: %w", err)
		}
		held[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list held locks: %w", err)
	}
	return held, nil
}

// LastJobForInstance reads the most recent job row for an instance, or (nil, nil) if it has
// none. 12 §9.2 needs it to decide whether a `provisioning` row has a checkpoint to resume from,
// and to re-run a `deleting` row with the keep_worlds its payload carried.
func (db *DB) LastJobForInstance(ctx context.Context, instanceID string) (*Job, error) {
	row := db.Reader.QueryRowContext(ctx, fmt.Sprintf(`
		SELECT %s FROM job_runs WHERE instance_id = ? ORDER BY created_at DESC LIMIT 1`,
		jobColumns), instanceID)
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up last job for instance %s: %w", instanceID, err)
	}
	return &j, nil
}

// JobRanAt reports whether a job on the instance was running at the given instant: started at
// or before it, and not finished until at or after it.
func (db *DB) JobRanAt(ctx context.Context, instanceID string, at time.Time) (bool, error) {
	t := FormatTime(at)
	var ran bool
	if err := db.Reader.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM job_runs
			WHERE instance_id = ? AND started_at IS NOT NULL AND started_at <= ?
			AND (finished_at IS NULL OR finished_at >= ?))`,
		instanceID, t, t).Scan(&ran); err != nil {
		return false, fmt.Errorf("look up jobs on instance %s at %s: %w", instanceID, t, err)
	}
	return ran, nil
}

// SweepTerminalJobs prunes terminal jobs in one DELETE: a row goes once it is older than
// retentionDays or falls outside the most recent 500 terminal rows of its instance and kind,
// whichever bites first. Global jobs group by kind alone, so a frequent kind never evicts the
// last run of a rare one.
func (db *DB) SweepTerminalJobs(ctx context.Context, now time.Time, retentionDays int) (int64, error) {
	cutoff := FormatTime(now.AddDate(0, 0, -retentionDays))
	res, err := db.Writer.ExecContext(ctx, `
		DELETE FROM job_runs WHERE id IN (
			SELECT id FROM (
				SELECT id, created_at,
				       ROW_NUMBER() OVER (
					       PARTITION BY COALESCE(instance_id, ''), kind ORDER BY created_at DESC
				       ) AS rn
				FROM job_runs
				WHERE status IN ('succeeded', 'failed', 'cancelled')
			) ranked
			WHERE rn > 500 OR created_at < ?
		)`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("sweep terminal jobs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("sweep terminal jobs: %w", err)
	}
	return n, nil
}

// LatestTerminalJobPerInstanceKind returns the newest terminal job for each instance and kind,
// so a failure a later run of the same kind superseded is already absent. Global jobs group
// under their kind alone; they have no instance page and are otherwise invisible.
func (db *DB) LatestTerminalJobPerInstanceKind(ctx context.Context) ([]Job, error) {
	return db.latestJobs(ctx, `status IN ('succeeded', 'failed', 'cancelled')`,
		`COALESCE(instance_id, ''), kind`, "latest terminal job per instance and kind")
}

// LatestCleanSignalPerInstance returns the newest job per instance that recorded a clean flag.
// Kinds that carry none are excluded rather than ranked: a backup between two stops would
// otherwise shadow the stop whose signal this reads (12 §3.4).
func (db *DB) LatestCleanSignalPerInstance(ctx context.Context) ([]Job, error) {
	return db.latestJobs(ctx, `clean IS NOT NULL AND instance_id IS NOT NULL`,
		`instance_id`, "latest clean signal per instance")
}

// latestJobs is the greatest-n-per-group read the conditions are built from: the newest row of
// each partition over the rows where matches, without its log, ordered by partition. The order
// decides which job an alert names when several failed on one instance.
func (db *DB) latestJobs(ctx context.Context, where, partition, what string) ([]Job, error) {
	// The window ranks ids only, so its sort carries no payloads or logs.
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(`
		SELECT %s FROM job_runs WHERE id IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (
					PARTITION BY %s ORDER BY created_at DESC, id DESC
				) AS rn
				FROM job_runs WHERE %s
			) ranked WHERE rn = 1
		) ORDER BY %s`, jobListColumns, partition, where, partition))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	return collectJobs(rows, what)
}

// RunningJobs returns every job currently claimed, without logs, for the overrun check.
func (db *DB) RunningJobs(ctx context.Context) ([]Job, error) {
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(
		`SELECT %s FROM job_runs WHERE status = 'running' ORDER BY started_at`, jobListColumns))
	if err != nil {
		return nil, fmt.Errorf("read running jobs: %w", err)
	}
	return collectJobs(rows, "running jobs")
}

func collectJobs(rows *sql.Rows, what string) ([]Job, error) {
	defer func() { _ = rows.Close() }()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", what, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	return out, nil
}

// JobFilter narrows an instance's job history. ScheduledOnly keeps the rows a schedule started,
// including those of a schedule since deleted. Since is inclusive and Until exclusive, both on
// when the job finished, or when it was created while it has not; a zero time leaves that side
// open. Kinds keeps the rows of those kinds; none keeps every kind.
type JobFilter struct {
	ScheduledOnly bool
	Kinds         []string
	Since         time.Time
	Until         time.Time
	// Nested leaves out the steps of a job that is listed itself; StepsOfJobs reads them.
	Nested bool
}

// where is the condition f puts on the jobs of an instance in table, a name or alias of job_runs, and its arguments.
func (f *JobFilter) where(table, instanceID string) (cond string, args []any) {
	cond, args = table+".instance_id = ?", []any{instanceID}
	if f.ScheduledOnly {
		cond += " AND " + table + ".scheduled = TRUE"
	}
	if len(f.Kinds) > 0 {
		cond += " AND " + table + ".kind IN (?" + strings.Repeat(", ?", len(f.Kinds)-1) + ")"
		for _, kind := range f.Kinds {
			args = append(args, kind)
		}
	}
	ended := "COALESCE(" + table + ".finished_at, " + table + ".created_at)"
	if !f.Since.IsZero() {
		cond += " AND " + ended + " >= ?"
		args = append(args, FormatTime(f.Since))
	}
	if !f.Until.IsZero() {
		cond += " AND " + ended + " < ?"
		args = append(args, FormatTime(f.Until))
	}
	return cond, args
}

// ListJobsForInstance reads an instance's job history without logs, newest first, one keyset page
// at a time.
// beforeCreatedAt and beforeID are the previous page's last row; empty values start at the newest.
func (db *DB) ListJobsForInstance(
	ctx context.Context, instanceID string, beforeCreatedAt, beforeID string, limit int, filter *JobFilter,
) ([]Job, error) {
	where, args := filter.where("job_runs", instanceID)
	if filter.Nested {
		parent, more := filter.where("parent", instanceID)
		where += " AND NOT EXISTS (SELECT 1 FROM job_runs parent WHERE parent.id = job_runs.parent_job_id AND " + parent + ")"
		args = append(args, more...)
	}
	if beforeCreatedAt != "" {
		where += " AND (created_at < ? OR (created_at = ? AND id < ?))"
		args = append(args, beforeCreatedAt, beforeCreatedAt, beforeID)
	}
	args = append(args, limit)

	return db.listJobs(ctx, instanceID, where+" ORDER BY created_at DESC, id DESC LIMIT ?", args)
}

// StepsOfJobs reads the steps the jobs ids ran on an instance, without logs, oldest first.
func (db *DB) StepsOfJobs(ctx context.Context, instanceID string, ids []string) ([]Job, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{instanceID}
	for _, id := range ids {
		args = append(args, id)
	}
	return db.listJobs(ctx, instanceID, "instance_id = ? AND parent_job_id IN (?"+strings.Repeat(", ?", len(ids)-1)+
		") ORDER BY created_at, id", args)
}

// listJobs reads the jobs of an instance that match where, a condition with its order and limit, without logs.
func (db *DB) listJobs(ctx context.Context, instanceID, where string, args []any) ([]Job, error) {
	rows, err := db.Reader.QueryContext(ctx,
		fmt.Sprintf(`SELECT %s FROM job_runs WHERE %s`, jobListColumns, where), args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs for instance %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("list jobs for instance %s: %w", instanceID, err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list jobs for instance %s: %w", instanceID, err)
	}
	return out, nil
}

// UsernamesByID resolves user ids to usernames in one query, so a page of jobs can name its
// requesters without a lookup per row. An id with no user is absent from the result.
func (db *DB) UsernamesByID(ctx context.Context, ids []string) (map[string]string, error) {
	names := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(
		`SELECT id, username FROM users WHERE id IN (%s)`, strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")),
		args...)
	if err != nil {
		return nil, fmt.Errorf("look up usernames: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("look up usernames: %w", err)
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look up usernames: %w", err)
	}
	return names, nil
}
