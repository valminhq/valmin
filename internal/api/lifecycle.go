package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// checkInstanceState is 12 §3.1's "Requires" column, checked before a job is submitted, so a
// client gets 409 invalid_state with allowed_states rather than racing the engine's
// compare-and-swap inside OnClaim.
func checkInstanceState(w http.ResponseWriter, r *http.Request, inst *store.Instance, kind jobs.Kind) bool {
	allowed := instance.AllowedFrom(kind)
	for _, s := range allowed {
		if instance.State(inst.State) == s {
			return true
		}
	}
	apierr.Write(w, r, apierr.New(errcode.InvalidState).With("state", inst.State).With("allowed_states", allowed))
	return false
}

// writeJobSubmitError is the ADR-030 shape every job-creating endpoint answers with: a lock
// collision is 409 job_in_progress naming the active job, never a queued placeholder.
func writeJobSubmitError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrBackupProtected) {
		apierr.Write(
			w,
			r,
			apierr.New(errcode.InvalidState).Msg("Cancel pending remote uploads before deleting this server."),
		)
		return
	}
	if errors.Is(err, control.ErrNoWorld) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(
			"This server has no world on disk, so there is nothing to back up. A new server writes its world when it first starts."),
		)
		return
	}
	var tooNew *control.WorldTooNewError
	if errors.As(err, &tooNew) {
		apierr.Write(w, r, worldTooNew(tooNew))
		return
	}
	var noGame *control.GameNotRestorableError
	if errors.As(err, &noGame) {
		apierr.Write(w, r, apierr.New(noGame.Code()).Msg(noGame.Error()))
		return
	}
	var inTheWay *control.InTheWayError
	if errors.As(err, &inTheWay) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(inTheWay.Error()+"."))
		return
	}
	var noSpace *instance.NotEnoughSpaceError
	if errors.As(err, &noSpace) {
		apierr.Write(w, r, apierr.New(errcode.InsufficientDisk).Msg(noSpace.Error()).
			With("free_bytes", noSpace.FreeBytes).With("need_bytes", noSpace.NeedBytes))
		return
	}
	if errors.Is(err, jobs.ErrShuttingDown) {
		apierr.Write(w, r, apierr.New(errcode.Unavailable))
		return
	}
	var conflict *store.JobConflict
	if errors.As(err, &conflict) {
		apierr.Write(w, r, apierr.New(errcode.JobInProgress).With("job_id", conflict.JobID))
		return
	}
	var lowDisk *jobs.LowDiskError
	if errors.As(err, &lowDisk) {
		apierr.Write(w, r, apierr.New(errcode.InsufficientDisk).
			With("free_bytes", lowDisk.Free).With("floor_bytes", lowDisk.Floor))
		return
	}
	apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
}

// worldTooNew is the answer to a request that would put a game on a world it cannot read.
func worldTooNew(e *control.WorldTooNewError) *apierr.Error {
	return apierr.New(errcode.WorldTooNew).Msg(e.Error()).
		With("world_version", e.World).With("reads_up_to", e.Reads).
		With("game_version", optional(e.Game)).With("world_game_version", optional(e.WorldGame))
}

// aroundStop is the part of a request that lets an action which needs a stopped server stop a
// running one first. Start starts it again once the action is done.
type aroundStop struct {
	Stop  bool `json:"stop,omitempty"`
	Start bool `json:"start,omitempty"`
}

// stopsFirst reports whether the action on inst runs around a stop: inst runs and req allows
// it. A server in any other state than stopped, or running without req.Stop, is answered 409
// instance_must_be_stopped, a caller who may not stop it, or start it when req asks, 403, and an
// open operation as operationSettled answers it; ok is false then.
func (h *Instances) stopsFirst(
	w http.ResponseWriter, r *http.Request, u *store.User, inst *store.Instance, req aroundStop,
) (around, ok bool) {
	switch state := instance.State(inst.State); {
	case state == instance.StateStopped:
		return false, true
	case state != instance.StateRunning || !req.Stop:
		apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped).With("state", inst.State))
		return false, false
	}
	ctx := r.Context()
	if !h.Authz.Can(ctx, u, authz.InstanceStop, inst.ID) ||
		(req.Start && !h.Authz.Can(ctx, u, authz.InstanceStart, inst.ID)) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return false, false
	}
	return true, operationSettled(w, r, h.DB, inst.ID)
}

