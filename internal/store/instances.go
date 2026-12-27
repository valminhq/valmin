package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Instance is the safe-to-serialize shape of an instances row. password is deliberately
// absent: it has its own audited endpoint (11 §9), and a field that is not on the struct
// cannot be marshalled by accident.
type Instance struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	State       string  `json:"state"`
	ContainerID *string `json:"container_id,omitempty"`
	// DataDir is the instance directory as the panel sees it. Never exposed over the API;
	// container bind sources are derived separately from data.host_root.
	DataDir             string  `json:"-"`
	BasePort            int     `json:"base_port"`
	ServerName          string  `json:"server_name"`
	WorldName           string  `json:"world_name"`
	Public              bool    `json:"public"`
	Crossplay           bool    `json:"crossplay"`
	CrossplayInstanceID string  `json:"crossplay_instance_id"`
	Preset              *string `json:"preset,omitempty"`
	Modifiers           *string `json:"modifiers,omitempty"`
	ExtraArgs           *string `json:"extra_args,omitempty"`
	Modded              bool    `json:"modded"`
	BepInExVersion      *string `json:"bepinex_version,omitempty"`
	RestartRequired     bool    `json:"restart_required"`
	// PendingRestart is a config or mod change, or a queued mod install, waiting for the next
	// start. Unlike RestartRequired it raises no alert: it only ever reports an operator's own
	// change.
	PendingRestart bool     `json:"pending_restart"`
	MemLimitMB     int      `json:"mem_limit_mb"`
	CPULimit       *float64 `json:"cpu_limit"`
	GameBuildID    *string  `json:"game_build_id,omitempty"`
	// GameBranch is the Steam branch the next install or game update fetches. Its password,
	// when it has one, is stored apart and never serialized.
	GameBranch string `json:"game_branch"`
	// GameBackups is how many of its own rolling backups the game keeps.
	GameBackups int `json:"game_backups"`
	// BackupKeepCold and BackupKeepHot are the retention counts, applied to quiesced and
	// hot-copy archives independently so a burst of hot copies cannot evict a cold one
	// (02 §4.4 step 7, B12). 0 keeps everything in that class.
	BackupKeepCold int `json:"backup_keep_cold"`
	BackupKeepHot  int `json:"backup_keep_hot"`
	// BackupKeepDaily and BackupKeepWeekly are for how many earlier days and weeks retention also
	// keeps one consistent archive. 0 turns either off.
	BackupKeepDaily  int `json:"backup_keep_daily"`
	BackupKeepWeekly int `json:"backup_keep_weekly"`
	// BackupOnRestart takes a cold archive after the stop of a restart, of an auto-stop and of a
	// scheduled stop. The name is the column's; a stop a person makes by hand never archives.
	BackupOnRestart     bool `json:"backup_on_restart"`
	RemoteBackupEnabled bool `json:"remote_backup_enabled"`
	RemoteKeepCold      int  `json:"remote_keep_cold"`
	RemoteKeepHot       int  `json:"remote_keep_hot"`
	RemoteKeepSnapshots int  `json:"remote_keep_snapshots"`
	// StatusPublished opts this instance into the unauthenticated status route. Default off,
	// and it is the authorization for that route, which has no session to ask Can() about
	// (ADR-156). Distinct from Public, which is the game's own community-list flag.
	StatusPublished bool `json:"status_published"`
	// StatusNotice and StatusConnectInfo are plain text the public status page shows: an
	// announcement, and how to join. Empty when unset.
	StatusNotice      string `json:"status_notice"`
	StatusConnectInfo string `json:"status_connect_info"`
	// StatusShowJoin adds the join address, or the join code with crossplay, to the public
	// status page; StatusShowModpack adds the current profile code.
	StatusShowJoin    bool `json:"status_show_join"`
	StatusShowModpack bool `json:"status_show_modpack"`
	// JoinHost is the host name or IP address players connect to, without a port. Empty when
	// unset.
	JoinHost string `json:"join_host"`
	// AutoStopMinutes stops the running server once it has had no players for this long. 0 is
	// off.
	AutoStopMinutes int `json:"auto_stop_minutes"`
	// Watchdog is what the panel does about a running server whose log has gone quiet: "off",
	// "alert" or "restart". The values are instance.Watchdog's.
	Watchdog string `json:"watchdog"`
	// SetupBeforeUpdate is what a mod update saves of the setup before it changes anything:
	// "full", "light" or "off". The values are control.SetupBeforeUpdate's.
	SetupBeforeUpdate string `json:"setup_before_update"`
	// SetupVersionsKept is how many automatic setups the server keeps.
	SetupVersionsKept int `json:"setup_versions_kept"`
	// SetupWorldsKept is how many of those, newest first, keep their link to a world backup.
	SetupWorldsKept int `json:"setup_worlds_kept"`
	// GameBuildsKept is how many of the game builds the server ran before this one the panel keeps,
	// each with the setups saved on it last.
	GameBuildsKept int `json:"game_builds_kept"`
	// TestOf is the server this instance is an update-test copy of, nil for an ordinary server.
	TestOf *string `json:"test_of,omitempty"`
	// TestPassed is whether the test that made this update-test copy ran to the end.
	TestPassed bool `json:"-"`
	// TestScheduled is whether a schedule made this update-test copy, so a later scheduled run
	// may replace it.
	TestScheduled bool `json:"-"`
	// TestFailed is whether the scheduled test that made this update-test copy failed: the copy
	// did not boot, or its mods did not load.
	TestFailed bool `json:"-"`
	// TestDoubt is why the test that made this update-test copy, though it ran to the end, does
	// not prove the update works, "" when nothing speaks against it.
	TestDoubt string `json:"-"`
	// ContainerStartedAt is when the observer last saw this instance's container start, nil
	// before its first look.
	ContainerStartedAt *time.Time `json:"-"`
	// UnfinishedRollback is the job that recorded a restored version whose files may still have to be put
	// in place, empty when there is none.
	UnfinishedRollback string `json:"-"`
	// WorldNotLoadedAt is when the server opened a new world although it had a saved one, nil when it did not or
	// that is dealt with.
	WorldNotLoadedAt *time.Time `json:"world_not_loaded_at"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

const instanceColumns = `id, name, state, container_id, data_dir, base_port, server_name, world_name,
	public, crossplay, crossplay_instance_id, preset, modifiers, extra_args, modded, bepinex_version,
	restart_required,
	(pending_restart OR EXISTS (SELECT 1 FROM queued_mod_installs q WHERE q.instance_id = instances.id)),
	mem_limit_mb, cpu_limit, game_build_id, game_branch, game_backups,
	backup_keep_cold, backup_keep_hot, backup_keep_daily, backup_keep_weekly, backup_on_restart, remote_backup_enabled,
 remote_keep_cold, remote_keep_hot, remote_keep_snapshots, status_published,
	status_notice, status_connect_info, status_show_join, status_show_modpack, join_host, auto_stop_minutes, watchdog, setup_before_update,
	setup_versions_kept, setup_worlds_kept, game_builds_kept, test_of,
	(test_passed_at IS NOT NULL), test_scheduled, test_failed, COALESCE(test_doubt, ''),
	container_started_at, COALESCE(unfinished_rollback, ''), world_not_loaded_at, created_at, updated_at`

func scanInstance(s scanner) (Instance, error) {
	var inst Instance
	var containerID, preset, modifiers, extraArgs, gameBuildID, bepinexVersion, containerStartedAt, testOf sql.NullString
	var worldNotLoadedAt sql.NullString
	var cpuLimit sql.NullFloat64
	var createdAt, updatedAt string

	if err := s.Scan(
		&inst.ID,
		&inst.Name,
		&inst.State,
		&containerID,
		&inst.DataDir,
		&inst.BasePort,
		&inst.ServerName,
		&inst.WorldName,
		&inst.Public,
		&inst.Crossplay,
		&inst.CrossplayInstanceID,
		&preset,
		&modifiers,
		&extraArgs,
		&inst.Modded,
		&bepinexVersion,
		&inst.RestartRequired,
		&inst.PendingRestart,
		&inst.MemLimitMB,
		&cpuLimit,
		&gameBuildID,
		&inst.GameBranch,
		&inst.GameBackups,
		&inst.BackupKeepCold,
		&inst.BackupKeepHot,
		&inst.BackupKeepDaily,
		&inst.BackupKeepWeekly,
		&inst.BackupOnRestart,
		&inst.RemoteBackupEnabled, &inst.RemoteKeepCold, &inst.RemoteKeepHot, &inst.RemoteKeepSnapshots,
		&inst.StatusPublished,
		&inst.StatusNotice,
		&inst.StatusConnectInfo,
		&inst.StatusShowJoin,
		&inst.StatusShowModpack,
		&inst.JoinHost,
		&inst.AutoStopMinutes,
		&inst.Watchdog,
		&inst.SetupBeforeUpdate,
		&inst.SetupVersionsKept,
		&inst.SetupWorldsKept,
		&inst.GameBuildsKept,
		&testOf,
		&inst.TestPassed,
		&inst.TestScheduled,
		&inst.TestFailed,
		&inst.TestDoubt,
		&containerStartedAt,
		&inst.UnfinishedRollback,
		&worldNotLoadedAt,
		&createdAt,
		&updatedAt,
	); err != nil {
		return Instance{}, fmt.Errorf("scan instance row: %w", err)
	}

	var err error
	if inst.CreatedAt, err = ParseTime(createdAt); err != nil {
		return Instance{}, fmt.Errorf("created_at: %w", err)
	}
	if inst.UpdatedAt, err = ParseTime(updatedAt); err != nil {
		return Instance{}, fmt.Errorf("updated_at: %w", err)
	}
	if containerID.Valid {
		inst.ContainerID = &containerID.String
	}
	if inst.ContainerStartedAt, err = parseNullTime(containerStartedAt); err != nil {
		return Instance{}, fmt.Errorf("container_started_at: %w", err)
	}
	if inst.WorldNotLoadedAt, err = parseNullTime(worldNotLoadedAt); err != nil {
		return Instance{}, fmt.Errorf("world_not_loaded_at: %w", err)
	}
	if preset.Valid {
		inst.Preset = &preset.String
	}
	if modifiers.Valid {
		inst.Modifiers = &modifiers.String
	}
	if extraArgs.Valid {
		inst.ExtraArgs = &extraArgs.String
	}
	if bepinexVersion.Valid {
		inst.BepInExVersion = &bepinexVersion.String
	}
	if gameBuildID.Valid {
		inst.GameBuildID = &gameBuildID.String
	}
	if cpuLimit.Valid {
		inst.CPULimit = &cpuLimit.Float64
	}
	if testOf.Valid {
		inst.TestOf = &testOf.String
	}
	return inst, nil
}

// InstanceByID reads one instance, or (nil, nil) when it does not exist, which a caller
// pairing this with an authorization decision answers as 404 (D2, ADR-038).
func (db *DB) InstanceByID(ctx context.Context, id string) (*Instance, error) {
	row := db.Reader.QueryRowContext(ctx,
		fmt.Sprintf(`SELECT %s FROM instances WHERE id = ?`, instanceColumns), id)
	inst, err := scanInstance(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up instance %s: %w", id, err)
	}
	return &inst, nil
}

// InstanceTestCopy returns the update-test copy made from sourceID, or nil when it has none.
func (db *DB) InstanceTestCopy(ctx context.Context, sourceID string) (*Instance, error) {
	row := db.Reader.QueryRowContext(ctx,
		fmt.Sprintf(`SELECT %s FROM instances WHERE test_of = ? LIMIT 1`, instanceColumns), sourceID)
	inst, err := scanInstance(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up the update test copy of instance %s: %w", sourceID, err)
	}
	return &inst, nil
}

// InstanceByContainerID returns one row that already claims containerID, or nil when the
// container is unclaimed. Container IDs are not installation identity and are therefore not
// a schema key, but adoption must still refuse to publish a second reference to one.
func (db *DB) InstanceByContainerID(ctx context.Context, containerID string) (*Instance, error) {
	row := db.Reader.QueryRowContext(ctx,
		fmt.Sprintf(`SELECT %s FROM instances WHERE container_id = ? LIMIT 1`, instanceColumns),
		containerID)
	inst, err := scanInstance(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up container %s owner: %w", containerID, err)
	}
	return &inst, nil
}

// ListInstances returns every row named in ids, newest first. ids == nil lists every
// instance — the admin path; a member's ids come from authz.VisibleInstances first, so an
// empty (non-nil) slice correctly returns no rows rather than every one.
//
// Filtered in Go rather than by a dynamic `WHERE id IN (...)`, so every instances query is
// built from a fixed string. At this scale one static query plus an in-memory filter is
// enough.
func (db *DB) ListInstances(ctx context.Context, ids []string) ([]Instance, error) {
	if ids != nil && len(ids) == 0 {
		return []Instance{}, nil
	}

	rows, err := db.Reader.QueryContext(ctx,
		fmt.Sprintf(`SELECT %s FROM instances ORDER BY name`, instanceColumns))
	if err != nil {
		return nil, fmt.Errorf("list instances: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var want map[string]bool
	if ids != nil {
		want = make(map[string]bool, len(ids))
		for _, id := range ids {
			want[id] = true
		}
	}

	instances := []Instance{}
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, fmt.Errorf("scan instance: %w", err)
		}
		if want == nil || want[inst.ID] {
			instances = append(instances, inst)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list instances: %w", err)
	}
	return instances, nil
}

// InstancePassword reads the encrypted envelope for GET /instances/{id}/password (11 §9). Its
// own query, never folded into instanceColumns, so the ciphertext is never in memory alongside
// a struct anything else marshals.
func (db *DB) InstancePassword(ctx context.Context, id string) (string, error) {
	var password string
	err := db.Reader.QueryRowContext(ctx, `SELECT password FROM instances WHERE id = ?`, id).Scan(&password)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read password for instance %s: %w", id, err)
	}
	return password, nil
}

// ResetInstancePassword stores a new encrypted password and sets restart_required, so the next
// start recreates the container with it.
func (db *DB) ResetInstancePassword(ctx context.Context, id, password string) error {
	res, err := db.Writer.ExecContext(ctx, `
		UPDATE instances SET password = ?, restart_required = TRUE, updated_at = ? WHERE id = ?`,
		password, Now(), id)
	if err != nil {
		return fmt.Errorf("reset password for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("reset password for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// TxInstancePassword reads an encrypted password inside a caller's transaction. Clone uses it
// while both instance locks are held so the destination secret and copied launch row describe
// the same source snapshot.
func TxInstancePassword(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var password string
	if err := tx.QueryRowContext(ctx, `SELECT password FROM instances WHERE id = ?`, id).
		Scan(&password); err != nil {
		return "", fmt.Errorf("read password for instance %s: %w", id, err)
	}
	return password, nil
}

// TxInstanceBranchPassword reads the encrypted branch password inside tx, or "" for none.
func TxInstanceBranchPassword(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var password sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT game_branch_password FROM instances WHERE id = ?`, id).
		Scan(&password); err != nil {
		return "", fmt.Errorf("read branch password for instance %s: %w", id, err)
	}
	return password.String, nil
}

