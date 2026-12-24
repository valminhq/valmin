package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// backupView is one catalogue row on the wire. It carries no path: 11 §8.3 keeps a raw
// filesystem path out of every response, which is why downloads address an archive by id.
type backupView struct {
	ID         string    `json:"id"`
	InstanceID string    `json:"instance_id"`
	SizeBytes  int64     `json:"size_bytes"`
	SHA256     string    `json:"sha256"`
	WorldName  string    `json:"world_name"`
	Trigger    string    `json:"trigger"`
	Consistent bool      `json:"consistent"`
	CreatedAt  time.Time `json:"created_at"`
	// ConfirmedAt is when a later backup last found the server's world holding exactly this
	// archive's files and kept this one instead, null until one did.
	ConfirmedAt *time.Time `json:"confirmed_at"`
	// Filename is what a download will be called, so a client need not rebuild the name.
	Filename string `json:"filename"`
	// PrunesNext is true when retention would remove this archive on its next run. The
	// daemon decides it because retention is one policy (02 §4.4 step 7); a client counting
	// rows of its own would be a second copy that drifts, and it can only see one page.
	PrunesNext bool `json:"prunes_next"`
	// WorldBytes is the size of the world inside the archive, null when it was never measured.
	WorldBytes *int64 `json:"world_bytes"`
	// WorldVersion is the save version of that world, null when it is not known.
	WorldVersion *int `json:"world_version"`
	// GameVersion is the version of the game the world was last played with, such as 1.0.32, null
	// when it is not known.
	GameVersion *string `json:"game_version"`
	// FitsGame is whether the installed game reads that world, null when the version of either is not
	// known.
	FitsGame *bool `json:"fits_game"`
	// WorldAttention is what the world check asks the operator to look at, empty when nothing.
	WorldAttention []backup.Attention `json:"world_attention"`
	// WorldCheck is what the world check says about the archive, and WorldUnchecked why it did not
	// read the world files, null when it did.
	WorldCheck     backup.CheckResult `json:"world_check"`
	WorldUnchecked *string            `json:"world_unchecked"`
	// KeptForSetup is true while a saved setup links the archive, which keeps it out of
	// retention and blocks deleting it.
	KeptForSetup bool `json:"kept_for_setup"`
	// Kept is true while the operator keeps the archive, which does the same.
	Kept bool `json:"kept"`
	// LinkedSetups names those setups, for a caller who may manage setups; omitted otherwise.
	LinkedSetups []setupLinkView `json:"linked_setups,omitempty"`
	// ModsMatchCurrent reports whether the archive was taken under the mods installed now, null
	// when it recorded no mods.
	ModsMatchCurrent *bool `json:"mods_match_current"`
	// MatchingSetups names the saved setups holding the mods the archive was taken under, newest
	// first, for a caller who may see setups; omitted otherwise.
	MatchingSetups []setupLinkView `json:"matching_setups,omitempty"`
}

// setupLinkView names one saved setup that links a backup.
type setupLinkView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// backupRemoval names one archive a coming backup would remove.
type backupRemoval struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// backupList is the catalogue page plus what retention would remove when the next consistent
// or best-effort backup is taken, so a client can say so before the backup starts.
type backupList struct {
	Page[backupView]
	RemovedByNextConsistent []backupRemoval `json:"removed_by_next_consistent"`
	RemovedByNextBestEffort []backupRemoval `json:"removed_by_next_best_effort"`
}

// auditBackup is the audit detail key naming the backup an entry is about.
const auditBackup = "backup_id"

// toBackupView renders b, apart from what is read outside its own row.
func toBackupView(b *store.Backup) backupView {
	v := backupView{
		ID: b.ID, InstanceID: b.InstanceID, SizeBytes: b.SizeBytes, SHA256: b.SHA256,
		WorldName: b.WorldName, Trigger: b.Trigger, Consistent: b.Consistent,
		CreatedAt: b.CreatedAt, ConfirmedAt: b.ConfirmedAt, Filename: filepath.Base(b.Path),
		WorldBytes: b.WorldBytes, WorldAttention: b.WorldAttention, WorldCheck: b.WorldCheck(),
		Kept: b.Kept,
	}
	if b.WorldUnchecked != "" {
		v.WorldUnchecked = &b.WorldUnchecked
	}
	if b.WorldVersion != nil && *b.WorldVersion > 0 {
		v.WorldVersion = b.WorldVersion
	}
	if v.WorldAttention == nil {
		v.WorldAttention = []backup.Attention{}
	}
	return v
}

// listBackups is GET /instances/{id}/backups (04 §3).
func (h *Instances) listBackups(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.BackupsList, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.loadVisible(w, r)
	if !ok {
		return
	}

	limit, err := ParseLimit(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}
	cursor, _, err := ParseCursor(r)
	if err != nil {
		apierr.Write(w, r, err)
		return
	}

	// One more than asked for, so the page knows there is a next one without a second
	// COUNT (11 §4).
	rows, err := h.DB.ListBackups(r.Context(), id, cursor.SortKey, cursor.ID, limit+1)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}

	var next *string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		encoded := Cursor{SortKey: store.FormatTime(last.CreatedAt), ID: last.ID}.Encode()
		next = &encoded
	}

	list, err := h.backupList(r.Context(), inst, rows, next)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if err := h.markSetupLinks(r.Context(), u, inst.ID, list.Items); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	h.markWorldMods(r.Context(), u, inst.ID, rows, list.Items)
	JSON(w, r, http.StatusOK, list)
}