// aroundStopJob is one action queued on a running server as a job of Kind: stop, Work, and a
// start when Start is set.
type aroundStopJob struct {
	Kind        jobs.Kind
	Work        control.ChainStep
	Start       bool
	RequestedBy string
	Payload     any
	Audit       *store.AuditEntry
	// Space is reserved for Work before the server is stopped, nil for none.
	Space *instance.SpaceReservation
}

// submitAroundStop queues a on the running inst. A stop that does not confirm the world was saved
// ends the job, so nothing archives or replaces a world the game may have left half-written.
func (h *Instances) submitAroundStop(ctx context.Context, inst *store.Instance, a *aroundStopJob) (*store.Job, error) {
	steps := []control.ChainStep{{Type: control.StepStop, RequireSave: true}, a.Work}
	if a.Start {
		steps = append(steps, control.ChainStep{Type: control.StepStart})
	}
	return h.ctl.Chainer.Submit(ctx, &control.ChainSubmission{
		Instance: inst, Steps: steps, Kind: a.Kind, From: instance.StateRunning,
		RequestedBy: a.RequestedBy, Payload: a.Payload, Audit: a.Audit, Space: a.Space,
	})
}

// playerWait is the optional body of a stop, restart or backup that takes a running server
// down: the minutes to wait for its players to leave after warning them, 0 for none.
type playerWait struct {
	WaitMinutes int `json:"wait_minutes,omitempty"`
}

// decodePlayerWait reads the optional playerWait body, answering an out-of-range wait itself;
// ok is false then.
func decodePlayerWait(w http.ResponseWriter, r *http.Request) (req playerWait, ok bool) {
	if err := DecodeOptional(r, &req); err != nil {
		apierr.Write(w, r, err)
		return req, false
	}
	if req.WaitMinutes < 0 || req.WaitMinutes > control.MaxPlayerWaitMinutes {
		writeFieldError(w, r, "wait_minutes", apierr.FieldOutOfRange,
			fmt.Sprintf("Between 0 and %d minutes.", control.MaxPlayerWaitMinutes))
		return req, false
	}
	return req, true
}

// submitAfterPlayers queues step on the running inst after warning its players and waiting
// req.WaitMinutes for them to leave, as one chain recorded under action.
func (h *Instances) submitAfterPlayers(
	ctx context.Context, inst *store.Instance, step string, action store.AuditAction, requestedBy string,
	req playerWait,
) (*store.Job, error) {
	return h.ctl.Chainer.SubmitAfterPlayers(ctx, inst, &control.ChainStep{Type: step}, req.WaitMinutes,
		control.StepOrigin{RequestedBy: requestedBy, Audit: jobAudit(ctx, requestedBy, inst.ID, action, req)})
}

// startRequest is the optional body of POST /instances/{id}/start.
type startRequest struct {
	// AllowNewWorld starts the server once although its game cannot read its world and would start a new,
	// empty one. It takes an administrator.
	AllowNewWorld bool `json:"allow_new_world,omitempty"`
	// BackUpFirst backs up the world before such a start, and keeps that backup. The server is not started
	// when the backup fails.
	BackUpFirst bool `json:"back_up_first,omitempty"`
}

