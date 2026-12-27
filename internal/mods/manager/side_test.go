package manager

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

func TestSuggestedSide(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tags []string
		want string
	}{
		{"both, on Thunderstore", []string{"Mods", "Server-side", "Client-side"}, "client_required"},
		{"client, on Thunderstore", []string{"Client-side", "Tweaks"}, "client_optional"},
		{"server, on Thunderstore", []string{"Server-side"}, "server_only"},
		{"both, on Hexium", []string{"Client & Server"}, "client_required"},
		{"client with an optional server, on Hexium", []string{"Client (& Server)"}, "client_required"},
		{"client, on Hexium", []string{"Client-only"}, "client_optional"},
		{"server, on Hexium", []string{"Server-only"}, "server_only"},
		{"neither", []string{"Mods", "Libraries"}, ""},
		{"no tags", nil, ""},
		{"a modpack on Thunderstore", []string{"Client-side", "Modpacks"}, ""},
		{"a modpack on Hexium", []string{"Client & Server", "Modpack"}, ""},
		{"a public modpack on Hexium", []string{"Public Modpack", "Client-only"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(tc.tags)
			if err != nil {
				t.Fatal(err)
			}
			if got := SuggestedSide(&store.ModPackage{CategoriesJSON: string(raw)}); got != tc.want {
				t.Errorf("SuggestedSide(%v) = %q, want %q", tc.tags, got, tc.want)
			}
		})
	}
	if got := SuggestedSide(nil); got != "" {
		t.Errorf("SuggestedSide(nil) = %q, want none", got)
	}
}

// sideWorld is a planner over a catalogue where each package needs the ones listed, and those
// packages installed with the given labels.
func sideWorld(t *testing.T, needs map[string][]string, labels map[string]string) (*Planner, []store.InstanceMod) {
	t.Helper()
	db := storetest.Open(t)
	installed := make([]store.InstanceMod, 0, len(needs))
	for _, name := range slices.Sorted(maps.Keys(needs)) {
		deps := make([]string, 0, len(needs[name]))
		for _, dep := range needs[name] {
			deps = append(deps, dep+"-1.0.0")
		}
		raw, err := json.Marshal(deps)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.UpsertModPackages(t.Context(),
			[]store.ModPackage{{Source: source.Thunderstore, FullName: name, LatestVersion: "1.0.0"}},
			[]store.ModVersion{{
				Source: source.Thunderstore, FullName: name, Version: "1.0.0", DependenciesJSON: string(raw),
			}}); err != nil {
			t.Fatal(err)
		}
		side := labels[name]
		if side == "" {
			side = store.SideUnknown
		}
		installed = append(installed, store.InstanceMod{
			FullName: name, Version: "1.0.0", Source: source.Thunderstore, Side: side,
		})
	}
	return &Planner{DB: db}, installed
}

func TestSideChanges(t *testing.T) {
	t.Parallel()
	const unknown, server, optional, required = store.SideUnknown, store.SideServerOnly,
		store.SideClientOptional, store.SideClientRequired
	for _, tc := range []struct {
		name    string
		needs   map[string][]string
		stored  map[string]string
		accept  map[string]string
		want    []store.SideChange
		skipped []string
	}{
		{
			name:   "a dependency follows the mod that needs it",
			needs:  map[string][]string{"N-Mod": {"N-Lib"}, "N-Lib": {"N-Base"}, "N-Base": nil},
			accept: map[string]string{"N-Mod": optional},
			want: []store.SideChange{
				{FullName: "N-Base", From: unknown, To: optional},
				{FullName: "N-Lib", From: unknown, To: optional},
				{FullName: "N-Mod", From: unknown, To: optional},
			},
		},
		{
			name:   "the optional mod needs the required one",
			needs:  map[string][]string{"N-A": {"N-B"}, "N-B": nil},
			accept: map[string]string{"N-A": optional, "N-B": required},
			want: []store.SideChange{
				{FullName: "N-A", From: unknown, To: optional},
				{FullName: "N-B", From: unknown, To: required},
			},
		},
		{
			name:   "the required mod needs the optional one",
			needs:  map[string][]string{"N-A": {"N-B"}, "N-B": nil},
			accept: map[string]string{"N-A": required, "N-B": optional},
			want: []store.SideChange{
				{FullName: "N-A", From: unknown, To: required},
				{FullName: "N-B", From: unknown, To: required},
			},
		},
		{
			name:   "a stored label is raised and never lowered",
			needs:  map[string][]string{"N-Mod": {"N-Strong", "N-Weak"}, "N-Strong": nil, "N-Weak": nil},
			stored: map[string]string{"N-Strong": required, "N-Weak": server},
			accept: map[string]string{"N-Mod": optional},
			want: []store.SideChange{
				{FullName: "N-Mod", From: unknown, To: optional},
				{FullName: "N-Weak", From: server, To: optional},
			},
		},
		{
			name:    "a labelled or missing mod is skipped, one raised by the same request is not",
			needs:   map[string][]string{"N-Done": nil, "N-Lib": nil, "N-Mod": {"N-Lib"}},
			stored:  map[string]string{"N-Done": server},
			accept:  map[string]string{"N-Done": required, "N-Gone": required, "N-Mod": server, "N-Lib": optional},
			skipped: []string{"N-Done", "N-Gone"},
			want: []store.SideChange{
				{FullName: "N-Lib", From: unknown, To: optional},
				{FullName: "N-Mod", From: unknown, To: server},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, installed := sideWorld(t, tc.needs, tc.stored)
			before := slices.Clone(installed)
			got, skipped, err := plan.SideChanges(t.Context(), installed, tc.accept)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("changes = %v, want %v", got, tc.want)
			}
			if !slices.Equal(skipped, tc.skipped) {
				t.Errorf("skipped = %v, want %v", skipped, tc.skipped)
			}
			if !slices.Equal(installed, before) {
				t.Error("the caller's list was changed")
			}
		})
	}
}
