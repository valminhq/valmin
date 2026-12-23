package manager

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"

	modresolver "github.com/valminhq/valmin/internal/mods/resolver"
	"github.com/valminhq/valmin/internal/store"
)

// sideRank orders the four tags by how much a client needs the package, so that a dependency
// reached from two parents takes the stronger claim: a package one mod merely offers to a
// client and another requires is required (ADR-175). Untagged is weakest, and server-only
// outranks it because it is a statement and not an absence.
var sideRank = map[string]int{
	store.SideUnknown:        0,
	store.SideServerOnly:     1,
	store.SideClientOptional: 2,
	store.SideClientRequired: 3,
}

// SuggestedSide reads the label a package's catalogue tags point to, "" when they say nothing. A
// package tagged for both sides is suggested as required on the client. A modpack gets none: a
// label reaches everything a package depends on, so it would label every member alike.
func SuggestedSide(pkg *store.ModPackage) string {
	client, server := false, false
	for _, tag := range categories(pkg) {
		switch tag {
		case modpackCategory, "Modpack", "Public Modpack":
			return ""
		case "Client-side", "Client-only":
			client = true
		case "Server-side", "Server-only":
			server = true
		case "Client & Server", "Client (& Server)":
			client, server = true, true
		}
	}
	switch {
	case client && server:
		return store.SideClientRequired
	case client:
		return store.SideClientOptional
	case server:
		return store.SideServerOnly
	}
	return ""
}

// Weaker reports whether the tag a mod carries claims less than side.
func Weaker(current, side string) bool { return sideRank[current] < sideRank[side] }

// DependenciesToRaise walks fullName's transitive closure at the versions this instance has
// installed and returns the packages whose tag claims less than side. Packages that are not
// installed are not in the closure: a tag is a row on an installed mod, and the export is
// where a missing dependency is reported (04 §3).
//
// A version the index cannot describe ends that branch. The dependencies of a package the
// index has never seen are unknown rather than empty, and a tag edit is not the place to
// refuse over it — the export already reports that closure as a conflict.
func (p *Planner) DependenciesToRaise(
	ctx context.Context, installed []store.InstanceMod, fullName, side string,
) ([]string, error) {
	byName := make(map[string]*store.InstanceMod, len(installed))
	for i := range installed {
		byName[installed[i].FullName] = &installed[i]
	}

	raise := []string{}
	seen := map[string]bool{fullName: true}
	for queue := []string{fullName}; len(queue) > 0; {
		parent := queue[0]
		queue = queue[1:]
		mod, ok := byName[parent]
		if !ok {
			continue
		}
		deps, _, ok, err := p.DB.ModVersionDependencies(ctx, parent, mod.Version, mod.Source)
		if err != nil {
			return nil, fmt.Errorf("read dependencies of %s: %w", parent, err)
		}
		if !ok {
			continue
		}
		for _, dep := range deps {
			name, _, ok := modresolver.ParseDependency(dep)
			if !ok || seen[name] {
				continue
			}
			seen[name] = true
			queue = append(queue, name)
			if installedDep, ok := byName[name]; ok && Weaker(installedDep.Side, side) {
				raise = append(raise, name)
			}
		}
	}
	sort.Strings(raise)
	return raise, nil
}

// SideChanges works out what labelling several installed mods changes: labels maps full names to
// the label each gets. Every label also reaches the mod's dependencies, and no label is lowered.
// The weakest labels go first, each on the outcome of the ones before, so the result does not
// depend on the order the mods are given in. A mod that is already labelled, or not installed, is
// left as it is and returned in skipped.
func (p *Planner) SideChanges(
	ctx context.Context, installed []store.InstanceMod, labels map[string]string,
) (changes []store.SideChange, skipped []string, err error) {
	working := slices.Clone(installed)
	index := make(map[string]int, len(working))
	for i := range working {
		index[working[i].FullName] = i
	}
	names := make([]string, 0, len(labels))
	for name := range labels {
		if i, ok := index[name]; !ok || installed[i].Side != store.SideUnknown {
			skipped = append(skipped, name)
			continue
		}
		names = append(names, name)
	}
	slices.Sort(skipped)
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(sideRank[labels[a]], sideRank[labels[b]]), cmp.Compare(a, b))
	})

	for _, name := range names {
		side := labels[name]
		working[index[name]].Side = side
		raise, err := p.DependenciesToRaise(ctx, working, name, side)
		if err != nil {
			return nil, nil, err
		}
		for _, dep := range raise {
			working[index[dep]].Side = side
		}
	}
	for i := range working {
		if working[i].Side != installed[i].Side {
			changes = append(changes, store.SideChange{
				FullName: working[i].FullName, From: installed[i].Side, To: working[i].Side,
			})
		}
	}
	return changes, skipped, nil
}
