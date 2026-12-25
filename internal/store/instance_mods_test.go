package store

import (
	"database/sql"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/mods/source"
)

func TestInstanceModVersionMissingIsFalseNotError(t *testing.T) {
	t.Parallel()
	db := open(t)
	_, _, ok, err := db.InstanceModVersion(t.Context(), "inst-a", "Nobody-Home")
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if ok {
		t.Error("ok = true for an uninstalled package, want false")
	}
}

func TestInstanceModVersionReadsTheInstalledRow(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	exec(t, db.Writer, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES (?, ?, 'stopped', ?, ?, ?, ?, 'v1.k.n.ct', ?, ?, ?)`,
		"inst-a", "inst-a", "/srv/valmin/instances/inst-a", 2456,
		"Server", "World", "cp-a", Now(), Now())
	exec(t, db.Writer, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, file_manifest, installed_at
	) VALUES ('inst-a', 'ValheimModding-Jotunn', 'hexium', '2.29.2', 'explicit', '[]', ?)`, Now())

	version, src, ok, err := db.InstanceModVersion(ctx, "inst-a", "ValheimModding-Jotunn")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || version != "2.29.2" {
		t.Errorf("version = %q, ok = %v, want 2.29.2, true", version, ok)
	}
	// The registry is read back with the version: an installed package is never re-sourced.
	if src != source.Hexium {
		t.Errorf("source = %v, want hexium", src)
	}
}

