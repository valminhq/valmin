package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

const (
	setupNameField = "name"
	// setupIDField is the audit detail naming a setup.
	setupIDField = "setup_id"
	// keptField is the body field and audit detail saying whether a setup or a backup is kept.
	keptField = "kept"
	// rollbackWorldField is the rollback request's field that restores the linked world too.
	rollbackWorldField = "world"
	rollbackGameField  = "game"
	rollbackModsField  = "mods"
	// The rollback's other fields, which a preview takes by the same names.
	rollbackConfigsField  = "configs"
	rollbackModsOnlyField = "mods_only"
	rollbackStartField    = "start"
	rollbackNewWorldField = "allow_new_world"
	// problemsField is the error detail listing what keeps a restore from running.
	problemsField = "problems"
	// worldBackupIDField names the world backup a setup links or a rollback restores.
	worldBackupIDField = "world_backup_id"
)

type setupSaveRequest struct {
	Name          string `json:"name"`
	WorldBackupID string `json:"world_backup_id,omitempty"`
	// Light keeps only the packages their registry archives cannot reproduce.
	Light bool `json:"light,omitempty"`
	// Kept marks the setup kept from the start, which holds its game build too.
	Kept bool `json:"kept,omitempty"`
	// BackUpWorld takes a world backup during the save and links it, in place of
	// WorldBackupID. The server must be stopped.
	BackUpWorld bool `json:"back_up_world,omitempty"`
	// LinkNextWorldBackup saves the setup waiting for the world backup the next mod change
	// takes, in place of the other two.
	LinkNextWorldBackup bool `json:"link_next_world_backup,omitempty"`
}

func (h *Instances) setupStopped(w http.ResponseWriter, r *http.Request, inst *store.Instance) bool {
	if inst.State != string(instance.StateStopped) {
		apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped).With("state", inst.State))
		return false
	}
	if !operationSettled(w, r, h.DB, inst.ID) {
		return false
	}
	if err := h.assertStopped(r.Context(), inst); err != nil {
		if errors.Is(err, instance.ErrServerRunning) {
			apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped))
		} else {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		}
		return false
	}
	return true
}

// setupSettled checks a setup save can read inst: stopped, or running with no operation open.
func (h *Instances) setupSettled(w http.ResponseWriter, r *http.Request, inst *store.Instance) bool {
	if !checkInstanceState(w, r, inst, jobs.KindSetupSave) {
		return false
	}
	if instance.State(inst.State) == instance.StateRunning {
		return operationSettled(w, r, h.DB, inst.ID)
	}
	return h.setupStopped(w, r, inst)
}

func (h *Instances) saveSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.SetupsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.setupInstance(w, r)
	if !ok || !h.setupSettled(w, r, inst) {
		return
	}
	var req setupSaveRequest
	if err := Decode(r, &req); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if err := h.checkSetupSave(r.Context(), u, inst, &req); err != nil {
		apierr.Write(w, r, err)
		return
	}

	staging, err := control.NewSetupStaging(h.Cfg.Data.Root)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	submitted := false
	defer func() {
		if !submitted {
			_ = os.RemoveAll(staging)
		}
	}()
	payload := control.SetupJobPayload{
		SetupID: store.NewID(), StagingDir: staging, Name: req.Name, BackupID: req.WorldBackupID,
		Light: req.Light, Kept: req.Kept, BackUpWorld: req.BackUpWorld, LinkNextWorld: req.LinkNextWorldBackup,
	}
	if req.BackUpWorld {
		archiveID := store.NewID()
		payload.ArchivePlan = control.ArchivePlan{
			ArchiveID: archiveID, ArchivePath: control.ArchivePath(h.Cfg.Data.Root, inst, archiveID),
		}
	}
	job, err := h.Engine.Submit(r.Context(), &jobs.Spec{
		Kind: jobs.KindSetupSave, LockKey: jobs.InstanceLockKey(id),
		LockKeys:   []string{control.SetupArtifactLock},
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: u.ID,
		Payload: payload,
		Audit: jobAudit(
			r.Context(),
			u.ID,
			id,
			store.AuditInstancesSetupsSave,
			map[string]any{
				setupIDField:             payload.SetupID,
				setupNameField:           req.Name,
				worldBackupIDField:       req.WorldBackupID,
				"light":                  req.Light,
				keptField:                req.Kept,
				"back_up_world":          req.BackUpWorld,
				"link_next_world_backup": req.LinkNextWorldBackup,
			},
		),
		OnClaim: control.SetupClaim(id, instance.State(inst.State)),
	}, h.ctl.SetupJobs.RunSave(inst, &payload, u.ID))
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	submitted = true
	Accepted(w, r, job.ID, toJobView(job))
}

