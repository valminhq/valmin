package api

import (
	"errors"
	"net/http"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// worldToolRequest is the body of POST /instances/{id}/world-tools: the tool, and Stop to stop a
// running server first.
type worldToolRequest struct {
	control.WorldTool
	Stop bool `json:"stop,omitempty"`
}

// runWorldTool is POST /instances/{id}/world-tools: back up the stopped world, start the server
// and run a world-maintenance mod's command over RCON. With "stop", a running server is stopped
// first. It answers 202 with the job.
func (h *Instances) runWorldTool(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.WorldTools, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	var req worldToolRequest
	if err := Decode(r, &req); err != nil {
		apierr.Write(w, r, err)
		return
	}
	tool := req.WorldTool
	if _, err := tool.Command(); err != nil {
		apierr.Write(w, r, apierr.New(errcode.ValidationFailed).Msg(err.Error()))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !checkInstanceState(w, r, inst, jobs.KindWorldTool) {
		return
	}
	if _, ok := h.stopsFirst(w, r, u, inst, aroundStop{Stop: req.Stop}); !ok {
		return
	}
	if !operationSettled(w, r, h.DB, id) {
		return
	}
	if !h.hasWorldToolMods(w, r, id, tool) {
		return
	}
	if _, ok := h.mustHaveContainer(w, r, inst); !ok {
		return
	}

	job, err := h.ctl.WorldTooler.Submit(r.Context(), &control.WorldToolSubmission{
		Instance: inst, Tool: tool, RequestedBy: u.ID,
		Audit: jobAudit(r.Context(), u.ID, id, store.AuditInstancesWorldToolsRun, tool),
	})
	if errors.Is(err, control.ErrInvalidWorldTool) {
		apierr.Write(w, r, apierr.New(errcode.ValidationFailed).Msg(err.Error()))
		return
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// hasWorldToolMods reports whether the instance id has tool's mod and the RCON mod installed and
// enabled, answering 409 unsupported naming the first one missing when it has not.
func (h *Instances) hasWorldToolMods(w http.ResponseWriter, r *http.Request, id string, tool control.WorldTool) bool {
	for _, pkg := range []string{tool.Package(), command.ValheimRCONPackage} {
		_, enabled, err := h.DB.EnabledModVersion(r.Context(), id, pkg)
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return false
		}
		if !enabled {
			apierr.Write(w, r, apierr.New(errcode.Unsupported).Msg("Install and enable "+pkg+" on this server first."))
			return false
		}
	}
	return true
}