// UsedBasePorts backs instance.Allocator's DB-side check (03 §2).
func (db *DB) UsedBasePorts(ctx context.Context) (map[int]bool, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT base_port FROM instances`)
	if err != nil {
		return nil, fmt.Errorf("list used base ports: %w", err)
	}
	defer func() { _ = rows.Close() }()

	used := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("scan base port: %w", err)
		}
		used[p] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list used base ports: %w", err)
	}
	return used, nil
}

// Outcomes an audit entry can record. A job-backed entry starts as AuditRequested and reads its
// final outcome from the job row.
const (
	AuditRequested = "requested"
	AuditSucceeded = "succeeded"
	AuditFailed    = "failed"
)

// AuditEntry is one row of the permanent record of who did what. It never cascades: deleting an
// instance does not erase the trail of what was done to it. ActorName and InstanceName override
// the names the writer would otherwise look up, for callers that write after the row is gone.
type AuditEntry struct {
	ID           string
	UserID       string
	InstanceID   string
	Action       AuditAction
	Detail       string
	IP           string
	ActorName    string
	InstanceName string
	JobID        string
	Outcome      string
}

// AuditDetail encodes an entry's structured detail as JSON. Details are plain maps and structs,
// which always encode; an empty detail is preferable to losing the entry if one does not.
func AuditDetail(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// WriteAuditLog records one entry.
func (db *DB) WriteAuditLog(ctx context.Context, e *AuditEntry) error {
	return writeAuditLog(ctx, db.Writer, e, time.Now().UTC())
}

// SetAuditOutcome records how a direct action ended, for an entry written before it ran.
func (db *DB) SetAuditOutcome(ctx context.Context, id, outcome string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE audit_log SET outcome = ? WHERE id = ?`, outcome, id); err != nil {
		return fmt.Errorf("set audit outcome %s: %w", id, err)
	}
	return nil
}

