package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ModQueueAction is what a queued mod change does to its package.
type ModQueueAction string

// The queued mod changes. The empty action is an install.
const (
	ModQueueInstall   ModQueueAction = "install"
	ModQueueUninstall ModQueueAction = "uninstall"
	ModQueueEnable    ModQueueAction = "enable"
	ModQueueDisable   ModQueueAction = "disable"
)

// QueuedModInstall is a mod change requested while its server ran, waiting for it to stop: an
// install of Version, or the uninstall, enable or disable Action names. RemoveOrphans and
// RemoveConfigs are an uninstall's options. Source and RequestedBy are empty when the request
// named none.
type QueuedModInstall struct {
	InstanceID    string
	FullName      string
	Action        ModQueueAction
	Version       string
	Source        string
	RemoveOrphans bool
	RemoveConfigs bool
	RequestedBy   string
	CreatedAt     time.Time
}

const queueModInstallSQL = `
	INSERT INTO queued_mod_installs (instance_id, full_name, action, version, source,
		remove_orphans, remove_configs, requested_by, created_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)
	ON CONFLICT (instance_id, full_name) DO UPDATE SET
		action = excluded.action, version = excluded.version, source = excluded.source,
		remove_orphans = excluded.remove_orphans, remove_configs = excluded.remove_configs,
		requested_by = excluded.requested_by,
		created_at = CASE WHEN EXISTS (
			SELECT 1 FROM update_skips s
			WHERE s.instance_id = excluded.instance_id AND s.created_at >= queued_mod_installs.created_at
		) THEN excluded.created_at ELSE queued_mod_installs.created_at END`

// queueModUpdateSQL is queueModInstallSQL that leaves a queued uninstall, enable or disable alone.
const queueModUpdateSQL = queueModInstallSQL + `
	WHERE queued_mod_installs.action = 'install'`

// QueueModInstall records q, replacing any change queued for the same package. The replacement
// keeps the package's place in the queue, unless the server skipped an update since: then it goes last, as a
// change asked for in spite of the skip.
func (db *DB) QueueModInstall(ctx context.Context, q *QueuedModInstall) error {
	return queueModInstall(ctx, db.Writer, queueModInstallSQL, q)
}

