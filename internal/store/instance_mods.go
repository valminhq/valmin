package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/mods/source"
)

// InstanceModVersion reads the currently-installed version of fullName on instanceID, and the
// registry its files came from. ok is false when the package is not installed on this instance.
//
// The registry is read alongside the version because an installed package is never re-sourced:
// its file manifest describes one registry's bytes (B14).
func (db *DB) InstanceModVersion(
	ctx context.Context,
	instanceID, fullName string,
) (version string, src source.Source, ok bool, err error) {
	var name string
	err = db.Reader.QueryRowContext(ctx,
		`SELECT version, source FROM instance_mods WHERE instance_id = ? AND full_name = ?`,
		instanceID, fullName,
	).Scan(&version, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", source.Source{}, false, nil
	}
	if err != nil {
		return "", source.Source{}, false,
			fmt.Errorf("read instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	if src, err = scanSource("instance_mods", name); err != nil {
		return "", source.Source{}, false, err
	}
	return version, src, true, nil
}

// LatestModRelease is when the newest of the catalogue's latest versions of instanceID's enabled, unlocked
// packages was published: the releases an update could bring to it. Versions the server skips and the packages
// heldBack reports are left out. ok is false when none of the others has a known date.
func (db *DB) LatestModRelease(
	ctx context.Context, instanceID string, heldBack func(fullName string) bool,
) (at time.Time, ok bool, err error) {
	skips, err := db.UpdateSkips(ctx, instanceID)
	if err != nil {
		return time.Time{}, false, err
	}
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT v.full_name, v.version, v.published_at
		FROM instance_mods im
		JOIN mod_packages p ON p.full_name = im.full_name AND p.source = im.source
		JOIN mod_versions v ON v.full_name = p.full_name AND v.source = p.source
			AND v.version = p.latest_version
		WHERE im.instance_id = ? AND im.enabled = TRUE AND im.locked = FALSE AND v.published_at IS NOT NULL
		ORDER BY v.published_at DESC`, instanceID)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read the latest mod release of %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var fullName, version, published string
		if err := rows.Scan(&fullName, &version, &published); err != nil {
			return time.Time{}, false, fmt.Errorf("scan a mod release of %s: %w", instanceID, err)
		}
		if skips.Mod(fullName, version) || heldBack(fullName) {
			continue
		}
		if at, err = ParseTime(published); err != nil {
			return time.Time{}, false, err
		}
		return at, true, nil
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("read the latest mod release of %s: %w", instanceID, err)
	}
	return time.Time{}, false, nil
}

// EnabledModVersion reads the version of fullName on instanceID when it is installed and
// enabled; ok is false otherwise. A disabled mod's files are parked outside server/, so the
// game does not load it and nothing that needs the mod running may count it.
func (db *DB) EnabledModVersion(ctx context.Context, instanceID, fullName string) (version string, ok bool, err error) {
	err = db.Reader.QueryRowContext(ctx,
		`SELECT version FROM instance_mods WHERE instance_id = ? AND full_name = ? AND enabled = TRUE`,
		instanceID, fullName,
	).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read enabled instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	return version, true, nil
}

// InstanceMod is one row of instance_mods (04 §2): a package installed on one instance, with
// the file manifest that makes its removal exact (ADR-009). FileManifest is the column's raw
// JSON, `[{path, sha256}]`, stored here and interpreted elsewhere.
type InstanceMod struct {
	InstanceID string
	FullName   string
	// Source is the registry the installed files came from. It is recorded at install and
	// never re-derived: the manifest describes those bytes and no others (B14).
	Source      source.Source
	Version     string
	InstalledAs string
	Side        string
	Enabled     bool
	// Locked holds the package at Version: bulk updates skip it and resolution never moves it.
	Locked       bool
	FileManifest string
	InstalledAt  string
}

// InstalledAs values (04 §2's CHECK constraint).
const (
	InstalledExplicit   = "explicit"
	InstalledDependency = "dependency"
)

// The labels an installed mod can carry, saying whether players need it. A fresh install is
// unknown until an admin labels it: the registry's tags only suggest a label.
const (
	SideUnknown        = "unknown"
	SideServerOnly     = "server_only"
	SideClientOptional = "client_optional"
	SideClientRequired = "client_required"
)

const instanceModColumns = `instance_id, full_name, source, version, installed_as, side, enabled, locked, file_manifest, installed_at`

// InstanceMods lists what is installed on one instance, ordered by full name so a page and a
// diff of it are stable.
func (db *DB) InstanceMods(ctx context.Context, instanceID string) ([]InstanceMod, error) {
	rows, err := db.Reader.QueryContext(ctx,
		`SELECT `+instanceModColumns+` FROM instance_mods WHERE instance_id = ? ORDER BY full_name`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("list instance_mods for %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []InstanceMod
	for rows.Next() {
		var (
			m   InstanceMod
			src string
		)
		if err := rows.Scan(&m.InstanceID, &m.FullName, &src, &m.Version, &m.InstalledAs,
			&m.Side, &m.Enabled, &m.Locked, &m.FileManifest, &m.InstalledAt); err != nil {
			return nil, fmt.Errorf("scan instance_mods for %s: %w", instanceID, err)
		}
		if m.Source, err = scanSource("instance_mods", src); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read instance_mods for %s: %w", instanceID, err)
	}
	return out, nil
}

// CataloguedMod is an installed package beside its catalogue row from the registry its files
// came from (Q39). The link is (full_name, source), the catalogue's own primary key, so one join
// answers what the mods page used to ask once per package: is there a newer version, and has
// the author deprecated it.
type CataloguedMod struct {
	InstanceMod
	// Package is nil when the installed registry's catalogue holds no row for this package:
	// never synced, or pulled upstream. Another registry's row is deliberately not substituted
	// here, since its latest version and deprecation describe different bytes (B14).
	Package *ModPackage
	// UnlistedAt is when a complete listing of the registry last omitted the package, empty
	// while the registry carries it or when Package is nil. Rows are never deleted, so a package
	// the registry has since pulled keeps its row and is told apart only by this stamp.
	UnlistedAt string
}

// InstanceModsCatalogued is InstanceMods joined to the catalogue, in one query.
func (db *DB) InstanceModsCatalogued(ctx context.Context, instanceID string) ([]CataloguedMod, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT m.instance_id, m.full_name, m.source, m.version, m.installed_as, m.side,
			m.enabled, m.locked, m.file_manifest, m.installed_at,
			p.full_name, p.namespace, p.name, p.description, p.latest_version,
			p.downloads, p.rating, p.is_deprecated, p.categories, p.icon_url, p.unlisted_at
		FROM instance_mods m
		LEFT JOIN mod_packages p ON p.full_name = m.full_name AND p.source = m.source
		WHERE m.instance_id = ?
		ORDER BY m.full_name`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("list catalogued instance_mods for %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []CataloguedMod
	for rows.Next() {
		var (
			c   CataloguedMod
			src string
			pkg struct {
				fullName, namespace, name, description, latest, categories, icon sql.NullString
				unlistedAt                                                       sql.NullString
				downloads, rating                                                sql.NullInt64
				deprecated                                                       sql.NullBool
			}
		)
		if err := rows.Scan(&c.InstanceID, &c.FullName, &src, &c.Version, &c.InstalledAs,
			&c.Side, &c.Enabled, &c.Locked, &c.FileManifest, &c.InstalledAt,
			&pkg.fullName, &pkg.namespace, &pkg.name, &pkg.description, &pkg.latest,
			&pkg.downloads, &pkg.rating, &pkg.deprecated, &pkg.categories, &pkg.icon,
			&pkg.unlistedAt); err != nil {
			return nil, fmt.Errorf("scan catalogued instance_mods for %s: %w", instanceID, err)
		}
		if c.Source, err = scanSource("instance_mods", src); err != nil {
			return nil, err
		}
		if pkg.fullName.Valid {
			c.Package = &ModPackage{
				FullName: pkg.fullName.String, Source: c.Source,
				Namespace: pkg.namespace.String, Name: pkg.name.String,
				Description: pkg.description.String, LatestVersion: pkg.latest.String,
				Downloads: pkg.downloads.Int64, Rating: int(pkg.rating.Int64),
				IsDeprecated: pkg.deprecated.Bool, CategoriesJSON: pkg.categories.String,
				IconURL: pkg.icon.String,
			}
			c.UnlistedAt = pkg.unlistedAt.String
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read catalogued instance_mods for %s: %w", instanceID, err)
	}
	return out, nil
}

// TxUpsertInstanceMods writes the manifest rows for an install. It takes a transaction rather
// than opening one, so the rows land in the same flip as the job's manifest_written checkpoint
// (12 §9.4, C1).
func TxUpsertInstanceMods(ctx context.Context, tx *sql.Tx, mods []InstanceMod) error {
	for i := range mods {
		m := &mods[i]
		// A row restored after a rolled-back update keeps its original timestamp: it records
		// the install still on disk, not the attempt that failed.
		now := m.InstalledAt
		if now == "" {
			now = Now()
		}
		if m.Source == (source.Source{}) {
			return fmt.Errorf("write instance_mods %s/%s: no registry named",
				m.InstanceID, m.FullName)
		}
		// source is updated on conflict because a package reinstalled from the other registry
		// is a different set of bytes under the same name. side, enabled and locked are not:
		// they are an admin's tags and survive an upgrade.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO instance_mods (`+instanceModColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (instance_id, full_name) DO UPDATE SET
				source = excluded.source,
				version = excluded.version,
				installed_as = excluded.installed_as,
				file_manifest = excluded.file_manifest,
				installed_at = excluded.installed_at`,
			m.InstanceID, m.FullName, m.Source.String(), m.Version, m.InstalledAs,
			m.Side, m.Enabled, m.Locked, m.FileManifest, now); err != nil {
			return fmt.Errorf("write instance_mods %s/%s: %w", m.InstanceID, m.FullName, err)
		}
	}
	return nil
}

// TxDeleteInstanceMods removes rows by full name, inside the job's own Finish flip alongside
// the terminal status (12 §6).
func TxDeleteInstanceMods(ctx context.Context, tx *sql.Tx, instanceID string, fullNames []string) error {
	for _, name := range fullNames {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM instance_mods WHERE instance_id = ? AND full_name = ?`, instanceID, name); err != nil {
			return fmt.Errorf("delete instance_mods %s/%s: %w", instanceID, name, err)
		}
	}
	return nil
}

// RollbackInstanceMods restores the rows an unfinished install had replaced and deletes the
// ones it had added, in one transaction. It runs after the files are undone from the manifests.
//
// Both halves in one call: an update rewrites a row in place, so undoing it means restoring the
// previous row. Deleting it instead would leave the old version's files on disk with no row
// naming them (B9).
func (db *DB) RollbackInstanceMods(
	ctx context.Context, instanceID string, restore []InstanceMod, remove []string,
) error {
	if len(restore) == 0 && len(remove) == 0 {
		return nil
	}
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin instance_mods rollback: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := TxUpsertInstanceMods(ctx, tx, restore); err != nil {
		return err
	}
	if err := TxDeleteInstanceMods(ctx, tx, instanceID, remove); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit instance_mods rollback: %w", err)
	}
	return nil
}

// SetInstanceModSide writes the admin's own client-requirement label on an installed package
// (04 §3); ok is false when no such mod is installed on this instance.
func (db *DB) SetInstanceModSide(
	ctx context.Context, instanceID, fullName, side string,
) (ok bool, err error) {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE instance_mods SET side = ? WHERE instance_id = ? AND full_name = ?`,
		side, instanceID, fullName)
	if err != nil {
		return false, fmt.Errorf("update instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	return rows > 0, nil
}

// SetInstanceModLocked sets or clears the version lock on an installed package; ok is false
// when no such mod is installed on this instance.
func (db *DB) SetInstanceModLocked(
	ctx context.Context, instanceID, fullName string, locked bool,
) (ok bool, err error) {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE instance_mods SET locked = ? WHERE instance_id = ? AND full_name = ?`,
		locked, instanceID, fullName)
	if err != nil {
		return false, fmt.Errorf("lock instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("lock instance_mods %s/%s: %w", instanceID, fullName, err)
	}
	return rows > 0, nil
}

// TxSetInstanceModEnabled records a disable or enable (Q37): the flag, and the manifest whose
// entries now say which files are parked. One statement in the job's Finish transaction, so
// the row flips exactly when the moved files are committed to (12 §6).
func TxSetInstanceModEnabled(
	ctx context.Context, tx *sql.Tx, instanceID, fullName string, enabled bool, manifest string,
) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE instance_mods SET enabled = ?, file_manifest = ?
		WHERE instance_id = ? AND full_name = ?`, enabled, manifest, instanceID, fullName)
	if err != nil {
		return fmt.Errorf("set enabled on %s/%s: %w", instanceID, fullName, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set enabled on %s/%s: %w", instanceID, fullName, err)
	}
	if n == 0 {
		return fmt.Errorf("set enabled on %s/%s: no such installed mod", instanceID, fullName)
	}
	return nil
}

// RaiseInstanceModSides sets one side tag on several of an instance's mods at once. The
// caller decides which rows are below the tag it is raising them to: ranking the four values
// is a decision (`03 §5.6`) and not something to spell as a CASE expression in SQL.
//
// One statement, so a cascade across a dependency closure either lands or does not (ADR-175).
func (db *DB) RaiseInstanceModSides(
	ctx context.Context, instanceID string, fullNames []string, side string,
) error {
	if len(fullNames) == 0 {
		return nil
	}
	args := make([]any, 0, len(fullNames)+2)
	args = append(args, side, instanceID)
	for _, name := range fullNames {
		args = append(args, name)
	}
	//nolint:gosec // G202: the only thing concatenated is a run of placeholders
	q := `UPDATE instance_mods SET side = ? WHERE instance_id = ? AND full_name IN (?` +
		strings.Repeat(", ?", len(fullNames)-1) + `)`
	if _, err := db.Writer.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("raise the side tag of %d mods on %s: %w", len(fullNames), instanceID, err)
	}
	return nil
}

// SideChange is the label of one installed mod before and after an edit.
type SideChange struct {
	FullName, From, To string
}

// errSideChanged rolls a set of label changes back.
var errSideChanged = errors.New("a mod no longer carries the label a change starts from")

// ChangeInstanceModSides writes several label changes together. ok is false, and nothing is
// written, when a mod is gone or no longer carries the label its change starts from.
func (db *DB) ChangeInstanceModSides(
	ctx context.Context, instanceID string, changes []SideChange,
) (ok bool, err error) {
	err = db.inTx(ctx, "change side tags", func(tx *sql.Tx) error {
		for _, c := range changes {
			res, err := tx.ExecContext(ctx, `
				UPDATE instance_mods SET side = ? WHERE instance_id = ? AND full_name = ? AND side = ?`,
				c.To, instanceID, c.FullName, c.From)
			if err != nil {
				return fmt.Errorf("change the side tag of %s/%s: %w", instanceID, c.FullName, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("change the side tag of %s/%s: %w", instanceID, c.FullName, err)
			}
			if n == 0 {
				return errSideChanged
			}
		}
		return nil
	})
	if errors.Is(err, errSideChanged) {
		return false, nil
	}
	return err == nil, err
}

// TxSetInstanceModSides writes side tags by package name inside the caller's transaction. A
// name with no installed row on this instance is skipped.
func TxSetInstanceModSides(ctx context.Context, tx *sql.Tx, instanceID string, sides map[string]string) error {
	for name, side := range sides {
		if _, err := tx.ExecContext(ctx,
			`UPDATE instance_mods SET side = ? WHERE instance_id = ? AND full_name = ?`,
			side, instanceID, name); err != nil {
			return fmt.Errorf("set the side tag of %s/%s: %w", instanceID, name, err)
		}
	}
	return nil
}

// TxClearModded is TxSetModded's inverse: the framework package is gone, so the instance is a
// vanilla server again. The flag gates E1's startup assertion, which would otherwise warn about
// missing plugin lines on a server that has no plugins.
func TxClearModded(ctx context.Context, tx *sql.Tx, instanceID string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET modded = FALSE, bepinex_version = NULL, updated_at = ? WHERE id = ?`,
		Now(), instanceID); err != nil {
		return fmt.Errorf("clear the modded flag on %s: %w", instanceID, err)
	}
	return nil
}

