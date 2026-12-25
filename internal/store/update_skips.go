package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
)

// UpdateSkips are the game builds one server leaves alone: nothing offers or installs them unless a person
// asks for them. The zero value skips nothing.
type UpdateSkips struct {
	builds map[string]bool
}

// Build reports whether the game build id is skipped. Only that build is: the numbers of two Steam branches
// say nothing about each other.
func (s UpdateSkips) Build(id string) bool { return s.builds[id] }

// BuildAfter reports whether a build newer than installed is skipped. An installed build that is not known
// counts as older than any.
func (s UpdateSkips) BuildAfter(installed string) bool {
	from, _ := strconv.ParseUint(installed, 10, 64)
	for id := range s.builds {
		if n, err := strconv.ParseUint(id, 10, 64); err == nil && n > from {
			return true
		}
	}
	return false
}

// add records one row of update_skips.
func (s *UpdateSkips) add(version string) {
	if s.builds == nil {
		s.builds = map[string]bool{}
	}
	s.builds[version] = true
}

// UpdateSkips reads what the server instanceID skips.
func (db *DB) UpdateSkips(ctx context.Context, instanceID string) (UpdateSkips, error) {
	rows, err := db.Reader.QueryContext(ctx,
		`SELECT instance_id, version FROM update_skips WHERE instance_id = ?`, instanceID)
	if err != nil {
		return UpdateSkips{}, fmt.Errorf("read what instance %s skips: %w", instanceID, err)
	}
	all, err := scanUpdateSkips(rows)
	return all[instanceID], err
}

// AllUpdateSkips reads what every server skips, by instance id. A server that skips nothing has no entry.
func (db *DB) AllUpdateSkips(ctx context.Context) (map[string]UpdateSkips, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT instance_id, version FROM update_skips`)
	if err != nil {
		return nil, fmt.Errorf("read what each server skips: %w", err)
	}
	return scanUpdateSkips(rows)
}

// scanUpdateSkips reads rows of an instance id and a version into skips by instance id, and closes them.
func scanUpdateSkips(rows *sql.Rows) (map[string]UpdateSkips, error) {
	defer func() { _ = rows.Close() }()
	out := map[string]UpdateSkips{}
	for rows.Next() {
		var instanceID, version string
		if err := rows.Scan(&instanceID, &version); err != nil {
			return nil, fmt.Errorf("scan update skip: %w", err)
		}
		s := out[instanceID]
		s.add(version)
		out[instanceID] = s
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read update skips: %w", err)
	}
	return out, nil
}

// SkipGameBuild makes the server instanceID leave the game build buildID alone, and records entry in the
// audit log with it.
func (db *DB) SkipGameBuild(ctx context.Context, instanceID, buildID string, entry *AuditEntry) error {
	return db.inTx(ctx, "skip a game build", func(tx *sql.Tx) error {
		if err := TxSkipGameBuild(ctx, tx, instanceID, buildID); err != nil {
			return err
		}
		return TxWriteAuditLog(ctx, tx, entry)
	})
}

// TxSkipGameBuild makes the server instanceID leave the game build buildID alone, inside the caller's
// transaction.
func TxSkipGameBuild(ctx context.Context, tx *sql.Tx, instanceID, buildID string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO update_skips (instance_id, full_name, version, created_at) VALUES (?, '', ?, ?)
		ON CONFLICT DO NOTHING`, instanceID, buildID, Now()); err != nil {
		return fmt.Errorf("skip build %s on instance %s: %w", buildID, instanceID, err)
	}
	return nil
}

// AllowGameBuilds ends every game skip of the server instanceID, and records entry in the audit log when there
// was one.
func (db *DB) AllowGameBuilds(ctx context.Context, instanceID string, entry *AuditEntry) error {
	return db.inTx(ctx, "allow every game build", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM update_skips WHERE instance_id = ? AND full_name = ''`, instanceID)
		if err != nil {
			return fmt.Errorf("allow every game build on instance %s: %w", instanceID, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("allow every game build on instance %s: %w", instanceID, err)
		} else if n == 0 {
			return nil
		}
		return TxWriteAuditLog(ctx, tx, entry)
	})
}

// txEndGameSkip ends the skip of the build a server now runs.
func txEndGameSkip(ctx context.Context, tx *sql.Tx, instanceID, buildID string) error {
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM update_skips WHERE instance_id = ? AND full_name = '' AND version = ?`, instanceID, buildID,
	); err != nil {
		return fmt.Errorf("end the skip of build %s on instance %s: %w", buildID, instanceID, err)
	}
	return nil
}

// TxCopyUpdateSkips gives the server toID every skip of fromID, for a clone of it.
func TxCopyUpdateSkips(ctx context.Context, tx *sql.Tx, fromID, toID string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO update_skips (instance_id, full_name, version, created_at)
		SELECT ?, full_name, version, created_at FROM update_skips WHERE instance_id = ?
		ON CONFLICT DO NOTHING`, toID, fromID,
	); err != nil {
		return fmt.Errorf("copy the skips of instance %s to %s: %w", fromID, toID, err)
	}
	return nil
}
