package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// moddedConfirmationMessage is what control.ErrModdedNotConfirmed reads as to the person who has to
// answer it. 09 §3 puts the consequence next to the choice, in these terms.
const moddedConfirmationMessage = "This instance has mods installed. A game update replaces " +
	"the server files, and the installed mods may not load against the new build. Confirm to continue."

// gameUpdateRoutes registers the game update of one server and its test on a copy.
func (h *Instances) gameUpdateRoutes(rt *routeTable) {
	rt.Handle("GET /api/v1/instances/{id}/update-status", http.HandlerFunc(h.updateStatus))
	rt.Handle("PUT /api/v1/instances/{id}/update-skip", http.HandlerFunc(h.skipUpdate))
	rt.Handle("DELETE /api/v1/instances/{id}/update-skip", http.HandlerFunc(h.allowUpdate))
	rt.Handle("GET /api/v1/instances/{id}/update-preview", http.HandlerFunc(h.updatePreview))
	rt.Handle("POST /api/v1/instances/{id}/update", http.HandlerFunc(h.updateGame))
	rt.Handle("GET /api/v1/instances/{id}/update-test", http.HandlerFunc(h.updateTestReport))
	rt.Handle("POST /api/v1/instances/{id}/update-test", http.HandlerFunc(h.startUpdateTest))
	rt.Handle("POST /api/v1/instances/{id}/update-test/apply", http.HandlerFunc(h.applyUpdateTest))
}

