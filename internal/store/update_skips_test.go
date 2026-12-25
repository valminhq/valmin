package store

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"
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

// installModRow records the package name as installed on the server id.
func installModRow(t *testing.T, db *DB, id, name string) {
	t.Helper()
	exec(t, db.Writer, `INSERT INTO instance_mods (instance_id, full_name, source, version, installed_as,
		file_manifest, installed_at) VALUES (?, ?, 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, id, name, Now())
}

// skipMod skips version of the package name on the server id, recorded as a person's.
func skipMod(t *testing.T, db *DB, id, name, version string) {
	t.Helper()
	if err := db.SkipModVersion(t.Context(), id, name, version, &AuditEntry{
		InstanceID: id, Action: AuditInstancesModsSkip,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestAModSkipCoversItsVersionAndOlder asserts which versions a skip leaves alone, on the package and the
// server it names.
func TestAModSkipCoversItsVersionAndOlder(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		skipped, version string
		want             bool
	}{
		{"2.10.0", "2.10.0", true},
		{"2.10.0", "2.9.0", true},
		{"2.10.0", "2.10.1", false},
		{"2.10.0", "2.10.0-beta.1", true},
		{"2.10.0-beta.1", "2.10.0", false},
		{"2.10.0", "nightly", false},
		{"nightly", "nightly", true},
		{"nightly", "1.0.0", false},
		{"2.10.0", "", false},
	} {
		t.Run(tt.skipped+" and "+tt.version, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 2456)
			seedInstance(t, db, "b", 2466)
			for _, id := range []string{"a", "b"} {
				installModRow(t, db, id, "Ns-One")
				installModRow(t, db, id, "Ns-Two")
			}
			skipMod(t, db, "a", "Ns-One", tt.skipped)
			a, b := skipsOf(t, db, "a"), skipsOf(t, db, "b")
			if got := a.Mod("Ns-One", tt.version); got != tt.want {
				t.Errorf("Mod(%q) = %v, want %v", tt.version, got, tt.want)
			}
			if a.Mod("Ns-Two", tt.skipped) || b.Mod("Ns-One", tt.skipped) || a.BuildAfter("") || b.AnyMod() {
				t.Error("the skip reaches another package, another server or the game")
			}
		})
	}
}

// TestASkipOfARemovedModWaitsForIt asserts a skip has no effect while its mod is not installed, and the same
// effect once it is back.
func TestASkipOfARemovedModWaitsForIt(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	installModRow(t, db, "a", "Ns-One")
	skipMod(t, db, "a", "Ns-One", "2.0.0")
	installModRow(t, db, "a", "Ns-Two")
	exec(t, db.Writer, `DELETE FROM instance_mods WHERE full_name = 'Ns-One'`)
	if s := skipsOf(t, db, "a"); s.AnyMod() || s.Mod("Ns-One", "2.0.0") {
		t.Errorf("a skip of a removed mod counts: %+v", s)
	}
	installModRow(t, db, "a", "Ns-One")
	if !skipsOf(t, db, "a").Mod("Ns-One", "2.0.0") {
		t.Error("the skip did not outlive the removal")
	}
}

// TestAModSkipTakesItsInstallOffTheQueue asserts a skip removes a queued install of a version it covers, and
// leaves a newer one, a downgrade, another package's and another kind of change.
func TestAModSkipTakesItsInstallOffTheQueue(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		queued QueuedModInstall
		kept   bool
	}{
		"the version":     {QueuedModInstall{FullName: "Ns-One", Version: "2.0.0"}, false},
		"an older one":    {QueuedModInstall{FullName: "Ns-One", Version: "1.5.0"}, false},
		"a newer one":     {QueuedModInstall{FullName: "Ns-One", Version: "2.1.0"}, true},
		"a downgrade":     {QueuedModInstall{FullName: "Ns-One", Version: "0.9.0"}, true},
		"another package": {QueuedModInstall{FullName: "Ns-Two", Version: "2.0.0"}, true},
		"a removal":       {QueuedModInstall{FullName: "Ns-One", Action: ModQueueUninstall}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 2456)
			installModRow(t, db, "a", "Ns-One")
			tt.queued.InstanceID = "a"
			if err := db.QueueModInstall(t.Context(), &tt.queued); err != nil {
				t.Fatal(err)
			}
			if tt.queued.Action != "" {
				exec(t, db.Writer, `UPDATE queued_mod_installs SET action = ?, version = ''`, tt.queued.Action)
			}
			skipMod(t, db, "a", "Ns-One", "2.0.0")
			queued, err := db.QueuedModInstalls(t.Context(), "a")
			if err != nil || (len(queued) == 1) != tt.kept {
				t.Errorf("queue = %+v, %v; want it kept: %v", queued, err, tt.kept)
			}
		})
	}
}

// TestASkipKnowsWhenItWasAdded asserts skips can be asked for by time: a mod's own, and the newest of any.
func TestASkipKnowsWhenItWasAdded(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	installModRow(t, db, "a", "Ns-One")
	before := time.Now().Add(-time.Second)
	if skipsOf(t, db, "a").AddedAfter(before) {
		t.Error("a server without skips says one was added")
	}
	skipMod(t, db, "a", "Ns-One", "2.0.0")
	after := time.Now().Add(time.Second)
	s := skipsOf(t, db, "a")
	if !s.ModSince("Ns-One", "1.5.0", before) || s.ModSince("Ns-One", "1.5.0", after) ||
		s.ModSince("Ns-One", "2.1.0", before) {
		t.Error("ModSince does not follow the time and the version of the skip")
	}
	if !s.AddedAfter(before) || s.AddedAfter(after) {
		t.Error("AddedAfter does not follow the time of the skip")
	}
}

// TestQueueingAgainAfterASkipCountsAsNew asserts a queued change keeps its place when it is replaced, and is
// dated anew when the server skipped an update since.
func TestQueueingAgainAfterASkipCountsAsNew(t *testing.T) {
	t.Parallel()
	db := open(t)
	seedInstance(t, db, "a", 2456)
	installModRow(t, db, "a", "Ns-Two")
	queue := func(version string) time.Time {
		t.Helper()
		if err := db.QueueModInstall(t.Context(), &QueuedModInstall{
			InstanceID: "a", FullName: "Ns-One", Version: version,
		}); err != nil {
			t.Fatal(err)
		}
		queued, err := db.QueuedModInstalls(t.Context(), "a")
		if err != nil || len(queued) != 1 || queued[0].Version != version {
			t.Fatalf("queue = %+v, %v; want %s", queued, err, version)
		}
		return queued[0].CreatedAt
	}
	first := queue("1.1.0")
	if again := queue("1.2.0"); !again.Equal(first) {
		t.Errorf("a replacement moved from %v to %v", first, again)
	}
	skipMod(t, db, "a", "Ns-Two", "2.0.0")
	second := queue("1.3.0")
	if !second.After(first) {
		t.Errorf("a replacement after a skip is still dated %v", second)
	}
	if again := queue("1.4.0"); !again.Equal(second) {
		t.Errorf("a replacement moved from %v to %v for a skip older than both", second, again)
	}
}

// TestAFinishedChangeSettlesModSkips asserts which skips are left once a change installed a version, on the
// package and the server it names.
func TestAFinishedChangeSettlesModSkips(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		skipped []string
		move    ModMove
		want    []string
	}{
		"the skipped version":      {[]string{"2.0.0"}, ModMove{Version: "2.0.0"}, nil},
		"a newer one":              {[]string{"1.5.0", "2.0.0"}, ModMove{Version: "2.1.0"}, nil},
		"one between two skips":    {[]string{"1.5.0", "2.0.0"}, ModMove{Version: "1.9.0"}, []string{"2.0.0"}},
		"lowered":                  {nil, ModMove{Version: "1.0.0", LoweredFrom: "2.0.0"}, []string{"2.0.0"}},
		"lowered to a skipped one": {[]string{"1.5.0"}, ModMove{Version: "1.5.0", LoweredFrom: "2.0.0"}, []string{"2.0.0"}},
		"lowered below a newer skip": {
			[]string{"3.0.0"}, ModMove{Version: "1.0.0", LoweredFrom: "2.0.0"}, []string{"2.0.0", "3.0.0"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 2456)
			seedInstance(t, db, "b", 2466)
			skipBuild(t, db, "a", "200")
			skipMod(t, db, "a", "Ns-Two", "1.0.0")
			for _, v := range tt.skipped {
				skipMod(t, db, "a", "Ns-One", v)
				skipMod(t, db, "b", "Ns-One", v)
			}
			tt.move.FullName = "Ns-One"
			if err := db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
				return TxSettleModSkips(ctx, tx, "a", []ModMove{tt.move})
			}); err != nil {
				t.Fatal(err)
			}
			if got := skipRows(t, db, "a", "Ns-One"); !slices.Equal(got, tt.want) {
				t.Errorf("skips %v, want %v", got, tt.want)
			}
			if got := skipRows(t, db, "b", "Ns-One"); !slices.Equal(got, tt.skipped) {
				t.Errorf("the other server skips %v, want %v", got, tt.skipped)
			}
			if len(skipRows(t, db, "a", "Ns-Two")) != 1 || len(skipRows(t, db, "a", "")) != 1 {
				t.Error("a skip of another mod or of the game is gone")
			}
		})
	}
}

// skipRows is the versions of a package that the server id skips, oldest version first.
func skipRows(t *testing.T, db *DB, id, name string) []string {
	t.Helper()
	rows, err := db.Reader.QueryContext(t.Context(),
		`SELECT version FROM update_skips WHERE instance_id = ? AND full_name = ? ORDER BY version`, id, name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAllowingModVersions asserts one mod or all of them can be allowed again, apart from the game.
func TestAllowingModVersions(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		allow    string
		one, two bool
	}{"one mod": {"Ns-One", false, true}, "every mod": {"", false, false}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t)
			seedInstance(t, db, "a", 2456)
			skipBuild(t, db, "a", "200")
			for _, mod := range []string{"Ns-One", "Ns-Two"} {
				installModRow(t, db, "a", mod)
				skipMod(t, db, "a", mod, "2.0.0")
			}
			if err := db.AllowModVersions(t.Context(), "a", tt.allow, &AuditEntry{
				InstanceID: "a", Action: AuditInstancesModsAllow,
			}); err != nil {
				t.Fatal(err)
			}
			s := skipsOf(t, db, "a")
			if s.Mod("Ns-One", "2.0.0") != tt.one || s.Mod("Ns-Two", "2.0.0") != tt.two || !s.Build("200") {
				t.Errorf("skips = %+v, want one %v, two %v and the game's kept", s, tt.one, tt.two)
			}
		})
	}
}
