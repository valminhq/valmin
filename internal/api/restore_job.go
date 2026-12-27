package api

import (
	"context"
	"net/http"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// restoreBackup is POST /instances/{id}/backups/{bid}/restore: the restore of a backup over a
// stopped server's world. With "stop" in the optional body, a running server is stopped first and
// started again afterwards when "start" is set, as one stop_and_restore job. The restore itself
// is never cancellable and parks the instance in `error` on any failure, and nothing starts the
// server after a failed one. A world the installed game cannot read is refused first.
func (h *Instances) restoreBackup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.BackupsRestore, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	var req aroundStop
	if err := DecodeOptional(r, &req); err != nil {
		apierr.Write(w, r, err)
		return
	}
	around, ok := h.stopsFirst(w, r, u, inst, req)
	if !ok {
		return
	}
	b, ok := h.mustLoadBackup(w, r, id)
	if !ok {
		return
	}
	if err := h.ctl.Restorer.Check(r.Context(), inst, b); err != nil {
		writeJobSubmitError(w, r, err)
		return
	}

	audit := jobAudit(r.Context(), u.ID, id, store.AuditInstancesBackupsRestore, control.RestorePayload{BackupID: b.ID})
	var job *store.Job
	var err error
	if around {
		space, planErr := h.ctl.Restorer.Plan(inst, b)
		if planErr != nil {
			writeJobSubmitError(w, r, planErr)
			return
		}
		job, err = h.submitAroundStop(r.Context(), inst, &aroundStopJob{
			Kind: jobs.KindStopAndRestore, Start: req.Start, RequestedBy: u.ID, Audit: audit, Space: space,
			Payload: stopAndRestorePayload{BackupID: b.ID, Start: req.Start},
			Work: control.ChainStep{
				Type: control.StepJob, Label: "restore the backup",
				Job: func(ctx context.Context, inst *store.Instance) (*store.Job, error) {
					return h.ctl.Restorer.Submit(ctx, inst, b, u.ID, nil, space)
				},
			},
		})
	} else {
		job, err = h.ctl.Restorer.Submit(r.Context(), inst, b, u.ID, audit, nil)
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// stopAndRestorePayload is what a stop_and_restore job records: the backup or the world in the
// save folder it restores, and whether it starts the server again.
type stopAndRestorePayload struct {
	BackupID string `json:"backup_id,omitempty"`
	World    string `json:"world,omitempty"`
	Start    bool   `json:"start"`
}
