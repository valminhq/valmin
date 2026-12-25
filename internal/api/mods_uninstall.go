package api

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

// uninstallMod is DELETE /instances/{id}/mods/{full_name} (04 §3): remove a package's
// files, driven by the manifest recorded when it was installed and by nothing else (B9).
func (m *Mods) uninstallMod(w http.ResponseWriter, r *http.Request) {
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
	removeOrphans, err := parseBoolQuery(r, "remove_orphans")
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	removeConfigs, err := parseBoolQuery(r, "remove_configs")
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	if removeConfigs && !m.Authz.Can(r.Context(), u, authz.ConfigEdit, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}

	names, configs, err := m.plan.PlanUninstall(
		r.Context(),
		inst,
		r.PathValue("full_name"),
		removeOrphans,
		removeConfigs,
	)
	if err != nil {
		writeRemovalError(w, r, err)
		return
	}

	detail := map[string]any{"full_names": names}
	if len(configs) > 0 {
		detail["configs"] = configs
	}
	job, err := m.install.SubmitUninstall(r.Context(), inst, names, configs, u.ID,
		jobAudit(r.Context(), u.ID, id, store.AuditInstancesModsUninstall, detail))
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// parseBoolQuery reads an opt-in boolean query parameter, such as uninstall's offer to remove
// unused dependencies and leftover config files. Absent is false.
func parseBoolQuery(r *http.Request, name string) (bool, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, apierr.New(errcode.InvalidParameter).With("parameter", name).Wrap(err)
	}
	return v, nil
}

// writeRemovalError maps the two answers an uninstall request can be refused with onto the
// registry: a mod that is not there, and one another mod needs.
func writeRemovalError(w http.ResponseWriter, r *http.Request, err error) {
	var notInstalled *manager.NotInstalledError
	if errors.As(err, &notInstalled) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	var required *manager.RequiredByError
	if errors.As(err, &required) {
		apierr.Write(w, r, apierr.New(errcode.ModConflict).
			With("required_by", required.By).
			Wrap(err))
		return
	}
	apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
}

// modPatchRequest is PATCH /instances/{id}/mods/{full_name}'s body. Every field is optional
// and a nil one is left alone, so a client that knows about one field cannot blank another by
// omitting it.
type modPatchRequest struct {
	Side    *string `json:"side"`
	Enabled *bool   `json:"enabled"`
	Locked  *bool   `json:"locked"`
	// SkipVersion is a version to leave alone, with every older one, or "" to skip none.
	SkipVersion *string `json:"skip_version"`
}

// sides is 04 §2's CHECK constraint, restated where the request is validated so a bad value
// is a 422 naming the field rather than a constraint violation surfacing as a 500.
var sides = map[string]bool{
	store.SideServerOnly: true, store.SideClientRequired: true, store.SideClientOptional: true,
	store.SideUnknown: true,
}

// decodeModPatch reads and validates the body. A request that sets nothing is refused
// rather than answered with an unchanged row: it is a client that thinks it changed
// something, which is the shape of failure ADR-050's unknown-field rejection exists for.
func decodeModPatch(w http.ResponseWriter, r *http.Request) (modPatchRequest, bool) {
	var body modPatchRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return body, false
	}
	var val apierr.Validation
	if body.Side == nil && body.Enabled == nil && body.Locked == nil && body.SkipVersion == nil {
		val.Add("side", apierr.FieldRequired, "Give at least one of side, enabled, locked or skip_version.")
	}
	if body.Side != nil && !sides[*body.Side] {
		val.Add("side", apierr.FieldInvalid,
			"side is one of server_only, client_required, client_optional, unknown.")
	}
	// A label is a row edit answered with the row; enabling moves files and is answered with a
	// job. One request cannot be both.
	if body.Enabled != nil && (body.Side != nil || body.Locked != nil || body.SkipVersion != nil) {
		val.Add("enabled", apierr.FieldInvalid,
			"Change enabled on its own: it moves the mod's files and runs as a job.")
	}
	if err := val.Err(); err != nil {
		apierr.Write(w, r, err)
		return body, false
	}
	return body, true
}

