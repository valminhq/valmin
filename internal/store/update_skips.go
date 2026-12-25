package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/valminhq/valmin/internal/mods/semver"
)

// UpdateSkips are the game builds and mod versions one server leaves alone: nothing offers or installs them
// unless a person asks for them. The zero value skips nothing.
type UpdateSkips struct {
	builds map[string]bool
	// mods holds the skips of each installed package by its full name.
	mods map[string][]modSkip
	// newest is when the last of the skips was added.
	newest time.Time
}

// modSkip is one skipped version of a package, and when it was skipped.
type modSkip struct {
	version string
	at      time.Time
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

// Mod reports whether version of the package fullName is skipped: it is a skipped version, or an older one.
func (s UpdateSkips) Mod(fullName, version string) bool {
	return s.ModSince(fullName, version, time.Time{})
}

// ModSince is Mod for the skips added at since or later.
func (s UpdateSkips) ModSince(fullName, version string, since time.Time) bool {
	return slices.ContainsFunc(s.mods[fullName], func(skip modSkip) bool {
		return !skip.at.Before(since) && skipCovers(skip.version, version)
	})
}

// AddedAfter reports whether a skip was added after at.
func (s UpdateSkips) AddedAfter(at time.Time) bool { return s.newest.After(at) }

// AnyMod reports whether any mod version is skipped.
func (s UpdateSkips) AnyMod() bool { return len(s.mods) > 0 }

// skipCovers reports whether a skip of the mod version skipped includes version. One that cannot be read is
// included only by a skip of itself.
func skipCovers(skipped, version string) bool {
	s, sOK := semver.ParseVersion(skipped)
	v, vOK := semver.ParseVersion(version)
	if !sOK || !vOK {
		return skipped == version
	}
	return semver.Compare(v, s) <= 0
}

// add records one row of update_skips.
func (s *UpdateSkips) add(fullName, version string, at time.Time) {
	if at.After(s.newest) {
		s.newest = at
	}
	if fullName != "" {
		if s.mods == nil {
			s.mods = map[string][]modSkip{}
		}
		s.mods[fullName] = append(s.mods[fullName], modSkip{version: version, at: at})
		return
	}
	if s.builds == nil {
		s.builds = map[string]bool{}
	}
	s.builds[version] = true
}

// selectUpdateSkips reads the skips that have an effect: the game's, and those of installed mods. A skip of a
// mod that was removed counts again once the mod is back.
const selectUpdateSkips = `
	SELECT s.instance_id, s.full_name, s.version, s.created_at FROM update_skips s
	WHERE (s.full_name = '' OR EXISTS (
		SELECT 1 FROM instance_mods im WHERE im.instance_id = s.instance_id AND im.full_name = s.full_name))`

// UpdateSkips reads what the server instanceID skips.
func (db *DB) UpdateSkips(ctx context.Context, instanceID string) (UpdateSkips, error) {
	rows, err := db.Reader.QueryContext(ctx, selectUpdateSkips+` AND s.instance_id = ?`, instanceID)
	if err != nil {
		return UpdateSkips{}, fmt.Errorf("read what instance %s skips: %w", instanceID, err)
	}
	all, err := scanUpdateSkips(rows)
	return all[instanceID], err
}

// AllUpdateSkips reads what every server skips, by instance id. A server that skips nothing has no entry.
func (db *DB) AllUpdateSkips(ctx context.Context) (map[string]UpdateSkips, error) {
	rows, err := db.Reader.QueryContext(ctx, selectUpdateSkips)
	if err != nil {
		return nil, fmt.Errorf("read what each server skips: %w", err)
	}
	return scanUpdateSkips(rows)
}

// scanUpdateSkips reads the rows of selectUpdateSkips into skips by instance id, and closes them.
func scanUpdateSkips(rows *sql.Rows) (map[string]UpdateSkips, error) {
	defer func() { _ = rows.Close() }()
	out := map[string]UpdateSkips{}
	for rows.Next() {
		var instanceID, fullName, version, created string
		if err := rows.Scan(&instanceID, &fullName, &version, &created); err != nil {
			return nil, fmt.Errorf("scan update skip: %w", err)
		}
		at, err := ParseTime(created)
		if err != nil {
			return nil, fmt.Errorf("a skip of instance %s: %w", instanceID, err)
		}
		s := out[instanceID]
		s.add(fullName, version, at)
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
	return db.endSkips(ctx, "allow every game build", entry,
		`DELETE FROM update_skips WHERE instance_id = ? AND full_name = ''`, instanceID)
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

// SkipModVersion makes the server instanceID leave version of the package fullName and every older one alone.
// A queued update to a version it covers is taken off the queue, and entry is recorded in the audit log with it.
func (db *DB) SkipModVersion(ctx context.Context, instanceID, fullName, version string, entry *AuditEntry) error {
	return db.inTx(ctx, "skip a mod version", func(tx *sql.Tx) error {
		if err := TxSkipModVersion(ctx, tx, instanceID, fullName, version); err != nil {
			return err
		}
		return TxWriteAuditLog(ctx, tx, entry)
	})
}

// TxSkipModVersion is SkipModVersion inside the caller's transaction, without an audit entry.
func TxSkipModVersion(ctx context.Context, tx *sql.Tx, instanceID, fullName, version string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO update_skips (instance_id, full_name, version, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, instanceID, fullName, version, Now()); err != nil {
		return fmt.Errorf("skip %s %s on instance %s: %w", fullName, version, instanceID, err)
	}
	var installed, queued string
	// Only an install names a version, so no other queued change is covered.
	err := tx.QueryRowContext(ctx, `
		SELECT im.version, q.version FROM queued_mod_installs q
		JOIN instance_mods im ON im.instance_id = q.instance_id AND im.full_name = q.full_name
		WHERE q.instance_id = ? AND q.full_name = ?`, instanceID, fullName).Scan(&installed, &queued)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("read the queued install of %s on instance %s: %w", fullName, instanceID, err)
	case !skipCovers(version, queued) || skipCovers(installed, queued):
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM queued_mod_installs WHERE instance_id = ? AND full_name = ?`, instanceID, fullName); err != nil {
		return fmt.Errorf("unqueue the skipped install of %s on instance %s: %w", fullName, instanceID, err)
	}
	return nil
}

// ModMove is a package a finished change installed at Version.
type ModMove struct {
	FullName string
	Version  string
	// LoweredFrom is the newer version a person moved the package away from, or empty.
	LoweredFrom string
}

// TxSettleModSkips brings the skips of the server instanceID in line with moves, inside the transaction that
// finishes the change: a skip of the version a package now has, or of an older one, ends, and the version it was
// lowered from is skipped.
func TxSettleModSkips(ctx context.Context, tx *sql.Tx, instanceID string, moves []ModMove) error {
	for _, m := range moves {
		if err := txEndModSkips(ctx, tx, instanceID, m.FullName, m.Version); err != nil {
			return err
		}
		if m.LoweredFrom == "" {
			continue
		}
		if err := TxSkipModVersion(ctx, tx, instanceID, m.FullName, m.LoweredFrom); err != nil {
			return err
		}
	}
	return nil
}

// txEndModSkips ends the skips of the package fullName that installing version overtakes.
func txEndModSkips(ctx context.Context, tx *sql.Tx, instanceID, fullName, version string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT version FROM update_skips WHERE instance_id = ? AND full_name = ?`, instanceID, fullName)
	if err != nil {
		return fmt.Errorf("read the skips of %s on instance %s: %w", fullName, instanceID, err)
	}
	defer func() { _ = rows.Close() }()
	var ended []string
	for rows.Next() {
		var skipped string
		if err := rows.Scan(&skipped); err != nil {
			return fmt.Errorf("scan a skip of %s on instance %s: %w", fullName, instanceID, err)
		}
		if skipCovers(version, skipped) {
			ended = append(ended, skipped)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read the skips of %s on instance %s: %w", fullName, instanceID, err)
	}
	for _, v := range ended {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM update_skips WHERE instance_id = ? AND full_name = ? AND version = ?`,
			instanceID, fullName, v,
		); err != nil {
			return fmt.Errorf("end the skip of %s %s on instance %s: %w", fullName, v, instanceID, err)
		}
	}
	return nil
}

// AllowModVersions ends every skip of the package fullName on the server instanceID, or of every package when
// fullName is empty. entry is recorded in the audit log when there was one.
func (db *DB) AllowModVersions(ctx context.Context, instanceID, fullName string, entry *AuditEntry) error {
	return db.endSkips(ctx, "allow mod versions", entry, `
		DELETE FROM update_skips WHERE instance_id = ? AND full_name <> '' AND ? IN ('', full_name)`,
		instanceID, fullName)
}

// endSkips deletes skips with query and records entry in the audit log when it deleted any.
func (db *DB) endSkips(ctx context.Context, what string, entry *AuditEntry, query string, args ...any) error {
	return db.inTx(ctx, what, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if n == 0 {
			return nil
		}
		return TxWriteAuditLog(ctx, tx, entry)
	})
}
