package manager

import (
	"maps"
	"slices"
	"strings"
	"testing"

	modresolver "github.com/valminhq/valmin/internal/mods/resolver"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// skipWorld is codeWorld with a mod App whose 2.0.0 needs Lib 2.0.0, both installed at 1.0.0, and Alone, which
// needs nothing.
func skipWorld(t *testing.T) *Planner {
	t.Helper()
	p := codeWorld(t)
	for name, deps := range map[string]string{"N-App": `["N-Lib-2.0.0"]`, "N-Lib": `[]`, "N-Alone": `[]`} {
		versions := []store.ModVersion{
			{Source: source.Thunderstore, FullName: name, Version: "1.0.0", DependenciesJSON: "[]"},
			{Source: source.Thunderstore, FullName: name, Version: "2.0.0", DependenciesJSON: deps},
			{Source: source.Thunderstore, FullName: name, Version: "2.1.0", DependenciesJSON: "[]"},
		}
		addMod(t, p, name, "2.0.0", versions)
	}
	return p
}

// addMod lists versions of the package name, whose newest is latest, and installs its 1.0.0 unless the name starts
// with "New-".
func addMod(t *testing.T, p *Planner, name, latest string, versions []store.ModVersion) {
	t.Helper()
	if err := p.DB.UpsertModPackages(t.Context(), []store.ModPackage{{
		Source: source.Thunderstore, FullName: name, Namespace: "N", Name: name[2:], LatestVersion: latest,
	}}, versions); err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(name, "New-") {
		return
	}
	if _, err := p.DB.Writer.ExecContext(t.Context(), `INSERT INTO instance_mods
		(instance_id, full_name, source, version, installed_as, file_manifest, installed_at)
		VALUES (?, ?, 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, codeInstance, name, store.Now()); err != nil {
		t.Fatal(err)
	}
}

// skip makes the instance skip versions, each package's by its full name.
func skip(t *testing.T, p *Planner, versions map[string]string) {
	t.Helper()
	for name, version := range versions {
		if err := p.DB.SkipModVersion(t.Context(), codeInstance, name, version, &store.AuditEntry{
			InstanceID: codeInstance, Action: store.AuditInstancesModsSkip,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOfferedUpdatesLeaveOutWhatIsSkipped asserts Update all is not offered a skipped version, nor an update
// that would raise another mod to one, and names what such an update needs.
func TestOfferedUpdatesLeaveOutWhatIsSkipped(t *testing.T) {
	t.Parallel()
	lib := PackageVersion{FullName: "N-Lib", Version: "2.0.0"}
	for name, tt := range map[string]struct {
		skips    map[string]string
		offered  map[string]bool
		heldBack map[string]PackageVersion
	}{
		"nothing": {nil, map[string]bool{"N-App": true, "N-Lib": true, "N-Alone": true}, nil},
		"a mod nothing needs": {
			map[string]string{"N-Alone": "2.0.0"}, map[string]bool{"N-App": true, "N-Lib": true}, nil,
		},
		"a mod another update needs": {
			map[string]string{"N-Lib": "2.0.0"},
			map[string]bool{"N-Alone": true},
			map[string]PackageVersion{"N-App": lib},
		},
		"a version past the one needed": {
			map[string]string{"N-Lib": "3.0.0"},
			map[string]bool{"N-Alone": true},
			map[string]PackageVersion{"N-App": lib},
		},
		"a version before the one needed": {
			map[string]string{"N-Lib": "1.5.0"}, map[string]bool{"N-App": true, "N-Lib": true, "N-Alone": true}, nil,
		},
		"the mod with the need": {
			map[string]string{"N-App": "2.0.0"}, map[string]bool{"N-Lib": true, "N-Alone": true}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := skipWorld(t)
			skip(t, p, tt.skips)
			got, err := p.OfferedUpdates(t.Context(), codeInstance)
			if err != nil {
				t.Fatal(err)
			}
			offered := map[string]bool{}
			for _, target := range got.Targets {
				if target.FullName[:2] == "N-" {
					offered[target.FullName] = true
				}
			}
			if !maps.Equal(offered, tt.offered) {
				t.Errorf("offered %v, want %v", offered, tt.offered)
			}
			if !maps.Equal(got.HeldBack, tt.heldBack) {
				t.Errorf("held back %v, want %v", got.HeldBack, tt.heldBack)
			}
			if !slices.ContainsFunc(got.Targets, func(u UpdateTarget) bool { return u.FullName == "Dual-Mod" }) {
				t.Errorf("targets %v lost an update no skip concerns", got.Targets)
			}
		})
	}
}

// release is one catalogued package of a hold-back case: its latest version, installed at 1.0.0 unless the name
// starts with "New-", and the dependencies of each listed version.
type release struct {
	latest   string
	versions map[string]string
}

// TestAnUpdateIsHeldBackOnlyForASkip asserts which updates of a batch wait for a skipped version, given what the
// rest of the batch installs, and that the batch left resolves.
func TestAnUpdateIsHeldBackOnlyForASkip(t *testing.T) {
	t.Parallel()
	const none = `[]`
	lib := PackageVersion{FullName: "N-Lib", Version: "2.0.0"}
	libSkipped := map[string]string{"N-Lib": "2.0.0"}
	for name, tt := range map[string]struct {
		catalogue map[string]release
		skipped   map[string]string
		offered   []string
		heldBack  map[string]PackageVersion
	}{
		"a newer release of the skipped mod is in the batch": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.1.0", map[string]string{"2.0.0": none, "2.1.0": none}},
			}, libSkipped, []string{"N-App", "N-Lib"}, nil,
		},
		"that release next to an update held back by another skip": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.1.0", map[string]string{"2.0.0": none, "2.1.0": none}},
				"N-Far": {"3.0.0", map[string]string{"3.0.0": none}},
				"N-Zed": {"2.0.0", map[string]string{"2.0.0": `["N-Far-3.0.0"]`}},
			},
			map[string]string{"N-Lib": "2.0.0", "N-Far": "3.0.0"},
			[]string{"N-App", "N-Lib"},
			map[string]PackageVersion{"N-Zed": {FullName: "N-Far", Version: "3.0.0"}},
		},
		"another update raises a new mod between them past the need": {
			map[string]release{
				"N-App":   {"2.0.0", map[string]string{"2.0.0": `["New-Mid-1.5.0"]`}},
				"N-Other": {"2.0.0", map[string]string{"2.0.0": `["New-Mid-1.6.0"]`}},
				"New-Mid": {"1.6.0", map[string]string{"1.5.0": `["N-Lib-2.0.0"]`, "1.6.0": none}},
				"N-Lib":   {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, []string{"N-App", "N-Other"}, nil,
		},
		"the batch moves the mod between them past the need": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Mid-1.5.0"]`}},
				"N-Mid": {"2.0.0", map[string]string{"1.5.0": `["N-Lib-2.0.0"]`, "2.0.0": none}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, []string{"N-App", "N-Mid"}, nil,
		},
		"an update that relies on a held back one": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Mid-2.0.0"]`}},
				"N-Mid": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, nil, map[string]PackageVersion{"N-App": lib, "N-Mid": lib},
		},
		"the needed version is not listed": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-1.9.0"]`}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, nil, map[string]PackageVersion{"N-App": {FullName: "N-Lib", Version: "1.9.0"}},
		},
		"an unlisted version of a held back mod": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Mid-1.5.0"]`}},
				"N-Mid": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, nil, map[string]PackageVersion{"N-App": lib, "N-Mid": lib},
		},
		"the two need each other": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": `["N-App-2.0.0"]`}},
			}, libSkipped, nil, map[string]PackageVersion{"N-App": lib},
		},
		"a cycle through a held back mod": {
			map[string]release{
				"N-App": {"2.0.0", map[string]string{"2.0.0": `["N-Mid-1.5.0"]`}},
				"N-Mid": {"2.0.0", map[string]string{"1.5.0": `["N-App-2.0.0"]`, "2.0.0": `["N-Lib-2.0.0"]`}},
				"N-Lib": {"2.0.0", map[string]string{"2.0.0": none}},
			}, libSkipped, nil, map[string]PackageVersion{"N-App": lib, "N-Mid": lib},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := codeWorld(t)
			for mod, r := range tt.catalogue {
				versions := make([]store.ModVersion, 0, len(r.versions)+1)
				versions = append(versions, store.ModVersion{
					Source: source.Thunderstore, FullName: mod, Version: "1.0.0", DependenciesJSON: none,
				})
				for version, deps := range r.versions {
					versions = append(versions, store.ModVersion{
						Source: source.Thunderstore, FullName: mod, Version: version, DependenciesJSON: deps,
					})
				}
				addMod(t, p, mod, r.latest, versions)
			}
			skip(t, p, tt.skipped)
			got, err := p.OfferedUpdates(t.Context(), codeInstance)
			if err != nil {
				t.Fatal(err)
			}
			var offered []string
			for _, target := range got.Targets {
				if target.FullName[:2] == "N-" {
					offered = append(offered, target.FullName)
				}
			}
			if !slices.Equal(offered, tt.offered) {
				t.Errorf("offered %v, want %v", offered, tt.offered)
			}
			if !maps.Equal(got.HeldBack, tt.heldBack) {
				t.Errorf("held back %v, want %v", got.HeldBack, tt.heldBack)
			}
			idx := NewIndex(t.Context(), p.DB, codeInstance, source.Source{}, p.Enabled)
			if _, err := PlanUpdates(got.Targets, idx); err != nil {
				t.Errorf("the updates left do not resolve: %v", err)
			}
		})
	}
}

