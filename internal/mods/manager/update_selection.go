package manager

import (
	"context"
	"fmt"
	"slices"

	"github.com/valminhq/valmin/internal/mods/semver"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// CompletedListings reports the registries whose catalogue holds a complete listing.
func CompletedListings(ctx context.Context, db *store.DB) (map[source.Source]bool, error) {
	out := map[source.Source]bool{}
	for _, src := range source.All() {
		var stamp string
		ok, err := db.CatalogueStateGet(ctx, ListingCompletedKey(src), &stamp)
		if err != nil {
			return nil, fmt.Errorf("read the listing state of %s: %w", src, err)
		}
		out[src] = ok
	}
	return out, nil
}

// Unlisted reports whether the installed registry's last complete listing omitted a package.
// Before any complete listing nothing counts as unlisted.
func Unlisted(c *store.CataloguedMod, completed map[source.Source]bool) bool {
	if !completed[c.Source] {
		return false
	}
	return c.Package == nil || c.UnlistedAt != ""
}

// ModUpdateVersion offers only a newer version from the installed registry.
func ModUpdateVersion(mod *store.InstanceMod, pkg *store.ModPackage) string {
	if pkg == nil || pkg.Source != mod.Source {
		return ""
	}
	installed, installedOK := semver.ParseVersion(mod.Version)
	latest, latestOK := semver.ParseVersion(pkg.LatestVersion)
	if installedOK && latestOK && semver.Compare(latest, installed) > 0 {
		return pkg.LatestVersion
	}
	return ""
}

// OfferedUpdates is what the catalogue offers the installed mods of a server.
type OfferedUpdates struct {
	// Targets are the updates Update all installs.
	Targets []UpdateTarget
	// HeldBack maps a mod left out of Targets to the skipped version its update needs.
	HeldBack map[string]PackageVersion
}

// PackageVersion names one version of a package.
type PackageVersion struct {
	FullName string `json:"full_name"`
	Version  string `json:"version"`
}

// PendingUpdates selects packages that can move to a newer indexed version.
func (p *Planner) PendingUpdates(ctx context.Context, instanceID string) ([]UpdateTarget, error) {
	offered, err := p.OfferedUpdates(ctx, instanceID)
	return offered.Targets, err
}

// OfferedUpdates selects packages that can move to a newer indexed version. It leaves out a version the server
// skips, and an update that cannot be installed without one.
func (p *Planner) OfferedUpdates(ctx context.Context, instanceID string) (OfferedUpdates, error) {
	rows, err := p.DB.InstanceModsCatalogued(ctx, instanceID)
	if err != nil {
		return OfferedUpdates{}, fmt.Errorf("read installed mods: %w", err)
	}
	completed, err := CompletedListings(ctx, p.DB)
	if err != nil {
		return OfferedUpdates{}, err
	}
	members, err := p.PackMembership(ctx, rows)
	if err != nil {
		return OfferedUpdates{}, err
	}
	skips, err := p.DB.UpdateSkips(ctx, instanceID)
	if err != nil {
		return OfferedUpdates{}, fmt.Errorf("read the skipped mod versions: %w", err)
	}
	targets := []UpdateTarget{}
	leftOut := map[string]PackageVersion{}
	for i := range rows {
		if !p.movable(&rows[i], members) || Unlisted(&rows[i], completed) {
			continue
		}
		version := ModUpdateVersion(&rows[i].InstanceMod, rows[i].Package)
		if version == "" {
			continue
		}
		if skips.Mod(rows[i].FullName, version) {
			leftOut[rows[i].FullName] = PackageVersion{FullName: rows[i].FullName, Version: version}
			continue
		}
		targets = append(targets, UpdateTarget{
			FullName: rows[i].FullName, Source: rows[i].Source.String(),
			FromVersion: rows[i].Version, Version: version,
		})
	}
	if !skips.AnyMod() {
		return OfferedUpdates{Targets: targets}, nil
	}
	return holdBack(targets, leftOut, NewIndex(ctx, p.DB, instanceID, source.Source{}, p.Enabled))
}

// movable reports whether Update all may move an installed mod: it is enabled, unlocked and from an enabled
// registry, and neither a modpack nor a mod following one.
func (p *Planner) movable(row *store.CataloguedMod, members map[string]PackMember) bool {
	member, inPack := members[row.FullName]
	return row.Enabled && !row.Locked && !IsPack(row.Package) &&
		(!inPack || !FollowsPack(&row.InstanceMod, member.Version)) && slices.Contains(p.Enabled, row.Source)
}

// updateIssue describes one invalid confirmed update target.
type updateIssue struct {
	Field   string
	Message string
}

// CheckUpdateTargets validates the confirmed versions against current installed rows.
func (p *Planner) CheckUpdateTargets(
	ctx context.Context, instanceID string, targets []UpdateTarget,
) ([]UpdateTarget, []updateIssue, error) {
	if len(targets) == 0 {
		return nil, []updateIssue{{Field: "targets", Message: "Name at least one mod to update."}}, nil
	}
	rows, err := p.DB.InstanceMods(ctx, instanceID)
	if err != nil {
		return nil, nil, fmt.Errorf("read installed mods: %w", err)
	}
	byName := make(map[string]*store.InstanceMod, len(rows))
	for i := range rows {
		byName[rows[i].FullName] = &rows[i]
	}
	seen := map[string]bool{}
	out := make([]UpdateTarget, 0, len(targets))
	var issues []updateIssue
	for i, target := range targets {
		field := fmt.Sprintf("targets[%d]", i)
		row := byName[target.FullName]
		message := ""
		switch {
		case seen[target.FullName]:
			message = target.FullName + " is named twice."
		case row == nil:
			message = target.FullName + " is not installed on this server."
		case !row.Enabled:
			message = target.FullName + " is disabled. Enable it before updating it."
		case row.Locked:
			message = target.FullName + " is locked. Unlock it before updating it."
		case target.Source != row.Source.String():
			message = target.FullName + " was installed from " + row.Source.String() + " and updates from there only."
		case !slices.Contains(p.Enabled, row.Source):
			message = row.Source.String() + " is not enabled on this panel."
		case !newer(target.Version, row.Version):
			message = target.Version + " is not newer than the installed " + row.Version + "."
		default:
			out = append(out, UpdateTarget{
				FullName: target.FullName, Source: target.Source,
				FromVersion: row.Version, Version: target.Version,
			})
		}
		if message != "" {
			issues = append(issues, updateIssue{Field: field, Message: message})
		}
		seen[target.FullName] = true
	}
	return out, issues, nil
}