// writeAuditLog inserts e, refusing an entry that names no action.
func writeAuditLog(ctx context.Context, execer execer, e *AuditEntry, now time.Time) error {
	if e.Action == (AuditAction{}) {
		return errors.New("write audit log entry: no action")
	}
	id := e.ID
	if id == "" {
		id = NewID()
	}
	outcome := e.Outcome
	if outcome == "" {
		outcome = AuditSucceeded
		if e.JobID != "" {
			outcome = AuditRequested
		}
	}
	if _, err := execer.ExecContext(ctx, `
		INSERT INTO audit_log (
			id, user_id, instance_id, action, detail, ip, created_at,
			actor_name, instance_name, job_id, outcome
		) VALUES (
			?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, NULLIF(?, ''), ?,
			COALESCE(NULLIF(?, ''), (SELECT username FROM users WHERE id = ?)),
			COALESCE(NULLIF(?, ''), (SELECT name FROM instances WHERE id = ?)),
			NULLIF(?, ''), ?)`,
		id, e.UserID, e.InstanceID, e.Action.String(), e.Detail, e.IP, FormatTime(now),
		e.ActorName, e.UserID, e.InstanceName, e.InstanceID, e.JobID, outcome); err != nil {
		return fmt.Errorf("write audit log entry %s: %w", e.Action, err)
	}
	return nil
}

// TxWriteAuditLog records an audit entry in a caller's transaction. Job claims use it so the
// durable audit row cannot exist without the job and locks, or vice versa.
func TxWriteAuditLog(ctx context.Context, tx *sql.Tx, e *AuditEntry) error {
	return writeAuditLog(ctx, tx, e, time.Now().UTC())
}

// ErrInstanceNotFound reports that an id names no row.
var ErrInstanceNotFound = errors.New("instance not found")

// InstanceLaunch is the field set PATCH /instances/{id} accepts. instance.limits and
// instance.extra_args stay admin-only because they shape the container; the rest is the
// grantable instance.settings (09 §3.2, D15).
//
// crossplay_instance_id is deliberately absent: it is fixed at provision and immutable for the
// instance's life, so toggling crossplay changes the flag and never the id (A5, ADR-027).
type InstanceLaunch struct {
	ServerName string
	// Password is already the encrypted envelope — this package never sees plaintext (10 §3).
	Password   string
	Public     bool
	Crossplay  bool
	Preset     *string
	Modifiers  *string
	MemLimitMB int
	CPULimit   *float64
	ExtraArgs  *string
	// GameBackups is ignored by a setup restore, which keeps the instance's current count.
	GameBackups int
}

// UpdateInstanceLaunch applies patch and sets restart_required, since these properties take
// effect at launch (12 §2.5). One statement, so a patch cannot land half-applied.
func (db *DB) UpdateInstanceLaunch(ctx context.Context, id string, patch *InstanceLaunch) error {
	return updateInstanceLaunch(ctx, db.Writer, id, patch)
}

