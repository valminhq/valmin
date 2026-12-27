package store

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/mods/source"
)

func TestSavedSetupBackupLinkAndArtifactReferences(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedUser(t, db, "admin")
	seedInstance(t, db, "server-a", 28000)
	seedInstance(t, db, "server-b", 28010)

	for _, b := range []Backup{
		{ID: "good", InstanceID: "server-a", Path: "/tmp/good", SHA256: "hash", WorldName: "Worldserver-a", Trigger: TriggerManual, Consistent: true},
		{ID: "hot", InstanceID: "server-a", Path: "/tmp/hot", SHA256: "hash", WorldName: "Worldserver-a", Trigger: TriggerManual},
		{ID: "foreign", InstanceID: "server-b", Path: "/tmp/foreign", SHA256: "hash", WorldName: "Worldserver-b", Trigger: TriggerManual, Consistent: true},
	} {
		if err := db.CreateBackup(t.Context(), &b); err != nil {
			t.Fatalf("CreateBackup(%s): %v", b.ID, err)
		}
	}

	for _, id := range []string{"hot", "foreign", "missing"} {
		s := &SavedSetup{
			ID:           id,
			InstanceID:   "server-a",
			Name:         "Working",
			CreatedBy:    "admin",
			SnapshotJSON: "{}",
			BackupID:     id,
		}
		if err := db.SaveSetup(t.Context(), s, nil); !errors.Is(err, ErrInvalidSetupBackup) {
			t.Errorf("SaveSetup(%s) = %v, want ErrInvalidSetupBackup", id, err)
		}
	}
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ref := SetupArtifactRef{FullName: "same-name", Source: "hexium", Version: "1.0.0", Kind: "files", SHA256: digest}
	for _, id := range []string{"first", "second"} {
		s := &SavedSetup{
			ID: id, InstanceID: "server-a", Name: "Working", CreatedBy: "admin",
			GameBuildID: "build", WorldName: "Worldserver-a", SnapshotJSON: "{}", BackupID: "good",
		}
		if err := db.SaveSetup(t.Context(), s, []SetupArtifactRef{ref}); err != nil {
			t.Fatalf("SaveSetup(%s): %v", id, err)
		}
	}
	list, err := db.ListSetups(t.Context(), "server-a")
	if err != nil || len(list) != 2 {
		t.Fatalf("ListSetups = %+v, %v, want two", list, err)
	}
	one, refs, err := db.SetupByID(t.Context(), "server-a", "first")
	if err != nil || one == nil || one.BackupID != "good" || len(refs) != 1 || refs[0] != ref {
		t.Fatalf("SetupByID = %+v, %+v, %v", one, refs, err)
	}
	foreign, _, err := db.SetupByID(t.Context(), "server-b", "first")
	if err != nil || foreign != nil {
		t.Fatalf("foreign SetupByID = %+v, %v", foreign, err)
	}
	pinned, err := db.BackupPinned(t.Context(), "server-a", "good")
	if err != nil || !pinned {
		t.Fatalf("BackupPinned = %v, %v", pinned, err)
	}
	if err := db.DeleteBackup(t.Context(), "server-a", "good"); err == nil {
		t.Fatal("DeleteBackup removed a linked backup")
	}
	if err := db.DeleteSetup(t.Context(), "server-a", "first"); err != nil {
		t.Fatalf("DeleteSetup(first): %v", err)
	}
	referenced, err := db.ReferencedSetupArtifacts(t.Context())
	if err != nil || !referenced[digest] {
		t.Fatalf("ReferencedSetupArtifacts = %+v, %v", referenced, err)
	}
	pinned, err = db.BackupPinned(t.Context(), "server-a", "good")
	if err != nil || !pinned {
		t.Fatalf("remaining setup lost backup link: %v, %v", pinned, err)
	}
	if err := db.DeleteSetup(t.Context(), "server-a", "second"); err != nil {
		t.Fatalf("DeleteSetup(second): %v", err)
	}
	referenced, err = db.ReferencedSetupArtifacts(t.Context())
	if err != nil || referenced[digest] {
		t.Fatalf("orphan digest still referenced: %+v, %v", referenced, err)
	}
	pinned, err = db.BackupPinned(t.Context(), "server-a", "good")
	if err != nil || pinned {
		t.Fatalf("BackupPinned after delete = %v, %v", pinned, err)
	}
	if err := db.DeleteBackup(t.Context(), "server-a", "good"); err != nil {
		t.Fatalf("DeleteBackup after unlink: %v", err)
	}
	if err := db.DeleteSetup(t.Context(), "server-a", "second"); !errors.Is(err, ErrSetupNotFound) {
		t.Errorf("second DeleteSetup = %v, want ErrSetupNotFound", err)
	}
}