// TestABrokenUpdateIsNotBlamedOnASkip asserts an update that would not resolve without any skip stays in the
// batch, whose plan reports why.
func TestABrokenUpdateIsNotBlamedOnASkip(t *testing.T) {
	t.Parallel()
	p := codeWorld(t)
	addMod(t, p, "N-Lib", "2.0.0", []store.ModVersion{
		{Source: source.Thunderstore, FullName: "N-Lib", Version: "2.0.0", DependenciesJSON: "[]"},
	})
	addMod(t, p, "N-App", "2.0.0", []store.ModVersion{
		{Source: source.Thunderstore, FullName: "N-App", Version: "2.0.0", DependenciesJSON: `["N-Gone-1.0.0"]`},
	})
	skip(t, p, map[string]string{"N-Lib": "2.0.0"})
	got, err := p.OfferedUpdates(t.Context(), codeInstance)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.HeldBack) != 0 || !slices.ContainsFunc(got.Targets, func(u UpdateTarget) bool {
		return u.FullName == "N-App"
	}) {
		t.Errorf("offered %+v, want N-App in the batch and nothing held back", got)
	}
}

// TestAnInstallLeavesASkippedFrameworkAlone asserts installing a mod raises BepInEx to its newest version, but
// not to a skipped one unless the mod needs it, and that the plan then marks it.
func TestAnInstallLeavesASkippedFrameworkAlone(t *testing.T) {
	t.Parallel()
	const newest = "5.4.2350"
	for name, tt := range map[string]struct {
		skipped, needs string
		want           string // the version BepInEx moves to, "" to stay
	}{
		"not skipped":                {"", "", newest},
		"skipped":                    {newest, "", ""},
		"skipped, needed by a mod":   {newest, newest, newest},
		"an older version skipped":   {"5.4.2340", "", newest},
		"skipped, an old one needed": {newest, "5.4.2333", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := skipWorld(t)
			if tt.skipped != "" {
				skip(t, p, map[string]string{BepInExPack: tt.skipped})
			}
			deps := `[]`
			if tt.needs != "" {
				deps = `["` + BepInExPack + "-" + tt.needs + `"]`
			}
			if err := p.DB.UpsertModPackages(t.Context(), []store.ModPackage{{
				Source: source.Thunderstore, FullName: "N-New", Namespace: "N", Name: "New", LatestVersion: "1.0.0",
			}}, []store.ModVersion{{
				Source: source.Thunderstore, FullName: "N-New", Version: "1.0.0", DependenciesJSON: deps,
			}}); err != nil {
				t.Fatal(err)
			}
			idx := NewIndex(t.Context(), p.DB, codeInstance, source.Thunderstore, p.Enabled)
			inst := &store.Instance{ID: codeInstance, Modded: true}
			plan, err := p.PlanInstall(t.Context(), inst, "N-New", "1.0.0", idx)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if i := slices.IndexFunc(plan.Closure.Nodes, func(n modresolver.Node) bool {
				return n.FullName == BepInExPack && !n.NoOp
			}); i >= 0 {
				got = plan.Closure.Nodes[i].Version
			}
			if got != tt.want {
				t.Errorf("BepInEx moves to %q, want %q", got, tt.want)
			}
			if raises := idx.RaisesSkipped(BepInExPack, newest); raises != (tt.skipped == newest) {
				t.Errorf("RaisesSkipped = %v with %q skipped", raises, tt.skipped)
			}
		})
	}
}