// TestInstanceModsCataloguedJoinsTheInstalledRegistryOnly is Q39's link: one query answers the
// catalogue question for every installed package, and only from the registry the files came
// from, since another registry's latest version describes different bytes (B14).
func TestInstanceModsCataloguedJoinsTheInstalledRegistryOnly(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	exec(t, db.Writer, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES ('inst-a', 'inst-a', 'stopped', '/srv/valmin/instances/inst-a', 2456,
		'Server', 'World', 'v1.k.n.ct', 'cp-a', ?, ?)`, Now(), Now())
	for _, row := range [][2]string{
		{"ValheimModding-Jotunn", "thunderstore"},
		{"Only-Elsewhere", "thunderstore"},
		{"Never-Synced", "thunderstore"},
	} {
		exec(t, db.Writer, `INSERT INTO instance_mods (
			instance_id, full_name, source, version, installed_as, file_manifest, installed_at
		) VALUES ('inst-a', ?, ?, '1.0.0', 'explicit', '[]', ?)`, row[0], row[1], Now())
	}
	if err := db.UpsertModPackages(ctx, []ModPackage{
		{
			FullName: "ValheimModding-Jotunn", Source: source.Thunderstore, Namespace: "ValheimModding",
			Name: "Jotunn", LatestVersion: "2.0.0", IsDeprecated: true, CategoriesJSON: "[]",
		},
		{
			FullName: "Only-Elsewhere", Source: source.Hexium, Namespace: "Only", Name: "Elsewhere",
			LatestVersion: "9.0.0", CategoriesJSON: "[]",
		},
	}, nil); err != nil {
		t.Fatal(err)
	}

	got, err := db.InstanceModsCatalogued(ctx, "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("rows = %d, want every installed package once", len(got))
	}
	byName := map[string]CataloguedMod{}
	for _, c := range got {
		byName[c.FullName] = c
	}
	jotunn := byName["ValheimModding-Jotunn"].Package
	if jotunn == nil || jotunn.LatestVersion != "2.0.0" || !jotunn.IsDeprecated || jotunn.Name != "Jotunn" {
		t.Errorf("Jotunn's catalogue row = %+v", jotunn)
	}
	if p := byName["Only-Elsewhere"].Package; p != nil {
		t.Errorf("a package installed from one registry joined the other's row: %+v", p)
	}
	if p := byName["Never-Synced"].Package; p != nil {
		t.Errorf("a package no catalogue has joined a row: %+v", p)
	}
}

// TestInstanceModsCataloguedCarriesTheUnlistedStamp asserts the join reports when a complete
// listing omitted a catalogue row, the one fact that tells a package pulled upstream from one
// still listed, since a sync never deletes a row. Listing the package again clears the stamp.
func TestInstanceModsCataloguedCarriesTheUnlistedStamp(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	exec(t, db.Writer, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES ('inst-a', 'inst-a', 'stopped', '/srv/valmin/instances/inst-a', 2456,
		'Server', 'World', 'v1.k.n.ct', 'cp-a', ?, ?)`, Now(), Now())
	for _, name := range []string{"Still-Listed", "Pulled", "Never-Listed"} {
		exec(t, db.Writer, `INSERT INTO instance_mods (
			instance_id, full_name, source, version, installed_as, file_manifest, installed_at
		) VALUES ('inst-a', ?, 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, name, Now())
	}
	upsert := func(names ...string) {
		t.Helper()
		rows := make([]ModPackage, 0, len(names))
		for _, name := range names {
			rows = append(rows, ModPackage{
				FullName: name, Source: source.Thunderstore, Namespace: "Ns", Name: name,
				LatestVersion: "1.0.0", CategoriesJSON: "[]",
			})
		}
		if err := db.UpsertModPackages(ctx, rows, nil); err != nil {
			t.Fatal(err)
		}
	}
	unlisted := func() map[string]*CataloguedMod {
		t.Helper()
		got, err := db.InstanceModsCatalogued(ctx, "inst-a")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*CataloguedMod{}
		for i := range got {
			out[got[i].FullName] = &got[i]
		}
		return out
	}

	upsert("Still-Listed", "Pulled")
	if err := db.MarkUnlisted(ctx, source.Thunderstore, map[string]bool{"Still-Listed": true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got := unlisted()
	if c := got["Still-Listed"]; c.Package == nil || c.UnlistedAt != "" {
		t.Errorf("Still-Listed = %+v, %q, want a row and no stamp", c.Package, c.UnlistedAt)
	}
	if c := got["Pulled"]; c.Package == nil || c.UnlistedAt == "" {
		t.Errorf("Pulled = %+v, %q, want a row with an unlisted stamp", c.Package, c.UnlistedAt)
	}
	if c := got["Never-Listed"]; c.Package != nil || c.UnlistedAt != "" {
		t.Errorf("Never-Listed = %+v, %q, want no row and no stamp", c.Package, c.UnlistedAt)
	}

	upsert("Pulled")
	if c := unlisted()["Pulled"]; c.UnlistedAt != "" {
		t.Errorf("Pulled after being listed again: UnlistedAt = %q, want none", c.UnlistedAt)
	}
}

// noneHeldBack is the heldBack of a server that installs every update.
func noneHeldBack(string) bool { return false }

// TestLatestModReleaseReadsOnlyTheInstalledRegistrysLatestVersion checks that the newest
// release counts only each enabled, unlocked package's latest version on its own registry, on
// this server: an older version, another registry's copy, a disabled or locked mod, another
// server's mod and a version without a date are ignored.
func TestLatestModReleaseReadsOnlyTheInstalledRegistrysLatestVersion(t *testing.T) {
	t.Parallel()
	db := open(t)
	ctx := t.Context()

	for _, id := range []string{"inst-a", "inst-b"} {
		exec(t, db.Writer, `INSERT INTO instances (
			id, name, state, data_dir, base_port, server_name, world_name, password,
			crossplay_instance_id, created_at, updated_at
		) VALUES (?, ?, 'stopped', ?, ?, 'Server', 'World', 'v1.k.n.ct', ?, ?, ?)`,
			id, id, "/srv/valmin/instances/"+id, map[string]int{"inst-a": 2456, "inst-b": 2466}[id],
			"cp-"+id, Now(), Now())
	}
	install := func(instance, name string, enabled, locked bool) {
		exec(t, db.Writer, `INSERT INTO instance_mods (
			instance_id, full_name, source, version, installed_as, file_manifest, installed_at,
			enabled, locked
		) VALUES (?, ?, 'thunderstore', '1.0.0', 'explicit', '[]', ?, ?, ?)`,
			instance, name, Now(), enabled, locked)
	}
	day := func(d int) time.Time { return time.Date(2026, 11, d, 12, 0, 0, 123456000, time.UTC) }
	pkg := func(name string, src source.Source) ModPackage {
		return ModPackage{
			FullName: name, Source: src, Namespace: "N", Name: name,
			LatestVersion: "2.0.0", CategoriesJSON: "[]",
		}
	}
	version := func(name string, src source.Source, v string, at time.Time) ModVersion {
		return ModVersion{FullName: name, Source: src, Version: v, DependenciesJSON: "[]", PublishedAt: at}
	}

	install("inst-a", "A-Undated", true, false)
	if err := db.UpsertModPackages(ctx,
		[]ModPackage{pkg("A-Undated", source.Thunderstore)},
		[]ModVersion{version("A-Undated", source.Thunderstore, "2.0.0", time.Time{})}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.LatestModRelease(ctx, "inst-a", noneHeldBack); err != nil || ok {
		t.Fatalf("only undated mods: ok = %v, err = %v, want false, nil", ok, err)
	}

	install("inst-a", "B-Older", true, false)
	install("inst-a", "C-Newest", true, false)
	install("inst-a", "D-Disabled", false, false)
	install("inst-a", "E-Locked", true, true)
	install("inst-b", "F-Elsewhere", true, false)
	if err := db.UpsertModPackages(ctx,
		[]ModPackage{
			pkg("B-Older", source.Thunderstore),
			pkg("C-Newest", source.Thunderstore), pkg("C-Newest", source.Hexium),
			pkg("D-Disabled", source.Thunderstore),
			pkg("E-Locked", source.Thunderstore),
			pkg("F-Elsewhere", source.Thunderstore),
		},
		[]ModVersion{
			version("B-Older", source.Thunderstore, "2.0.0", day(5)),
			version("C-Newest", source.Thunderstore, "1.0.0", day(28)),
			version("C-Newest", source.Thunderstore, "2.0.0", day(10)),
			version("C-Newest", source.Hexium, "2.0.0", day(27)),
			version("D-Disabled", source.Thunderstore, "2.0.0", day(26)),
			version("E-Locked", source.Thunderstore, "2.0.0", day(25)),
			version("F-Elsewhere", source.Thunderstore, "2.0.0", day(24)),
		}); err != nil {
		t.Fatal(err)
	}

	at, ok, err := db.LatestModRelease(ctx, "inst-a", noneHeldBack)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !at.Equal(day(10)) {
		t.Errorf("latest release = %v, ok = %v, want %v, true", at, ok, day(10))
	}

	held := func(name string) bool { return name == "C-Newest" }
	if at, ok, err := db.LatestModRelease(ctx, "inst-a", held); err != nil || !ok || !at.Equal(day(5)) {
		t.Errorf("with the newest held back = %v, %v, %v, want %v", at, ok, err, day(5))
	}
	skipMod(t, db, "inst-a", "C-Newest", "2.0.0")
	if at, ok, err := db.LatestModRelease(ctx, "inst-a", noneHeldBack); err != nil || !ok || !at.Equal(day(5)) {
		t.Errorf("with the newest skipped = %v, %v, %v, want %v", at, ok, err, day(5))
	}
	skipMod(t, db, "inst-a", "B-Older", "2.0.0")
	if at, ok, err := db.LatestModRelease(ctx, "inst-a", noneHeldBack); err != nil || ok {
		t.Errorf("with every release skipped = %v, %v, %v, want none", at, ok, err)
	}
}

// TestChangeInstanceModSidesIsAllOrNothing asserts label changes land together, and that none
// does when one mod no longer carries the label its change starts from.
func TestChangeInstanceModSidesIsAllOrNothing(t *testing.T) {
	t.Parallel()
	db := open(t)
	row := newInstance(NewID(), 2456)
	if err := db.CreateInstance(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	mods := make([]InstanceMod, 0, 2)
	for _, name := range []string{"N-A", "N-B"} {
		mods = append(mods, InstanceMod{
			InstanceID: row.ID, FullName: name, Source: source.Thunderstore, Version: "1.0.0",
			InstalledAs: InstalledExplicit, Side: SideUnknown, Enabled: true, FileManifest: "[]",
		})
	}
	if err := db.inTx(t.Context(), "seed", func(tx *sql.Tx) error {
		return TxUpsertInstanceMods(t.Context(), tx, mods)
	}); err != nil {
		t.Fatal(err)
	}
	sides := func() [2]string {
		got, err := db.InstanceMods(t.Context(), row.ID)
		if err != nil || len(got) != 2 {
			t.Fatalf("read mods: %d, %v", len(got), err)
		}
		return [2]string{got[0].Side, got[1].Side}
	}

	for _, tc := range []struct {
		name    string
		changes []SideChange
		ok      bool
		want    [2]string
	}{
		{
			"one label moved on", []SideChange{
				{"N-A", SideUnknown, SideServerOnly}, {"N-B", SideClientOptional, SideClientRequired},
			}, false, [2]string{SideUnknown, SideUnknown},
		},
		{
			"one mod is gone", []SideChange{
				{"N-A", SideUnknown, SideServerOnly}, {"N-C", SideUnknown, SideServerOnly},
			}, false, [2]string{SideUnknown, SideUnknown},
		},
		{
			"both as expected", []SideChange{
				{"N-A", SideUnknown, SideServerOnly}, {"N-B", SideUnknown, SideClientRequired},
			}, true, [2]string{SideServerOnly, SideClientRequired},
		},
	} {
		ok, err := db.ChangeInstanceModSides(t.Context(), row.ID, tc.changes)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := sides(); ok != tc.ok || got != tc.want {
			t.Errorf("%s: ok = %v with labels %v, want %v with %v", tc.name, ok, got, tc.ok, tc.want)
		}
	}
}
