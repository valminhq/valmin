package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

type cloneRequest struct {
	Name string `json:"name"`
	aroundStop
}

// clone copies a stopped source. The claim creates the destination while holding both instance
// locks, so neither the observer nor another job can see a partial snapshot boundary. With "stop",
// a running source is stopped first, cloned at rest and started again when "start" is set, as one
// stop_and_clone job.
func (h *Instances) clone(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	sourceID := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, sourceID) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.InstanceClone, sourceID) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	source, ok := h.mustLoadInstance(w, r, sourceID)
	if !ok {
		return
	}
	var body cloneRequest
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	around, ok := h.stopsFirst(w, r, u, source, body.aroundStop)
	if !ok {
		return
	}
	var val apierr.Validation
	if !cloneNameValid(&val, body.Name) {
		apierr.Write(w, r, val.Err())
		return
	}

	destinationID := store.NewID()

	destination := &store.Instance{
		ID: destinationID, Name: body.Name,
		State:      string(instance.StateProvisioning),
		DataDir:    instance.DataDir(h.Cfg.Data.Root, destinationID),
		ServerName: source.ServerName, WorldName: source.WorldName,
		Public: source.Public, Crossplay: source.Crossplay, CrossplayInstanceID: destinationID,
		Preset: source.Preset, Modifiers: source.Modifiers, ExtraArgs: source.ExtraArgs,
		Modded: source.Modded, BepInExVersion: source.BepInExVersion,
		MemLimitMB: source.MemLimitMB, CPULimit: source.CPULimit, GameBuildID: source.GameBuildID,
		BackupKeepCold: source.BackupKeepCold, BackupKeepHot: source.BackupKeepHot,
		BackupOnRestart: source.BackupOnRestart,
	}
	archiveID := store.NewID()
	archivePath := filepath.Join(instance.BackupsDir(h.Cfg.Data.Root), destinationID,
		backup.Name(body.Name, "clone", archiveID))
	run := &control.CloneRun{
		Source: source, Destination: destination,
		ArchiveID: archiveID, ArchivePath: archivePath, RequestedBy: u.ID,
		AuditIP: clientIP(r.Context()),
	}
	if around {
		h.submitStopAndClone(w, r, u, source, run, body.Start)
		return
	}
	job, err := h.ctl.Cloner.SubmitOnFreePort(r.Context(), h.ctl.Ports, run)
	if err != nil {
		var conflict *store.JobConflict
		switch {
		case errors.As(err, &conflict):
			writeJobSubmitError(w, r, err)
		case errors.Is(err, store.ErrInstanceNameTaken), errors.Is(err, store.ErrBasePortTaken),
			errors.Is(err, instance.ErrPortsExhausted):
			writeCreateInstanceError(w, r, err)
		case errors.Is(err, store.ErrInstanceNotStopped):
			apierr.Write(w, r, apierr.New(errcode.InvalidState).
				With("state", "changed").With("allowed_states", []instance.State{instance.StateStopped}))
		default:
			writeJobSubmitError(w, r, err)
		}
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// cloneNameValid reports whether name can name a clone: not empty and free of path characters.
// A refused name adds its reason to val.
func cloneNameValid(val *apierr.Validation, name string) bool {
	if name == "" {
		val.Add("name", apierr.FieldRequired, "Name is required.")
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		val.Add("name", apierr.FieldInvalid, "Name contains invalid path characters.")
		return false
	}
	return true
}

// submitStopAndClone queues run on the running source as one stop_and_clone job. The job records
// the stop in the audit log and the clone job its own entry, as it does on its own. A name another
// server holds, and a source that could not be started again, are refused before anything stops; a name
// taken in between fails the clone step with the source stopped.
func (h *Instances) submitStopAndClone(
	w http.ResponseWriter, r *http.Request, u *store.User, source *store.Instance, run *control.CloneRun, start bool,
) {
	taken, err := h.DB.InstanceNameInUse(r.Context(), run.Destination.Name, "")
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if taken {
		writeCreateInstanceError(w, r, store.ErrInstanceNameTaken)
		return
	}
	if run.Within, err = h.ctl.Cloner.Plan(source); err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	if start {
		if err := h.ctl.GameBuilds.CheckStart(r.Context(), source); err != nil {
			writeJobSubmitError(w, r, err)
			return
		}
	}
	job, err := h.submitAroundStop(r.Context(), source, &aroundStopJob{
		Kind: jobs.KindStopAndClone, Start: start, RequestedBy: u.ID, Space: run.Within,
		Payload: stopAndClonePayload{Name: run.Destination.Name, InstanceID: run.Destination.ID, Start: start},
		Audit:   jobAudit(r.Context(), u.ID, source.ID, store.AuditInstancesStop, struct{}{}),
		Work: control.ChainStep{
			Type: control.StepJob, Label: "clone the server",
			Job: func(ctx context.Context, stopped *store.Instance) (*store.Job, error) {
				run.Source = stopped
				return h.ctl.Cloner.SubmitOnFreePort(ctx, h.ctl.Ports, run)
			},
		},
	})
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// stopAndClonePayload is what a stop_and_clone job records: the copy's name and id, and whether
// the source is started again.
type stopAndClonePayload struct {
	Name       string `json:"name"`
	InstanceID string `json:"instance_id"`
	Start      bool   `json:"start"`
}
