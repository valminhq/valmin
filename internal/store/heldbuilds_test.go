package store

import (
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"
)

// runBuilds has server id run each of builds in turn, a moment apart.
func runBuilds(t *testing.T, db *DB, id string, builds ...string) {
	t.Helper()
	for _, build := range builds {
		if err := db.inTx(t.Context(), "run", func(tx *sql.Tx) error {
			return TxSetInstanceBuildID(t.Context(), tx, id, build)
		}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestHeldGameBuilds asserts a server keeps the last builds it ran before its current one, by when it left
// them and not by their numbers, as many as it asks for, and each server for itself.
func TestHeldGameBuilds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		kept int
		runs []string
		want []string
	}{
		{"never updated", 2, []string{"10"}, nil},
		{"updated once", 2, []string{"10", "20"}, []string{"10"}},
		{"more than it keeps", 2, []string{"10", "20", "30", "40"}, []string{"20", "30"}},
		{"gone back to an older one", 1, []string{"10", "30", "20"}, []string{"30"}},
		{"gone back to one it left", 2, []string{"10", "20", "10"}, []string{"20"}},
		{"left one again", 1, []string{"10", "20", "30", "10", "40"}, []string{"10"}},
		{"reinstalled", 2, []string{"10", "20", "20"}, []string{"10"}},
		{"keeps none", 0, []string{"10", "20", "30"}, nil},
		{"not a Steam build", 2, []string{"public", "20", "30"}, []string{"20"}},
		{"more than the default", 10, []string{"1", "2", "3", "4"}, []string{"1", "2", "3"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 28000)
			seedInstance(t, db, "b", 28010)
			runBuilds(t, db, "a", tt.runs...)
			runBuilds(t, db, "b", "77", "88")
			exec(t, db.Writer, `UPDATE instances SET game_builds_kept = ? WHERE id = 'a'`, tt.kept)
			// A server whose build is not known keeps the ones it left all the same.
			exec(t, db.Writer, `UPDATE instances SET game_build_id = NULL WHERE id = 'b'`)

			held, err := db.HeldGameBuilds(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(held["77"], []string{"b"}) {
				t.Errorf("the other server's build is kept for %v, want b", held["77"])
			}
			delete(held, "77")
			if got := slices.Sorted(maps.Keys(held)); !slices.Equal(got, tt.want) {
				t.Errorf("kept builds = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestPruneSparesTheSetupsOfHeldBuilds asserts pruning keeps, on each older build a server keeps, its newest
// automatic setup and the newest one with a world backup, whatever the other two counts are, and that they
// go once that build is no longer kept.
func TestPruneSparesTheSetupsOfHeldBuilds(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 28000)
	seedInstance(t, db, "b", 28010)
	exec(t, db.Writer, `UPDATE instances SET setup_versions_kept = 1, setup_worlds_kept = 0`)
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	save := func(id, build string, world bool) {
		t.Helper()
		created = created.Add(time.Hour)
		s := &SavedSetup{
			ID:           id,
			InstanceID:   "a",
			Name:         id,
			SnapshotJSON: "{}",
			GameBuildID:  build,
			Automatic:    true,
			CreatedAt:    created,
		}
		if world {
			s.BackupID = "world-" + id
			if err := db.CreateBackup(t.Context(), &Backup{
				ID: s.BackupID, InstanceID: "a", Path: "/tmp/" + id, SHA256: "hash", WorldName: "Worlda",
				Trigger: TriggerPreUpdate, Consistent: true,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.SaveSetup(t.Context(), s, nil); err != nil {
			t.Fatal(err)
		}
	}
	// left is each remaining setup and whether it still links its world.
	left := func() map[string]bool {
		t.Helper()
		if err := db.inTx(t.Context(), "prune", func(tx *sql.Tx) error {
			return TxPruneAutomaticSetups(t.Context(), tx, "a", "")
		}); err != nil {
			t.Fatal(err)
		}
		list, err := db.ListSetups(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for i := range list {
			got[list[i].ID] = list[i].BackupID != ""
		}
		return got
	}
	for _, s := range []struct {
		id, build string
		world     bool
	}{
		{"10-old", "10", true},
		{"10-new", "10", true},
		{"15-never-ran", "15", true},
		{"20-old", "20", true},
		{"20-world", "20", true},
		{"20-new", "20", false},
		{"30-old", "30", true},
		{"30-new", "30", true},
	} {
		save(s.id, s.build, s.world)
	}
	runBuilds(t, db, "a", "10", "20", "30")
	// What another server keeps says nothing about this one's setups.
	runBuilds(t, db, "b", "15", "16")

	want := map[string]bool{"10-new": true, "20-world": true, "20-new": false, "30-new": false}
	if got := left(); !maps.Equal(got, want) {
		t.Errorf("setups left = %v, want %v", got, want)
	}
	exec(t, db.Writer, `UPDATE instances SET game_builds_kept = 1`)
	delete(want, "10-new")
	if got := left(); !maps.Equal(got, want) {
		t.Errorf("setups left with one build kept = %v, want %v", got, want)
	}
	exec(t, db.Writer, `UPDATE instances SET game_builds_kept = 0`)
	if got, want := left(), map[string]bool{"30-new": false}; !maps.Equal(got, want) {
		t.Errorf("setups left with no build kept = %v, want %v", got, want)
	}
}

// TestAKeptSetupOutlastsRetention asserts a setup the operator keeps uses no slot of either count, keeps its
// world, holds the game build it was saved on though its server keeps no older one, is not deleted, and is
// treated like any other once it is no longer kept.
func TestAKeptSetupOutlastsRetention(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 28000)
	runBuilds(t, db, "a", "10", "20")
	exec(t, db.Writer, `UPDATE instances SET setup_versions_kept = 1, setup_worlds_kept = 1, game_builds_kept = 0`)
	for i, s := range []SavedSetup{
		{ID: "old", GameBuildID: "10"},
		{ID: "gone", GameBuildID: "20"},
		{ID: "newest", GameBuildID: "20"},
		{ID: "kept-newest", GameBuildID: "20", Kept: true},
	} {
		s.InstanceID, s.Name, s.SnapshotJSON, s.Automatic = "a", s.ID, "{}", true
		s.CreatedAt, s.BackupID = time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC), "world-"+s.ID
		if err := db.CreateBackup(t.Context(), &Backup{
			ID: s.BackupID, InstanceID: "a", Path: "/tmp/" + s.ID, SHA256: "hash", WorldName: "Worlda",
			Trigger: TriggerPreUpdate, Consistent: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveSetup(t.Context(), &s, nil); err != nil {
			t.Fatal(err)
		}
	}
	keep := func(id string, kept bool) {
		t.Helper()
		found, err := db.SetSetupKept(t.Context(), "a", id, kept, &AuditEntry{Action: AuditInstancesSetupsKeep})
		if err != nil || !found {
			t.Fatalf("keep %s: %v = %v, %v", id, kept, found, err)
		}
	}
	// linked is each setup left by the retention and whether it links its world.
	linked := func() map[string]bool {
		t.Helper()
		if err := db.inTx(t.Context(), "prune", func(tx *sql.Tx) error {
			return TxPruneAutomaticSetups(t.Context(), tx, "a", "")
		}); err != nil {
			t.Fatal(err)
		}
		list, err := db.ListSetups(t.Context(), "a")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for i := range list {
			got[list[i].ID] = list[i].BackupID != ""
		}
		return got
	}
	held := func() []string {
		t.Helper()
		builds, err := db.HeldGameBuilds(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(builds))
	}

	keep("old", true)
	if got, want := linked(), map[string]bool{
		"old":         true,
		"newest":      true,
		"kept-newest": true,
	}; !maps.Equal(
		got,
		want,
	) {
		t.Errorf("setups left = %v, want %v", got, want)
	}
	// The build the server runs is in use, not kept for a setup.
	if got := held(); !slices.Equal(got, []string{"10"}) {
		t.Errorf("kept builds = %v, want the kept setup's 10", got)
	}
	// One reason to keep the build is as good as two.
	exec(t, db.Writer, `UPDATE instances SET game_builds_kept = 1`)
	if builds, err := db.HeldGameBuilds(t.Context()); err != nil || !slices.Equal(builds["10"], []string{"a"}) {
		t.Errorf("build 10 is kept for %v, %v; want a, once", builds["10"], err)
	}
	exec(t, db.Writer, `UPDATE instances SET game_builds_kept = 0`)
	if err := db.DeleteSetup(t.Context(), "a", "old"); !errors.Is(err, ErrSetupKept) {
		t.Errorf("DeleteSetup of a kept setup = %v, want ErrSetupKept", err)
	}
	if found, err := db.SetSetupKept(t.Context(), "b", "old", false, &AuditEntry{}); err != nil || found {
		t.Errorf("another server's setup = %v, %v; want it not found", found, err)
	}

	keep("old", false)
	if got := held(); len(got) != 0 {
		t.Errorf("kept builds = %v once the setup is no longer kept, want none", got)
	}
	if got, want := linked(), map[string]bool{"newest": true, "kept-newest": true}; !maps.Equal(got, want) {
		t.Errorf("setups left = %v once no longer kept, want %v", got, want)
	}
}

// TestSetupsByGameBuild asserts each build lists the setups of every server saved on it, newest first, and
// one saved without a build is in none.
func TestSetupsByGameBuild(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 28000)
	seedInstance(t, db, "b", 28010)
	for i, s := range []SavedSetup{
		{ID: "first", InstanceID: "a", GameBuildID: "10"},
		{ID: "second", InstanceID: "b", GameBuildID: "10", Kept: true},
		{ID: "other", InstanceID: "a", GameBuildID: "20"},
		{ID: "none", InstanceID: "a"},
	} {
		s.Name, s.SnapshotJSON = "named "+s.ID, "{}"
		s.CreatedAt = time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC)
		if err := db.SaveSetup(t.Context(), &s, nil); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.SetupsByGameBuild(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]SetupName{
		"10": {{"second", "named second", "b", true}, {"first", "named first", "a", false}},
		"20": {{"other", "named other", "a", false}},
	}
	if !maps.EqualFunc(got, want, slices.Equal[[]SetupName]) {
		t.Errorf("setups = %v, want %v", got, want)
	}
}

// TestMigrationRecordsTheBuildsServersRan asserts an upgraded panel knows the builds its servers ran before
// from their setups, backups and finished game updates, by the newest of the three, and not the one they run
// now, and that a copy made to test an update keeps none.
func TestMigrationRecordsTheBuildsServersRan(t *testing.T) {
	t.Parallel()
	db := migrateTo(t, 66)
	seedInstance(t, db, "a", 28000)
	seedInstance(t, db, "b", 28010)
	exec(t, db.Writer, `UPDATE instances SET game_build_id = '30' WHERE id = 'a'`)
	at := func(day int) string { return FormatTime(time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC)) }
	for id, s := range map[string]struct {
		build string
		day   int
	}{"s1": {"10", 1}, "s2": {"20", 2}, "s3": {"30", 5}, "s4": {"", 6}, "s5": {"public", 7}} {
		exec(t, db.Writer, `INSERT INTO saved_setups (id, instance_id, name, created_at, game_build_id, world_name,
			snapshot_json) VALUES (?, 'a', ?, ?, ?, 'Worlda', '{}')`, id, id, at(s.day), s.build)
	}
	for id, b := range map[string]struct {
		instance string
		build    any
		day      int
	}{"b1": {"a", "10", 4}, "b2": {"a", nil, 8}, "b3": {"b", "10", 3}} {
		exec(t, db.Writer, `INSERT INTO backups (id, instance_id, path, size_bytes, sha256, world_name, trigger,
			consistent, created_at, game_build) VALUES (?, ?, ?, 1, 'abc', 'World', 'manual', TRUE, ?, ?)`,
			id, b.instance, "/srv/"+id, at(b.day), b.build)
	}
	for id, j := range map[string]struct {
		kind, status, message string
		day                   int
	}{
		"j1": {"game_update", "succeeded", "game updated to build 25; the server is stopped", 6},
		"j2": {"game_update", "succeeded", "game updated to build 20; the server is stopped", 3},
		"j3": {"game_update", "succeeded", "game updated to build 30; the server is stopped", 9},
		"j4": {"game_update", "failed", "game updated to build 26; the server is stopped", 6},
		"j5": {"mod_install", "succeeded", "installed 27 mods", 6},
		"j6": {"game_update", "succeeded", "the server already runs build 28", 6},
	} {
		exec(t, db.Writer, `INSERT INTO job_runs (id, kind, status, lock_key, instance_id, message, created_at,
			finished_at) VALUES (?, ?, ?, 'instance:a', 'a', ?, ?, ?)`, id, j.kind, j.status, j.message, at(1), at(j.day))
	}
	seedInstance(t, db, "copy", 28020)
	exec(t, db.Writer, `UPDATE instances SET test_of = 'a' WHERE id = 'copy'`)

	applyVersion(t, db, 67)

	for id, want := range map[string]int{"a": 2, "copy": 0} {
		var kept int
		if err := db.Reader.QueryRowContext(t.Context(), `SELECT game_builds_kept FROM instances WHERE id = ?`,
			id).Scan(&kept); err != nil || kept != want {
			t.Errorf("server %s keeps %d older builds, %v; want %d", id, kept, err, want)
		}
	}
	rows, err := db.Reader.QueryContext(
		t.Context(),
		`SELECT instance_id || ' ' || build_id, left_at FROM instance_builds`,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var build, left string
		if err := rows.Scan(&build, &left); err != nil {
			t.Fatal(err)
		}
		got[build] = left
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"a 10": at(4), "a 20": at(3), "a 25": at(6), "b 10": at(3)}; !maps.Equal(got, want) {
		t.Errorf("builds = %v, want %v", got, want)
	}
}