// patchMod is PATCH /instances/{id}/mods/{full_name} (04 §3): the admin's own labels on an
// installed mod.
//
// A `side` carries down the dependency closure, since a client that needs a mod needs what
// that mod needs, and tagging a closure by hand is where an operator ships a client profile
// missing one package (ADR-175). It only ever raises a tag: the strongest claim on a shared
// dependency is the true one.
//
// `side` is only ever set by an admin, here or by accepting suggestions in labelMods: the
// registry's tags are not reliable enough to label a mod by themselves.
//
// `locked` holds the mod at its installed version: Update all skips it, and an install that
// would move it is refused with a conflict instead. It changes no file, so it is a label too,
// and every change is written to the audit log.
//
// `skip_version` leaves one release, and any older one, out of Update all and scheduled updates; `""` ends
// the skip. It changes no file either, and is audited too.
//
// `enabled` is not a label: it moves the package's files in or out of server/ (Q37), so it is
// answered with a job, needs a stopped server, and is sent on its own.
func (m *Mods) patchMod(w http.ResponseWriter, r *http.Request) {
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
	if !m.mustLoadTaggableInstance(w, r, id) {
		return
	}

	body, ok := decodeModPatch(w, r)
	if !ok {
		return
	}

	fullName := r.PathValue("full_name")
	if body.Enabled != nil {
		m.submitToggle(w, r, u, id, fullName, *body.Enabled)
		return
	}
	if !m.checkSkip(w, r, id, fullName, body.SkipVersion) {
		return
	}
	if body.Locked != nil && !m.setLocked(w, r, u, id, fullName, *body.Locked) {
		return
	}
	if body.SkipVersion != nil && !m.setSkip(w, r, u, id, fullName, *body.SkipVersion) {
		return
	}
	if body.Side != nil && !m.setSide(w, r, id, fullName, *body.Side) {
		return
	}
	m.writeInstalledMod(w, r, id, fullName)
}