// checkSetupSave trims req's name and checks the request: a name of the right length, at most
// one way to link a world backup, a stopped server and the backup permission for taking one, and
// a linkable backup.
func (h *Instances) checkSetupSave(
	ctx context.Context,
	u *store.User,
	inst *store.Instance,
	req *setupSaveRequest,
) error {
	req.Name = strings.TrimSpace(req.Name)
	switch {
	case req.Name == "" || len(req.Name) > control.MaxSetupNameBytes:
		return apierr.New(errcode.ValidationFailed).With("field", setupNameField)
	case req.LinkNextWorldBackup && (req.BackUpWorld || req.WorldBackupID != ""):
		return apierr.New(errcode.ValidationFailed).With("field", "link_next_world_backup")
	case req.BackUpWorld && req.WorldBackupID != "":
		return apierr.New(errcode.ValidationFailed).With("field", "back_up_world")
	case req.BackUpWorld && inst.State != string(instance.StateStopped):
		return apierr.New(errcode.ValidationFailed).With("field", "back_up_world")
	case req.BackUpWorld && !h.Authz.Can(ctx, u, authz.BackupsCreate, inst.ID):
		return apierr.New(errcode.Forbidden)
	case req.WorldBackupID != "":
		return h.validateSetupBackup(ctx, inst, req.WorldBackupID)
	}
	return nil
}

// validateSetupBackup checks backupID names a consistent backup of inst that is on disk and, when
// it recorded its mods, was taken under the mods inst has installed now.
func (h *Instances) validateSetupBackup(ctx context.Context, inst *store.Instance, backupID string) error {
	b, err := h.DB.BackupByID(ctx, inst.ID, backupID)
	if err != nil {
		return apierr.New(errcode.Internal).Wrap(err)
	}
	if b == nil {
		return apierr.New(errcode.NotFound)
	}
	if !b.Consistent {
		return apierr.New(errcode.ValidationFailed).With("field", worldBackupIDField)
	}
	if _, err := os.Stat(b.Path); err != nil { //nolint:gosec // the path is the backup catalogue's own
		return apierr.New(errcode.ValidationFailed).With("field", worldBackupIDField).Wrap(err)
	}
	if b.ModsFingerprint == "" {
		return nil
	}
	current, err := h.ctl.SetupState.ModsFingerprint(ctx, inst.ID)
	if err != nil {
		return apierr.New(errcode.Internal).Wrap(err)
	}
	if current != b.ModsFingerprint {
		return apierr.New(errcode.ValidationFailed).With("field", worldBackupIDField)
	}
	return nil
}

func (h *Instances) restoreSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.SetupsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.setupInstance(w, r)
	if !ok || !h.setupStopped(w, r, inst) {
		return
	}
	row, refs, err := h.DB.SetupByID(r.Context(), inst.ID, r.PathValue("sid"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if row == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	plan, err := h.ctl.SetupRollback.Plan(r.Context(), inst, row, refs, &control.RollbackChoice{})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if r.Header.Get("If-Match") != plan.Restore.ETag {
		apierr.Write(w, r, apierr.New(errcode.StaleWrite))
		return
	}
	if problems := plan.Problems(); len(problems) > 0 {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).With(problemsField, problems))
		return
	}
	job, err := h.ctl.SetupJobs.SubmitRestore(r.Context(), &control.SetupRestoreSubmission{
		Instance: inst, Setup: row, Refs: refs, ETag: plan.Restore.ETag, RequestedBy: u.ID,
		Audit: jobAudit(r.Context(), u.ID, id, store.AuditInstancesSetupsRestore,
			map[string]any{setupIDField: row.ID, setupNameField: row.Name}),
	})
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