func updateInstanceLaunch(ctx context.Context, ex execer, id string, patch *InstanceLaunch) error {
	res, err := ex.ExecContext(ctx, `
		UPDATE instances SET server_name = ?, password = ?, public = ?, crossplay = ?,
			preset = ?, modifiers = ?, mem_limit_mb = ?, cpu_limit = ?, extra_args = ?,
			game_backups = ?, restart_required = TRUE, updated_at = ?
		WHERE id = ?`,
		patch.ServerName, patch.Password, patch.Public, patch.Crossplay,
		patch.Preset, patch.Modifiers, patch.MemLimitMB, patch.CPULimit, patch.ExtraArgs,
		patch.GameBackups, Now(), id)
	if err != nil {
		return fmt.Errorf("update launch settings for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update launch settings for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// BackupPolicy is one instance's retention, in archives kept per class, plus whether a
// restart takes a cold archive on its way through `stopped` (02 §4.4 step 7).
type BackupPolicy struct {
	KeepCold  int
	KeepHot   int
	OnRestart bool
}

// UpdateInstanceBackupPolicy applies policy. Deliberately not part of UpdateInstanceLaunch:
// these take effect immediately and shape no container, so they must not set
// restart_required.
func (db *DB) UpdateInstanceBackupPolicy(ctx context.Context, id string, policy BackupPolicy) error {
	return updateInstanceBackupPolicy(ctx, db.Writer, id, policy)
}

func updateInstanceBackupPolicy(ctx context.Context, ex execer, id string, policy BackupPolicy) error {
	res, err := ex.ExecContext(ctx, `
		UPDATE instances SET backup_keep_cold = ?, backup_keep_hot = ?, backup_on_restart = ?,
			updated_at = ?
		WHERE id = ?`,
		policy.KeepCold, policy.KeepHot, policy.OnRestart, Now(), id)
	if err != nil {
		return fmt.Errorf("update backup policy for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update backup policy for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// BackupTiers is for how many earlier days and weeks retention also keeps one consistent archive.
// It is apart from BackupPolicy, which saved setups and share codes carry.
type BackupTiers struct {
	Daily, Weekly int
}

func updateInstanceBackupTiers(ctx context.Context, ex execer, id string, tiers BackupTiers) error {
	if _, err := ex.ExecContext(ctx, `
		UPDATE instances SET backup_keep_daily = ?, backup_keep_weekly = ?, updated_at = ? WHERE id = ?`,
		tiers.Daily, tiers.Weekly, Now(), id); err != nil {
		return fmt.Errorf("update backup tiers for instance %s: %w", id, err)
	}
	return nil
}

// UpdateInstanceAutoStop sets how many idle minutes stop the server; 0 turns auto-stop off.
// It shapes no container, so it leaves restart_required alone.
func (db *DB) UpdateInstanceAutoStop(ctx context.Context, id string, minutes int) error {
	return updateInstanceAutoStop(ctx, db.Writer, id, minutes)
}

// UpdateInstanceWatchdog sets what the panel does about a running server whose log has gone
// quiet. It shapes no container, so it leaves restart_required alone.
func (db *DB) UpdateInstanceWatchdog(ctx context.Context, id, mode string) error {
	return updateInstanceWatchdog(ctx, db.Writer, id, mode)
}

func updateInstanceSetupBeforeUpdate(ctx context.Context, ex execer, id, mode string) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET setup_before_update = ?, updated_at = ? WHERE id = ?`, mode, Now(), id)
	if err != nil {
		return fmt.Errorf("update setup before update for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update setup before update for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// SetupRetention is how many automatic setups a server keeps, how many of those, newest first,
// keep their link to a world backup, and how many older game builds are kept with their setups on
// top of both.
type SetupRetention struct {
	Versions int
	Worlds   int
	Builds   int
}

// updateInstanceSetupRetention stores r and applies it to the setups the server already has.
func updateInstanceSetupRetention(ctx context.Context, ex execer, id string, r SetupRetention) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET setup_versions_kept = ?, setup_worlds_kept = ?, game_builds_kept = ?, updated_at = ?
		WHERE id = ?`,
		r.Versions, r.Worlds, r.Builds, Now(), id)
	if err != nil {
		return fmt.Errorf("update setup retention for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update setup retention for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return TxPruneAutomaticSetups(ctx, ex, id, "")
}

func updateInstanceWatchdog(ctx context.Context, ex execer, id, mode string) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET watchdog = ?, updated_at = ? WHERE id = ?`, mode, Now(), id)
	if err != nil {
		return fmt.Errorf("update watchdog for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update watchdog for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func updateInstanceAutoStop(ctx context.Context, ex execer, id string, minutes int) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET auto_stop_minutes = ?, updated_at = ? WHERE id = ?`, minutes, Now(), id)
	if err != nil {
		return fmt.Errorf("update auto-stop for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update auto-stop for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// InstanceBranchPassword reads the encrypted password of the instance's branch, or "" when the
// branch has none.
func (db *DB) InstanceBranchPassword(ctx context.Context, id string) (string, error) {
	var password sql.NullString
	err := db.Reader.QueryRowContext(ctx,
		`SELECT game_branch_password FROM instances WHERE id = ?`, id).Scan(&password)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInstanceNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read branch password for instance %s: %w", id, err)
	}
	return password.String, nil
}

// UpdateInstanceBranch sets the branch the next install or game update fetches, with its
// encrypted password, or "" for none. The running server is untouched, so restart_required is
// left alone.
func (db *DB) UpdateInstanceBranch(ctx context.Context, id, branch, password string) error {
	return updateInstanceBranch(ctx, db.Writer, id, branch, password)
}

// TxUpdateInstanceBranch is UpdateInstanceBranch inside a caller's transaction.
func TxUpdateInstanceBranch(ctx context.Context, tx *sql.Tx, id, branch, password string) error {
	return updateInstanceBranch(ctx, tx, id, branch, password)
}

func updateInstanceBranch(ctx context.Context, ex execer, id, branch, password string) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET game_branch = ?, game_branch_password = ?, updated_at = ? WHERE id = ?`,
		branch, nullIfEmpty(password), Now(), id)
	if err != nil {
		return fmt.Errorf("update branch for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update branch for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// NewInstance is what CreateInstance needs to insert a fresh row in `created` (12 §2.1).
// Password is already the encrypted envelope — this package never sees plaintext (10 §3).
type NewInstance struct {
	ID                  string
	Name                string
	DataDir             string
	BasePort            int
	ServerName          string
	WorldName           string
	Password            string
	Public              bool
	Crossplay           bool
	CrossplayInstanceID string
	Preset              string
	Modifiers           string // JSON object (04 §2), or ""
	ExtraArgs           string // argv tail, or ""
	MemLimitMB          int
	CPULimit            *float64
	// GameBranch is the Steam branch to install, "" meaning public. GameBranchPassword is its
	// encrypted password, or "".
	GameBranch         string
	GameBranchPassword string
	// BackupKeepCold, BackupKeepHot and BackupOnRestart are the backup policy; nil keeps the
	// column's default.
	BackupKeepCold  *int
	BackupKeepHot   *int
	BackupOnRestart *bool
	// Watchdog is what the panel does when the server stops responding, "" keeping the column's
	// default. A clone copies its source's instead.
	Watchdog string
	// UpdateTest makes a clone an update-test copy of its source: not public, not crossplay,
	// running on CPULimit, stopping itself after ten idle minutes, and allowed to be made from
	// a running source.
	UpdateTest bool
	// TestScheduled records that a schedule made the update-test copy.
	TestScheduled bool
}

// ErrInstanceNameTaken and ErrBasePortTaken report which of instances' two user-visible UNIQUE
// columns collided: a name the caller chose, or a base port the panel allocated and lost a race
// on.
var (
	ErrInstanceNameTaken  = errors.New("instance name already taken")
	ErrBasePortTaken      = errors.New("base port already reserved")
	ErrInstanceIDTaken    = errors.New("instance identity already claimed")
	ErrInstanceNotStopped = errors.New("instance is not stopped")
)

// AdoptedInstance is the verified row reconstructed from an existing managed container.
// Password is already encrypted for ID; the store never receives the plaintext.
type AdoptedInstance struct {
	ID                  string
	Name                string
	State               string
	ContainerID         string
	DataDir             string
	BasePort            int
	ServerName          string
	WorldName           string
	Password            string
	Public              bool
	Crossplay           bool
	CrossplayInstanceID string
	Preset              *string
	Modifiers           *string
	ExtraArgs           *string
	Modded              bool
	MemLimitMB          int
	CPULimit            *float64
	GameBuildID         string
	GameBranch          string
}

// TxAdoptInstance publishes a verified orphan as one stable instance row. The caller holds
// its instance lock and has already completed every Docker and filesystem check.
func TxAdoptInstance(ctx context.Context, tx *sql.Tx, n *AdoptedInstance) error {
	now := Now()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO instances (
			id, name, state, container_id, data_dir, base_port, server_name, world_name, password,
			public, crossplay, crossplay_instance_id, preset, modifiers, extra_args, modded,
			restart_required, mem_limit_mb, cpu_limit, game_build_id, game_branch, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.Name, n.State, n.ContainerID, n.DataDir, n.BasePort, n.ServerName, n.WorldName,
		n.Password, n.Public, n.Crossplay, n.CrossplayInstanceID, n.Preset, n.Modifiers,
		n.ExtraArgs, n.Modded, n.MemLimitMB, n.CPULimit, n.GameBuildID, branchOrPublic(n.GameBranch),
		now, now)
	if err == nil {
		return nil
	}
	if !isUniqueViolation(err) {
		return fmt.Errorf("adopt instance %s: %w", n.ID, err)
	}

	checks := []struct {
		query string
		args  []any
		err   error
	}{
		{
			`SELECT EXISTS(SELECT 1 FROM instances WHERE id = ? OR crossplay_instance_id = ?)`,
			[]any{n.ID, n.CrossplayInstanceID},
			ErrInstanceIDTaken,
		},
		{`SELECT EXISTS(SELECT 1 FROM instances WHERE name = ?)`, []any{n.Name}, ErrInstanceNameTaken},
		{`SELECT EXISTS(SELECT 1 FROM instances WHERE base_port = ?)`, []any{n.BasePort}, ErrBasePortTaken},
	}
	for _, check := range checks {
		var exists bool
		if scanErr := tx.QueryRowContext(ctx, check.query, check.args...).Scan(&exists); scanErr != nil {
			return fmt.Errorf("adopt instance %s: classify conflict: %w", n.ID, scanErr)
		}
		if exists {
			return check.err
		}
	}
	return ErrInstanceIDTaken
}

// SetInstanceStatusPublished flips the public status opt-in. Its own statement for the same
// reason the backup policy has one: it shapes no container, so it must not set
// restart_required.
func (db *DB) SetInstanceStatusPublished(ctx context.Context, id string, published bool) error {
	return setInstanceStatusPublished(ctx, db.Writer, id, published)
}

func setInstanceStatusPublished(ctx context.Context, ex execer, id string, published bool) error {
	res, err := ex.ExecContext(ctx, `
		UPDATE instances SET status_published = ?, updated_at = ? WHERE id = ?`,
		published, Now(), id)
	if err != nil {
		return fmt.Errorf("update status publication for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update status publication for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// InstanceNameInUse reports whether an instance other than id is named name.
func (db *DB) InstanceNameInUse(ctx context.Context, name, id string) (bool, error) {
	var used bool
	if err := db.Reader.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM instances WHERE name = ? AND id != ?)`, name, id,
	).Scan(&used); err != nil {
		return false, fmt.Errorf("check instance name %s: %w", name, err)
	}
	return used, nil
}

// RenameInstance sets the panel name of instance id. It reports ErrInstanceNameTaken when another
// instance is already named name.
func (db *DB) RenameInstance(ctx context.Context, id, name string) error {
	return renameInstance(ctx, db.Writer, id, name)
}

func renameInstance(ctx context.Context, ex execer, id, name string) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET name = ?, updated_at = ? WHERE id = ?`, name, Now(), id)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrInstanceNameTaken
		}
		return fmt.Errorf("rename instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rename instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// SetInstanceStatusText stores the public status page's notice and connection guidance. Like
// the opt-in, it shapes no container, so it must not set restart_required.
func (db *DB) SetInstanceStatusText(ctx context.Context, id, notice, connectInfo string) error {
	return setInstanceStatusText(ctx, db.Writer, id, notice, connectInfo)
}

func setInstanceStatusText(ctx context.Context, ex execer, id, notice, connectInfo string) error {
	res, err := ex.ExecContext(ctx, `
		UPDATE instances SET status_notice = ?, status_connect_info = ?, updated_at = ? WHERE id = ?`,
		notice, connectInfo, Now(), id)
	if err != nil {
		return fmt.Errorf("update status page text for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update status page text for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// updateInstanceJoinHost sets the address players connect to. It shapes no container, so it
// leaves restart_required alone.
func updateInstanceJoinHost(ctx context.Context, ex execer, id, host string) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE instances SET join_host = ?, updated_at = ? WHERE id = ?`, host, Now(), id)
	if err != nil {
		return fmt.Errorf("update join host for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update join host for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// StatusShow is what the public status page adds beyond its text: how to join, and the current
// profile code.
type StatusShow struct {
	Join    bool
	Modpack bool
}

// setInstanceStatusShow sets what the public status page adds beyond its text. It shapes no
// container, so it leaves restart_required alone.
func setInstanceStatusShow(ctx context.Context, ex execer, id string, show StatusShow) error {
	res, err := ex.ExecContext(ctx, `
		UPDATE instances SET status_show_join = ?, status_show_modpack = ?, updated_at = ? WHERE id = ?`,
		show.Join, show.Modpack, Now(), id)
	if err != nil {
		return fmt.Errorf("update status page contents for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update status page contents for instance %s: %w", id, err)
	}
	if n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

// PublishedStatus is everything the unauthenticated status route may read. A narrow struct
// rather than the whole row, so a column added later cannot reach that route by being added
// to instanceColumns. JobKind is the kind of the job holding the instance lock, empty when
// none does.
type PublishedStatus struct {
	ServerName  string
	State       string
	Notice      string
	ConnectInfo string
	JobKind     string
	Show        StatusShow
	// JoinHost, BasePort and Crossplay are read only when Show.Join is set.
	JoinHost  string
	BasePort  int
	Crossplay bool
}

// PublishedInstanceStatus returns the row only if it exists and has opted in, and (nil, nil)
// otherwise. The two cases are deliberately indistinguishable to the caller: a route that
// answered differently for "not published" and "does not exist" would be an existence oracle,
// and here it faces the internet. lockKey is the instance's job lock key, read for JobKind.
func (db *DB) PublishedInstanceStatus(ctx context.Context, id, lockKey string) (*PublishedStatus, error) {
	var st PublishedStatus
	err := db.Reader.QueryRowContext(ctx, `
		SELECT server_name, state, status_notice, status_connect_info,
			COALESCE((SELECT jr.kind FROM job_locks jl JOIN job_runs jr ON jr.id = jl.job_id
				WHERE jl.lock_key = ?), ''),
			status_show_join, status_show_modpack, join_host, base_port, crossplay
		FROM instances WHERE id = ? AND status_published = TRUE`, lockKey, id).
		Scan(&st.ServerName, &st.State, &st.Notice, &st.ConnectInfo, &st.JobKind,
			&st.Show.Join, &st.Show.Modpack, &st.JoinHost, &st.BasePort, &st.Crossplay)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up published status for instance %s: %w", id, err)
	}
	return &st, nil
}

// CreateInstance inserts a new instance row already `created`, reserving base_port and
// crossplay_instance_id in the same statement, and applies any backup policy field and watchdog
// n sets in the same transaction. An empty Preset, Modifiers or ExtraArgs is stored as NULL.
func (db *DB) CreateInstance(ctx context.Context, n *NewInstance) error {
	var preset, modifiers, extraArgs any
	if n.Preset != "" {
		preset = n.Preset
	}
	if n.Modifiers != "" {
		modifiers = n.Modifiers
	}
	if n.ExtraArgs != "" {
		extraArgs = n.ExtraArgs
	}
	now := Now()
	err := db.inTx(ctx, "transaction", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO instances (
				id, name, state, data_dir, base_port, server_name, world_name, password,
				public, crossplay, crossplay_instance_id, preset, modifiers, extra_args,
				mem_limit_mb, cpu_limit, game_branch, game_branch_password, created_at, updated_at
			) VALUES (?, ?, 'created', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.ID, n.Name, n.DataDir, n.BasePort, n.ServerName, n.WorldName, n.Password,
			n.Public, n.Crossplay, n.CrossplayInstanceID, preset, modifiers, extraArgs,
			n.MemLimitMB, n.CPULimit, branchOrPublic(n.GameBranch), nullIfEmpty(n.GameBranchPassword),
			now, now); err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		// Each unset field keeps the column default the INSERT just wrote.
		_, err := tx.ExecContext(ctx, `
			UPDATE instances SET backup_keep_cold = COALESCE(?, backup_keep_cold),
				backup_keep_hot = COALESCE(?, backup_keep_hot),
				backup_on_restart = COALESCE(?, backup_on_restart),
				watchdog = COALESCE(?, watchdog)
			WHERE id = ?`,
			n.BackupKeepCold, n.BackupKeepHot, n.BackupOnRestart, nullIfEmpty(n.Watchdog), n.ID)
		if err != nil {
			return fmt.Errorf("set backup policy and watchdog: %w", err)
		}
		return nil
	})
	if err == nil {
		return nil
	}
	if !isUniqueViolation(err) {
		return fmt.Errorf("create instance %s: %w", n.Name, err)
	}
	var nameExists bool
	if scanErr := db.Reader.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM instances WHERE name = ?)`, n.Name,
	).Scan(&nameExists); scanErr != nil {
		return fmt.Errorf("create instance %s: check name: %w", n.Name, scanErr)
	}
	if nameExists {
		return ErrInstanceNameTaken
	}
	return ErrBasePortTaken
}

// updateTestAutoStopMinutes is how long an update-test copy may sit empty before it stops.
const updateTestAutoStopMinutes = 10

// TxCreateCloneInstance creates the provisioning destination by copying the source's durable
// settings while replacing every identity-bearing field. The state predicate is part of the
// INSERT, inside the transaction that takes both job locks: the source must be stopped, or
// running when n.UpdateTest is set.
func TxCreateCloneInstance(
	ctx context.Context, tx *sql.Tx, sourceID string, n *NewInstance,
) error {
	now := Now()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO instances (
			id, name, state, data_dir, base_port, server_name, world_name, password,
			public, crossplay, crossplay_instance_id, preset, modifiers, extra_args,
			modded, bepinex_version, restart_required, mem_limit_mb, cpu_limit, game_build_id,
			game_branch, game_branch_password, game_backups, auto_stop_minutes, watchdog, join_host,
			backup_keep_cold, backup_keep_hot, backup_keep_daily, backup_keep_weekly,
			backup_on_restart, setup_before_update,
			setup_versions_kept, setup_worlds_kept, game_builds_kept, test_of, test_scheduled,
			created_at, updated_at
		)
		SELECT ?, ?, 'provisioning', ?, ?, server_name, world_name, ?,
			public AND NOT ?, crossplay AND NOT ?, ?, preset, modifiers, extra_args,
			modded, bepinex_version, FALSE, mem_limit_mb, COALESCE(?, cpu_limit), game_build_id,
			game_branch, ?, game_backups,
			CASE WHEN ? THEN ? ELSE auto_stop_minutes END,
			CASE WHEN ? THEN 'off' ELSE watchdog END, join_host,
			backup_keep_cold, backup_keep_hot, backup_keep_daily, backup_keep_weekly,
			CASE WHEN ? THEN FALSE ELSE backup_on_restart END,
			CASE WHEN ? THEN 'off' ELSE setup_before_update END,
			setup_versions_kept, setup_worlds_kept, CASE WHEN ? THEN 0 ELSE game_builds_kept END,
			CASE WHEN ? THEN id END, ?, ?, ?
		FROM instances WHERE id = ? AND (state = 'stopped' OR (? AND state = 'running'))`,
		n.ID, n.Name, n.DataDir, n.BasePort, n.Password,
		n.UpdateTest, n.UpdateTest, n.CrossplayInstanceID,
		n.CPULimit, nullIfEmpty(n.GameBranchPassword),
		n.UpdateTest, updateTestAutoStopMinutes,
		n.UpdateTest,
		n.UpdateTest,
		n.UpdateTest,
		n.UpdateTest,
		n.UpdateTest, n.TestScheduled, now, now, sourceID, n.UpdateTest)
	if err != nil {
		if !isUniqueViolation(err) {
			return fmt.Errorf("create clone destination %s: %w", n.Name, err)
		}
		var nameExists bool
		if scanErr := tx.QueryRowContext(ctx,
			`SELECT EXISTS(SELECT 1 FROM instances WHERE name = ?)`, n.Name,
		).Scan(&nameExists); scanErr != nil {
			return fmt.Errorf("create clone destination %s: check name: %w", n.Name, scanErr)
		}
		if nameExists {
			return ErrInstanceNameTaken
		}
		return ErrBasePortTaken
	}
	nRows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("create clone destination %s: %w", n.Name, err)
	}
	if nRows != 1 {
		return fmt.Errorf("source instance %s: %w", sourceID, ErrInstanceNotStopped)
	}
	return nil
}

// TxUpdateInstanceState is UpdateInstanceState's compare-and-swap inside a caller's own
// transaction, so a job's OnClaim/OnFinish hook can land a state flip atomically with the
// lock.
func TxUpdateInstanceState(ctx context.Context, tx *sql.Tx, id, from, to string) (bool, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE instances SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
		to, Now(), id, from)
	if err != nil {
		return false, fmt.Errorf("move instance %s from %s to %s: %w", id, from, to, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("move instance %s from %s to %s: %w", id, from, to, err)
	}
	return n == 1, nil
}

// UpdateInstanceStateAudited is UpdateInstanceState with its audit record in the same
// transaction: the record is written exactly when the row moves.
func (db *DB) UpdateInstanceStateAudited(
	ctx context.Context, id, from, to string, audit *AuditEntry,
) (bool, error) {
	var moved bool
	err := db.inTx(ctx, "move instance state", func(tx *sql.Tx) error {
		var err error
		if moved, err = TxUpdateInstanceState(ctx, tx, id, from, to); err != nil || !moved {
			return err
		}
		return writeAuditLog(ctx, tx, audit, time.Now().UTC())
	})
	if err != nil {
		return false, err
	}
	return moved, nil
}

// TxSetUnfinishedRollback records jobID as the job whose restored version may still have files to put in
// place on instance id. An empty jobID clears it.
func TxSetUnfinishedRollback(ctx context.Context, tx *sql.Tx, id, jobID string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET unfinished_rollback = ? WHERE id = ?`, nullIfEmpty(jobID), id); err != nil {
		return fmt.Errorf("record the unfinished rollback of instance %s: %w", id, err)
	}
	return nil
}

// LastRollback is what the newest restore of a saved version changed on a server, and what brings it back.
type LastRollback struct {
	// JobID is the restore's own job.
	JobID string `json:"job_id"`
	// SetupID is the version the server went back to, and SetupName its name then.
	SetupID   string `json:"setup_id"`
	SetupName string `json:"setup_name"`
	// Changed is the parts the restore changed.
	Changed RollbackParts `json:"changed"`
	// UndoSetupID is the version that holds the server as it was before, empty when none could be saved.
	UndoSetupID string `json:"undo_setup_id,omitempty"`
	// WorldName is the world the server had loaded, and WorldBackupID the backup taken of it, empty without one.
	WorldName     string `json:"world_name"`
	WorldBackupID string `json:"world_backup_id,omitempty"`
}

// RollbackParts is a set of the parts of a server that a rollback can change.
type RollbackParts struct {
	Mods     bool `json:"mods"`
	Configs  bool `json:"configs"`
	Settings bool `json:"settings"`
	Game     bool `json:"game"`
	World    bool `json:"world"`
}

// TxSetLastRollback records r as the newest restore of a saved version on the instance id.
func TxSetLastRollback(ctx context.Context, tx *sql.Tx, id string, r *LastRollback) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode the last rollback of instance %s: %w", id, err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE instances SET last_rollback = ? WHERE id = ?`,
		string(raw),
		id,
	); err != nil {
		return fmt.Errorf("record the last rollback of instance %s: %w", id, err)
	}
	return nil
}

