package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ConditionWorldNotLoaded is the kind of the alert about a server that opened a new world instead of its saved one.
const ConditionWorldNotLoaded = "world_not_loaded"

// SetWorldSaved records that instanceID's world is known to have a save since at.
func (db *DB) SetWorldSaved(ctx context.Context, instanceID string, at time.Time) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET world_saved_at = ? WHERE id = ?`, FormatTime(at), instanceID); err != nil {
		return fmt.Errorf("record that the world of instance %s is saved: %w", instanceID, err)
	}
	return nil
}

// ExpectNewWorld records that the next world of instanceID is to be a new one, so opening it is no loss. A power
// cut does not undo the record.
func (db *DB) ExpectNewWorld(ctx context.Context, instanceID string) error {
	return db.InDurableTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE instances SET world_saved_at = NULL WHERE id = ?`, instanceID); err != nil {
			return fmt.Errorf("record that instance %s is to get a new world: %w", instanceID, err)
		}
		return nil
	})
}

// NoteWorldSaved records that instanceID's world has a save since at, unless one is known already.
func (db *DB) NoteWorldSaved(ctx context.Context, instanceID string, at time.Time) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET world_saved_at = ? WHERE id = ? AND world_saved_at IS NULL`,
		FormatTime(at), instanceID); err != nil {
		return fmt.Errorf("record the first save of instance %s: %w", instanceID, err)
	}
	return nil
}

// NoteWorldMissing records that instanceID opened a new world at at, if its own was saved before that, and reports
// whether it did. A loss already recorded stays as it is, so the time is that of the first one.
func (db *DB) NoteWorldMissing(ctx context.Context, instanceID string, at time.Time) (lost bool, err error) {
	when := FormatTime(at)
	res, err := db.Writer.ExecContext(ctx, `UPDATE instances SET world_not_loaded_at = ?
		WHERE id = ? AND world_saved_at < ? AND world_not_loaded_at IS NULL`, when, instanceID, when)
	if err != nil {
		return false, fmt.Errorf("record the missing world of instance %s: %w", instanceID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record the missing world of instance %s: %w", instanceID, err)
	}
	return n > 0, nil
}

// TxSetWorldReplaced records that another world took the place of instanceID's own, last played with played. What
// is recorded of the one before ends with it, as does the alert of its loss: losing the new world too is then an
// alert of its own, even when no scan ran in between.
func TxSetWorldReplaced(ctx context.Context, tx *sql.Tx, instanceID string, played WorldPlayed) error {
	if err := TxSetWorldPlayed(ctx, tx, instanceID, played); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET world_saved_at = NULL, world_not_loaded_at = NULL WHERE id = ?`, instanceID); err != nil {
		return fmt.Errorf("forget the replaced world of instance %s: %w", instanceID, err)
	}
	return txResolveWorldNotLoaded(ctx, tx, instanceID)
}

// KeepNewWorld records that the new world instanceID opened is to stay in place of the one it did not load, which
// ends the alert, and reports whether there was such a loss. The world counts as saved from now on: the line that
// told of the loss means nothing when it is read again, while losing this world too is a loss of its own. After
// ExpectNewWorld yet another new world is still expected, so nothing counts as saved.
func (db *DB) KeepNewWorld(ctx context.Context, instanceID string, audit *AuditEntry) (kept bool, err error) {
	err = db.InTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE instances SET world_not_loaded_at = NULL,
			world_saved_at = CASE WHEN world_saved_at IS NOT NULL THEN ? END
			WHERE id = ? AND world_not_loaded_at IS NOT NULL`, Now(), instanceID)
		if err != nil {
			return fmt.Errorf("keep the new world of instance %s: %w", instanceID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("keep the new world of instance %s: %w", instanceID, err)
		}
		if n == 0 {
			return nil
		}
		kept = true
		if err := txResolveWorldNotLoaded(ctx, tx, instanceID); err != nil {
			return err
		}
		return TxWriteAuditLog(ctx, tx, audit)
	})
	return kept && err == nil, err
}

// txResolveWorldNotLoaded closes the open alert about a world instanceID did not load.
func txResolveWorldNotLoaded(ctx context.Context, tx *sql.Tx, instanceID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE alert_conditions SET resolved_at = ?
		WHERE instance_id = ? AND kind = ? AND resolved_at IS NULL`,
		Now(), instanceID, ConditionWorldNotLoaded); err != nil {
		return fmt.Errorf("resolve the alert about the world of instance %s: %w", instanceID, err)
	}
	return nil
}

// worldFoundSince reports whether o is about a world that was not loaded and whose record has since ended, which a
// scan that read the instances before that cannot know.
func worldFoundSince(ctx context.Context, tx *sql.Tx, o *ObservedCondition) (bool, error) {
	if o.Kind != ConditionWorldNotLoaded || o.InstanceID == nil {
		return false, nil
	}
	var found bool
	if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM instances WHERE id = ? AND world_not_loaded_at IS NOT NULL)`, *o.InstanceID).Scan(&found); err != nil {
		return false, fmt.Errorf("read whether instance %s still misses its world: %w", *o.InstanceID, err)
	}
	return found, nil
}