func TestSavedSetupRestoreStateIsExact(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "server", 28000)
	old := InstanceMod{
		InstanceID: "server", FullName: "old", Source: source.Thunderstore,
		Version: "1.0.0", InstalledAs: InstalledExplicit, Side: SideUnknown,
		Enabled: true, FileManifest: "[]",
	}
	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := TxUpsertInstanceMods(t.Context(), tx, []InstanceMod{old}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	mods := []InstanceMod{
		{
			InstanceID: "server", FullName: "denikson-BepInExPack_Valheim", Source: source.Hexium,
			Version: "5.4.1", InstalledAs: InstalledExplicit, Side: "server_only",
			Enabled: true, Locked: true, FileManifest: "[]",
		},
		{
			InstanceID: "server", FullName: "disabled", Source: source.Thunderstore,
			Version: "2.0.0", InstalledAs: InstalledDependency, Side: "client_optional",
			Enabled: false, Locked: true, FileManifest: "[]",
		},
	}
	launch := InstanceLaunch{
		ServerName: "Restored", Password: "ignore-this",
		Public: true, Crossplay: true, MemLimitMB: 8192,
	}
	backup := BackupPolicy{KeepCold: 7, KeepHot: 8, OnRestart: true}
	tx, err = db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := TxApplySetupState(
		t.Context(),
		tx,
		"server",
		mods,
		&SetupSettings{Launch: launch, Backup: backup},
	); err != nil {
		t.Fatalf("TxApplySetupState: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	inst, err := db.InstanceByID(t.Context(), "server")
	if err != nil || inst == nil {
		t.Fatalf("InstanceByID = %+v, %v", inst, err)
	}
	if inst.WorldName != "Worldserver" || inst.ServerName != "Restored" ||
		!inst.Modded || inst.BepInExVersion == nil || *inst.BepInExVersion != "5.4.1" ||
		inst.RestartRequired || !inst.PendingRestart || inst.BackupKeepCold != 7 || inst.BackupKeepHot != 8 ||
		!inst.BackupOnRestart {
		t.Errorf("restored instance = %+v", inst)
	}
	var password string
	if err := db.Reader.QueryRowContext(t.Context(), "SELECT password FROM instances WHERE id = ?", "server").
		Scan(&password); err != nil {
		t.Fatal(err)
	}
	if password != "v1.k.n.ct" {
		t.Errorf("password = %q, want original encrypted value", password)
	}
	got, err := db.InstanceMods(t.Context(), "server")
	if err != nil || len(got) != 2 {
		t.Fatalf("InstanceMods = %+v, %v", got, err)
	}
	if got[1].FullName != "disabled" || got[1].Enabled || !got[1].Locked ||
		got[1].Side != "client_optional" || got[1].Source != source.Thunderstore {
		t.Errorf("disabled mod state = %+v", got[1])
	}
	if strings.Contains(got[0].FullName, "old") || strings.Contains(got[1].FullName, "old") {
		t.Errorf("old mod survived restore: %+v", got)
	}

	exec(t, db.Writer, "UPDATE instances SET state = 'running' WHERE id = ?", "server")
	tx, err = db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	err = TxApplySetupState(t.Context(), tx, "server", nil, &SetupSettings{Launch: launch, Backup: backup})
	_ = tx.Rollback()
	if !errors.Is(err, ErrInstanceNotStopped) {
		t.Errorf("running restore = %v, want ErrInstanceNotStopped", err)
	}
}

// TestSavedSetupConfigsAndAutomaticRetention asserts a setup's config files round-trip, count
// as referenced blobs, and that pruning keeps only the newest automatic setups and the spared
// one.
func TestSavedSetupConfigsAndAutomaticRetention(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "server-a", 28000)
	const digest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	configs := []SetupConfigRef{{File: "EWD/a.yaml", SHA256: digest, SizeBytes: 3}}
	for i, id := range []string{"auto-1", "auto-2", "auto-3", "manual"} {
		s := &SavedSetup{
			ID: id, InstanceID: "server-a", Name: id, SnapshotJSON: "{}",
			Automatic: id != "manual", ConfigsTruncated: true, Configs: configs,
			CreatedAt: time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC),
		}
		if err := db.SaveSetup(t.Context(), s, nil); err != nil {
			t.Fatalf("SaveSetup(%s): %v", id, err)
		}
	}
	one, _, err := db.SetupByID(t.Context(), "server-a", "auto-1")
	if err != nil || one == nil || !one.Automatic || !one.ConfigsTruncated ||
		!reflect.DeepEqual(one.Configs, configs) {
		t.Fatalf("SetupByID = %+v, %v", one, err)
	}
	referenced, err := db.ReferencedSetupArtifacts(t.Context())
	if err != nil || !referenced[digest] {
		t.Fatalf("ReferencedSetupArtifacts = %v, %v, want the config digest", referenced, err)
	}
	exec(t, db.Writer, `UPDATE instances SET setup_versions_kept = 1, setup_worlds_kept = 1`)
	if err := db.inTx(t.Context(), "prune", func(tx *sql.Tx) error {
		return TxPruneAutomaticSetups(t.Context(), tx, "server-a", "auto-1")
	}); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListSetups(t.Context(), "server-a")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, s := range list {
		ids = append(ids, s.ID)
	}
	if want := []string{"manual", "auto-3", "auto-1"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("setups after pruning = %v, want %v", ids, want)
	}
}

