package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/valminhq/valmin/internal/backup"
)

// Backup is one row of the archive catalogue (04 §2). A row exists only once the archive
// has been renamed into place (12 §9.4), so a catalogue entry always names a complete file —
// which is what lets a restore trust the row without re-verifying the archive first.
type Backup struct {
	ID         string    `json:"id"`
	InstanceID string    `json:"instance_id"`
	Path       string    `json:"-"` // 11 §8.3: never a raw path in a response
	SizeBytes  int64     `json:"size_bytes"`
	SHA256     string    `json:"sha256"`
	WorldName  string    `json:"world_name"`
	Trigger    string    `json:"trigger"`
	Consistent bool      `json:"consistent"`
	CreatedAt  time.Time `json:"created_at"`
	// WorldBytes is the size of the world inside the archive, nil when it was never measured.
	WorldBytes *int64 `json:"world_bytes"`
	// WorldVersion is the highest version the archived world's files state, 0 when they state none and
	// nil when they were never read for it.
	WorldVersion *int `json:"world_version"`
	// WorldAttention is what the world check asked the operator to look at. Empty when the world
	// passed, was acknowledged, or was never checked.
	WorldAttention []backup.Attention `json:"world_attention"`
	// WorldUnchecked says in a few words why the world check did not read the archive's world files,
	// empty when it did. A new row with no WorldBytes is given a reason when it names none.
	WorldUnchecked string `json:"world_unchecked"`
	// ModsFingerprint hashes the managed mods the archived world was last played with. Empty when
	// they were never recorded. Read back only: a new row takes its instance's world mods.
	ModsFingerprint string `json:"-"`
	// GameBuild is the game build the archived world was last played with, empty when it was never
	// recorded. Read back only, like ModsFingerprint.
	GameBuild string `json:"-"`
	// Kept is whether the operator keeps the archive, which holds it out of retention and refuses
	// deleting it.
	Kept bool `json:"kept"`
	// ContentsSHA256 hashes the name and bytes of every entry the archive holds. Empty for an
	// archive taken before it was recorded, which no later archive is matched against.
	ContentsSHA256 string `json:"-"`
	// ConfirmedAt is when a later archive last found the server's world holding exactly this
	// archive's files, nil until one did.
	ConfirmedAt *time.Time `json:"confirmed_at"`
}

// FreshAt is when the archive last held its server's world: when a later archive confirmed it,
// or when it was taken.
func (b *Backup) FreshAt() time.Time {
	if b.ConfirmedAt != nil {
		return *b.ConfirmedAt
	}
	return b.CreatedAt
}

// WorldCheck is what the world check says about the archive.
func (b *Backup) WorldCheck() backup.CheckResult {
	return backup.ResultOf(len(b.WorldAttention) > 0, b.WorldUnchecked != "")
}

// freshness is FreshAt in SQL, over a backups row in scope unqualified.
const freshness = `COALESCE(confirmed_at, created_at)`

// Backup trigger values, matching the CHECK constraint in migration 0001.
const (
	TriggerManual     = "manual"
	TriggerScheduled  = "scheduled"
	TriggerPreUpdate  = "pre_update"
	TriggerPreRestore = "pre_restore"
	// TriggerPreImport is 03 §4.1 rule 6's snapshot: the world that was there before an
	// import replaced it.
	TriggerPreImport = "pre_import"
)

// SnapshotTrigger reports whether an archive with this trigger is a snapshot: the copy a
// restore, import or update takes of the world it is about to replace. Retention counts
// snapshots apart from the operator's own archives.
func SnapshotTrigger(trigger string) bool {
	return trigger == TriggerPreUpdate || trigger == TriggerPreRestore || trigger == TriggerPreImport
}

// snapshotTriggers is SnapshotTrigger's set as an SQL list.
const snapshotTriggers = `('pre_update','pre_restore','pre_import')`