// ForgetLastRollback drops the record of the newest restore on the instance id, whose undo would overwrite a change
// made since.
func (db *DB) ForgetLastRollback(ctx context.Context, id string) error {
	if _, err := db.Writer.ExecContext(ctx, `UPDATE instances SET last_rollback = NULL WHERE id = ?`, id); err != nil {
		return fmt.Errorf("forget the last rollback of instance %s: %w", id, err)
	}
	return nil
}

// LastRollback reads the newest restore of a saved version on the instance id, nil when there was none.
func (db *DB) LastRollback(ctx context.Context, id string) (*LastRollback, error) {
	var raw sql.NullString
	err := db.Reader.QueryRowContext(ctx, `SELECT last_rollback FROM instances WHERE id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !raw.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the last rollback of instance %s: %w", id, err)
	}
	var r LastRollback
	if err := json.Unmarshal([]byte(raw.String), &r); err != nil {
		return nil, fmt.Errorf("decode the last rollback of instance %s: %w", id, err)
	}
	return &r, nil
}

// SetContainerStartedAt records when the observer saw the instance's container start.
func (db *DB) SetContainerStartedAt(ctx context.Context, id string, at time.Time) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET container_started_at = ? WHERE id = ?`, FormatTime(at), id,
	); err != nil {
		return fmt.Errorf("record container start for instance %s: %w", id, err)
	}
	return nil
}