// TestPruneReleasesWorldBackupsPastTheWorldsKept asserts pruning keeps the world backup links of
// only the newest linked automatic setups, leaves manual and spared setups linked, and with no
// worlds kept releases every other link.
func TestPruneReleasesWorldBackupsPastTheWorldsKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		worlds int
		want   map[string]bool
	}{
		{worlds: 2, want: map[string]bool{"auto-1": true, "auto-3": true, "auto-4": true, "manual": true}},
		{worlds: 0, want: map[string]bool{"auto-1": true, "manual": true}},
	} {
		db := open(t)
		seedInstance(t, db, "server-a", 28000)
		ids := []string{"auto-1", "auto-2", "unlinked", "auto-3", "auto-4", "manual"}
		for i, id := range ids {
			s := &SavedSetup{
				ID: id, InstanceID: "server-a", Name: id, SnapshotJSON: "{}", Automatic: id != "manual",
				CreatedAt: time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC),
			}
			if id != "unlinked" {
				if err := db.CreateBackup(t.Context(), &Backup{
					ID: "world-" + id, InstanceID: "server-a", Path: "/tmp/" + id, SHA256: "hash",
					WorldName: "Worldserver-a", Trigger: TriggerPreUpdate, Consistent: true,
				}); err != nil {
					t.Fatal(err)
				}
				s.BackupID = "world-" + id
			}
			if err := db.SaveSetup(t.Context(), s, nil); err != nil {
				t.Fatalf("SaveSetup(%s): %v", id, err)
			}
		}
		exec(t, db.Writer, `UPDATE instances SET setup_worlds_kept = ?`, tc.worlds)
		if err := db.inTx(t.Context(), "prune", func(tx *sql.Tx) error {
			return TxPruneAutomaticSetups(t.Context(), tx, "server-a", "auto-1")
		}); err != nil {
			t.Fatal(err)
		}
		list, err := db.ListSetups(t.Context(), "server-a")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, s := range list {
			if s.BackupID != "" {
				got[s.ID] = true
			}
		}
		if len(list) != len(ids) || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("worlds %d: %d setups, linked %v, want %d setups, linked %v",
				tc.worlds, len(list), got, len(ids), tc.want)
		}
	}
}

