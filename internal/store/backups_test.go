package store

import (
	"database/sql"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup"
)

// worldCheckEpoch anchors the archive times these tests write, a minute apart.
var worldCheckEpoch = time.Date(2026, 10, 21, 19, 0, 0, 0, time.UTC)

// seedArchive records an archive taken minute minutes after worldCheckEpoch. A negative
// worldBytes leaves the size unmeasured; a non-empty attention flags it.
func seedArchive(
	t *testing.T, db *DB, id, trigger string, minute int, worldBytes int64, attention ...backup.Attention,
) {
	t.Helper()
	b := &Backup{
		ID: id, InstanceID: "i1", Path: "/srv/" + id + ".tar.gz", SizeBytes: 1, SHA256: "abc",
		WorldName: "Builders", Trigger: trigger, Consistent: true, WorldAttention: attention,
	}
	if worldBytes >= 0 {
		b.WorldBytes = &worldBytes
	}
	if err := db.CreateBackup(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	at := FormatTime(worldCheckEpoch.Add(time.Duration(minute) * time.Minute))
	exec(t, db.Writer, `UPDATE backups SET created_at = ? WHERE id = ?`, at, id)
	if SnapshotTrigger(trigger) {
		exec(t, db.Writer, `UPDATE instances SET world_snapshot_at = ? WHERE id = 'i1'`, at)
	}
}

// recordArchive runs TxRecordArchive for b in its own transaction, with the backup
// BackupHoldingWorld finds for it, and returns the kept ID.
func recordArchive(t *testing.T, db *DB, b *Backup) string {
	t.Helper()
	held, err := db.BackupHoldingWorld(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	heldID := ""
	if held != nil {
		heldID = held.ID
	}
	return recordArchiveKeeping(t, db, b, heldID)
}

// recordArchiveKeeping runs TxRecordArchive for b in its own transaction, keeping heldID, and
// returns the kept ID.
func recordArchiveKeeping(t *testing.T, db *DB, b *Backup, heldID string) string {
	t.Helper()
	var kept string
	err := db.inTx(t.Context(), "record archive", func(tx *sql.Tx) error {
		var err error
		kept, err = TxRecordArchive(t.Context(), tx, b, heldID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return kept
}

// heldArchive is a new archive of the Builders world of i1 holding the files hashed "same",
// verified unless unverified is set.
func heldArchive(id, trigger string, unverified bool) *Backup {
	b := &Backup{
		ID: id, InstanceID: "i1", Path: "/srv/" + id + ".tar.gz", SizeBytes: 1, SHA256: id,
		WorldName: "Builders", Trigger: trigger, Consistent: true, ContentsSHA256: "same",
	}
	if !unverified {
		size := int64(1000)
		b.WorldBytes = &size
	}
	return b
}

// TestTxRecordArchiveKeepsTheBackupHoldingTheWorld asserts an archive whose files an existing
// backup already holds keeps that backup instead of being recorded, and is recorded otherwise.
func TestTxRecordArchiveKeepsTheBackupHoldingTheWorld(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing *Backup
		archive  *Backup
		kept     bool
	}{
		{
			"the same world keeps the existing backup",
			heldArchive("old", TriggerManual, false), heldArchive("new", TriggerScheduled, false), true,
		},
		{
			"a snapshot keeps an existing backup",
			heldArchive("old", TriggerManual, false), heldArchive("new", TriggerPreUpdate, true), true,
		},
		{
			"a snapshot keeps an existing snapshot",
			heldArchive("old", TriggerPreRestore, true), heldArchive("new", TriggerPreUpdate, true), true,
		},
		{
			"a verified archive refuses an unverified backup",
			heldArchive("old", TriggerPreUpdate, true), heldArchive("new", TriggerManual, false), false,
		},
		{"a hot copy never stands in", func() *Backup {
			b := heldArchive("old", TriggerManual, false)
			b.Consistent = false
			return b
		}(), heldArchive("new", TriggerManual, false), false},
		{"a hot copy keeps nothing", heldArchive("old", TriggerManual, false), func() *Backup {
			b := heldArchive("new", TriggerManual, false)
			b.Consistent = false
			return b
		}(), false},
		{"another world is not the same", func() *Backup {
			b := heldArchive("old", TriggerManual, false)
			b.WorldName = "Another"
			return b
		}(), heldArchive("new", TriggerManual, false), false},
		{"other files are not the same", func() *Backup {
			b := heldArchive("old", TriggerManual, false)
			b.ContentsSHA256 = "other"
			return b
		}(), heldArchive("new", TriggerManual, false), false},
		{
			"an archive without a contents hash is recorded",
			heldArchive("old", TriggerManual, false), func() *Backup {
				b := heldArchive("new", TriggerManual, false)
				b.ContentsSHA256 = ""
				return b
			}(), false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			if err := db.CreateBackup(t.Context(), tc.existing); err != nil {
				t.Fatal(err)
			}
			want := "new"
			if tc.kept {
				want = "old"
			}

			if got := recordArchive(t, db, tc.archive); got != want {
				t.Errorf("TxRecordArchive kept %q, want %q", got, want)
			}
			created, err := db.BackupByID(t.Context(), "i1", "new")
			if err != nil {
				t.Fatal(err)
			}
			if (created != nil) == tc.kept {
				t.Errorf("new archive recorded = %v, want %v", created != nil, !tc.kept)
			}
			old, err := db.BackupByID(t.Context(), "i1", "old")
			if err != nil || old == nil {
				t.Fatalf("BackupByID(old) = %+v, %v", old, err)
			}
			if (old.ConfirmedAt != nil) != tc.kept {
				t.Errorf("existing backup confirmed_at = %v, want set %v", old.ConfirmedAt, tc.kept)
			}
		})
	}
}

// TestTxRecordArchiveKeptBySnapshotRestartsTheWorldCheck asserts a snapshot that keeps an
// existing backup fills in its unknown mods and game build and restarts the world comparison,
// leaving that backup out of it, while a later backup that keeps it again brings it back as the baseline.
func TestTxRecordArchiveKeptBySnapshotRestartsTheWorldCheck(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	if err := db.CreateBackup(t.Context(), heldArchive("old", TriggerManual, false)); err != nil {
		t.Fatal(err)
	}
	exec(t, db.Writer, `UPDATE instances SET world_mods_fingerprint = 'played', world_game_build = '100'
		WHERE id = 'i1'`)
	if _, _, ok, err := db.WorldBaseline(t.Context(), "i1", "Builders"); err != nil || !ok {
		t.Fatalf("WorldBaseline before the snapshot = %v, %v, want the existing backup", ok, err)
	}

	if got := recordArchive(t, db, heldArchive("snap", TriggerPreUpdate, true)); got != "old" {
		t.Fatalf("TxRecordArchive kept %q, want old", got)
	}

	old, err := db.BackupByID(t.Context(), "i1", "old")
	if err != nil || old == nil {
		t.Fatalf("BackupByID(old) = %+v, %v", old, err)
	}
	if old.ModsFingerprint != "played" {
		t.Errorf("kept backup records mods %q, want the world's \"played\"", old.ModsFingerprint)
	}
	if old.GameBuild != "100" {
		t.Errorf("kept backup records build %q, want the world's 100", old.GameBuild)
	}
	if _, _, ok, err := db.WorldBaseline(t.Context(), "i1", "Builders"); err != nil || ok {
		t.Errorf("WorldBaseline after the snapshot = %v, %v, want none", ok, err)
	}
	exec(t, db.Writer, `UPDATE instances SET world_game_build = '200' WHERE id = 'i1'`)
	if got := recordArchive(t, db, heldArchive("next", TriggerScheduled, false)); got != "old" {
		t.Fatalf("TxRecordArchive kept %q, want old", got)
	}
	if old, err = db.BackupByID(t.Context(), "i1", "old"); err != nil || old.GameBuild != "100" {
		t.Errorf("a backup kept again = %+v, %v, want the build it recorded, 100", old, err)
	}
	if _, _, ok, err := db.WorldBaseline(t.Context(), "i1", "Builders"); err != nil || !ok {
		t.Errorf("WorldBaseline once a backup found the world current again = %v, %v, want old", ok, err)
	}
}

// TestTxRecordArchiveQueuesTheKeptBackupOnce asserts a kept backup that was never uploaded is
// queued for upload, and only once however often it is kept.
func TestTxRecordArchiveQueuesTheKeptBackupOnce(t *testing.T) {
	t.Parallel()
	db, instanceID := remoteBackupFixture(t)
	old := heldArchive("old", TriggerManual, false)
	old.InstanceID = instanceID
	if err := db.CreateBackup(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	exec(t, db.Writer, `UPDATE instances SET remote_backup_enabled = TRUE WHERE id = ?`, instanceID)

	for _, id := range []string{"first", "second"} {
		b := heldArchive(id, TriggerScheduled, false)
		b.InstanceID = instanceID
		if got := recordArchive(t, db, b); got != "old" {
			t.Fatalf("TxRecordArchive(%s) kept %q, want old", id, got)
		}
	}
	var copies int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM remote_copies WHERE backup_id = 'old'`).Scan(&copies); err != nil {
		t.Fatal(err)
	}
	if copies != 1 {
		t.Errorf("remote copies of the kept backup = %d, want 1", copies)
	}

	exec(t, db.Writer, `UPDATE remote_copies SET status = 'failed' WHERE backup_id = 'old'`)
	b := heldArchive("third", TriggerScheduled, false)
	b.InstanceID = instanceID
	recordArchive(t, db, b)
	var status string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT status FROM remote_copies WHERE backup_id = 'old'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Errorf("failed upload of the kept backup is %q after keeping it again, want pending", status)
	}
}

// TestTxRecordArchiveKeepsForTheOperator asserts an archive to be kept leaves the backup that holds
// the world kept, whether that is a new one or an earlier one, and that an archive nobody asked to
// keep does not release an earlier one that is.
func TestTxRecordArchiveKeepsForTheOperator(t *testing.T) {
	for _, tc := range []struct {
		name string
		// earlier is whether the backup already holding the world is kept, nil when there is none.
		earlier *bool
		keep    bool
		want    bool
	}{
		{"a new backup", nil, false, false},
		{"a new backup to keep", nil, true, true},
		{"an earlier backup", new(false), false, false},
		{"an earlier backup to keep", new(false), true, true},
		{"an earlier kept backup", new(true), false, true},
		{"an earlier kept backup to keep", new(true), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			wantID := "new"
			if tc.earlier != nil {
				old := heldArchive("old", TriggerManual, false)
				old.Kept = *tc.earlier
				if err := db.CreateBackup(t.Context(), old); err != nil {
					t.Fatal(err)
				}
				wantID = "old"
			}
			archive := heldArchive("new", TriggerManual, false)
			archive.Kept = tc.keep

			id := recordArchive(t, db, archive)

			if id != wantID {
				t.Fatalf("TxRecordArchive = %q, want %q", id, wantID)
			}
			got, err := db.BackupByID(t.Context(), "i1", id)
			if err != nil || got == nil {
				t.Fatalf("BackupByID(%s) = %+v, %v", id, got, err)
			}
			if got.Kept != tc.want {
				t.Errorf("backup %s kept = %v, want %v", id, got.Kept, tc.want)
			}
		})
	}
}

// TestTxRecordArchiveRecordsWhenTheHeldBackupIsGone asserts an archive is recorded when the
// backup found holding its world was deleted before the finish.
func TestTxRecordArchiveRecordsWhenTheHeldBackupIsGone(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)

	if got := recordArchiveKeeping(t, db, heldArchive("new", TriggerManual, false), "deleted"); got != "new" {
		t.Errorf("TxRecordArchive kept %q, want the new archive recorded", got)
	}
	if b, err := db.BackupByID(t.Context(), "i1", "new"); err != nil || b == nil {
		t.Errorf("BackupByID(new) = %+v, %v, want it recorded", b, err)
	}
}

// TestTxPruneBackupSparesABackupKeptSinceSelection asserts retention leaves an archive a later
// one found still holding the world after retention read it, or that the operator has kept since,
// and removes one that reads as it did then.
func TestTxPruneBackupSparesABackupKeptSinceSelection(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	seedArchive(t, db, "kept", TriggerScheduled, 0, 1000)
	seedArchive(t, db, "unchanged", TriggerScheduled, 1, 1000)
	confirmed := FormatTime(worldCheckEpoch.Add(5 * time.Minute))
	exec(t, db.Writer, `UPDATE backups SET confirmed_at = ? WHERE id = 'unchanged'`, confirmed)
	seedArchive(t, db, "chosen", TriggerScheduled, 2, 1000)
	exec(t, db.Writer, `UPDATE backups SET kept = TRUE WHERE id = 'chosen'`)
	read := map[string]string{"kept": "", "unchanged": confirmed, "chosen": ""}
	exec(t, db.Writer, `UPDATE backups SET confirmed_at = ? WHERE id = 'kept'`,
		FormatTime(worldCheckEpoch.Add(10*time.Minute)))

	err := db.inTx(t.Context(), "prune", func(tx *sql.Tx) error {
		for id, was := range read {
			if err := TxPruneBackup(t.Context(), tx, "i1", id, was); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"kept": true, "unchanged": false, "chosen": true} {
		b, err := db.BackupByID(t.Context(), "i1", id)
		if err != nil {
			t.Fatal(err)
		}
		if (b != nil) != want {
			t.Errorf("backup %s still catalogued = %v, want %v", id, b != nil, want)
		}
	}
}

// TestKeptBackupCountsAsTheNewest asserts a backup confirmed by a later archive counts from that
// moment for the last backup time and for which archive the world check reports.
func TestKeptBackupCountsAsTheNewest(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	seedArchive(t, db, "good", TriggerScheduled, 0, 1000)
	seedArchive(t, db, "bad", TriggerScheduled, 1, 300, damaged)
	confirmed := worldCheckEpoch.Add(5 * time.Minute)
	exec(t, db.Writer, `UPDATE backups SET confirmed_at = ? WHERE id = 'good'`, FormatTime(confirmed))

	last, err := db.LastBackupTimes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !last["i1"].Equal(confirmed) {
		t.Errorf("LastBackupTimes = %v, want the confirmation at %v", last["i1"], confirmed)
	}
	flagged, err := db.FlaggedLatest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(flagged) != 0 {
		t.Errorf("FlaggedLatest = %+v, want nothing once the passing backup was confirmed later", flagged)
	}
}

var damaged = backup.Attention{Code: backup.AttentionChunkMissing, Message: "a chunk is missing"}

func TestBackupRoundTripsTheWorldCheck(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	seedArchive(t, db, "b1", TriggerManual, 0, 4096, damaged)
	seedArchive(t, db, "b2", TriggerManual, 1, -1)

	b1, err := db.BackupByID(t.Context(), "i1", "b1")
	if err != nil {
		t.Fatal(err)
	}
	if b1.WorldBytes == nil || *b1.WorldBytes != 4096 || len(b1.WorldAttention) != 1 ||
		b1.WorldAttention[0] != damaged {
		t.Errorf("b1 read back as bytes=%v attention=%+v", b1.WorldBytes, b1.WorldAttention)
	}
	b2, err := db.BackupByID(t.Context(), "i1", "b2")
	if err != nil {
		t.Fatal(err)
	}
	if b2.WorldBytes != nil || b2.WorldAttention != nil {
		t.Errorf("an unmeasured archive read back as bytes=%v attention=%+v", b2.WorldBytes, b2.WorldAttention)
	}
}

func TestWorldBaseline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		seed   func(t *testing.T, db *DB)
		want   int64
		wantOK bool
	}{
		{"the newest archive that passed", func(t *testing.T, db *DB) {
			seedArchive(t, db, "old", TriggerScheduled, 0, 100)
			seedArchive(t, db, "new", TriggerScheduled, 1, 200)
		}, 200, true},
		// A broken world archived every day stays compared against the last one that passed,
		// rather than becoming its own baseline.
		{"flagged archives are skipped", func(t *testing.T, db *DB) {
			seedArchive(t, db, "good", TriggerScheduled, 0, 1000)
			seedArchive(t, db, "bad1", TriggerScheduled, 1, 300, damaged)
			seedArchive(t, db, "bad2", TriggerScheduled, 2, 300, damaged)
		}, 1000, true},
		{"unmeasured archives are skipped", func(t *testing.T, db *DB) {
			seedArchive(t, db, "measured", TriggerScheduled, 0, 1000)
			seedArchive(t, db, "legacy", TriggerScheduled, 1, -1)
		}, 1000, true},
		// Restore, import, mod updates and world tools take a snapshot first: the world changed
		// on purpose, so nothing before it is a fair comparison.
		{"a snapshot starts the comparison again", func(t *testing.T, db *DB) {
			seedArchive(t, db, "before", TriggerScheduled, 0, 1000)
			seedArchive(t, db, "snap", TriggerPreUpdate, 1, -1)
		}, 0, false},
		{"archives after the snapshot count", func(t *testing.T, db *DB) {
			seedArchive(t, db, "before", TriggerScheduled, 0, 1000)
			seedArchive(t, db, "snap", TriggerPreRestore, 1, -1)
			seedArchive(t, db, "after", TriggerManual, 2, 400)
		}, 400, true},
		{"an acknowledged archive passes", func(t *testing.T, db *DB) {
			seedArchive(t, db, "good", TriggerScheduled, 0, 1000)
			seedArchive(t, db, "reset", TriggerScheduled, 1, 300, damaged)
			if ok, err := db.AcknowledgeWorld(t.Context(), "i1", "reset", nil); err != nil || !ok {
				t.Fatalf("AcknowledgeWorld = %v, %v", ok, err)
			}
		}, 300, true},
		{"no archives", func(*testing.T, *DB) {}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			tc.seed(t, db)
			got, _, ok, err := db.WorldBaseline(t.Context(), "i1", "Builders")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("WorldBaseline = %d, %v, want %d, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestWorldBaselineIgnoresAnotherWorld(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	seedArchive(t, db, "b1", TriggerScheduled, 0, 1000)

	if _, _, ok, err := db.WorldBaseline(t.Context(), "i1", "Another"); err != nil || ok {
		t.Errorf("WorldBaseline(Another) = %v, %v, want no baseline", ok, err)
	}
}

func TestAcknowledgeWorldReportsAnUnknownArchive(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	if ok, err := db.AcknowledgeWorld(t.Context(), "i1", "missing", nil); err != nil || ok {
		t.Errorf("AcknowledgeWorld(missing) = %v, %v, want false", ok, err)
	}
}

func TestFlaggedLatestIsTheNewestArchiveOnly(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	seedArchive(t, db, "bad", TriggerScheduled, 0, 300, damaged)
	seedArchive(t, db, "snap", TriggerPreUpdate, 1, -1)

	got, err := db.FlaggedLatest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got["i1"].ID != "bad" {
		t.Fatalf("FlaggedLatest = %+v, want the flagged archive, a later snapshot not hiding it", got)
	}

	seedArchive(t, db, "good", TriggerScheduled, 2, 300)
	if got, err = db.FlaggedLatest(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("FlaggedLatest = %+v, %v, want nothing once a newer archive passed", got, err)
	}
}

// TestCreateBackupRecordsTheWorldsMods asserts a new backup records the mods its instance's world
// was last played with, none when those are unknown, whatever the caller set on the row.
func TestCreateBackupRecordsTheWorldsMods(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	unknown := &Backup{
		ID: "unknown", InstanceID: "i1", Path: "/srv/unknown.tar.gz", SHA256: "abc",
		WorldName: "Builders", Trigger: TriggerManual, ModsFingerprint: "ignored",
	}
	if err := db.CreateBackup(t.Context(), unknown); err != nil {
		t.Fatal(err)
	}
	exec(t, db.Writer, `UPDATE instances SET world_mods_fingerprint = 'played' WHERE id = 'i1'`)
	played := *unknown
	played.ID, played.Path = "played", "/srv/played.tar.gz"
	if err := db.CreateBackup(t.Context(), &played); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]string{"unknown": "", "played": "played"} {
		b, err := db.BackupByID(t.Context(), "i1", id)
		if err != nil || b == nil {
			t.Fatalf("BackupByID(%s) = %+v, %v", id, b, err)
		}
		if b.ModsFingerprint != want {
			t.Errorf("backup %s records mods %q, want %q", id, b.ModsFingerprint, want)
		}
	}
}

// TestCreateBackupSaysWhyAWorldWasNotChecked asserts an archive nothing measured is recorded as
// unchecked with a reason whatever its trigger, and a measured one as what its check found.
func TestCreateBackupSaysWhyAWorldWasNotChecked(t *testing.T) {
	t.Parallel()
	size := int64(1000)
	for _, tc := range []struct {
		name       string
		trigger    string
		worldBytes *int64
		unchecked  string
		attention  []backup.Attention
		want       backup.CheckResult
		reason     string
	}{
		{"a pre-restore copy", TriggerPreRestore, nil, "", nil, backup.CheckUnchecked, "safety copy"},
		{"a pre-update copy", TriggerPreUpdate, nil, "", nil, backup.CheckUnchecked, "safety copy"},
		{"a pre-import copy", TriggerPreImport, nil, "", nil, backup.CheckUnchecked, "safety copy"},
		{"a clone's first backup", TriggerManual, nil, "", nil, backup.CheckUnchecked, "made without a check"},
		{"an unknown format", TriggerScheduled, &size, "Version 43.", nil, backup.CheckUnchecked, "Version 43."},
		{"a checked world", TriggerScheduled, &size, "", nil, backup.CheckPassed, ""},
		{
			"a finding in an unknown format", TriggerScheduled, &size, "Version 43.",
			[]backup.Attention{damaged},
			backup.CheckAttention, "Version 43.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			b := heldArchive("b1", tc.trigger, true)
			b.WorldBytes, b.WorldUnchecked, b.WorldAttention = tc.worldBytes, tc.unchecked, tc.attention
			if err := db.CreateBackup(t.Context(), b); err != nil {
				t.Fatal(err)
			}

			got, err := db.BackupByID(t.Context(), "i1", "b1")
			if err != nil || got == nil {
				t.Fatalf("BackupByID = %+v, %v", got, err)
			}
			if got.WorldCheck() != tc.want || got.WorldUnchecked != tc.reason {
				t.Errorf("read back as %s because %q, want %s because %q",
					got.WorldCheck(), got.WorldUnchecked, tc.want, tc.reason)
			}
		})
	}
}

// TestTxRecordArchiveGivesTheKeptBackupItsCheck asserts a checked archive of an unchanged world
// hands its result to the unchecked backup kept in its place, and to that backup's remote copy.
// A finding the kept backup already carries stays, and any other kept backup keeps the result it
// has, so an acknowledged finding does not return.
func TestTxRecordArchiveGivesTheKeptBackupItsCheck(t *testing.T) {
	t.Parallel()
	const reason = "Version 43."
	for _, tc := range []struct {
		name               string
		held, fresh        string
		heldAttention      []backup.Attention
		freshAttention     []backup.Attention
		want               backup.CheckResult
		flagged, unchecked bool
	}{
		{"a pass", reason, "", nil, nil, backup.CheckPassed, false, false},
		{"a finding", reason, "", nil, []backup.Attention{damaged}, backup.CheckAttention, true, false},
		{
			"a pass on a backup with a finding", reason, "",
			[]backup.Attention{damaged},
			nil, backup.CheckAttention, true, false,
		},
		{"another unchecked archive", reason, "Version 44.", nil, nil, backup.CheckUnchecked, false, true},
		{
			"a finding on a backup already checked", "", "",
			nil,
			[]backup.Attention{damaged},
			backup.CheckPassed, false, false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, instanceID := remoteBackupFixture(t)
			held := heldArchive("old", TriggerScheduled, false)
			held.InstanceID, held.WorldUnchecked, held.WorldAttention = instanceID, tc.held, tc.heldAttention
			if err := db.CreateBackup(t.Context(), held); err != nil {
				t.Fatal(err)
			}
			if _, err := db.QueueRemoteCopy(t.Context(), instanceID, "old", nil); err != nil {
				t.Fatal(err)
			}
			fresh := heldArchive("new", TriggerScheduled, false)
			fresh.InstanceID, fresh.WorldUnchecked, fresh.WorldAttention = instanceID, tc.fresh, tc.freshAttention

			if got := recordArchive(t, db, fresh); got != "old" {
				t.Fatalf("TxRecordArchive kept %q, want old", got)
			}
			got, err := db.BackupByID(t.Context(), instanceID, "old")
			if err != nil || got == nil {
				t.Fatalf("BackupByID = %+v, %v", got, err)
			}
			if got.WorldCheck() != tc.want {
				t.Errorf("the kept backup reads %s, want %s", got.WorldCheck(), tc.want)
			}
			copies, err := db.ListRemoteCopies(t.Context(), instanceID, "", "", 10)
			if err != nil || len(copies) != 1 {
				t.Fatalf("remote copies = %+v, %v, want one", copies, err)
			}
			if c := copies[0]; c.WorldFlagged != tc.flagged || c.WorldUnchecked != tc.unchecked {
				t.Errorf("the copy reads flagged %v unchecked %v, want %v and %v",
					c.WorldFlagged, c.WorldUnchecked, tc.flagged, tc.unchecked)
			}
		})
	}
}

// TestFlaggedLatestIsNotClearedByAnUncheckedArchive asserts a later archive clears a flagged one
// only when its own check says at least as much, and that the newest flagged one is reported.
func TestFlaggedLatestIsNotClearedByAnUncheckedArchive(t *testing.T) {
	t.Parallel()
	type archive struct{ flagged, unchecked bool }
	flagged, unread, passed := archive{flagged: true}, archive{unchecked: true}, archive{}
	flaggedUnread := archive{flagged: true, unchecked: true}
	for _, tc := range []struct {
		name     string
		archives []archive
		want     string
	}{
		{"an unchecked archive leaves it", []archive{flagged, unread}, "b0"},
		{"several unchecked archives leave it", []archive{flagged, unread, unread}, "b0"},
		{"a passing archive clears it", []archive{flagged, unread, passed}, ""},
		{"an unchecked archive clears an unchecked one", []archive{flaggedUnread, unread}, ""},
		{"the newest of two is reported", []archive{flagged, flagged, unread}, "b1"},
		{"the checked one outlasts the unchecked one", []archive{flagged, flaggedUnread, unread}, "b0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			for i, a := range tc.archives {
				var found []backup.Attention
				if a.flagged {
					found = []backup.Attention{damaged}
				}
				id := "b" + strconv.Itoa(i)
				seedArchive(t, db, id, TriggerScheduled, i, 1000, found...)
				if a.unchecked {
					exec(t, db.Writer, `UPDATE backups SET world_unchecked = 'Version 43.' WHERE id = ?`, id)
				}
			}

			got, err := db.FlaggedLatest(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got["i1"].ID != tc.want {
				t.Errorf("FlaggedLatest reports %q, want %q", got["i1"].ID, tc.want)
			}
		})
	}
}

// TestCreateBackupRecordsTheWorldsGameBuild asserts a backup records the build its instance's world
// was last played with, not the one now installed, and nothing while that is unknown.
func TestCreateBackupRecordsTheWorldsGameBuild(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "i1", 2456)
	exec(t, db.Writer, `UPDATE instances SET game_build_id = '200' WHERE id = 'i1'`)
	seedArchive(t, db, "unknown", TriggerManual, 0, 1000)
	exec(t, db.Writer, `UPDATE instances SET world_game_build = '100' WHERE id = 'i1'`)
	seedArchive(t, db, "played", TriggerManual, 1, 1000)

	for id, want := range map[string]string{"unknown": "", "played": "100"} {
		b, err := db.BackupByID(t.Context(), "i1", id)
		if err != nil || b == nil {
			t.Fatalf("BackupByID(%s) = %+v, %v", id, b, err)
		}
		if b.GameBuild != want {
			t.Errorf("backup %s records build %q, want %q", id, b.GameBuild, want)
		}
	}
}

// TestMigrationSaysWhichOldBackupsWereNotChecked asserts the upgrade gives a reason to every
// backup that was never measured and none to one that was.
func TestMigrationSaysWhichOldBackupsWereNotChecked(t *testing.T) {
	t.Parallel()
	db := migrateTo(t, 62)
	seedInstance(t, db, "i1", 2456)
	for id, b := range map[string]struct {
		trigger string
		bytes   any
	}{
		"snapshot": {TriggerPreUpdate, nil}, "old": {TriggerManual, nil}, "checked": {TriggerScheduled, 1000},
	} {
		exec(t, db.Writer, `INSERT INTO backups (id, instance_id, path, size_bytes, sha256, world_name,
			trigger, consistent, world_bytes, created_at) VALUES (?, 'i1', ?, 1, 'abc', 'Builders', ?, TRUE, ?, ?)`,
			id, "/srv/"+id, b.trigger, b.bytes, Now())
	}

	applyVersion(t, db, 63)

	for id, want := range map[string]string{
		"snapshot": "safety copy", "old": "made without a check", "checked": "",
	} {
		var reason string
		if err := db.Reader.QueryRowContext(t.Context(),
			`SELECT COALESCE(world_unchecked, '') FROM backups WHERE id = ?`, id).Scan(&reason); err != nil {
			t.Fatal(err)
		}
		if reason != want {
			t.Errorf("backup %s reads unchecked because %q, want %q", id, reason, want)
		}
	}
}

// TestBackupsRecordTheirWorldVersion asserts a backup keeps the version it was recorded with, one
// recorded without is listed as unread until it is given one, and a version is never replaced.
func TestBackupsRecordTheirWorldVersion(t *testing.T) {
	t.Parallel()
	db, instanceID := remoteBackupFixture(t)
	version := func(id string) int {
		t.Helper()
		b, err := db.BackupByID(t.Context(), instanceID, id)
		if err != nil || b == nil {
			t.Fatalf("BackupByID(%s) = %+v, %v", id, b, err)
		}
		if b.WorldVersion == nil {
			return -1
		}
		return *b.WorldVersion
	}
	unread := func() []string {
		t.Helper()
		list, err := db.BackupsWithoutWorldVersion(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(list))
		for i := range list {
			ids = append(ids, list[i].ID)
		}
		return ids
	}
	known, none := 42, 0
	for i, b := range []struct {
		id      string
		version *int
	}{{"old", nil}, {"known", &known}, {"none", &none}, {"new", nil}} {
		row := heldArchive(b.id, TriggerManual, false)
		row.InstanceID, row.ContentsSHA256, row.WorldVersion = instanceID, b.id, b.version
		if err := db.CreateBackup(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		exec(t, db.Writer, `UPDATE backups SET created_at = ? WHERE id = ?`,
			FormatTime(worldCheckEpoch.Add(time.Duration(i)*time.Minute)), b.id)
	}
	if got := unread(); !slices.Equal(got, []string{"new", "old"}) {
		t.Errorf("unread backups = %v, want new then old", got)
	}
	if version("known") != 42 || version("none") != 0 || version("old") != -1 {
		t.Errorf("versions = %d, %d, %d, want 42, 0 and unread", version("known"), version("none"), version("old"))
	}
	for _, id := range []string{"known", "new"} {
		if err := db.SetBackupWorldVersion(t.Context(), id, 37); err != nil {
			t.Fatal(err)
		}
	}
	if version("known") != 42 || version("new") != 37 {
		t.Errorf("versions = %d and %d, want 42 kept and 37 recorded", version("known"), version("new"))
	}

	// A later archive of the same files gives a kept backup the version it lacked.
	for _, given := range []int{41, 42} {
		fresh := heldArchive("fresh", TriggerManual, false)
		fresh.InstanceID, fresh.ContentsSHA256, fresh.WorldVersion = instanceID, "old", &given
		if got := recordArchive(t, db, fresh); got != "old" {
			t.Fatalf("TxRecordArchive kept %q, want old", got)
		}
		if version("old") != 41 {
			t.Errorf("the kept backup's version = %d, want 41", version("old"))
		}
	}
}

// TestNewestReadableBackup asserts which backup is offered to a game that reads worlds up to
// version 37, among backups taken a minute apart.
func TestNewestReadableBackup(t *testing.T) {
	type taken struct {
		id      string
		version *int
		change  func(b *Backup)
		// confirmed is how many minutes after the first backup a later archive confirmed this one,
		// 0 for never.
		confirmed int
	}
	for _, tc := range []struct {
		name    string
		backups []taken
		want    string
	}{
		{"none at all", nil, ""},
		{"the newest of those it reads", []taken{
			{id: "a", version: new(36)}, {id: "b", version: new(37)}, {id: "c", version: new(38)},
		}, "b"},
		{"only newer worlds", []taken{{id: "a", version: new(38)}}, ""},
		{"an unread version", []taken{{id: "a"}}, ""},
		{"a world stating no version", []taken{{id: "a", version: new(0)}}, ""},
		{"a best-effort copy", []taken{
			{id: "a", version: new(37), change: func(b *Backup) { b.Consistent = false }},
		}, ""},
		{"a world that needs a look", []taken{
			{id: "a", version: new(37), change: func(b *Backup) { b.WorldAttention = []backup.Attention{damaged} }},
		}, ""},
		{"another world", []taken{
			{id: "a", version: new(37), change: func(b *Backup) { b.WorldName = "Another" }},
		}, ""},
		{"another server", []taken{
			{id: "a", version: new(37), change: func(b *Backup) { b.InstanceID = "i2" }},
		}, ""},
		{"an older one confirmed later", []taken{
			{id: "a", version: new(37), confirmed: 5}, {id: "b", version: new(37)},
		}, "a"},
		{"two equally fresh", []taken{
			{id: "a", version: new(37), confirmed: 5},
			{id: "c", version: new(37), confirmed: 5},
			{id: "b", version: new(37), confirmed: 5},
		}, "c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "i1", 2456)
			seedInstance(t, db, "i2", 2466)
			for i, row := range tc.backups {
				b := heldArchive(row.id, TriggerManual, false)
				b.WorldVersion = row.version
				if row.change != nil {
					row.change(b)
				}
				if err := db.CreateBackup(t.Context(), b); err != nil {
					t.Fatal(err)
				}
				exec(t, db.Writer, `UPDATE backups SET created_at = ? WHERE id = ?`,
					FormatTime(worldCheckEpoch.Add(time.Duration(i)*time.Minute)), row.id)
				if row.confirmed > 0 {
					exec(t, db.Writer, `UPDATE backups SET confirmed_at = ? WHERE id = ?`,
						FormatTime(worldCheckEpoch.Add(time.Duration(row.confirmed)*time.Minute)), row.id)
				}
			}

			got, err := db.NewestReadableBackup(t.Context(), "i1", "Builders", 37)
			if err != nil {
				t.Fatal(err)
			}
			id := ""
			if got != nil {
				id = got.ID
			}
			if id != tc.want {
				t.Errorf("NewestReadableBackup = %q, want %q", id, tc.want)
			}
		})
	}
}
