package store

import (
	"context"
	"database/sql"
	"testing"
)

// skipBuild skips a game build of a server, recorded as a person's.
func skipBuild(t *testing.T, db *DB, id, build string) {
	t.Helper()
	if err := db.SkipGameBuild(t.Context(), id, build, &AuditEntry{
		InstanceID: id, Action: AuditInstancesGameSkip,
	}); err != nil {
		t.Fatal(err)
	}
}

// skipsOf reads what the server id skips.
func skipsOf(t *testing.T, db *DB, id string) UpdateSkips {
	t.Helper()
	skips, err := db.UpdateSkips(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return skips
}

// TestAGameSkipCoversOneBuildOfOneServer asserts a skip holds for the build it names, on the server it names.
func TestAGameSkipCoversOneBuildOfOneServer(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	seedInstance(t, db, "b", 2466)
	skipBuild(t, db, "a", "200")
	skipBuild(t, db, "a", "200")

	a, b := skipsOf(t, db, "a"), skipsOf(t, db, "b")
	for build, want := range map[string]bool{"199": false, "200": true, "201": false, "": false} {
		if got := a.Build(build); got != want {
			t.Errorf("a.Build(%q) = %v, want %v", build, got, want)
		}
	}
	if b.Build("200") || b.BuildAfter("") {
		t.Errorf("a skip of server a counts for b: %+v", b)
	}
	for installed, want := range map[string]bool{"": true, "public": true, "199": true, "200": false, "1000": false} {
		if got := a.BuildAfter(installed); got != want {
			t.Errorf("a.BuildAfter(%q) = %v, want %v", installed, got, want)
		}
	}

	all, err := db.AllUpdateSkips(t.Context())
	if err != nil || len(all) != 1 || !all["a"].Build("200") {
		t.Errorf("AllUpdateSkips = %+v, %v, want only a's build 200", all, err)
	}
}

// TestWhatEndsAGameSkip asserts running the build or allowing the game again ends a skip, and that running
// another build, whose number may be of another branch, does not.
func TestWhatEndsAGameSkip(t *testing.T) {
	t.Parallel()
	run := func(build string) func(*testing.T, *DB) {
		return func(t *testing.T, db *DB) {
			t.Helper()
			if err := db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
				return TxSetInstanceBuildID(ctx, tx, "a", build)
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tt := range map[string]struct {
		act              func(*testing.T, *DB)
		want200, want300 bool
		audited          string
	}{
		"running it":      {run("200"), false, true, ""},
		"running a newer": {run("250"), true, true, ""},
		"allowing again": {func(t *testing.T, db *DB) {
			t.Helper()
			if err := db.AllowGameBuilds(t.Context(), "a", &AuditEntry{
				InstanceID: "a", Action: AuditInstancesGameAllow,
			}); err != nil {
				t.Fatal(err)
			}
		}, false, false, "instances.game.allow"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 2456)
			seedInstance(t, db, "b", 2466)
			for _, id := range []string{"a", "b"} {
				skipBuild(t, db, id, "200")
				skipBuild(t, db, id, "300")
			}
			tt.act(t, db)
			a, b := skipsOf(t, db, "a"), skipsOf(t, db, "b")
			if a.Build("200") != tt.want200 || a.Build("300") != tt.want300 {
				t.Errorf("skips 200: %v, 300: %v; want %v, %v",
					a.Build("200"), a.Build("300"), tt.want200, tt.want300)
			}
			if !b.Build("200") || !b.Build("300") {
				t.Errorf("another server lost its skips: %+v", b)
			}
			var action string
			if err := db.Reader.QueryRowContext(t.Context(),
				`SELECT COALESCE((SELECT action FROM audit_log WHERE action <> 'instances.game.skip'), '')`,
			).Scan(&action); err != nil || action != tt.audited {
				t.Errorf("audited %q, %v; want %q", action, err, tt.audited)
			}
		})
	}
}

// TestAllowingNothingLeavesNoTrace asserts allowing the game again on a server that skips nothing is not audited.
func TestAllowingNothingLeavesNoTrace(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	if err := db.AllowGameBuilds(t.Context(), "a", &AuditEntry{
		InstanceID: "a", Action: AuditInstancesGameAllow,
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_log`).Scan(&n); err != nil || n != 0 {
		t.Errorf("audit rows = %d, %v; want none", n, err)
	}
}

// TestASkipThatIsNotRecordedIsNotMade asserts a skip and its audit entry are written together.
func TestASkipThatIsNotRecordedIsNotMade(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	if err := db.SkipGameBuild(t.Context(), "a", "200", &AuditEntry{}); err == nil {
		t.Fatal("SkipGameBuild accepted an entry without an action")
	}
	if skipsOf(t, db, "a").Build("200") {
		t.Error("the build is skipped with nothing in the audit log")
	}
}

// TestACloneAndADeletionTakeTheSkips asserts a copy skips what its source does, and a deleted server leaves
// no skip behind.
func TestACloneAndADeletionTakeTheSkips(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	seedInstance(t, db, "b", 2466)
	skipBuild(t, db, "a", "200")
	skipBuild(t, db, "a", "300")
	skipBuild(t, db, "b", "300")
	if err := db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		return TxCopyUpdateSkips(ctx, tx, "a", "b")
	}); err != nil {
		t.Fatal(err)
	}
	exec(t, db.Writer, `DELETE FROM instances WHERE id = 'a'`)
	if skipsOf(t, db, "a").Build("200") || !skipsOf(t, db, "b").Build("200") {
		t.Error("want the copy to skip build 200 and the deleted server to leave no skip")
	}
}