// writeInstalledMod answers with one installed mod's row, or a 404 when it is not installed. It carries no load
// status, which only the installed list reads.
func (m *Mods) writeInstalledMod(w http.ResponseWriter, r *http.Request, id, fullName string) {
	mods, err := m.DB.InstanceMods(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	i := slices.IndexFunc(mods, func(mod store.InstanceMod) bool { return mod.FullName == fullName })
	if i < 0 {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	pkg, err := m.indexedPackage(r.Context(), fullName, mods[i].Source, nil)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	skips, err := m.DB.UpdateSkips(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	view := toInstalledModView(&mods[i], pkg, nil)
	withSkips(&view, skips)
	JSON(w, r, http.StatusOK, view)
}

// setLocked writes a version lock and its audit entry. It writes the response and reports false
// when the request cannot go ahead.
func (m *Mods) setLocked(
	w http.ResponseWriter, r *http.Request, u *store.User, id, fullName string, locked bool,
) bool {
	version, _, installed, err := m.DB.InstanceModVersion(r.Context(), id, fullName)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if !installed {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return false
	}
	found, err := m.DB.SetInstanceModLocked(r.Context(), id, fullName, locked)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return false
	}
	action := store.AuditInstancesModsUnlock
	if locked {
		action = store.AuditInstancesModsLock
	}
	if err := m.DB.WriteAuditLog(r.Context(), &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: action, IP: clientIP(r.Context()),
		Detail: store.AuditDetail(map[string]string{"full_name": fullName, "version": version}),
	}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	return true
}

// checkSkip refuses to skip a version that is not newer than the installed one, or of a mod that is not
// installed. Nil and "" skip nothing. It writes the response and reports false when it refuses.
func (m *Mods) checkSkip(w http.ResponseWriter, r *http.Request, id, fullName string, version *string) bool {
	if version == nil {
		return true
	}
	installed, _, found, err := m.DB.InstanceModVersion(r.Context(), id, fullName)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return false
	}
	if *version != "" && !manager.Newer(*version, installed) {
		writeFieldError(w, r, "skip_version", apierr.FieldInvalid,
			"Skip a version newer than the installed "+installed+".")
		return false
	}
	return true
}

// setSkip makes the server leave version of a mod alone, or skip none of its versions when version is empty. It
// writes the response and reports false when that fails.
func (m *Mods) setSkip(
	w http.ResponseWriter, r *http.Request, u *store.User, id, fullName, version string,
) bool {
	entry := &store.AuditEntry{UserID: u.ID, InstanceID: id, IP: clientIP(r.Context())}
	var err error
	if version == "" {
		entry.Action = store.AuditInstancesModsAllow
		entry.Detail = store.AuditDetail(map[string]string{"full_name": fullName})
		err = m.DB.AllowModVersions(r.Context(), id, fullName, entry)
	} else {
		entry.Action = store.AuditInstancesModsSkip
		entry.Detail = store.AuditDetail(map[string]string{"full_name": fullName, "version": version})
		err = m.DB.SkipModVersion(r.Context(), id, fullName, version, entry)
	}
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	return true
}

// allowMods is DELETE /instances/{id}/mods/skips: the server skips no mod version any more.
func (m *Mods) allowMods(w http.ResponseWriter, r *http.Request) {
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
	if !m.mustLoadTaggableInstance(w, r, id) {
		return
	}
	if err := m.DB.AllowModVersions(r.Context(), id, "", &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesModsAllow, IP: clientIP(r.Context()),
	}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setSide writes a side tag and raises it down the mod's dependency closure. It writes the
// response and reports false when the request cannot go ahead.
func (m *Mods) setSide(w http.ResponseWriter, r *http.Request, id, fullName, side string) bool {
	found, err := m.DB.SetInstanceModSide(r.Context(), id, fullName, side)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return false
	}
	mods, err := m.DB.InstanceMods(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	raise, err := m.plan.DependenciesToRaise(r.Context(), mods, fullName, side)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	if err := m.DB.RaiseInstanceModSides(r.Context(), id, raise, side); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return false
	}
	return true
}

// mustLoadInstance reads id, writing a 500 on a read failure and a 404 on a missing row.
func (m *Mods) mustLoadInstance(w http.ResponseWriter, r *http.Request, id string) (*store.Instance, bool) {
	inst, err := m.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return nil, false
	}
	if inst == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return nil, false
	}
	return inst, true
}

// mustLoadTaggableInstance is patchMod's preamble. It deliberately does not require the
// server to be stopped: `side` is a label nothing on disk or in the container reads, so the
// reason install and uninstall wait for a stopped server — BepInEx reads the plugin directory
// once at startup (B11, C19) — does not apply to it. `enabled` does move files, and its own
// path adds the stopped check. An outstanding definition step still blocks, since the chain
// reinstalls the mods whose tags these are (ADR-164).
//
// Writes the response and reports false when the request cannot go ahead.
func (m *Mods) mustLoadTaggableInstance(w http.ResponseWriter, r *http.Request, id string) bool {
	if _, ok := m.mustLoadInstance(w, r, id); !ok {
		return false
	}
	return operationSettled(w, r, m.DB, id)
}

// mustLoadEditableInstance is the preamble the two mod-writing endpoints share: the instance,
// stopped, and owing no outstanding definition step. BepInEx reads the plugin directory once at
// startup, so changing it under a running server does nothing until a restart and risks pulling
// a file out from under a process holding it open (B11, C19); an open operation would overwrite
// the change with the definition the chain still owes (ADR-164). patchMod writes no file and
// has a lighter preamble of its own.
//
// Writes the response and reports false when the request cannot go ahead.
func (m *Mods) mustLoadEditableInstance(
	w http.ResponseWriter, r *http.Request, id string,
) (*store.Instance, bool) {
	inst, ok := m.mustLoadInstance(w, r, id)
	if !ok {
		return nil, false
	}
	if instance.State(inst.State) != instance.StateStopped {
		apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped).With("state", inst.State))
		return nil, false
	}
	if !operationSettled(w, r, m.DB, id) {
		return nil, false
	}
	return inst, true
}
