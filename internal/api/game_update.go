package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// moddedConfirmationMessage is what control.ErrModdedNotConfirmed reads as to the person who has to
// answer it. 09 §3 puts the consequence next to the choice, in these terms.
const moddedConfirmationMessage = "This instance has mods installed. A game update replaces " +
	"the server files, and the installed mods may not load against the new build. Confirm to continue."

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

	var job *store.Job
	var err error
	if around {
		job, err = h.submitAroundStop(r.Context(), inst, &aroundStopJob{
			Kind: jobs.KindStopAndUpdate, Start: body.Start, RequestedBy: u.ID,
			Payload: stopAndUpdatePayload{ConfirmModded: body.ConfirmModded, Start: body.Start},
			Audit:   jobAudit(r.Context(), u.ID, id, store.AuditInstancesGameUpdate, struct{}{}),
			Work:    control.ChainStep{Type: control.StepGameUpdate, Confirmed: body.ConfirmModded},
		})
	} else {
		job, err = h.submitGameUpdate(r.Context(), inst, body.ConfirmModded, u.ID, "")
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// gameUpdateRequest is the body of POST /instances/{id}/update.
type gameUpdateRequest struct {
	control.GameUpdatePayload
	aroundStop
}

// stopAndUpdatePayload is what a stop_and_update job records.
type stopAndUpdatePayload struct {
	ConfirmModded bool `json:"confirm_modded"`
	Start         bool `json:"start"`
}

// submitGameUpdate shares the domain submission path with scheduled updates.
func (h *Instances) submitGameUpdate(
	ctx context.Context, inst *store.Instance, confirmed bool, requestedBy, scheduleID string,
) (*store.Job, error) {
	return h.ctl.GameUpdater.Submit(ctx, &control.GameUpdateSubmission{
		Instance: inst, Confirmed: confirmed, RequestedBy: requestedBy, ScheduleID: scheduleID,
		Audit: jobAudit(ctx, requestedBy, inst.ID, store.AuditInstancesGameUpdate, struct{}{}),
	})
}

// assertStopped asks Docker whether the server is down, for a job about to read or replace a
// tree the server writes. The state column said `stopped` when the lock was taken, and the lock
// keeps the panel out; it does not keep out `unless-stopped` after a host reboot or an operator
// with a docker CLI, and renaming a tree out from under a running server is unrecoverable.
// Never call it inside a write transaction: it is a Docker round trip.
func (h *Instances) assertStopped(ctx context.Context, inst *store.Instance) error {
	return control.AssertStopped(ctx, h.Runtime, inst)
}