// backupList builds the response for one page of rows, marking each archive retention would
// remove on its next run and naming what the next backup of each kind would remove.
func (h *Instances) backupList(
	ctx context.Context, inst *store.Instance, rows []store.Backup, next *string,
) (*backupList, error) {
	retention, err := h.ctl.Pruner.Preview(ctx, inst)
	if err != nil {
		return nil, fmt.Errorf("retention for instance %s: %w", inst.ID, err)
	}
	doomed := make(map[string]bool, len(retention.Now))
	for _, a := range retention.Now {
		doomed[a.ID] = true
	}
	builds, err := h.DB.GameBuilds(ctx)
	if err != nil {
		return nil, fmt.Errorf("backups of instance %s: %w", inst.ID, err)
	}
	reads := h.ctl.GameBuilds.Installed(ctx, inst.DataDir).WorldVersion
	views := make([]backupView, 0, len(rows))
	for i := range rows {
		v := toBackupView(&rows[i])
		v.GameVersion = optional(builds[rows[i].GameBuild].GameVersion)
		v.FitsGame = instance.FitWorld(deref(rows[i].WorldVersion), reads).Known()
		v.PrunesNext = doomed[v.ID]
		views = append(views, v)
	}
	consistent, err := h.removals(ctx, inst.ID, retention.AfterConsistent)
	if err != nil {
		return nil, err
	}
	bestEffort, err := h.removals(ctx, inst.ID, retention.AfterBestEffort)
	if err != nil {
		return nil, err
	}
	return &backupList{
		Page:                    NewPage(views, next),
		RemovedByNextConsistent: consistent,
		RemovedByNextBestEffort: bestEffort,
	}, nil
}

// markSetupLinks marks each archive in views that a saved setup links and, for a caller who may
// see setups, names those setups.
func (h *Instances) markSetupLinks(ctx context.Context, u *store.User, instanceID string, views []backupView) error {
	links, err := h.DB.BackupSetupLinks(ctx, instanceID)
	if err != nil {
		return err
	}
	for i := range views {
		views[i].KeptForSetup = len(links[views[i].ID]) > 0
	}
	if !h.canSeeSetups(ctx, u, instanceID) {
		return nil
	}
	for i := range views {
		views[i].LinkedSetups = setupLinkViews(links[views[i].ID])
	}
	return nil
}

// markWorldMods marks whether each archive in views, rendered from the row at the same index in
// rows, was taken under the mods installed now and, for a caller who may see setups, names the
// setups holding its mods. Neither is needed to list backups, so a failure is logged and leaves
// the one it affects unset.
func (h *Instances) markWorldMods(
	ctx context.Context, u *store.User, instanceID string, rows []store.Backup, views []backupView,
) {
	if current, err := h.ctl.SetupState.ModsFingerprint(ctx, instanceID); err != nil {
		slog.WarnContext(ctx, "backups listed without comparing their mods with the installed ones",
			slog.String("instance_id", instanceID), slog.Any("error", err))
	} else {
		for i := range views {
			if rows[i].ModsFingerprint != "" {
				match := rows[i].ModsFingerprint == current
				views[i].ModsMatchCurrent = &match
			}
		}
	}
	if !h.canSeeSetups(ctx, u, instanceID) {
		return
	}
	matches, err := h.DB.BackupSetupMatches(ctx, instanceID)
	if err != nil {
		slog.WarnContext(ctx, "backups listed without the setups holding their mods",
			slog.String("instance_id", instanceID), slog.Any("error", err))
		return
	}
	for i := range views {
		views[i].MatchingSetups = setupLinkViews(matches[views[i].ID])
	}
}

// setupLinkViews renders setups as setupLinkViews, nil for none.
func setupLinkViews(setups []store.SetupLink) []setupLinkView {
	if len(setups) == 0 {
		return nil
	}
	out := make([]setupLinkView, 0, len(setups))
	for _, s := range setups {
		out = append(out, setupLinkView{ID: s.ID, Name: s.Name})
	}
	return out
}

// removals names each archive retention would remove, with the time it was taken, newest
// first. An archive that vanished from the catalogue meanwhile is left out.
func (h *Instances) removals(
	ctx context.Context, instanceID string, entries []backup.Entry,
) ([]backupRemoval, error) {
	out := make([]backupRemoval, 0, len(entries))
	for _, e := range entries {
		row, err := h.DB.BackupByID(ctx, instanceID, e.ID)
		if err != nil {
			return nil, fmt.Errorf("read backup %s: %w", e.ID, err)
		}
		if row != nil {
			out = append(out, backupRemoval{ID: row.ID, CreatedAt: row.CreatedAt})
		}
	}
	return out, nil
}