const insertBackup = `
	INSERT INTO backups (id, instance_id, path, size_bytes, sha256, world_name, trigger, consistent,
		world_bytes, world_attention, world_unchecked, contents_sha256, world_version,
		kept, mods_fingerprint, game_build, created_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		(SELECT world_mods_fingerprint FROM instances WHERE id = ?),
		(SELECT world_game_build FROM instances WHERE id = ?), ?)`

// CreateBackup records a finished archive, with the mods and game build its instance's world was
// last played with. A snapshot also restarts its instance's world comparison.
func (db *DB) CreateBackup(ctx context.Context, b *Backup) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backup catalogue insert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := createBackup(ctx, tx, b); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backup catalogue insert: %w", err)
	}
	return nil
}

// TxCreateBackup records a finished archive inside a caller's transaction, so a job's
// catalogue row lands in the same commit as its state flip (12 §6). It writes data already
// in memory: the archive is written and verified before the transaction opens (C1).
func TxCreateBackup(ctx context.Context, tx *sql.Tx, b *Backup) error {
	return createBackup(ctx, tx, b)
}

func createBackup(ctx context.Context, ex execer, b *Backup) error {
	attention, err := encodeAttention(b.WorldAttention)
	if err != nil {
		return fmt.Errorf("record backup for instance %s: %w", b.InstanceID, err)
	}
	now := Now()
	if _, err := ex.ExecContext(ctx, insertBackup,
		b.ID, b.InstanceID, b.Path, b.SizeBytes, b.SHA256, b.WorldName, b.Trigger, b.Consistent,
		b.WorldBytes, attention, nullIfEmpty(uncheckedReason(b)), nullIfEmpty(b.ContentsSHA256),
		b.WorldVersion, b.Kept, b.InstanceID, b.InstanceID, now,
	); err != nil {
		return fmt.Errorf("record backup for instance %s: %w", b.InstanceID, err)
	}
	if err := markSnapshot(ctx, ex, b, now); err != nil {
		return err
	}
	return enqueueRemoteCopy(ctx, ex, b.InstanceID, b.ID, true)
}

// uncheckedReason is why nothing read b's world files, empty when something did. A row nothing
// measured was never checked, whether or not its caller says so.
func uncheckedReason(b *Backup) string {
	switch {
	case b.WorldUnchecked != "" || b.WorldBytes != nil:
		return b.WorldUnchecked
	case SnapshotTrigger(b.Trigger):
		return "safety copy"
	}
	return "made without a check"
}

// markSnapshot records now as when b's instance last archived its world before changing it on
// purpose, when b is a snapshot.
func markSnapshot(ctx context.Context, ex execer, b *Backup, now string) error {
	if !SnapshotTrigger(b.Trigger) {
		return nil
	}
	if _, err := ex.ExecContext(ctx, `UPDATE instances SET world_snapshot_at = ? WHERE id = ?`,
		now, b.InstanceID); err != nil {
		return fmt.Errorf("record the snapshot of instance %s: %w", b.InstanceID, err)
	}
	return nil
}

// holdingWorld selects the backup of an instance that already holds a new archive's files: one
// of the same world with the same contents hash, consistent, and verified unless the new archive
// is not. A hot copy keeps none. Its arguments are the instance, the world, the hash, whether the
// new archive is consistent, and whether it went unverified.
const holdingWorld = `SELECT ` + backupColumns + ` FROM backups
	WHERE instance_id = ? AND world_name = ? AND contents_sha256 = ? AND consistent AND ?
	AND (world_bytes IS NOT NULL OR ?)
	ORDER BY ` + freshness + ` DESC, id DESC LIMIT 1`

// BackupHoldingWorld returns the backup of b's instance that already holds b's files, which a
// caller may pass to TxRecordArchive to keep instead of b, or nil when there is none or b has no
// contents hash.
func (db *DB) BackupHoldingWorld(ctx context.Context, b *Backup) (*Backup, error) {
	if b.ContentsSHA256 == "" {
		return nil, nil
	}
	held, err := scanBackup(db.Reader.QueryRowContext(ctx, holdingWorld,
		b.InstanceID, b.WorldName, b.ContentsSHA256, b.Consistent, b.WorldBytes == nil))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up a backup holding the world of instance %s: %w", b.InstanceID, err)
	}
	return &held, nil
}