// TestAModChangeEndsTheWaitForAWorldBackup asserts a setup stops waiting for a world backup once
// one of the instance's mods is added, removed, or changes registry, version or enabled state,
// and keeps waiting through changes to its side or lock.
func TestAModChangeEndsTheWaitForAWorldBackup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, change string
		ends         bool
	}{
		{"side", `UPDATE instance_mods SET side = 'client_required' WHERE full_name = 'Ns-A'`, false},
		{"lock", `UPDATE instance_mods SET locked = TRUE WHERE full_name = 'Ns-A'`, false},
		{"same version", `UPDATE instance_mods SET version = '1.0.0' WHERE full_name = 'Ns-A'`, false},
		{"version", `UPDATE instance_mods SET version = '2.0.0' WHERE full_name = 'Ns-A'`, true},
		{"registry", `UPDATE instance_mods SET source = 'hexium' WHERE full_name = 'Ns-A'`, true},
		{"enabled", `UPDATE instance_mods SET enabled = FALSE WHERE full_name = 'Ns-A'`, true},
		{"removed", `DELETE FROM instance_mods WHERE full_name = 'Ns-A'`, true},
		{"added", `INSERT INTO instance_mods (instance_id, full_name, version, installed_as, file_manifest,
			installed_at) VALUES ('server-a', 'Ns-B', '1.0.0', 'explicit', '[]', '2026-01-01T00:00:00Z')`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "server-a", 28000)
			exec(t, db.Writer, `INSERT INTO instance_mods (instance_id, full_name, version, installed_as,
				file_manifest, installed_at) VALUES ('server-a', 'Ns-A', '1.0.0', 'explicit', '[]', ?)`, Now())
			if err := db.SaveSetup(t.Context(), &SavedSetup{
				ID: "waiting", InstanceID: "server-a", Name: "waiting", SnapshotJSON: "{}", WorldPending: true,
			}, nil); err != nil {
				t.Fatal(err)
			}
			exec(t, db.Writer, tc.change)
			row, _, err := db.SetupByID(t.Context(), "server-a", "waiting")
			if err != nil || row == nil {
				t.Fatalf("SetupByID = %+v, %v", row, err)
			}
			if row.WorldPending == tc.ends {
				t.Errorf("after a %s change, waiting = %v, want %v", tc.name, row.WorldPending, !tc.ends)
			}
		})
	}
}