// readableBackupView is a backup offered in place of a world the game cannot read.
type readableBackupView struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// start is POST /instances/{id}/start (04 §3, ADR-028): `stopped` only — `start` from
// `error` is not permitted (12 §2.4), because a parked instance has probable world damage.
func (h *Instances) start(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceStart, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	body, ok := h.decodeStart(w, r, u, id)
	if !ok {
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !checkInstanceState(w, r, inst, jobs.KindStart) {
		return
	}
	if !operationSettled(w, r, h.DB, id) {
		return
	}
	containerID, ok := h.mustHaveContainer(w, r, inst)
	if !ok {
		return
	}
	if !body.AllowNewWorld {
		if err := h.ctl.GameBuilds.CheckStart(r.Context(), inst); err != nil {
			h.writeStartRefusal(w, r, u, inst, err)
			return
		}
	}

	audit := jobAudit(r.Context(), u.ID, id, store.AuditInstancesStart, body)
	var job *store.Job
	var err error
	if body.BackUpFirst {
		job, err = h.submitBackupAndStart(r.Context(), inst, u.ID, audit)
	} else {
		job, err = h.ctl.Starter.Submit(r.Context(), &control.StartSubmission{
			Instance: inst, ContainerID: containerID, RequestedBy: u.ID, Audit: audit,
			AllowNewWorld: body.AllowNewWorld,
		})
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// decodeStart reads the optional body of a start of id by u. A confirmation from anyone but an
// administrator is answered 403 and a backup without one 422; ok is false then.
func (h *Instances) decodeStart(
	w http.ResponseWriter, r *http.Request, u *store.User, id string,
) (body startRequest, ok bool) {
	if err := DecodeOptional(r, &body); err != nil {
		apierr.Write(w, r, err)
		return body, false
	}
	if body.AllowNewWorld && !h.Authz.Can(r.Context(), u, authz.InstanceUpdate, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return body, false
	}
	if body.BackUpFirst && !body.AllowNewWorld {
		writeFieldError(w, r, "back_up_first", apierr.FieldInvalid,
			"Only a start with allow_new_world can back up first.")
		return body, false
	}
	return body, true
}

// writeStartRefusal answers a start CheckStart refused with err. For a caller who may restore backups it
// names the newest one the installed game reads, or null.
func (h *Instances) writeStartRefusal(
	w http.ResponseWriter, r *http.Request, u *store.User, inst *store.Instance, err error,
) {
	var tooNew *control.WorldTooNewError
	if !errors.As(err, &tooNew) {
		writeJobSubmitError(w, r, err)
		return
	}
	var readable *readableBackupView
	if h.Authz.Can(r.Context(), u, authz.BackupsRestore, inst.ID) {
		b, err := h.DB.NewestReadableBackup(r.Context(), inst.ID, inst.WorldName, tooNew.Reads)
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		if b != nil {
			readable = &readableBackupView{ID: b.ID, CreatedAt: b.CreatedAt}
		}
	}
	apierr.Write(w, r, worldTooNew(tooNew).With("backup", readable))
}

// submitBackupAndStart queues a kept backup of the stopped inst and then the start an administrator
// confirmed on a world its game cannot read, as one chain job. A failed backup leaves it stopped.
func (h *Instances) submitBackupAndStart(
	ctx context.Context, inst *store.Instance, requestedBy string, audit *store.AuditEntry,
) (*store.Job, error) {
	steps := []control.ChainStep{
		{Type: control.StepBackup, Keep: true},
		{Type: control.StepStart, AllowNewWorld: true},
	}
	return h.ctl.Chainer.Submit(ctx, &control.ChainSubmission{
		Instance: inst, Steps: steps, Kind: jobs.KindChain, From: instance.StateStopped,
		RequestedBy: requestedBy, Payload: control.ChainPayload{Steps: steps}, Audit: audit,
	})
}

// stop is POST /instances/{id}/stop: graceful SIGINT, drain timeout. With wait_minutes it warns
// the players and waits for them to leave first, as one chain job.
func (h *Instances) stop(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceStop, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !checkInstanceState(w, r, inst, jobs.KindStop) {
		return
	}
	containerID, ok := h.mustHaveContainer(w, r, inst)
	if !ok {
		return
	}
	wait, ok := decodePlayerWait(w, r)
	if !ok {
		return
	}

	var job *store.Job
	var err error
	if wait.WaitMinutes > 0 {
		job, err = h.submitAfterPlayers(r.Context(), inst, control.StepStop, store.AuditInstancesStop, u.ID, wait)
	} else {
		job, err = h.ctl.Stopper.Submit(r.Context(), &control.StopSubmission{
			Instance: inst, ContainerID: containerID, RequestedBy: u.ID,
			Audit: jobAudit(r.Context(), u.ID, id, store.AuditInstancesStop, struct{}{}),
		})
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// restart is POST /instances/{id}/restart: `stopping`→`starting` as one job. With wait_minutes
// it warns the players and waits for them to leave first, as one chain job.
func (h *Instances) restart(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceRestart, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !checkInstanceState(w, r, inst, jobs.KindRestart) {
		return
	}
	containerID, ok := h.mustHaveContainer(w, r, inst)
	if !ok {
		return
	}
	wait, ok := decodePlayerWait(w, r)
	if !ok {
		return
	}

	var job *store.Job
	var err error
	if wait.WaitMinutes > 0 {
		job, err = h.submitAfterPlayers(r.Context(), inst, control.StepRestart, store.AuditInstancesRestart, u.ID, wait)
	} else {
		job, err = h.submitRestart(r.Context(), inst, containerID, u.ID, "")
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// submitRestart shares the domain submission path with scheduled restarts.
func (h *Instances) submitRestart(
	ctx context.Context, inst *store.Instance, containerID, requestedBy, scheduleID string,
) (*store.Job, error) {
	return h.ctl.Restarter.Submit(ctx, &control.RestartSubmission{
		Instance: inst, ContainerID: containerID, RequestedBy: requestedBy, ScheduleID: scheduleID,
		Audit: jobAudit(ctx, requestedBy, inst.ID, store.AuditInstancesRestart, struct{}{}),
	})
}

// parseKeepWorlds reads DELETE /instances/{id}'s one query parameter (04 §3). Absent
// defaults to true (12 §10): the panel never removes worlds/ unless told to.
func parseKeepWorlds(r *http.Request) (bool, error) {
	raw := r.URL.Query().Get("keep_worlds")
	if raw == "" {
		return true, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, apierr.New(errcode.InvalidParameter).With("parameter", "keep_worlds").Wrap(err)
	}
	return v, nil
}

// delete is DELETE /instances/{id} (04 §3, ADR-028): from `stopped` or `error` only.
func (h *Instances) delete(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceDelete, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	keepWorlds, err := parseKeepWorlds(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	if !checkInstanceState(w, r, inst, jobs.KindDelete) {
		return
	}
	job, err := h.submitDelete(r.Context(), inst, keepWorlds, u.ID)
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// submitDelete claims `<current> → deleting` and dispatches the delete job. from is the
// instance's own state: `stopped` or `error` for the endpoint, and `deleting` for a re-run of a
// delete whose process died (12 §9.2), which the compare-and-swap accepts as a
// self-transition.
func (h *Instances) submitDelete(
	ctx context.Context, inst *store.Instance, keepWorlds bool, requestedBy string,
) (*store.Job, error) {
	return h.ctl.Deleter.Submit(ctx, &control.DeleteSubmission{
		Instance:    inst,
		KeepWorlds:  keepWorlds,
		RequestedBy: requestedBy,
		Audit: jobAudit(
			ctx,
			requestedBy,
			inst.ID,
			store.AuditInstancesDelete,
			control.DeletePayload{KeepWorlds: keepWorlds},
		),
	})
}

// mustLoadInstance reads id, answering 404 on both a read failure and a missing row — the
// same envelope get() already uses.
func (h *Instances) mustLoadInstance(w http.ResponseWriter, r *http.Request, id string) (*store.Instance, bool) {
	inst, err := h.DB.InstanceByID(r.Context(), id)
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

// mustHaveContainer defends a data-integrity invariant rather than a client mistake: every
// instance reachable from `stopped` or `running` has already been through a successful
// provision (12 §2.2), which always sets container_id.
func (h *Instances) mustHaveContainer(w http.ResponseWriter, r *http.Request, inst *store.Instance) (string, bool) {
	if inst.ContainerID == nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).
			Wrap(fmt.Errorf("instance %s in state %s has no container_id", inst.ID, inst.State)))
		return "", false
	}
	return *inst.ContainerID, true
}