// TxRecordArchive records a finished archive inside a caller's transaction, or keeps heldID, the
// backup BackupHoldingWorld found holding the same files, when that is given and still
// catalogued. The backup kept that way is marked current now, is marked Kept when b is, takes the
// world's mods and game build and b's world version where it recorded none, takes b's world check
// when b was checked and it was not, is queued for upload to any destination that never had it, and
// has a failed upload tried again when its instance uploads automatically. Either way a snapshot restarts the instance's world comparison. It
// returns the ID of the backup that holds the world, b.ID when b was recorded; the caller removes b's
// file when it was not.
func TxRecordArchive(ctx context.Context, tx *sql.Tx, b *Backup, heldID string) (string, error) {
	now := Now()
	kept := false
	if heldID != "" {
		res, err := tx.ExecContext(ctx, `UPDATE backups SET confirmed_at = ?,
			mods_fingerprint = COALESCE(mods_fingerprint, (SELECT world_mods_fingerprint FROM instances WHERE id = ?)),
			game_build = COALESCE(game_build, (SELECT world_game_build FROM instances WHERE id = ?)),
			world_version = COALESCE(world_version, ?), kept = kept OR ?
			WHERE id = ? AND instance_id = ?`,
			now, b.InstanceID, b.InstanceID, b.WorldVersion, b.Kept, heldID, b.InstanceID)
		if err != nil {
			return "", fmt.Errorf("keep backup %s for instance %s: %w", heldID, b.InstanceID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", fmt.Errorf("keep backup %s for instance %s: %w", heldID, b.InstanceID, err)
		}
		kept = n == 1
	}
	if !kept {
		if err := createBackup(ctx, tx, b); err != nil {
			return "", err
		}
		return b.ID, nil
	}
	if err := adoptCheck(ctx, tx, b, heldID); err != nil {
		return "", err
	}
	if err := markSnapshot(ctx, tx, b, now); err != nil {
		return "", err
	}
	if err := enqueueRemoteCopy(ctx, tx, b.InstanceID, heldID, true); err != nil {
		return "", err
	}
	if err := retryFailedCopies(ctx, tx, b.InstanceID, heldID); err != nil {
		return "", err
	}
	return heldID, nil
}

// adoptCheck gives heldID, a backup holding the same files as b, and its remote copies the result
// of b's world check, when b was checked and heldID was not. A finding heldID already carries stays
// when b has none, and a backup already checked keeps its result, so a finding the operator
// acknowledged does not return.
func adoptCheck(ctx context.Context, tx *sql.Tx, b *Backup, heldID string) error {
	if uncheckedReason(b) != "" {
		return nil
	}
	attention, err := encodeAttention(b.WorldAttention)
	if err != nil {
		return fmt.Errorf("give backup %s its world check: %w", heldID, err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE backups SET world_unchecked = NULL,
		world_attention = COALESCE(?, world_attention)
		WHERE id = ? AND instance_id = ? AND world_unchecked IS NOT NULL`, attention, heldID, b.InstanceID)
	if err != nil {
		return fmt.Errorf("give backup %s its world check: %w", heldID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("give backup %s its world check: %w", heldID, err)
	}
	if n == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE remote_copies SET world_unchecked = FALSE,
		world_flagged = (SELECT world_attention IS NOT NULL FROM backups WHERE id = ?)
		WHERE backup_id = ? AND instance_id = ?`, heldID, heldID, b.InstanceID); err != nil {
		return fmt.Errorf("give the remote copies of backup %s its world check: %w", heldID, err)
	}
	return nil
}

// TxPruneBackup removes one catalogue row retention selected, inside a caller's transaction,
// unless a remote copy protects it, the operator has kept it since, or its confirmed_at no longer
// reads confirmed, the value retention saw ("" for none): a later archive found it still holding
// its server's world since.
// The caller unlinks the archive after the commit, and only once the row is gone.
func TxPruneBackup(ctx context.Context, tx *sql.Tx, instanceID, id, confirmed string) error {
	if err := TxCheckRemoteProtection(ctx, tx, instanceID, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM backups WHERE id = ? AND instance_id = ?
		AND confirmed_at IS ? AND NOT kept`, id, instanceID, nullIfEmpty(confirmed)); err != nil {
		return fmt.Errorf("prune backup %s: %w", id, err)
	}
	return nil
}

// backupColumns is the row, in the order scanBackup reads it.
const backupColumns = `id, instance_id, path, size_bytes, sha256, world_name, trigger,
	consistent, created_at, world_bytes, world_attention, mods_fingerprint, contents_sha256,
	confirmed_at, world_unchecked, game_build, kept, world_version`

// scanBackup reads one row in backupColumns order.
func scanBackup(s scanner) (Backup, error) {
	var b Backup
	var createdAt string
	var worldBytes sql.NullInt64
	var attention, fingerprint, contents, confirmedAt, unchecked, build sql.NullString
	if err := s.Scan(&b.ID, &b.InstanceID, &b.Path, &b.SizeBytes, &b.SHA256,
		&b.WorldName, &b.Trigger, &b.Consistent, &createdAt, &worldBytes, &attention,
		&fingerprint, &contents, &confirmedAt, &unchecked, &build, &b.Kept, &b.WorldVersion); err != nil {
		return Backup{}, fmt.Errorf("scan backup row: %w", err)
	}
	b.ModsFingerprint, b.ContentsSHA256 = fingerprint.String, contents.String
	b.WorldUnchecked, b.GameBuild = unchecked.String, build.String
	var err error
	if b.CreatedAt, err = ParseTime(createdAt); err != nil {
		return Backup{}, fmt.Errorf("backup created_at: %w", err)
	}
	if confirmedAt.Valid {
		at, err := ParseTime(confirmedAt.String)
		if err != nil {
			return Backup{}, fmt.Errorf("backup confirmed_at: %w", err)
		}
		b.ConfirmedAt = &at
	}
	if worldBytes.Valid {
		b.WorldBytes = &worldBytes.Int64
	}
	if attention.Valid {
		if err := json.Unmarshal([]byte(attention.String), &b.WorldAttention); err != nil {
			return Backup{}, fmt.Errorf("backup %s world_attention: %w", b.ID, err)
		}
	}
	return b, nil
}

// encodeAttention renders findings for the world_attention column, NULL for none.
func encodeAttention(found []backup.Attention) (any, error) {
	if len(found) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(found)
	if err != nil {
		return nil, fmt.Errorf("encode world attention: %w", err)
	}
	return string(raw), nil
}

// WorldPlayed is what a world was last played with: the fingerprint of its managed mods and the
// Steam build of its game. Either is empty when unknown.
type WorldPlayed struct {
	ModsFingerprint string
	GameBuild       string
}

// WorldPlayed is what instanceID's world was last played with.
func (db *DB) WorldPlayed(ctx context.Context, instanceID string) (WorldPlayed, error) {
	var fingerprint, build sql.NullString
	err := db.Reader.QueryRowContext(ctx,
		`SELECT world_mods_fingerprint, world_game_build FROM instances WHERE id = ?`, instanceID,
	).Scan(&fingerprint, &build)
	if err != nil {
		return WorldPlayed{}, fmt.Errorf("read what the world of instance %s was played with: %w", instanceID, err)
	}
	return WorldPlayed{ModsFingerprint: fingerprint.String, GameBuild: build.String}, nil
}

// TxSetWorldPlayed records played as what instanceID's world was last played with.
func TxSetWorldPlayed(ctx context.Context, tx *sql.Tx, instanceID string, played WorldPlayed) error {
	if _, err := tx.ExecContext(ctx,
		`UPDATE instances SET world_mods_fingerprint = ?, world_game_build = ? WHERE id = ?`,
		nullIfEmpty(played.ModsFingerprint), nullIfEmpty(played.GameBuild), instanceID); err != nil {
		return fmt.Errorf("record what the world of instance %s was played with: %w", instanceID, err)
	}
	return nil
}

// txSetUnknownWorldMods records fingerprint as the mods instanceID's world was last played with
// when they are unknown, and leaves them as they are otherwise.
func txSetUnknownWorldMods(ctx context.Context, tx *sql.Tx, instanceID, fingerprint string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE instances SET world_mods_fingerprint = ?
		WHERE id = ? AND world_mods_fingerprint IS NULL`, nullIfEmpty(fingerprint), instanceID); err != nil {
		return fmt.Errorf("record the world mods of instance %s: %w", instanceID, err)
	}
	return nil
}

// InstancesWithoutWorldMods returns the IDs of the instances whose world's mods are unknown.
func (db *DB) InstancesWithoutWorldMods(ctx context.Context) ([]string, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT id FROM instances WHERE world_mods_fingerprint IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("list instances whose world mods are unknown: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan an instance whose world mods are unknown: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list instances whose world mods are unknown: %w", err)
	}
	return ids, nil
}

// SetUnknownWorldMods records, for each instance ID in fingerprints whose world's mods are
// unknown, its fingerprint as those mods.
func (db *DB) SetUnknownWorldMods(ctx context.Context, fingerprints map[string]string) error {
	return db.inTx(ctx, "record world mods", func(tx *sql.Tx) error {
		for id, fingerprint := range fingerprints {
			if err := txSetUnknownWorldMods(ctx, tx, id, fingerprint); err != nil {
				return err
			}
		}
		return nil
	})
}

// WorldBaseline is the archive a new one's world size is compared against: the freshest of
// instanceID's archives of worldName that was measured, passed the world check and is not a
// snapshot, holding the world since the instance's last snapshot. A snapshot marks the panel
// changing the world on purpose, so the comparison starts again after one. ok is false when
// there is none.
func (db *DB) WorldBaseline(
	ctx context.Context, instanceID, worldName string,
) (bytes int64, at time.Time, ok bool, err error) {
	var createdAt string
	err = db.Reader.QueryRowContext(ctx, `SELECT world_bytes, created_at FROM backups
		WHERE instance_id = ? AND world_name = ? AND world_bytes IS NOT NULL
		AND world_attention IS NULL AND trigger NOT IN `+snapshotTriggers+`
		AND `+freshness+` > COALESCE((SELECT world_snapshot_at FROM instances WHERE id = ?), '')
		ORDER BY `+freshness+` DESC, id DESC LIMIT 1`,
		instanceID, worldName, instanceID).Scan(&bytes, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	if err != nil {
		return 0, time.Time{}, false, fmt.Errorf("read the world baseline of instance %s: %w", instanceID, err)
	}
	if at, err = ParseTime(createdAt); err != nil {
		return 0, time.Time{}, false, fmt.Errorf("world baseline created_at: %w", err)
	}
	return bytes, at, true, nil
}

// AcknowledgeWorld clears the world check's findings on one archive and its remote copies,
// which makes it the size baseline later archives are compared against, and records audit
// with it when given. It
// reports whether the archive exists.
func (db *DB) AcknowledgeWorld(ctx context.Context, instanceID, id string, audit *AuditEntry) (bool, error) {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin world acknowledgement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE backups SET world_attention = NULL WHERE id = ? AND instance_id = ?`, id, instanceID)
	if err != nil {
		return false, fmt.Errorf("acknowledge the world of backup %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("acknowledge the world of backup %s: %w", id, err)
	}
	if n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE remote_copies SET world_flagged = FALSE
		WHERE backup_id = ? AND instance_id = ?`, id, instanceID); err != nil {
		return false, fmt.Errorf("acknowledge the remote copies of backup %s: %w", id, err)
	}
	if audit != nil {
		if err := writeAuditLog(ctx, tx, audit, time.Now().UTC()); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit world acknowledgement: %w", err)
	}
	return true, nil
}

// FlaggedLatest is, for each instance, the freshest archive other than a snapshot that the world
// check flagged and no fresher one clears. An unflagged archive clears it, unless that one went
// unchecked and the flagged one did not. An instance with none is absent.
func (db *DB) FlaggedLatest(ctx context.Context) (map[string]Backup, error) {
	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM backups b
		WHERE world_attention IS NOT NULL AND trigger NOT IN %s
		AND NOT EXISTS (SELECT 1 FROM backups n WHERE n.instance_id = b.instance_id
			AND n.trigger NOT IN %s AND n.world_attention IS NULL
			AND (n.world_unchecked IS NULL OR b.world_unchecked IS NOT NULL)
			AND (COALESCE(n.confirmed_at, n.created_at) > COALESCE(b.confirmed_at, b.created_at)
				OR (COALESCE(n.confirmed_at, n.created_at) = COALESCE(b.confirmed_at, b.created_at)
					AND n.id > b.id)))
		ORDER BY `+freshness+`, id`,
		backupColumns, snapshotTriggers, snapshotTriggers))
	if err != nil {
		return nil, fmt.Errorf("read flagged backups: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out[b.InstanceID] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read flagged backups: %w", err)
	}
	return out, nil
}

// BackupByID reads one archive belonging to instanceID, or (nil, nil) when there is no such
// row, which the handler answers as 404 (D2, ADR-038). Scoping by instance is what keeps an
// id from another instance indistinguishable from one that never existed.
func (db *DB) BackupByID(ctx context.Context, instanceID, id string) (*Backup, error) {
	row := db.Reader.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT %s FROM backups WHERE id = ? AND instance_id = ?`, backupColumns), id, instanceID)
	b, err := scanBackup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up backup %s: %w", id, err)
	}
	return &b, nil
}