func (h *Instances) deleteSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.SetupsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.setupInstance(w, r)
	if !ok {
		return
	}
	row, _, err := h.DB.SetupByID(r.Context(), inst.ID, r.PathValue("sid"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if row == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if row.Kept {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(
			"This version is marked to be kept. Stop keeping it before deleting it."))
		return
	}
	job, err := h.ctl.SetupJobs.SubmitDelete(r.Context(), inst, row, u.ID,
		jobAudit(r.Context(), u.ID, id, store.AuditInstancesSetupsDelete,
			map[string]any{setupIDField: row.ID, setupNameField: row.Name}))
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// patchSetup is PATCH /instances/{id}/setups/{sid}, which sets whether the setup is kept. Gated on
// setups.manage, since it decides what retention and a cache prune may delete.
func (h *Instances) patchSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.SetupsManage, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	var body struct {
		Kept *bool `json:"kept"`
	}
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if body.Kept == nil {
		writeFieldError(w, r, keptField, apierr.FieldRequired, "Say whether to keep this version.")
		return
	}
	inst, ok := h.setupInstance(w, r)
	if !ok {
		return
	}
	row, _, err := h.DB.SetupByID(r.Context(), inst.ID, r.PathValue("sid"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	found := false
	if row != nil {
		found, err = h.DB.SetSetupKept(r.Context(), inst.ID, row.ID, *body.Kept, &store.AuditEntry{
			UserID:     u.ID,
			InstanceID: inst.ID,
			Action:     store.AuditInstancesSetupsKeep,
			Detail: store.AuditDetail(
				map[string]any{setupIDField: row.ID, setupNameField: row.Name, keptField: *body.Kept},
			),
			IP: clientIP(r.Context()),
		})
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rollbackAudit is what the audit log records of a rollback.
type rollbackAudit struct {
	SetupID string `json:"setup_id"`
	Name    string `json:"name"`
	control.RollbackChoice
}

// rollbackSetup handles POST /instances/{id}/setups/{sid}/rollback: one job that stops the
// server if it runs, restores the setup and, if asked, its game and its linked world, and starts the server
// if asked. An If-Match on a stopped server must be the preview's ETag.
func (h *Instances) rollbackSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.canSeeSetups(r.Context(), u, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.setupInstance(w, r)
	if !ok || !checkInstanceState(w, r, inst, jobs.KindSetupRollback) || !operationSettled(w, r, h.DB, inst.ID) {
		return
	}
	var req control.RollbackChoice
	if err := Decode(r, &req); err != nil {
		apierr.Write(w, r, err)
		return
	}
	req.ModsOnly = req.ModsOnly || !h.Authz.Can(r.Context(), u, authz.SetupsManage, id)
	req.World = req.World || req.WorldBackupID != ""
	runs, err := h.ctl.SetupRollback.Runs(r.Context(), inst)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	row, etag, err := h.checkRollback(r, u, inst, runs, &req)
	var answered *apierr.Error
	if errors.As(err, &answered) {
		apierr.Write(w, r, answered)
		return
	}
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	job, err := h.ctl.SetupRollback.Submit(r.Context(), &control.RollbackSubmission{
		Instance: inst, Runs: runs, RequestedBy: u.ID,
		Payload: control.RollbackPayload{SetupID: row.ID, ETag: etag, RollbackChoice: req},
		Audit: jobAudit(r.Context(), u.ID, id, store.AuditInstancesSetupsRollback,
			rollbackAudit{SetupID: row.ID, Name: row.Name, RollbackChoice: req}),
	})
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// checkRollback checks the rollback choice of the setup the request names onto inst, which running says runs. It
// returns that setup and the fingerprint the server must still have, "" for none: that of an If-Match on a stopped
// server.
func (h *Instances) checkRollback(
	r *http.Request, u *store.User, inst *store.Instance, running bool, choice *control.RollbackChoice,
) (row *store.SavedSetup, etag string, err error) {
	ctx := r.Context()
	if !h.canRollBack(ctx, u, inst.ID, running, choice) {
		return nil, "", apierr.New(errcode.Forbidden)
	}
	row, refs, err := h.DB.SetupByID(ctx, inst.ID, r.PathValue("sid"))
	if err != nil {
		return nil, "", err
	}
	if row == nil {
		return nil, "", apierr.New(errcode.NotFound)
	}
	_, plan, err := h.setupPreview(ctx, inst, row, refs, choice)
	if err != nil {
		return nil, "", err
	}
	if err := plan.Refusal(control.PartServer); err != nil {
		return nil, "", err
	}
	// A world that does not fit is one problem with a code of its own, which must not hide the others.
	world := plan.Refusal(control.PartWorld)
	if problems := plan.Problems(); len(problems) > 1 || (len(problems) == 1 && world == nil) {
		return nil, "", apierr.New(errcode.InvalidState).With(problemsField, problems)
	}
	if match := r.Header.Get("If-Match"); match != "" && !running {
		if match != plan.Restore.ETag {
			return nil, "", apierr.New(errcode.StaleWrite)
		}
		etag = match
	}
	if world != nil {
		return nil, "", world
	}
	return row, etag, plan.Unconfirmed()
}

// checkRollbackWorld checks the world backup choice restores is one of setup's world backups and
// still on disk: the one it names, or the linked one when it names none.
func checkRollbackWorld(choice *control.RollbackChoice, setup *setupDetailView) error {
	if !choice.World {
		return nil
	}
	if choice.WorldBackupID == "" {
		if setup.WorldBackup == nil || !setup.WorldBackup.Available {
			return apierr.New(errcode.ValidationFailed).With("field", rollbackWorldField)
		}
		return nil
	}
	for _, b := range setup.WorldBackups {
		if b.ID == choice.WorldBackupID && b.Available {
			return nil
		}
	}
	return apierr.New(errcode.ValidationFailed).With("field", worldBackupIDField)
}

// canRollBack reports whether u holds the rights a rollback's steps need on the instance id: to
// stop it when it runs, to start it when choice starts it, to restore backups when choice restores the world, and
// to update the game when choice changes it or accepts that it may not read the world.
func (h *Instances) canRollBack(
	ctx context.Context, u *store.User, id string, running bool, choice *control.RollbackChoice,
) bool {
	needsUpdate := choice.Game || choice.AllowNewWorld
	return (!running || h.Authz.Can(ctx, u, authz.InstanceStop, id)) &&
		(!choice.Start || h.Authz.Can(ctx, u, authz.InstanceStart, id)) &&
		(!choice.World || h.Authz.Can(ctx, u, authz.BackupsRestore, id)) &&
		(!needsUpdate || h.Authz.Can(ctx, u, authz.InstanceUpdate, id))
}