// TxSetInstanceBuildID records the build an instance now runs, and the one it leaves, inside a caller's
// transaction so it commits with the job's own state flip. Setups saved on another build stop waiting for a
// world backup, since the next one holds a world the new build has played, and a skip of the build ends.
// Provisioning writes the build through TxFinishProvisioning instead.
func TxSetInstanceBuildID(ctx context.Context, tx *sql.Tx, id, gameBuildID string) error {
	if err := noteBuildLeft(ctx, tx, id, gameBuildID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET game_build_id = ?, updated_at = ? WHERE id = ?`,
		gameBuildID, Now(), id,
	); err != nil {
		return fmt.Errorf("record build %s for instance %s: %w", gameBuildID, id, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE saved_setups SET world_pending = FALSE
		WHERE instance_id = ? AND world_pending AND game_build_id <> ?`, id, gameBuildID); err != nil {
		return fmt.Errorf("end the wait of setups on another build of instance %s: %w", id, err)
	}
	return txEndGameSkip(ctx, tx, id, gameBuildID)
}

// TxFinishProvisioning is the provision job's OnFinish (12 §6): the terminal state flip and
// the container id it produced, both already in memory.
func TxFinishProvisioning(ctx context.Context, tx *sql.Tx, id, from, to, containerID, gameBuildID string) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE instances SET state = ?, container_id = ?, game_build_id = ?, updated_at = ?
		WHERE id = ? AND state = ?`,
		to, containerID, gameBuildID, Now(), id, from)
	if err != nil {
		return fmt.Errorf("finish provisioning instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finish provisioning instance %s: %w", id, err)
	}
	if n != 1 {
		return fmt.Errorf("finish provisioning instance %s: not in state %s", id, from)
	}
	return nil
}

// TxFinishStart is a successful start or restart's OnFinish (12 §6): the terminal state flip
// plus clearing restart_required and pending_restart (ADR-012). A failed start leaves the flag alone, which is why
// this is separate from TxUpdateInstanceState.
func TxFinishStart(ctx context.Context, tx *sql.Tx, id, from, to string) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE instances SET state = ?, restart_required = FALSE, pending_restart = FALSE, updated_at = ?
		WHERE id = ? AND state = ?`,
		to, Now(), id, from)
	if err != nil {
		return fmt.Errorf("finish start for instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finish start for instance %s: %w", id, err)
	}
	if n != 1 {
		return fmt.Errorf("finish start for instance %s: not in state %s", id, from)
	}
	return nil
}

