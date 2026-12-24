package store

import (
	"context"
	"database/sql"
	"fmt"
)

// InTx runs fn in one write transaction and commits it unless fn returns an error. fn holds the panel's
// only writer, so it must do nothing slow.
func (db *DB) InTx(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit write: %w", err)
	}
	return nil
}