// SetPendingRestart marks an instance whose config or mod change only takes effect at launch,
// cleared by the next successful start. It is TxSetPendingRestart for a caller with nothing else
// to write, such as a config edit, which changes a file rather than a row.
func (db *DB) SetPendingRestart(ctx context.Context, instanceID string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET pending_restart = TRUE, updated_at = ? WHERE id = ?`,
		Now(), instanceID); err != nil {
		return fmt.Errorf("mark %s as pending a restart: %w", instanceID, err)
	}
	return nil
}

func TxSetPendingRestart(ctx context.Context, tx *sql.Tx, instanceID string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET pending_restart = TRUE, updated_at = ? WHERE id = ?`,
		Now(), instanceID); err != nil {
		return fmt.Errorf("set pending_restart on %s: %w", instanceID, err)
	}
	return nil
}

// WriteInstanceMods records an install's manifest rows and marks the instance as pending a
// restart, in one transaction. The download, extraction and hashing that produced the rows all
// finished before this is called (12 §6).
func (db *DB) WriteInstanceMods(ctx context.Context, instanceID string, mods []InstanceMod) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin instance_mods write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := TxUpsertInstanceMods(ctx, tx, mods); err != nil {
		return err
	}
	if err := TxSetPendingRestart(ctx, tx, instanceID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit instance_mods write: %w", err)
	}
	return nil
}

// TxSetModded records that an instance now runs BepInEx (ADR-019, 04 §2). A flag and a
// version, not a state: 12 §2's state machine is about the container.
func TxSetModded(ctx context.Context, tx *sql.Tx, instanceID, bepinexVersion string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET modded = TRUE, bepinex_version = ?, updated_at = ? WHERE id = ?`,
		bepinexVersion, Now(), instanceID); err != nil {
		return fmt.Errorf("mark %s modded: %w", instanceID, err)
	}
	return nil
}