// TestAnotherGameBuildEndsTheWaitForAWorldBackup asserts a setup waits while its server stays on
// the game build it was saved on, and that another server's setups are left alone.
func TestAnotherGameBuildEndsTheWaitForAWorldBackup(t *testing.T) {
	t.Parallel()
	db := open(t)
	for i, id := range []string{"server-a", "server-b"} {
		seedInstance(t, db, id, 28000+10*i)
		if err := db.SaveSetup(t.Context(), &SavedSetup{
			ID: id + "-setup", InstanceID: id, Name: "waiting", SnapshotJSON: "{}",
			GameBuildID: "100", WorldPending: true,
		}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []struct {
		build   string
		waiting int
	}{{"100", 1}, {"200", 0}} {
		if err := db.inTx(t.Context(), "set build", func(tx *sql.Tx) error {
			return TxSetInstanceBuildID(t.Context(), tx, "server-a", step.build)
		}); err != nil {
			t.Fatal(err)
		}
		if rows, err := db.PendingSetups(t.Context(), "server-a"); err != nil || len(rows) != step.waiting {
			t.Errorf("on build %s, waiting = %+v, %v; want %d", step.build, rows, err, step.waiting)
		}
	}
	if rows, err := db.PendingSetups(t.Context(), "server-b"); err != nil || len(rows) != 1 {
		t.Errorf("the other server's waiting setups = %+v, %v; want 1", rows, err)
	}
}

// TestARestoreWithoutSettingsKeepsThem asserts a setup restore given no settings replaces the mod
// rows and marks the restart while every launch and backup setting stays as it was.
func TestARestoreWithoutSettingsKeepsThem(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "server", 28000)
	exec(t, db.Writer, `UPDATE instances SET server_name = 'Kept', mem_limit_mb = 6144, extra_args = '-x',
		backup_keep_cold = 9 WHERE id = 'server'`)
	mods := []InstanceMod{{
		InstanceID: "server", FullName: "Ns-One", Source: source.Thunderstore, Version: "1.0.0",
		InstalledAs: InstalledExplicit, Side: SideUnknown, Enabled: true, FileManifest: "[]",
	}}
	tx, err := db.Writer.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := TxApplySetupState(t.Context(), tx, "server", mods, nil); err != nil {
		_ = tx.Rollback()
		t.Fatalf("TxApplySetupState: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	inst, err := db.InstanceByID(t.Context(), "server")
	if err != nil || inst == nil {
		t.Fatalf("InstanceByID = %+v, %v", inst, err)
	}
	if inst.ServerName != "Kept" || inst.MemLimitMB != 6144 || inst.ExtraArgs == nil || *inst.ExtraArgs != "-x" ||
		inst.BackupKeepCold != 9 || !inst.PendingRestart {
		t.Errorf("instance after a restore without settings = %+v", inst)
	}
	if got, err := db.InstanceMods(t.Context(), "server"); err != nil || len(got) != 1 {
		t.Errorf("InstanceMods = %+v, %v, want the restored one", got, err)
	}
}

// TestSetupWorldBackupsListEveryBackup asserts a setup's world backups are every backup of its
// instance, newest first; that the setup list counts those taken under the same mods, consistent
// or not, plus the one it links; and that the backup list names the setup.
func TestSetupWorldBackupsListEveryBackup(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "server-a", 28000)
	seedInstance(t, db, "server-b", 28010)
	for i, b := range []struct {
		id, instance, worldMods string
	}{
		{"linked", "server-a", "other"},
		{"same-cold", "server-a", "mods"},
		{"same-hot", "server-a", "mods"},
		{"different", "server-a", "other"},
		{"unrecorded", "server-a", ""},
		{"foreign", "server-b", "mods"},
	} {
		exec(t, db.Writer, `UPDATE instances SET world_mods_fingerprint = NULLIF(?, '') WHERE id = ?`,
			b.worldMods, b.instance)
		row := Backup{
			ID: b.id, InstanceID: b.instance, Path: "/tmp/" + b.id, SHA256: "hash", WorldName: "World",
			Trigger: TriggerManual, Consistent: b.id == "linked" || b.id == "same-cold",
		}
		if err := db.CreateBackup(t.Context(), &row); err != nil {
			t.Fatalf("CreateBackup(%s): %v", b.id, err)
		}
		exec(t, db.Writer, `UPDATE backups SET created_at = ? WHERE id = ?`,
			FormatTime(time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC)), b.id)
	}
	setup := &SavedSetup{
		ID: "setup", InstanceID: "server-a", Name: "setup", SnapshotJSON: "{}",
		BackupID: "linked", ModsFingerprint: "mods",
	}
	if err := db.SaveSetup(t.Context(), setup, nil); err != nil {
		t.Fatal(err)
	}

	got, err := db.SetupWorldBackups(t.Context(), setup)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, b := range got {
		ids = append(ids, b.ID)
	}
	if want := []string{"unrecorded", "different", "same-hot", "same-cold", "linked"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("SetupWorldBackups = %v, want %v", ids, want)
	}
	list, err := db.ListSetups(t.Context(), "server-a")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSetups = %+v, %v", list, err)
	}
	if list[0].WorldBackups != 3 || !list[0].WorldBackupsNewest.Equal(got[2].CreatedAt) {
		t.Errorf("listed world backups = %d, newest %v, want 3, newest %v",
			list[0].WorldBackups, list[0].WorldBackupsNewest, got[2].CreatedAt)
	}
	matches, err := db.BackupSetupMatches(t.Context(), "server-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || len(matches["same-cold"]) != 1 || matches["same-cold"][0].ID != "setup" {
		t.Errorf("BackupSetupMatches = %+v, want the setup for same-cold and same-hot only", matches)
	}
}
