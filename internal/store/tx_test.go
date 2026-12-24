package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// TestInDurableTxFlushesOnlyItsOwnCommit asserts a durable transaction commits with the full flush, and that
// the writer is back to its usual one afterwards, also when the transaction is rolled back.
func TestInDurableTxFlushesOnlyItsOwnCommit(t *testing.T) {
	t.Parallel()
	db := open(t)
	const normal, full = 1, 2
	undone := errors.New("undone")
	for _, want := range []error{nil, undone} {
		var during, after int
		err := db.InDurableTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
			if err := tx.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&during); err != nil {
				return err
			}
			return want
		})
		if !errors.Is(err, want) {
			t.Fatalf("InDurableTx = %v, want %v", err, want)
		}
		if err := db.Writer.QueryRowContext(t.Context(), `PRAGMA synchronous`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if during != full || after != normal {
			t.Errorf("synchronous = %d during and %d after, want %d and %d", during, after, full, normal)
		}
	}
}

// TestInDurableTxOutlivesItsCaller asserts a caller that gives up during a durable transaction neither undoes
// it nor leaves the writer flushing every commit.
func TestInDurableTxOutlivesItsCaller(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := db.InDurableTx(ctx, func(context.Context, *sql.Tx) error {
		cancel()
		return nil
	}); err != nil {
		t.Errorf("InDurableTx = %v, want it committed", err)
	}
	var synchronous int
	if err := db.Writer.QueryRowContext(t.Context(), `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if synchronous != 1 {
		t.Errorf("synchronous = %d afterwards, want 1", synchronous)
	}
}

// TestUpdateJobCheckpointDurablyRecordsIt asserts the checkpoint is on the job's row and no other's.
func TestUpdateJobCheckpointDurablyRecordsIt(t *testing.T) {
	t.Parallel()
	db := open(t)
	for _, id := range []string{"moved", "other"} {
		if _, err := db.Writer.ExecContext(t.Context(), `INSERT INTO job_runs (
			id, kind, status, lock_key, instance_name, payload, created_at
		) VALUES (?, 'game_update', 'running', ?, '', '{}', ?)`,
			id, id, Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpdateJobCheckpointDurably(t.Context(), "moved", "swap_started"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"moved": "swap_started", "other": ""} {
		job, err := db.JobByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if job.Checkpoint != nil {
			got = *job.Checkpoint
		}
		if got != want {
			t.Errorf("checkpoint of %s = %q, want %q", id, got, want)
		}
	}
}
