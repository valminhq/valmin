package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

// InTx runs fn in one write transaction and commits it unless fn returns an error. fn holds the panel's
// only writer, so it must do nothing slow.
func (db *DB) InTx(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	return runTx(ctx, db.Writer, fn)
}

// InDurableTx is InTx for a transaction that a power cut must not undo: once it returns, that
// transaction and every one committed before it are on the disk. Any other commit survives a panel that is
// killed, but a power cut may undo the latest ones. Once begun, it is not cut short with ctx.
func (db *DB) InDurableTx(ctx context.Context, fn func(context.Context, *sql.Tx) error) error {
	conn, err := db.Writer.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take the writer: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `PRAGMA synchronous = FULL`); err != nil {
		return fmt.Errorf("make the next commit durable: %w", err)
	}
	defer func() {
		// Left at FULL, the writer is slower and nothing else.
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA synchronous = NORMAL`); err != nil {
			slog.WarnContext(ctx, "the database writer still flushes every commit", slog.Any("error", err))
		}
	}()
	// A cancelled transaction rolls back in the background, during which synchronous cannot be set back.
	return runTx(context.WithoutCancel(ctx), conn, fn)
}

// beginner starts transactions: the writer pool, or its one connection.
type beginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// runTx runs fn in one transaction of b and commits it unless fn returns an error.
func runTx(ctx context.Context, b beginner, fn func(context.Context, *sql.Tx) error) error {
	tx, err := b.BeginTx(ctx, nil)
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