// NewestReadableBackup returns the freshest backup of an instance's world that a game reading worlds
// up to version highest can open, or nil when there is none. The backup is consistent, needs no look
// and states its world's version.
func (db *DB) NewestReadableBackup(
	ctx context.Context, instanceID, worldName string, highest int,
) (*Backup, error) {
	b, err := scanBackup(db.Reader.QueryRowContext(ctx, `SELECT `+backupColumns+` FROM backups
		WHERE instance_id = ? AND world_name = ? AND consistent AND world_attention IS NULL
		AND world_version BETWEEN 1 AND ?
		ORDER BY `+freshness+` DESC, id DESC LIMIT 1`, instanceID, worldName, highest))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up a backup of instance %s with a world up to version %d: %w",
			instanceID, highest, err)
	}
	return &b, nil
}

// BackupsWithoutWorldVersion returns every backup whose world version was never read, newest first.
func (db *DB) BackupsWithoutWorldVersion(ctx context.Context) ([]Backup, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT `+backupColumns+` FROM backups
		WHERE world_version IS NULL ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list backups without a world version: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list backups without a world version: %w", err)
	}
	return out, nil
}

// SetBackupWorldVersion records the version of the world in a backup unless it has one.
func (db *DB) SetBackupWorldVersion(ctx context.Context, id string, version int) error {
	if _, err := db.Writer.ExecContext(ctx,
		`UPDATE backups SET world_version = ? WHERE id = ? AND world_version IS NULL`, version, id); err != nil {
		return fmt.Errorf("record the world version of backup %s: %w", id, err)
	}
	return nil
}

