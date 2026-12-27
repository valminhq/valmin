package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// updateSkipRequest is the body of PUT /instances/{id}/update-skip.
type updateSkipRequest struct {
	BuildID string `json:"build_id"`
}

// skipUpdate is PUT /instances/{id}/update-skip: the server leaves one game build alone, whatever its state.
// Schedules, update tests and alerts pass over it, and a person can still install it.
func (h *Instances) skipUpdate(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceUpdate, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	if _, ok := h.mustLoadInstance(w, r, id); !ok {
		return
	}
	var body updateSkipRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	// Builds are compared as Steam writes them, without leading zeros.
	if !instance.KnownBuildID(body.BuildID) || strings.HasPrefix(body.BuildID, "0") {
		writeFieldError(w, r, "build_id", apierr.FieldInvalid, "Name the Steam build to skip by its number.")
		return
	}
	h.changeGameSkip(w, r, h.DB.SkipGameBuild(r.Context(), id, body.BuildID, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesGameSkip, IP: clientIP(r.Context()),
		Detail: store.AuditDetail(map[string]string{"build_id": body.BuildID}),
	}))
}

// allowUpdate is DELETE /instances/{id}/update-skip: the server skips no game build any more.
func (h *Instances) allowUpdate(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceUpdate, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	if _, ok := h.mustLoadInstance(w, r, id); !ok {
		return
	}
	h.changeGameSkip(w, r, h.DB.AllowGameBuilds(r.Context(), id, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesGameAllow, IP: clientIP(r.Context()),
	}))
}

// changeGameSkip answers a change of what a server skips that ended with err, and has the alerts of the
// server read again.
func (h *Instances) changeGameSkip(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	h.rescanAlerts(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

// rescanAlerts queues an alert scan now rather than at its next turn. One that is already running or cannot
// be queued is left to that turn.
func (h *Instances) rescanAlerts(ctx context.Context) {
	if h.alerts == nil {
		return
	}
	var running *store.JobConflict
	if _, err := h.alerts.Submit(ctx, ""); err != nil && !errors.As(err, &running) {
		slog.WarnContext(ctx, "alert scan not queued", slog.Any("error", err))
	}
}
