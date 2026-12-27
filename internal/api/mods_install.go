package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// installMods handles POST /instances/{id}/mods: resolve, download, place, and record a
// manifest per package. It answers 202 with a job.
func (m *Mods) installMods(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !m.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !m.Authz.Can(r.Context(), u, authz.ModsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := m.mustLoadEditableInstance(w, r, id)
	if !ok {
		return
	}

	body, ok := decodePackageRequest(w, r)
	if !ok {
		return
	}

	audit, err := m.installAudit(r.Context(), u.ID, id, body)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	job, err := m.submitInstall(r.Context(), inst, body, u.ID, audit, nil)
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// modVersionChange is one package moving between versions in audit detail. From is empty for a
// package that was not installed.
type modVersionChange struct {
	FullName string `json:"full_name"`
	From     string `json:"from,omitempty"`
	To       string `json:"to"`
}

// modInstallDetail is the audit detail of one package install.
type modInstallDetail struct {
	modVersionChange
	Source string `json:"source"`
}

// installAudit is the audit entry of an install request, recording the version it replaces. The
// registry is the one the operator named, else the one an installed copy came from, which is
// where the job resolves it.
func (m *Mods) installAudit(
	ctx context.Context, userID, instanceID string, req resolveRequest,
) (*store.AuditEntry, error) {
	from, installedFrom, installed, err := m.DB.InstanceModVersion(ctx, instanceID, req.FullName)
	if err != nil {
		return nil, fmt.Errorf("read the installed version of %s: %w", req.FullName, err)
	}
	src := req.Source
	if src == "" && installed {
		src = installedFrom.String()
	}
	return jobAudit(ctx, userID, instanceID, store.AuditInstancesModsInstall, modInstallDetail{
		modVersionChange: modVersionChange{FullName: req.FullName, From: from, To: req.Version},
		Source:           src,
	}), nil
}

// submitInstall converts the HTTP request into a manager install submission.
func (m *Mods) submitInstall(
	ctx context.Context,
	inst *store.Instance,
	req resolveRequest,
	requestedBy string,
	audit *store.AuditEntry,
	afterFinish func(context.Context),
) (*store.Job, error) {
	return m.install.Submit(ctx, &manager.InstallSubmission{
		Instance: inst, RequestedBy: requestedBy, Audit: audit, AfterFinish: afterFinish,
		Payload: &manager.InstallPayload{
			FullName: req.FullName, Version: req.Version, Source: req.Source, Unowned: req.Unowned,
		},
	})
}

// installedModView is one row of GET /instances/{id}/mods. The file manifest is not on it:
// it belongs to uninstall, runs to thousands of paths, and no screen renders it.
type installedModView struct {
	FullName string `json:"full_name"`
	// Source is the registry the installed files came from, so the UI can mark it and compare
	// an available update against the same registry rather than the other one.
	Source string `json:"source"`
	// The package's author and its own name, carried separately so a screen can render
	// "Warfare, by Therzie" rather than the ident. Read from the catalogue and never split out of
	// FullName, whose halves may each contain a hyphen; empty when the catalogue holds no row.
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	// UpdateVersion is the newer version the registry offers, empty while the server skips it: SkippedVersion
	// names it then.
	UpdateVersion  string `json:"update_version"`
	SkippedVersion string `json:"skipped_version"`
	// HeldBackBy is the skipped version of another mod that this update needs, which leaves it out of Update
	// all, null when it needs none. Only the installed list reports it.
	HeldBackBy   *manager.PackageVersion `json:"held_back_by"`
	IsDeprecated bool                    `json:"is_deprecated"`
	// NotIndexed is a package its own registry's last complete listing did not carry. Nothing
	// about it can be read any more, which is not the same as an author saying nothing, so it is
	// reported rather than left to look like a healthy row (Q39).
	NotIndexed  bool   `json:"not_indexed"`
	InstalledAs string `json:"installed_as"`
	Side        string `json:"side"`
	// SuggestedSide is the label the package's registry tags point to, "" once the mod is
	// labelled or when they say nothing.
	SuggestedSide string `json:"suggested_side"`
	Enabled       bool   `json:"enabled"`
	// Locked holds the mod at Version: Update all skips it and no install moves it.
	Locked bool `json:"locked"`
	// IsPack is a modpack: a package whose dependencies are the mods it bundles.
	IsPack bool `json:"is_pack"`
	// Pack is the installed modpack naming this mod, PackVersion the version that pack pins,
	// and PackOverride true when the mod no longer follows the pack: it is locked, was installed
	// by hand, or sits at another version. Empty and false outside any installed modpack.
	Pack         string `json:"pack"`
	PackVersion  string `json:"pack_version"`
	PackOverride bool   `json:"pack_override"`
	InstalledAt  string `json:"installed_at"`
	FileCount    int    `json:"file_count"`
	// ConfigFileCount is how many of FileCount are under BepInEx/config/: the files an
	// uninstall leaves in place, since they hold the admin's settings.
	ConfigFileCount int `json:"config_file_count"`
	// ConfigFiles names, sorted, the config files this package placed that the configs endpoints
	// serve, as those endpoints name them. A file a plugin writes on first launch is not listed.
	ConfigFiles []string `json:"config_files"`
	// LeftoverConfigs names, sorted, the config files in the config directory that belong to this
	// package alone: the ones it placed and the ones its plugin wrote. An uninstall leaves them
	// unless asked to remove them. Omitted outside the installed list.
	LeftoverConfigs []string `json:"leftover_configs,omitempty"`
	// LoadStatus is this mod's load verification. Null means there is nothing to compare
	// against — no BepInEx log yet, or a package that places no plugin — and is distinct
	// from LoadNotSeen, which is an observation.
	LoadStatus *string `json:"load_status"`
	// LoadError is the loader's own line naming the failure when LoadStatus is LoadFailed, the
	// exception that ended the load when it is LoadCrashed, and null otherwise.
	LoadError *string `json:"load_error"`
	// LogErrors are the first maxModLogErrors distinct errors in the loader log's last run that
	// name this mod, matched by name, so a likely link rather than a certain one. LogErrorCount
	// is how many distinct errors named it, among the run's first 200 distinct ones. Both are
	// empty for a disabled mod or one installed after that run.
	LogErrors     []loaderErrorView `json:"log_errors"`
	LogErrorCount int               `json:"log_error_count"`
}

// loaderErrorView is one error from the loader log: the line that opened it, the lines that
// followed, such as its stack trace, and how often it repeated.
type loaderErrorView struct {
	Line   string   `json:"line"`
	Detail []string `json:"detail"`
	// Count is how many times the run logged this error, the same line and stack.
	Count int `json:"count"`
}

// maxModLogErrors bounds the errors one mod row carries.
const maxModLogErrors = 5

// Load statuses on installedModView. "failed" is a plugin the chainloader said it could not
// load; "crashed" is one that threw while loading, which the chainloader does not notice; "not_seen"
// is a plugin it said nothing about, which stays the superset for a failure no failure line describes.
const (
	LoadLoaded  = string(instance.ModLoaded)
	LoadNotSeen = string(instance.ModNotSeen)
	LoadFailed  = string(instance.ModFailed)
	LoadCrashed = string(instance.ModCrashed)
)

// pluginLoadView is the boot-level half of load verification: what BepInEx said it would
// load, what it named, and whether those two disagree.
type pluginLoadView struct {
	ObservedAt string `json:"observed_at"`
	// Declared is the count line's number, null when the run printed none.
	Declared *int `json:"declared"`
	Loaded   int  `json:"loaded"`
	// Failed is how many plugins the loader said it could not load.
	Failed int `json:"failed"`
	// Complete is whether the loader logged that it finished. Until then the counts are partial.
	Complete bool `json:"complete"`
	// Discrepancy is null when the two agree. It is reported rather than resolved: the
	// gap between them is a plugin BepInEx meant to load and never named.
	Discrepancy *string `json:"discrepancy"`
}

// listInstalledMods handles GET /instances/{id}/mods, gated on mods.list.
func (m *Mods) listInstalledMods(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !m.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !m.Authz.Can(r.Context(), u, authz.ModsList, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}

	inst, ok := m.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	mods, err := m.DB.InstanceModsCatalogued(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	// A log the panel cannot read costs the load statuses and nothing else — the installed
	// list comes from the database. Failing the page here would hide the screen an admin
	// reaches for precisely when their mods are not working.
	load, err := instance.ReadPluginLoad(inst.DataDir, m.Patterns)
	if err != nil {
		slog.WarnContext(r.Context(), "could not read the BepInEx log for load verification",
			slog.String("instance_id", id), slog.Any("error", err))
	}

	views, err := m.installedViews(r.Context(), inst, mods, load)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, map[string]any{"mods": views, "plugin_load": toPluginLoadView(load)})
}

// installedViews describes the mods installed on inst, in order, load being what the loader last reported.
func (m *Mods) installedViews(
	ctx context.Context, inst *store.Instance, mods []store.CataloguedMod, load *instance.PluginLoad,
) ([]installedModView, error) {
	completed, err := manager.CompletedListings(ctx, m.DB)
	if err != nil {
		return nil, err
	}
	members, err := m.plan.PackMembership(ctx, mods)
	if err != nil {
		return nil, err
	}
	left, err := m.leftOut(ctx, inst.ID)
	if err != nil {
		return nil, err
	}

	manifests := make(map[string][]string, len(mods))
	for i := range mods {
		manifests[mods[i].FullName] = instance.ManifestPaths(mods[i].FileManifest)
	}
	leftovers := leftoverConfigs(ctx, inst, manifests)
	logErrors := load.ErrorsByMod(manifests)

	views := make([]installedModView, 0, len(mods))
	for i := range mods {
		// The join answered the update and deprecation questions for every row (Q39). Only a
		// package the installed registry's catalogue lacks costs a lookup of its own, and only
		// for its author and display name, which another registry may still carry. A miss is
		// not an error — see installedModView.Namespace.
		pkg := mods[i].Package
		if pkg == nil {
			if pkg, err = m.indexedPackage(ctx, mods[i].FullName, mods[i].Source, nil); err != nil {
				return nil, err
			}
		}
		view := toInstalledModView(&mods[i].InstanceMod, pkg, load)
		withPack(&view, &mods[i].InstanceMod, members)
		view.LeftoverConfigs = leftovers[mods[i].FullName]
		withLogErrors(&view, logErrors[mods[i].FullName])
		m.withListing(&view, &mods[i], completed)
		left.mark(&view)
		views = append(views, view)
	}
	return views, nil
}

// withListing drops the update of a mod whose registry is off or no longer lists it, and reports the latter: its
// latest version is what the registry offered before it pulled the package, so nobody can install it.
func (m *Mods) withListing(view *installedModView, row *store.CataloguedMod, completed map[source.Source]bool) {
	view.NotIndexed = manager.Unlisted(row, completed)
	if _, enabled := m.Clients[row.Source]; !enabled || view.NotIndexed {
		view.UpdateVersion = ""
	}
}

// leftoverConfigs maps each installed package to the config files that belong to it alone. Like
// the log, an unreadable config directory costs these and nothing else.
func leftoverConfigs(ctx context.Context, inst *store.Instance, manifests map[string][]string) map[string][]string {
	plugins, err := instance.ConfigPlugins(inst.DataDir)
	if err != nil {
		slog.WarnContext(ctx, "could not read the config directory to match configs to mods",
			slog.String("instance_id", inst.ID), slog.Any("error", err))
	}
	return instance.ConfigOwners(manifests, plugins)
}

func toInstalledModView(m *store.InstanceMod, pkg *store.ModPackage, load *instance.PluginLoad) installedModView {
	var manifest []installer.ManifestEntry
	// A manifest that will not decode costs the file count and nothing else, so the row is
	// still listed: a mod the user can see and uninstall beats a 500 on the whole page.
	_ = json.Unmarshal([]byte(m.FileManifest), &manifest)
	var namespace, name string
	deprecated, suggested := false, ""
	if pkg != nil {
		namespace, name = pkg.Namespace, pkg.Name
		deprecated = pkg.Source == m.Source && pkg.IsDeprecated
	}
	if m.Side == store.SideUnknown {
		suggested = manager.SuggestedSide(pkg)
	}
	// A disabled mod is not meant to load, so there is nothing to verify (Q37).
	var status, loadErr *string
	if m.Enabled {
		status, loadErr = loadStatus(m, manifest, load)
	}
	configs, configFiles := 0, []string{}
	for _, e := range manifest {
		if !installer.UserConfig(e.Path) {
			continue
		}
		configs++
		// The configs endpoints address only a flat .cfg directly under the config directory.
		file := strings.TrimPrefix(e.Path, instance.ConfigDir+"/")
		if !strings.Contains(file, "/") && strings.HasSuffix(file, ".cfg") {
			configFiles = append(configFiles, file)
		}
	}
	slices.Sort(configFiles)
	return installedModView{
		Source:          m.Source.String(),
		IsDeprecated:    deprecated,
		FullName:        m.FullName,
		Namespace:       namespace,
		Name:            name,
		Version:         m.Version,
		UpdateVersion:   manager.ModUpdateVersion(m, pkg),
		InstalledAs:     m.InstalledAs,
		Side:            m.Side,
		SuggestedSide:   suggested,
		Enabled:         m.Enabled,
		Locked:          m.Locked,
		IsPack:          manager.IsPack(pkg),
		InstalledAt:     m.InstalledAt,
		FileCount:       len(manifest),
		ConfigFileCount: configs,
		ConfigFiles:     configFiles,
		LoadStatus:      status,
		LoadError:       loadErr,
		LogErrors:       []loaderErrorView{},
	}
}

// withLogErrors fills a view's loader log errors, leaving them empty unless the mod was meant
// to load in the run they come from: it is enabled and was installed before that run.
func withLogErrors(view *installedModView, errs []instance.LoaderError) {
	if view.LoadStatus == nil || *view.LoadStatus == loadPending {
		return
	}
	view.LogErrorCount = len(errs)
	for _, e := range errs[:min(len(errs), maxModLogErrors)] {
		view.LogErrors = append(view.LogErrors, loaderErrorView{Line: e.Line, Detail: e.Detail, Count: e.Count})
	}
}

// leftOutUpdates is what a server skips, and the mods whose update needs a skipped version of another one.
type leftOutUpdates struct {
	skips    store.UpdateSkips
	heldBack map[string]manager.PackageVersion
}

// leftOut reads which updates Update all leaves out of the server id.
func (m *Mods) leftOut(ctx context.Context, id string) (leftOutUpdates, error) {
	skips, err := m.DB.UpdateSkips(ctx, id)
	if err != nil || !skips.AnyMod() {
		return leftOutUpdates{skips: skips}, err
	}
	offered, err := m.plan.OfferedUpdates(ctx, id)
	return leftOutUpdates{skips: skips, heldBack: offered.HeldBack}, err
}

// mark sets on a mod's view whether its update is skipped or held back.
func (l leftOutUpdates) mark(view *installedModView) {
	withSkips(view, l.skips)
	if needs, ok := l.heldBack[view.FullName]; ok {
		view.HeldBackBy = &needs
	}
}

// withSkips moves an update the server skips from the view's update version to its skipped one.
func withSkips(view *installedModView, skips store.UpdateSkips) {
	if skips.Mod(view.FullName, view.UpdateVersion) {
		view.SkippedVersion, view.UpdateVersion = view.UpdateVersion, ""
	}
}

// withPack fills a view's modpack fields from the installed modpacks' membership.
func withPack(view *installedModView, row *store.InstanceMod, members map[string]manager.PackMember) {
	member, ok := members[row.FullName]
	if !ok {
		return
	}
	view.Pack, view.PackVersion = member.Pack, member.Version
	view.PackOverride = !manager.FollowsPack(row, member.Version)
}

// loadStatus reports whether one mod loaded, and the log line that says why when it failed or crashed.
// Null means no answer: the package places no plugin, or there is no chainloader run to read
// yet. A plugin installed after the last run is "pending", since that run could not load it.
func loadStatus(
	m *store.InstanceMod, manifest []installer.ManifestEntry, load *instance.PluginLoad,
) (status, reason *string) {
	paths := installer.Paths(manifest)
	if load != nil && instance.IsPlugin(paths) {
		if at, err := store.ParseTime(m.InstalledAt); err == nil && at.After(load.ObservedAt) {
			return new(loadPending), nil
		}
	}
	st, why := load.ModStatus(m.FullName, paths)
	if st == "" {
		return nil, nil
	}
	s := string(st)
	if st == instance.ModFailed || st == instance.ModCrashed {
		return &s, &why
	}
	return &s, nil
}

// loadPending is the load status of a plugin installed after the last chainloader run.
const loadPending = "pending"

func toPluginLoadView(load *instance.PluginLoad) *pluginLoadView {
	if load == nil {
		return nil
	}
	view := pluginLoadView{
		ObservedAt: load.ObservedAt.UTC().Format(time.RFC3339),
		Loaded:     load.LoadedCount(),
		Failed:     len(load.Failed),
		Complete:   load.Complete,
	}
	if load.Declared >= 0 {
		declared := load.Declared
		view.Declared = &declared
	}
	if d := load.Discrepancy(); d != "" {
		view.Discrepancy = &d
	}
	return &view
}

// decodePackageRequest reads the {full_name, version, source?} body both resolve and install
// take, answering 422 with the field errors if a required one is missing or source names no
// configured registry. An unrecognised registry is rejected rather than ignored: silently
// installing from the other one is the wrong bytes, not a near miss (B14).
func decodePackageRequest(w http.ResponseWriter, r *http.Request) (resolveRequest, bool) {
	var body resolveRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return body, false
	}
	if err := validatePackageRequest(&body); err != nil {
		apierr.Write(w, r, err)
		return body, false
	}
	return body, true
}

// validatePackageRequest checks the fields every install-shaped body carries.
func validatePackageRequest(body *resolveRequest) error {
	var val apierr.Validation
	if strings.TrimSpace(body.FullName) == "" {
		val.Add("full_name", apierr.FieldRequired, "full_name is required.")
	}
	if strings.TrimSpace(body.Version) == "" {
		val.Add("version", apierr.FieldRequired, "version is required.")
	}
	if name := strings.TrimSpace(body.Source); name != "" {
		if _, ok := source.ByName(name); !ok {
			val.Add("source", apierr.FieldInvalid, "source must name a configured mod registry.")
		}
	}
	if !body.Unowned.Valid() {
		val.Add("unowned", apierr.FieldNotAnOption, `unowned must be "keep" or "replace".`)
	}
	return val.Err()
}