// SetBackupKept sets whether the operator keeps one archive and records audit with it. It reports
// whether the archive exists.
func (db *DB) SetBackupKept(ctx context.Context, instanceID, id string, kept bool, audit *AuditEntry) (bool, error) {
	found := false
	err := db.inTx(ctx, "keep backup", func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE backups SET kept = ? WHERE id = ? AND instance_id = ?`,
			kept, id, instanceID)
		if err != nil {
			return fmt.Errorf("set whether backup %s is kept: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("set whether backup %s is kept: %w", id, err)
		}
		if found = n > 0; !found {
			return nil
		}
		return writeAuditLog(ctx, tx, audit, time.Now().UTC())
	})
	return found && err == nil, err
}

const deleteBackup = `DELETE FROM backups WHERE id = ? AND instance_id = ?`

// DeleteBackup removes one catalogue row. Unlinking the archive is the caller's: this
// package never touches the filesystem (C1).
func (db *DB) DeleteBackup(ctx context.Context, instanceID, id string) error {
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backup deletion: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := TxDeleteBackup(ctx, tx, instanceID, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backup deletion: %w", err)
	}
	return nil
}

// TxDeleteBackup removes one catalogue row inside a caller's transaction, whoever keeps it: checking
// that is the caller's. The caller unlinks the archive after the commit, and only once the row is
// gone.
func TxDeleteBackup(ctx context.Context, tx *sql.Tx, instanceID, id string) error {
	if err := TxCheckRemoteProtection(ctx, tx, instanceID, id); err != nil {
		return err
	}
	return deleteBackupRow(ctx, tx, instanceID, id)
}

func deleteBackupRow(ctx context.Context, ex execer, instanceID, id string) error {
	if _, err := ex.ExecContext(ctx, deleteBackup, id, instanceID); err != nil {
		return fmt.Errorf("delete backup %s: %w", id, err)
	}
	return nil
}

// ListBackups returns an instance's archives, newest first, one keyset page at a time
// (ADR-035): created_at with id breaking the tie, since two archives can share a second.
func (db *DB) ListBackups(
	ctx context.Context, instanceID, beforeCreatedAt, beforeID string, limit int,
) ([]Backup, error) {
	where := "instance_id = ?"
	args := []any{instanceID}
	if beforeCreatedAt != "" {
		where += " AND (created_at < ? OR (created_at = ? AND id < ?))"
		args = append(args, beforeCreatedAt, beforeCreatedAt, beforeID)
	}
	args = append(args, limit)

	rows, err := db.Reader.QueryContext(ctx, fmt.Sprintf(
		`SELECT %s FROM backups WHERE %s ORDER BY created_at DESC, id DESC LIMIT ?`,
		backupColumns, where), args...)
	if err != nil {
		return nil, fmt.Errorf("list backups for instance %s: %w", instanceID, err)
	}
	defer func() { _ = rows.Close() }()

	out := []Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, fmt.Errorf("scan backup: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list backups for instance %s: %w", instanceID, err)
	}
	return out, nil
}

// LastBackupTimes returns, for each instance, when a consistent archive last held its world:
// the newest one taken or confirmed by a later archive. A hot copy is left out: it is
// best-effort, so it must not stand in for the backup a schedule owes. An instance absent from
// the map has no consistent archive on record.
func (db *DB) LastBackupTimes(ctx context.Context) (map[string]time.Time, error) {
	rows, err := db.Reader.QueryContext(ctx, `SELECT instance_id, MAX(`+freshness+`)
		FROM backups WHERE consistent GROUP BY instance_id`)
	if err != nil {
		return nil, fmt.Errorf("read last backup times: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]time.Time{}
	for rows.Next() {
		var instanceID, at string
		if err := rows.Scan(&instanceID, &at); err != nil {
			return nil, fmt.Errorf("scan last backup time: %w", err)
		}
		t, err := ParseTime(at)
		if err != nil {
			return nil, fmt.Errorf("parse last backup time: %w", err)
		}
		out[instanceID] = t
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read last backup times: %w", err)
	}
	return out, nil
}
