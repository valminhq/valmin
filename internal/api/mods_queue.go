package api

import (
	"net/http"
	"strings"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/store"
)

// queuedModView is one mod change waiting for its server to stop. Version and Source are an
// install's; RemoveOrphans and RemoveConfigs an uninstall's.
type queuedModView struct {
	FullName      string               `json:"full_name"`
	Action        store.ModQueueAction `json:"action"`
	Version       string               `json:"version"`
	Source        string               `json:"source"`
	RemoveOrphans bool                 `json:"remove_orphans,omitempty"`
	RemoveConfigs bool                 `json:"remove_configs,omitempty"`
	CreatedAt     string               `json:"created_at"`
}

// modQueueView is GET /instances/{id}/mods/queue: the changes in the order they will run.
type modQueueView struct {
	Queued []queuedModView `json:"queued"`
}

// queueModRequest is POST /instances/{id}/mods/queue's body: an install's package request, or
// with Action set, the uninstall, enable or disable of an installed package.
type queueModRequest struct {
	resolveRequest
	Action        store.ModQueueAction `json:"action"`
	RemoveOrphans bool                 `json:"remove_orphans"`
	RemoveConfigs bool                 `json:"remove_configs"`
}

func toQueuedModView(q *store.QueuedModInstall) queuedModView {
	action := q.Action
	if action == "" {
		action = store.ModQueueInstall
	}
	return queuedModView{
		FullName: q.FullName, Action: action, Version: q.Version, Source: q.Source,
		RemoveOrphans: q.RemoveOrphans, RemoveConfigs: q.RemoveConfigs,
		CreatedAt: q.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func toModQueueView(queued []store.QueuedModInstall) modQueueView {
	view := modQueueView{Queued: make([]queuedModView, 0, len(queued))}
	for i := range queued {
		view.Queued = append(view.Queued, toQueuedModView(&queued[i]))
	}
	return view
}

// listModQueue handles GET /instances/{id}/mods/queue, gated on mods.list.
func (m *Mods) listModQueue(w http.ResponseWriter, r *http.Request) {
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
	queued, err := m.DB.QueuedModInstalls(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusOK, toModQueueView(queued))
}

// queueModChange handles POST /instances/{id}/mods/queue: a mod change to run once the server
// is stopped. An install takes the body of POST /instances/{id}/mods; an uninstall, enable or
// disable is checked against the installed mods now and again when it runs. A change replaces
// any queued for the same package. Asking for the state a mod is already in cancels its queued
// enable or disable and answers 204.
func (m *Mods) queueModChange(w http.ResponseWriter, r *http.Request) {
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
	if _, ok := m.mustLoadInstance(w, r, id); !ok {
		return
	}
	var body queueModRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if err := validateQueueModRequest(&body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	q := &store.QueuedModInstall{
		InstanceID: id, FullName: body.FullName, Action: body.Action, RequestedBy: u.ID,
		Version: body.Version, Source: body.Source,
		RemoveOrphans: body.RemoveOrphans, RemoveConfigs: body.RemoveConfigs,
	}
	if !m.checkQueuedChange(w, r, u, id, &body) {
		return
	}
	if err := m.DB.QueueModInstall(r.Context(), q); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	q.CreatedAt = time.Now()
	JSON(w, r, http.StatusCreated, toQueuedModView(q))
}

// checkQueuedChange checks an uninstall, enable or disable against the installed mods before it
// is queued, with the answers the immediate request gives. A toggle to the state the mod is
// already in cancels its queued one. It writes the response and reports false when nothing is to
// be queued.
func (m *Mods) checkQueuedChange(
	w http.ResponseWriter, r *http.Request, u *store.User, id string, body *queueModRequest,
) bool {
	switch body.Action {
	case store.ModQueueInstall:
		// Its package is resolved when it runs, as a direct install's is.
	case store.ModQueueUninstall:
		if body.RemoveConfigs && !m.Authz.Can(r.Context(), u, authz.ConfigEdit, id) {
			apierr.Write(w, r, apierr.New(errcode.Forbidden))
			return false
		}
		if _, err := m.plan.RemovalSet(r.Context(), id, body.FullName, body.RemoveOrphans); err != nil {
			writeRemovalError(w, r, err)
			return false
		}
	case store.ModQueueEnable, store.ModQueueDisable:
		enable := body.Action == store.ModQueueEnable
		row, err := m.plan.PlanToggle(r.Context(), id, body.FullName, enable)
		if err != nil {
			writeToggleError(w, r, err)
			return false
		}
		if row.Enabled == enable {
			m.cancelQueuedToggle(w, r, id, body.FullName)
			return false
		}
	}
	return true
}

// validateQueueModRequest checks a queued change's fields: an install's as POST
// /instances/{id}/mods checks them, and for any other action a package name and only the options
// that action reads. An omitted action is an install.
func validateQueueModRequest(body *queueModRequest) error {
	if body.Action == "" {
		body.Action = store.ModQueueInstall
	}
	var val apierr.Validation
	switch body.Action {
	case store.ModQueueInstall:
		if body.RemoveOrphans || body.RemoveConfigs {
			val.Add("remove_orphans", apierr.FieldInvalid, "Only an uninstall takes removal options.")
			return val.Err()
		}
		return validatePackageRequest(&body.resolveRequest)
	case store.ModQueueUninstall, store.ModQueueEnable, store.ModQueueDisable:
	default:
		val.Add("action", apierr.FieldNotAnOption, "action is one of install, uninstall, enable, disable.")
	}
	if strings.TrimSpace(body.FullName) == "" {
		val.Add("full_name", apierr.FieldRequired, "full_name is required.")
	}
	if body.Version != "" || body.Source != "" || body.Unowned != "" {
		val.Add("version", apierr.FieldInvalid, "Only an install takes version, source or unowned.")
	}
	if body.Action != store.ModQueueUninstall && (body.RemoveOrphans || body.RemoveConfigs) {
		val.Add("remove_orphans", apierr.FieldInvalid, "Only an uninstall takes removal options.")
	}
	return val.Err()
}

// cancelQueuedToggle takes off the queue an enable or disable of fullName, which a request for
// the state the mod is already in withdraws, and answers 204. Any other queued change stays.
func (m *Mods) cancelQueuedToggle(w http.ResponseWriter, r *http.Request, id, fullName string) {
	if err := m.DB.UnqueueModToggle(r.Context(), id, fullName); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// queueModUpdates handles POST /instances/{id}/mods/updates/queue: the confirmed targets of
// POST /instances/{id}/mods/updates, queued together for the next stop or restart. A mod with a
// removal or switch queued keeps it and is left out. It answers with the whole queue.
func (m *Mods) queueModUpdates(w http.ResponseWriter, r *http.Request) {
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
	if _, ok := m.mustLoadInstance(w, r, id); !ok {
		return
	}
	var body applyUpdatesRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	var val apierr.Validation
	targets, err := m.checkUpdateTargets(r.Context(), id, body.Targets, &val)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := val.Err(); err != nil {
		apierr.Write(w, r, err)
		return
	}
	entries := make([]store.QueuedModInstall, len(targets))
	for i, t := range targets {
		entries[i] = store.QueuedModInstall{
			InstanceID: id, FullName: t.FullName, Version: t.Version, Source: t.Source, RequestedBy: u.ID,
		}
	}
	if err := m.DB.QueueModInstalls(r.Context(), entries); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	queued, err := m.DB.QueuedModInstalls(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	JSON(w, r, http.StatusCreated, toModQueueView(queued))
}

// unqueueModInstall handles DELETE /instances/{id}/mods/queue/{full_name}: withdraw a queued change.
func (m *Mods) unqueueModInstall(w http.ResponseWriter, r *http.Request) {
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
	removed, err := m.DB.UnqueueModInstall(r.Context(), id, r.PathValue("full_name"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !removed {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
