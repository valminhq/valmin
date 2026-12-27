package manager

import (
	"context"
	"fmt"
	"slices"
	"time"

	modresolver "github.com/valminhq/valmin/internal/mods/resolver"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// heldUpdates finds the updates of a batch that cannot be installed while the server skips others.
type heldUpdates struct {
	idx *Index
	// offered names the mods the batch moves.
	offered map[string]bool
	// leftOut maps each mod whose update is not in the batch to the skipped version behind that.
	leftOut map[string]PackageVersion
	// seen is the package versions walked for the current target.
	seen map[string]bool
}

// holdBack takes out of targets each update that needs a skipped version, given leftOut, the skipped updates by
// mod. A target that would not resolve without any skip either stays, so that the plan of them all reports why.
func holdBack(targets []UpdateTarget, leftOut map[string]PackageVersion, idx *Index) (OfferedUpdates, error) {
	out := OfferedUpdates{Targets: targets, HeldBack: map[string]PackageVersion{}}
	h := heldUpdates{idx: idx, offered: map[string]bool{}, leftOut: leftOut}
	for _, t := range targets {
		h.offered[t.FullName] = true
	}
	// Leaving one update out can expose another that relied on it.
	for held := true; held && h.blocked(out.Targets); {
		held = false
		kept := []UpdateTarget{}
		for _, t := range out.Targets {
			h.seen = map[string]bool{}
			needs, ok := h.need(t.FullName, t.Version, nil)
			if !ok {
				kept = append(kept, t)
				continue
			}
			held = true
			delete(h.offered, t.FullName)
			h.leftOut[t.FullName], out.HeldBack[t.FullName] = needs, needs
		}
		out.Targets = kept
	}
	if idx.err != nil {
		return OfferedUpdates{}, fmt.Errorf("find the updates that need a skipped version: %w", idx.err)
	}
	return out, nil
}

// blocked reports whether targets do not resolve together, or raise an installed mod to a skipped version.
func (h *heldUpdates) blocked(targets []UpdateTarget) bool {
	closure, err := updateClosure(targets, h.idx)
	if err != nil {
		return true
	}
	_, skipped := h.idx.skippedSince(closure, time.Time{})
	return skipped
}

// need is the skipped version that installing the package name at version waits for. path is the packages that
// led to it.
func (h *heldUpdates) need(name, version string, path []string) (needs PackageVersion, ok bool) {
	if h.seen[versionKey(name, version)] {
		return PackageVersion{}, false
	}
	h.seen[versionKey(name, version)] = true
	deps, listed := h.idx.Dependencies(name, version)
	if !listed {
		needs, ok = h.leftOut[name]
		return needs, ok
	}
	path = append(path, name)
	for _, dep := range deps {
		depName, minimum, parsed := modresolver.ParseDependency(dep)
		if !parsed {
			continue
		}
		if needs, ok = h.edgeNeed(depName, minimum, path); ok {
			return needs, true
		}
	}
	return PackageVersion{}, false
}

// edgeNeed is need for a dependency on name at minimum or newer. A dependency the server already meets, or that
// the batch moves itself, needs nothing.
func (h *heldUpdates) edgeNeed(name, minimum string, path []string) (needs PackageVersion, ok bool) {
	if i := slices.Index(path, name); i >= 0 {
		// The resolver refuses a cycle. It would not walk one through a mod the batch moved.
		for _, member := range path[i:] {
			if needs, ok = h.leftOut[member]; ok {
				return needs, true
			}
		}
		return PackageVersion{}, false
	}
	installed, present := h.idx.Installed(name)
	if h.offered[name] || h.idx.Held(name) || present && !newer(minimum, installed) {
		return PackageVersion{}, false
	}
	if h.idx.RaisesSkipped(name, minimum) {
		return PackageVersion{FullName: name, Version: minimum}, true
	}
	return h.need(name, minimum, path)
}

// skippedSince is the first package of closure that it raises to a version the server skips by a skip added at
// since or later.
func (idx *Index) skippedSince(closure modresolver.Closure, since time.Time) (PackageVersion, bool) {
	for _, n := range closure.Nodes {
		if !n.NoOp && idx.RaisesSkipped(n.FullName, n.Version) && idx.skips.ModSince(n.FullName, n.Version, since) {
			return PackageVersion{FullName: n.FullName, Version: n.Version}, true
		}
	}
	return PackageVersion{}, false
}

// UpdatesNeedSkipped reports whether installing targets together raises a mod to a version the server skips.
func (p *Planner) UpdatesNeedSkipped(ctx context.Context, instanceID string, targets []UpdateTarget) (bool, error) {
	idx := NewIndex(ctx, p.DB, instanceID, source.Source{}, p.Enabled)
	if idx.err != nil || !idx.skips.AnyMod() {
		return false, idx.err
	}
	skipped := false
	// The job reports a batch that does not resolve.
	if closure, err := updateClosure(targets, idx); err == nil {
		_, skipped = idx.skippedSince(closure, time.Time{})
	}
	return skipped, idx.err
}

// QueuedInstallNeeds is the version that the queued install q raises a mod to and that the server skipped after
// q was queued. ok is false when there is none.
func (p *Planner) QueuedInstallNeeds(
	ctx context.Context, inst *store.Instance, q *store.QueuedModInstall,
) (needs PackageVersion, ok bool, err error) {
	prefer, _ := source.ByName(q.Source)
	idx := NewIndex(ctx, p.DB, inst.ID, prefer, p.Enabled)
	if idx.err != nil || !idx.skips.AnyMod() {
		return PackageVersion{}, false, idx.err
	}
	// The job reports an install that does not resolve.
	if plan, err := p.PlanInstall(ctx, inst, q.FullName, q.Version, idx); err == nil {
		needs, ok = idx.skippedSince(plan.Closure, q.CreatedAt)
	}
	return needs, ok, idx.err
}