// downloadBackup is GET /instances/{id}/backups/{bid}/download (04 §3, 11 §8.3). The path
// served comes from the catalogue row, never from the request (D13).
func (h *Instances) downloadBackup(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.BackupsDownload, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	b, ok := h.mustLoadBackup(w, r, id)
	if !ok {
		return
	}

	// b.Path is the row's, written by the job that made the archive (D13).
	f, err := os.Open(b.Path)
	if errors.Is(err, os.ErrNotExist) {
		// The row outlived its file. A statement about this archive, not a panel fault, and
		// never a truncated 200.
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	defer func() { _ = f.Close() }()

	name := filepath.Base(b.Path)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", b.SizeBytes))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	// ServeContent answers Range requests, so an interrupted download of a large world
	// resumes rather than restarts.
	http.ServeContent(w, r, name, b.CreatedAt, f)
}

// deleteBackup is DELETE /instances/{id}/backups/{bid} (04 §3), gated on backups.restore:
// there is no backups.delete action (ADR-126).
func (h *Instances) deleteBackup(w http.ResponseWriter, r *http.Request) {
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
	b, ok := h.mustLoadBackup(w, r, id)
	if !ok {
		return
	}
	// The row goes in a transaction that also checks no setup links to it. The archive is
	// unlinked only after the commit, so a slow disk never holds the panel's one writer.
	err := h.DB.DeleteBackupUnpinned(r.Context(), id, b.ID, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesBackupsDelete,
		Detail: store.AuditDetail(map[string]string{auditBackup: b.ID}), IP: clientIP(r.Context()),
	})
	if errors.Is(err, store.ErrBackupPinned) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(
			"A mod history version keeps this backup. Delete that version before deleting the backup."))
		return
	}
	if errors.Is(err, store.ErrBackupKept) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(
			"This backup is marked to be kept. Stop keeping it before deleting it."))
		return
	}
	if errors.Is(err, store.ErrBackupInUse) {
		apierr.Write(w, r, apierr.New(errcode.InvalidState).Msg(
			"A job that is still running took this backup before changing the server. "+
				"Delete it once that job has ended."))
		return
	}
	if err != nil {
		writeBackupDeletionError(w, r, err)
		return
	}
	if err := os.Remove(b.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.ErrorContext(r.Context(), "remove deleted backup archive; the file is left on disk",
			slog.String("instance_id", id), slog.String("backup_id", b.ID), slog.Any("error", err))
	}
	w.WriteHeader(http.StatusNoContent)
}

// patchBackup is PATCH /instances/{id}/backups/{bid}, which sets whether the archive is kept.
// Gated on backups.restore, since it decides what retention and a member may delete.
func (h *Instances) patchBackup(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		Kept *bool `json:"kept"`
	}
	if err := Decode(r, &body); err != nil {
		apierr.Write(w, r, err)
		return
	}
	if body.Kept == nil {
		writeFieldError(w, r, keptField, apierr.FieldRequired, "Say whether to keep this backup.")
		return
	}
	b, ok := h.mustLoadBackup(w, r, id)
	if !ok {
		return
	}
	found, err := h.DB.SetBackupKept(r.Context(), id, b.ID, *body.Kept, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesBackupsKeep,
		Detail: store.AuditDetail(map[string]any{auditBackup: b.ID, keptField: *body.Kept}), IP: clientIP(r.Context()),
	})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// acknowledgeWorld is POST /instances/{id}/backups/{bid}/acknowledge: the operator has
// looked at what the world check flagged and accepts the archive's world. Gated on
// backups.restore, since it decides which archive retention protects.
func (h *Instances) acknowledgeWorld(w http.ResponseWriter, r *http.Request) {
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
	b, ok := h.mustLoadBackup(w, r, id)
	if !ok {
		return
	}
	found, err := h.DB.AcknowledgeWorld(r.Context(), id, b.ID, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesBackupsAcknowledgeWorld,
		Detail: store.AuditDetail(map[string]string{auditBackup: b.ID}), IP: clientIP(r.Context()),
	})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mustLoadBackup resolves {bid} within the instance the caller is already authorized for.
// An archive belonging to another instance is 404, the same as one that never existed
// (ADR-038).
func (h *Instances) mustLoadBackup(
	w http.ResponseWriter, r *http.Request, instanceID string,
) (*store.Backup, bool) {
	if _, ok := h.loadVisible(w, r); !ok {
		return nil, false
	}
	b, err := h.DB.BackupByID(r.Context(), instanceID, strings.TrimSpace(r.PathValue("bid")))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return nil, false
	}
	if b == nil {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return nil, false
	}
	return b, true
}

func writeBackupDeletionError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrBackupProtected) {
		apierr.Write(
			w,
			r,
			apierr.New(errcode.InvalidState).Msg("Cancel the pending remote upload before deleting this backup."),
		)
		return
	}
	apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
}