// updateGame is POST /instances/{id}/update: a game update of a stopped server, which is left
// stopped so its first start verifies that BepInEx and the plugins load. With "stop" in the body,
// a running server is stopped first and started again afterwards when "start" is set, as one
// stop_and_update job.
func (h *Instances) updateGame(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceUpdate, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	var body gameUpdateRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	around, ok := h.stopsFirst(w, r, u, inst, body.aroundStop)
	if !ok {
		return
	}
	// Checked before the submit, so an unconfirmed modded update creates no job row at all
	// rather than one that fails a second later.
	if err := control.ConfirmModded(inst, body.ConfirmModded); err != nil {
		if errors.Is(err, control.ErrModdedNotConfirmed) {
			writeFieldError(w, r, "confirm_modded", apierr.FieldRequired, moddedConfirmationMessage)
			return
		}
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	if err := h.ctl.GameUpdater.Check(inst); err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	if !body.AllowNewWorld {
		if err := h.checkBranchBuild(r.Context(), inst); err != nil {
			writeJobSubmitError(w, r, err)
			return
		}
	}

	audit := jobAudit(r.Context(), u.ID, id, store.AuditInstancesGameUpdate,
		gameUpdateAudit{AllowNewWorld: body.AllowNewWorld})
	var job *store.Job
	var err error
	if around {
		space, planErr := h.ctl.GameUpdater.Plan(r.Context(), inst, "")
		if planErr != nil {
			writeJobSubmitError(w, r, planErr)
			return
		}
		job, err = h.submitAroundStop(r.Context(), inst, &aroundStopJob{
			Kind: jobs.KindStopAndUpdate, Start: body.Start, RequestedBy: u.ID, Space: space,
			Payload: stopAndUpdatePayload{ConfirmModded: body.ConfirmModded, Start: body.Start},
			Audit:   audit,
			Work: control.ChainStep{
				Type: control.StepGameUpdate, Confirmed: body.ConfirmModded, AllowNewWorld: body.AllowNewWorld,
			},
		})
	} else {
		job, err = h.ctl.GameUpdater.Submit(r.Context(), &control.GameUpdateSubmission{
			Instance: inst, Confirmed: body.ConfirmModded, AllowNewWorld: body.AllowNewWorld,
			AllowSkipped: true, RequestedBy: u.ID, Audit: audit,
		})
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// checkBranchBuild returns a WorldTooNewError when the build an update of inst would install cannot read
// its world. A build that is not known passes, and the update checks it once it is downloaded.
func (h *Instances) checkBranchBuild(ctx context.Context, inst *store.Instance) error {
	status, err := control.ObserveGame(ctx, h.DB, inst)
	if err != nil {
		return err
	}
	build := buildToInstall(inst, &status)
	if build == "" {
		return nil
	}
	return h.ctl.GameBuilds.CheckUpdate(ctx, inst, build)
}

// maxAddedGroups and maxAddedFiles cap what an update preview lists: the groups on each side, and
// the files named in each group.
const (
	maxAddedGroups = 50
	maxAddedFiles  = 5
)

// updatePreviewView is what a game update keeps and removes of the files added to a server.
type updatePreviewView struct {
	Kept    []addedGroupView `json:"kept"`
	Removed []addedGroupView `json:"removed"`
	// RemovedKnown is false when the build the server runs is not cached, so added files outside
	// BepInEx cannot be told from the game's own and Removed lists none of them.
	RemovedKnown bool `json:"removed_known"`
}

// addedGroupView is a set of added files that look like one thing. Kind is loader, mod,
// mod_files or other; Files names the first few of FileCount.
type addedGroupView struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	FileCount int      `json:"file_count"`
	Files     []string `json:"files"`
}

// updatePreview is GET /instances/{id}/update-preview: what a game update would do with the files
// added to the server by hand or written by its mods.
func (h *Instances) updatePreview(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceUpdate, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	mods, err := h.DB.InstanceMods(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	added, err := instance.FindAddedFiles(inst.DataDir, instance.CacheDir(h.Cfg.Data.Root), mods)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	removed := added.Removed
	if len(added.ConfigLinks) > 0 {
		links := instance.AddedGroup{Kind: instance.AddedOther, Name: instance.ConfigDir, Files: added.ConfigLinks}
		removed = append([]instance.AddedGroup{links}, removed...)
	}
	JSON(w, r, http.StatusOK, updatePreviewView{
		Kept: addedGroupViews(added.Kept), Removed: addedGroupViews(removed), RemovedKnown: added.RemovedKnown,
	})
}

// addedGroupViews renders groups, folding those past maxAddedGroups into one last nameless group.
func addedGroupViews(groups []instance.AddedGroup) []addedGroupView {
	if len(groups) > maxAddedGroups {
		rest := instance.AddedGroup{Kind: instance.AddedOther}
		for _, g := range groups[maxAddedGroups-1:] {
			rest.Files = append(rest.Files, g.Files...)
		}
		groups = append(slices.Clone(groups[:maxAddedGroups-1]), rest)
	}
	out := make([]addedGroupView, 0, len(groups))
	for _, g := range groups {
		out = append(out, addedGroupView{
			Kind: string(g.Kind), Name: g.Name, FileCount: len(g.Files),
			Files: g.Files[:min(len(g.Files), maxAddedFiles)],
		})
	}
	return out
}

// gameUpdateRequest is the body of POST /instances/{id}/update.
type gameUpdateRequest struct {
	control.GameUpdatePayload
	aroundStop
	// AllowNewWorld installs a build that cannot read the server's world. The start after it asks again.
	AllowNewWorld bool `json:"allow_new_world,omitempty"`
}

// gameUpdateAudit is what the audit log records of a game update.
type gameUpdateAudit struct {
	AllowNewWorld bool `json:"allow_new_world,omitempty"`
}

// stopAndUpdatePayload is what a stop_and_update job records.
type stopAndUpdatePayload struct {
	ConfirmModded bool `json:"confirm_modded"`
	Start         bool `json:"start"`
}

// assertStopped asks Docker whether the server is down, for a job about to read or replace a
// tree the server writes. The state column said `stopped` when the lock was taken, and the lock
// keeps the panel out; it does not keep out `unless-stopped` after a host reboot or an operator
// with a docker CLI, and renaming a tree out from under a running server is unrecoverable.
// Never call it inside a write transaction: it is a Docker round trip.
func (h *Instances) assertStopped(ctx context.Context, inst *store.Instance) error {
	return control.AssertStopped(ctx, h.Runtime, inst)
}