// TxDeleteInstance is the delete job's OnFinish (12 §6): the row is removed outright, which is
// `deleting`'s only successor (12 §2.1). ON DELETE SET NULL then clears job_runs's reference to
// it, this job's own row included (12 §4.2).
func TxDeleteInstance(ctx context.Context, tx *sql.Tx, id, from string) error {
	res, err := tx.ExecContext(ctx, `DELETE FROM instances WHERE id = ? AND state = ?`, id, from)
	if err != nil {
		return fmt.Errorf("delete instance %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete instance %s: %w", id, err)
	}
	if n != 1 {
		return fmt.Errorf("delete instance %s: not in state %s", id, from)
	}
	return nil
}

// SetInstanceContainerID repoints a row at the container reconciliation found for it.
// Reconciliation joins on the io.valmin.instance.id label rather than this column, so a stale
// or lost container_id is recoverable and what the join found wins (08 §6.1).
func (db *DB) SetInstanceContainerID(ctx context.Context, id, containerID string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET container_id = ?, updated_at = ? WHERE id = ?`,
		containerID, Now(), id,
	); err != nil {
		return fmt.Errorf("set container id for instance %s: %w", id, err)
	}
	return nil
}

// UpdateInstanceState is the compare-and-swap 12 §1 needs for its two writers: the row only
// moves if it is still in from when the write lands.
func (db *DB) UpdateInstanceState(ctx context.Context, id, from, to string) (bool, error) {
	res, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
		to, Now(), id, from)
	if err != nil {
		return false, fmt.Errorf("move instance %s from %s to %s: %w", id, from, to, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("move instance %s from %s to %s: %w", id, from, to, err)
	}
	return n == 1, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func branchOrPublic(branch string) string {
	if branch == "" {
		return "public"
	}
	return branch
}

// InstanceBranch is the Steam branch a server installs and its sealed password, empty for none.
type InstanceBranch struct {
	Name     string
	Password string
}

// RemotePolicy is whether an instance's new backups go off-host, and how many copies of each
// class the destination keeps.
type RemotePolicy struct {
	Enabled           bool
	KeepCold, KeepHot int
	KeepSnapshots     int
}

// StatusText is the notice and connection details the public status page shows.
type StatusText struct {
	Notice      string
	ConnectInfo string
}

// InstanceUpdate is one edit of an instance: every set field is written.
type InstanceUpdate struct {
	Launch          *InstanceLaunch
	Backup          *BackupPolicy
	BackupTiers     *BackupTiers
	AutoStopMinutes *int
	Watchdog        *string
	// SetupBeforeUpdate is "full", "light" or "off".
	SetupBeforeUpdate *string
	SetupRetention    *SetupRetention
	JoinHost          *string
	Branch            *InstanceBranch
	Remote            *RemotePolicy
	StatusText        *StatusText
	StatusPublished   *bool
	StatusShow        *StatusShow
	Name              *string
}

// UpdateInstance writes every field u sets and its audit entries in one transaction, so a
// failure partway leaves the instance as it was. A taken name is ErrInstanceNameTaken.
func (db *DB) UpdateInstance(ctx context.Context, id string, u *InstanceUpdate, audits []*AuditEntry) error {
	return db.inTx(ctx, "update instance", func(tx *sql.Tx) error {
		for _, w := range u.writes(ctx, tx, id) {
			if err := w(); err != nil {
				return err
			}
		}
		now := time.Now().UTC()
		for _, a := range audits {
			if err := writeAuditLog(ctx, tx, a, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// writes is one statement for each field u sets.
func (u *InstanceUpdate) writes(ctx context.Context, ex execer, id string) []func() error {
	var out []func() error
	if u.Launch != nil {
		out = append(out, func() error { return updateInstanceLaunch(ctx, ex, id, u.Launch) })
	}
	if u.Backup != nil {
		out = append(out, func() error { return updateInstanceBackupPolicy(ctx, ex, id, *u.Backup) })
	}
	if u.BackupTiers != nil {
		out = append(out, func() error { return updateInstanceBackupTiers(ctx, ex, id, *u.BackupTiers) })
	}
	if u.AutoStopMinutes != nil {
		out = append(out, func() error { return updateInstanceAutoStop(ctx, ex, id, *u.AutoStopMinutes) })
	}
	if u.Watchdog != nil {
		out = append(out, func() error { return updateInstanceWatchdog(ctx, ex, id, *u.Watchdog) })
	}
	if u.SetupBeforeUpdate != nil {
		out = append(out, func() error {
			return updateInstanceSetupBeforeUpdate(ctx, ex, id, *u.SetupBeforeUpdate)
		})
	}
	if r := u.SetupRetention; r != nil {
		out = append(out, func() error { return updateInstanceSetupRetention(ctx, ex, id, *r) })
	}
	if u.JoinHost != nil {
		out = append(out, func() error { return updateInstanceJoinHost(ctx, ex, id, *u.JoinHost) })
	}
	if b := u.Branch; b != nil {
		out = append(out, func() error { return updateInstanceBranch(ctx, ex, id, b.Name, b.Password) })
	}
	if r := u.Remote; r != nil {
		out = append(out, func() error {
			return updateRemotePolicy(ctx, ex, id, r.Enabled, r.KeepCold, r.KeepHot, r.KeepSnapshots)
		})
	}
	if t := u.StatusText; t != nil {
		out = append(out, func() error { return setInstanceStatusText(ctx, ex, id, t.Notice, t.ConnectInfo) })
	}
	if u.StatusPublished != nil {
		out = append(out, func() error { return setInstanceStatusPublished(ctx, ex, id, *u.StatusPublished) })
	}
	if show := u.StatusShow; show != nil {
		out = append(out, func() error { return setInstanceStatusShow(ctx, ex, id, *show) })
	}
	if u.Name != nil {
		out = append(out, func() error { return renameInstance(ctx, ex, id, *u.Name) })
	}
	return out
}

// MarkTestPassed is TxMarkTestPassed in a transaction of its own, for a test run inside a job of
// another kind.
func (db *DB) MarkTestPassed(ctx context.Context, id, doubt string) error {
	return db.inTx(ctx, "record a passed test", func(tx *sql.Tx) error {
		return TxMarkTestPassed(ctx, tx, id, doubt)
	})
}

// MarkTestFailed records that the scheduled test which made the update-test copy id failed.
func (db *DB) MarkTestFailed(ctx context.Context, id string) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE instances SET test_failed = TRUE WHERE id = ?`, id); err != nil {
		return fmt.Errorf("record the failed test of instance %s: %w", id, err)
	}
	return nil
}

// TxMarkTestPassed records, inside a caller's transaction, that the test which made the
// update-test copy id ran to the end, with what gives cause to doubt it, "" for nothing.
func TxMarkTestPassed(ctx context.Context, tx *sql.Tx, id, doubt string) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET test_passed_at = ?, test_doubt = ? WHERE id = ?`,
		Now(), nullIfEmpty(doubt), id); err != nil {
		return fmt.Errorf("record the passed test of instance %s: %w", id, err)
	}
	return nil
}