// TestACodeDoesNotSelectASkippedVersion asserts a code's skipped version is marked, can be chosen and is not
// selected by itself, and that lowering a mod is not called a skip.
func TestACodeDoesNotSelectASkippedVersion(t *testing.T) {
	t.Parallel()
	p := skipWorld(t)
	skip(t, p, map[string]string{"N-Lib": "2.0.0", "Down-Mod": "3.0.0"})
	rows, _, err := p.ClassifyCode(t.Context(), codeInstance, []CodeMod{
		{FullName: "N-Lib", Version: "2.0.0"},
		{FullName: "N-Alone", Version: "2.0.0"},
		{FullName: "Down-Mod", Version: "1.0.0"},
		{FullName: "New-Both", Version: "1.0.0"},
	}, source.Thunderstore)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][3]bool{ // actionable, skipped, selected
		"N-Lib":    {true, true, false},
		"N-Alone":  {true, false, true},
		"Down-Mod": {true, false, false},
		"New-Both": {true, false, true},
	}
	for i := range rows {
		r := &rows[i]
		if got := [3]bool{r.Actionable(), r.Skipped, DefaultCodeSelection(r)}; got != want[r.FullName] {
			t.Errorf("%s: actionable, skipped, selected = %v, want %v", r.FullName, got, want[r.FullName])
		}
	}
	if len(rows) != len(want) {
		t.Errorf("rows = %+v, want %d", rows, len(want))
	}
}
