package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/store"
)

type commandRequest struct {
	Command string `json:"command"`
}

type commandResponse struct {
	Accepted bool   `json:"accepted"`
	Output   string `json:"output"`
}

func (h *Instances) command(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.CommandsSend, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, err := h.DB.InstanceByID(r.Context(), id)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if inst == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	var body commandRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	// Written before the send, so a command that cannot be audited is never sent.
	auditID := store.NewID()
	if err := h.DB.WriteAuditLog(r.Context(), &store.AuditEntry{
		ID: auditID, UserID: u.ID, InstanceID: id, Action: store.AuditInstancesCommandsSend,
		Detail:  store.AuditDetail(map[string]string{"channel": "rcon", "command": body.Command}),
		Outcome: store.AuditRequested, IP: clientIP(r.Context()),
	}); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	scope := command.ScopeOperator
	if h.Authz.Can(r.Context(), u, authz.CommandsUnrestricted, id) {
		scope = command.ScopeAny
	}
	output, err := h.Commands.SendAs(r.Context(), inst, body.Command, scope)
	outcome := store.AuditSucceeded
	if err != nil {
		outcome = store.AuditFailed
	}
	if outcomeErr := h.DB.SetAuditOutcome(context.WithoutCancel(r.Context()), auditID, outcome); outcomeErr != nil {
		slog.ErrorContext(r.Context(), "command audit outcome not recorded",
			slog.String("instance_id", id), slog.String("audit_id", auditID), slog.Any("error", outcomeErr))
	}
	if err != nil {
		writeCommandError(w, r, err)
		return
	}
	JSON(w, r, http.StatusOK, commandResponse{Accepted: true, Output: output})
}

func writeCommandError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, command.ErrUnsupported):
		apierr.Write(w, r, apierr.New(errcode.Unsupported).Wrap(err))
	case errors.Is(err, command.ErrInvalidState):
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Wrap(err))
	case errors.Is(err, command.ErrInvalidCommand), errors.Is(err, command.ErrCommandForbidden):
		apierr.Write(w, r, apierr.New(errcode.ValidationFailed).With("field", "command").Wrap(err))
	case errors.Is(err, command.ErrRateLimited):
		apierr.Write(w, r, apierr.New(errcode.RateLimited).Wrap(err))
	default:
		apierr.Write(w, r, apierr.New(errcode.Unavailable).Wrap(err))
	}
}