// QueueModInstalls records every entry of qs, all or none, as installs that replace a queued
// install of the same package. A package with an uninstall, enable or disable queued keeps it.
func (db *DB) QueueModInstalls(ctx context.Context, qs []QueuedModInstall) error {
	return db.inTx(ctx, "queue mod installs", func(tx *sql.Tx) error {
		for i := range qs {
			if err := queueModInstall(ctx, tx, queueModUpdateSQL, &qs[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func queueModInstall(ctx context.Context, ex execer, query string, q *QueuedModInstall) error {
	action := q.Action
	if action == "" {
		action = ModQueueInstall
	}
	if _, err := ex.ExecContext(ctx, query,
		q.InstanceID, q.FullName, action, q.Version, q.Source, q.RemoveOrphans, q.RemoveConfigs,
		q.RequestedBy, Now(),
	); err != nil {
		return fmt.Errorf("queue install of %s on instance %s: %w", q.FullName, q.InstanceID, err)
	}
	return nil
}

// QueuedModInstalls lists an instance's queued changes, oldest first.
func (db *DB) QueuedModInstalls(ctx context.Context, instanceID string) ([]QueuedModInstall, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT instance_id, full_name, action, version, source, remove_orphans, remove_configs,
			COALESCE(requested_by, ''), created_at
		FROM queued_mod_installs WHERE instance_id = ? ORDER BY created_at, full_name`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("list queued installs of instance %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()
	var out []QueuedModInstall
	for rows.Next() {
		var q QueuedModInstall
		var created string
		if err := rows.Scan(&q.InstanceID, &q.FullName, &q.Action, &q.Version, &q.Source,
			&q.RemoveOrphans, &q.RemoveConfigs, &q.RequestedBy, &created); err != nil {
			return nil, fmt.Errorf("scan queued install: %w", err)
		}
		if q.CreatedAt, err = ParseTime(created); err != nil {
			return nil, fmt.Errorf("queued install of %s: %w", q.FullName, err)
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list queued installs of instance %s: %w", instanceID, err)
	}
	return out, nil
}

// UnqueueModInstall removes a package's queued change and reports whether there was one.
func (db *DB) UnqueueModInstall(ctx context.Context, instanceID, fullName string) (bool, error) {
	res, err := db.Writer.ExecContext(ctx,
		`DELETE FROM queued_mod_installs WHERE instance_id = ? AND full_name = ?`, instanceID, fullName)
	if err != nil {
		return false, fmt.Errorf("unqueue install of %s on instance %s: %w", fullName, instanceID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("unqueue install of %s on instance %s: %w", fullName, instanceID, err)
	}
	return n > 0, nil
}

// UnqueueModToggle removes a package's queued enable or disable, leaving any other queued change.
func (db *DB) UnqueueModToggle(ctx context.Context, instanceID, fullName string) error {
	if _, err := db.Writer.ExecContext(ctx, `
		DELETE FROM queued_mod_installs
		WHERE instance_id = ? AND full_name = ? AND action IN ('enable', 'disable')`, instanceID, fullName,
	); err != nil {
		return fmt.Errorf("unqueue toggle of %s on instance %s: %w", fullName, instanceID, err)
	}
	return nil
}

// TxUnqueueInstalls removes the queued install of each named package inside the caller's transaction, leaving any
// other queued change.
func TxUnqueueInstalls(ctx context.Context, tx *sql.Tx, instanceID string, fullNames []string) error {
	for _, name := range fullNames {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM queued_mod_installs
			WHERE instance_id = ? AND full_name = ? AND action = 'install'`, instanceID, name,
		); err != nil {
			return fmt.Errorf("unqueue the install of %s on instance %s: %w", name, instanceID, err)
		}
	}
	return nil
}

// UnqueueModInstalls removes the queued changes of every named package.
func (db *DB) UnqueueModInstalls(ctx context.Context, instanceID string, fullNames []string) error {
	return db.inTx(ctx, "unqueue mod installs", func(tx *sql.Tx) error {
		for _, name := range fullNames {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM queued_mod_installs WHERE instance_id = ? AND full_name = ?`, instanceID, name,
			); err != nil {
				return fmt.Errorf("unqueue install of %s on instance %s: %w", name, instanceID, err)
			}
		}
		return nil
	})
}

// InstancesWithModQueue lists the instances holding a queued change or an owed start.
func (db *DB) InstancesWithModQueue(ctx context.Context) ([]string, error) {
	rows, err := db.Reader.QueryContext(ctx, `
		SELECT instance_id FROM queued_mod_installs
		UNION SELECT instance_id FROM queued_mod_starts`)
	if err != nil {
		return nil, fmt.Errorf("list instances with a mod queue: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan instance with a mod queue: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list instances with a mod queue: %w", err)
	}
	return out, nil
}

// TxQueueModStart records, in the transaction that stops a restarting server, that it is owed
// a start once its queued changes have run.
func TxQueueModStart(ctx context.Context, tx *sql.Tx, instanceID, requestedBy string) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO queued_mod_starts (instance_id, requested_by, created_at) VALUES (?, NULLIF(?, ''), ?)
		ON CONFLICT (instance_id) DO NOTHING`, instanceID, requestedBy, Now()); err != nil {
		return fmt.Errorf("queue start of instance %s: %w", instanceID, err)
	}
	return nil
}

// QueuedModStart reports whether an instance is owed a start, and who asked for it.
func (db *DB) QueuedModStart(ctx context.Context, instanceID string) (owed bool, requestedBy string, err error) {
	err = db.Reader.QueryRowContext(ctx,
		`SELECT COALESCE(requested_by, '') FROM queued_mod_starts WHERE instance_id = ?`, instanceID,
	).Scan(&requestedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("read queued start of instance %s: %w", instanceID, err)
	}
	return true, requestedBy, nil
}

// ClearQueuedModStart drops an instance's owed start.
func (db *DB) ClearQueuedModStart(ctx context.Context, instanceID string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`DELETE FROM queued_mod_starts WHERE instance_id = ?`, instanceID); err != nil {
		return fmt.Errorf("clear queued start of instance %s: %w", instanceID, err)
	}
	return nil
}
