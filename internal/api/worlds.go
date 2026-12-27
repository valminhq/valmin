package api

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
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

// UploadLimitBytes is 11 §8.3's per-route override: the 1 MiB default is for JSON, and a world
// is hundreds of megabytes.
//
// Behind a reverse proxy it is irrelevant (Q23): nginx's own client_max_body_size rejects the
// upload first, with a 413 outside the panel's envelope.
const (
	UploadLimitBytes = 4 << 30 // 4 GiB
	uploadEntryLimit = 128
)

// The two files a Valheim world is (03 §1). Both must move together: a .db without its
// .fwl is not a world the server will load.
const (
	worldDBExt  = ".db"
	worldFWLExt = ".fwl"
)

type uploadBudget struct {
	limit      int64
	remaining  int64
	entries    int
	maxEntries int
}

func newUploadBudget(limit int64, maxEntries int) *uploadBudget {
	return &uploadBudget{limit: limit, remaining: limit, maxEntries: maxEntries}
}

// errTooManyFiles marks a budget overrun on the file count, which free disk space has no part in.
var errTooManyFiles = errors.New("the upload holds more files than the limit")

func (b *uploadBudget) write(src io.Reader, path string) error {
	if b.entries >= b.maxEntries {
		return apierr.New(errcode.PayloadTooLarge).
			With("limit_bytes", b.limit).
			With("limit_entries", b.maxEntries).
			Wrap(errTooManyFiles)
	}
	b.entries++
	n, err := copyStaged(src, path, b.remaining)
	b.remaining -= min(n, b.remaining)
	if err != nil {
		var apiErr *apierr.Error
		if errors.As(err, &apiErr) && apiErr.Code == errcode.PayloadTooLarge {
			return apierr.New(errcode.PayloadTooLarge).
				With("limit_bytes", b.limit).
				With("limit_entries", b.maxEntries)
		}
		return err
	}
	return nil
}

// worldRoutes registers the routes that list, import, restore and delete a server's worlds.
// The two imports are streams, free of the request timeout: an upload can take longer than it
// to arrive, and an import from a backup expands its archive inside the request. Only the
// upload lifts the body cap; the other's body is a small JSON object.
func (h *Instances) worldRoutes(rt *routeTable) {
	rt.Handle("GET /api/v1/instances/{id}/worlds", http.HandlerFunc(h.listWorlds))
	rt.LargeStream("POST /api/v1/instances/{id}/worlds/import", http.HandlerFunc(h.importWorld))
	rt.Stream("POST /api/v1/instances/{id}/worlds/import-backup", http.HandlerFunc(h.importBackup))
	rt.Handle("POST /api/v1/instances/{id}/worlds/{name}/restore", http.HandlerFunc(h.restoreWorldFromDisk))
	rt.Handle("DELETE /api/v1/instances/{id}/worlds/{name}", http.HandlerFunc(h.deleteWorld))
	rt.Handle("GET /api/v1/backups/orphaned", http.HandlerFunc(h.orphanedBackups))
}

// importWorld is POST /instances/{id}/worlds/import (04 §3, 12 §3.1): requires `stopped`,
// leaves the instance `stopped`, and holds the lock throughout without changing state.
// worldView is one world the panel can see in an instance's savedir. A null size is a file
// that is not there, which is a different statement from zero and is how half a pair reads.
type worldView struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	// Layout is "directory" for 1.0's world directory and "pair" for the pre-1.0 `.db`/`.fwl`
	// (03 §4). Both are in the field and an operator looking at a savedir sees one of them.
	Layout string `json:"layout"`
	// Bytes is everything the world occupies. For 1.0 that is the whole directory: the `.db2`
	// alone is a small part of a world whose chunks hold the rest.
	Bytes      int64  `json:"bytes"`
	DBBytes    *int64 `json:"db_bytes"`
	FWLBytes   *int64 `json:"fwl_bytes"`
	ModifiedAt string `json:"modified_at"`
	// Loaded marks the world this instance is configured to load. False on every row means the
	// server would find nothing, which is the answer a backup refusing to verify is reporting
	// from the other end (02 §4.4 step 5).
	Loaded bool `json:"loaded"`
	// Complete is both halves of the pair present. A world missing one is not loadable and is
	// not archivable, and the panel says so here rather than only when a backup refuses.
	Complete bool `json:"complete"`
	// GameBackup marks one of the game's own rolling saves of a world.
	GameBackup bool `json:"game_backup"`
}

// listWorlds is GET /instances/{id}/worlds (04 §3): what the panel can actually see under this
// instance's savedir, which is the tree a backup archives.
//
// It exists because the failure it answers is silent from every other direction: a backup that
// refuses to verify says the pair it wanted is not in the archive, and nothing said whether the
// world is under another name, in another directory, or not there at all (operator report,
// 14 Sep 2026). Gated on backups.list, the same viewer capability as the catalogue it explains.
func (h *Instances) listWorlds(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.BackupsList, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	worlds, err := instance.ListWorlds(inst.DataDir)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	items := make([]worldView, 0, len(worlds))
	for i := range worlds {
		world := &worlds[i]
		items = append(items, worldView{
			Name: world.Name, Dir: world.Dir, Layout: layoutName(world.Directory),
			Bytes:   world.Bytes,
			DBBytes: sizeOrNil(world.DataBytes), FWLBytes: sizeOrNil(world.HeaderBytes),
			ModifiedAt: store.FormatTime(world.ModifiedAt),
			Loaded:     world.Name == inst.WorldName,
			Complete:   world.Loadable(),
			GameBackup: backup.IsAutoSave(world.Name),
		})
	}
	// One instance holds a handful of worlds, so there is nothing to page through (04 §3).
	JSON(w, r, http.StatusOK, NewPage(items, nil))
}

// layoutName names which of 03 §4's two on-disk shapes this world is in.
func layoutName(directory bool) string {
	if directory {
		return "directory"
	}
	return "pair"
}

// sizeOrNil renders ListWorlds's -1 as JSON null: the file is absent, not empty.
func sizeOrNil(size int64) *int64 {
	if size < 0 {
		return nil
	}
	return &size
}

func (h *Instances) importWorld(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.WorldImport, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	// C19: a job never implicitly stops a running server. An import against a running
	// instance is 409 instance_must_be_stopped, and the server keeps running.
	if instance.State(inst.State) != instance.StateStopped {
		apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped).With("state", inst.State))
		return
	}

	budget, release, ok := h.reserveUpload(w, r, id)
	if !ok {
		return
	}
	defer release()

	staging, err := instance.NewImportStaging(h.Cfg.Data.Root, "import-*")
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	// Everything below either submits a job that owns the staging directory, or fails and
	// must leave nothing behind (12 §9.4).
	submitted := false
	defer func() {
		if !submitted {
			_ = os.RemoveAll(staging)
		}
	}()

	allowVariant := r.URL.Query().Get("allow_backup_variant") == "true"
	if err := stageUpload(r, staging, budget); err != nil {
		apierr.Write(w, r, err)
		return
	}

	job, err := h.submitWorldImport(
		r.Context(),
		inst,
		staging,
		instance.BackupVariants(allowVariant),
		u.ID,
		jobAudit(
			r.Context(),
			u.ID,
			id,
			store.AuditInstancesWorldsImport,
			map[string]string{"world": stagedWorldName(staging)},
		),
	)
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	submitted = true
	Accepted(w, r, job.ID, toJobView(job))
}

// keepWorld is POST /instances/{id}/worlds/keep: someone goes on with the new world a server opened instead of its
// saved one. It ends the alert and touches no file, so the server may be running, and without such an alert it
// changes nothing.
func (h *Instances) keepWorld(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.WorldImport, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	kept, err := h.DB.KeepNewWorld(r.Context(), id, &store.AuditEntry{
		UserID: u.ID, InstanceID: id, Action: store.AuditInstancesWorldsKeep,
		Detail: store.AuditDetail(struct{}{}), IP: clientIP(r.Context()),
	})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if kept {
		h.Engine.AnnounceInstance(context.WithoutCancel(r.Context()), id)
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	JSON(w, r, http.StatusOK, h.view(inst))
}

// submitWorldImport submits the job that validates the world staged in staging and publishes
// it as inst's world. It holds the instance lock without changing its state, and the claim
// fails if the instance stopped being stopped since the handler looked. The job owns staging
// once this succeeds. audit is the request's entry, nil for an import another job runs.
func (h *Instances) submitWorldImport(
	ctx context.Context, inst *store.Instance, staging string,
	variants instance.BackupVariants, requestedBy string, audit *store.AuditEntry,
) (*store.Job, error) {
	id := inst.ID
	return h.Engine.Submit(ctx, &jobs.Spec{
		Kind: jobs.KindWorldImport, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: requestedBy,
		Payload: control.WorldImportPayload{StagingDir: staging, AllowBackupVariant: bool(variants)},
		Audit:   audit,
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			ok, err := instance.HoldStateTx(ctx, tx, id, instance.StateStopped)
			if err != nil {
				return fmt.Errorf("claim world_import for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s is no longer stopped", id)
			}
			return nil
		},
	}, h.ctl.Worlds.RunWorldImport(inst, staging, variants))
}

// reserveUpload takes the instance's single upload slot and returns how many bytes its staging
// may write: the upload limit, or less when the data root's free space above the floor, minus
// what other uploads have reserved, is smaller. Every server's live world shares that disk, so
// staging must never take it below the floor. The caller must call release once the staged
// bytes are on disk or removed, where the free-space reading accounts for them.
func (h *Instances) reserveUpload(
	w http.ResponseWriter, r *http.Request, id string,
) (budget int64, release func(), ok bool) {
	var reported *instance.DiskThresholds
	if reader := h.Streams.Reader(id); reader != nil {
		reported = reader.Disk()
	}
	floor := alarmFloor(h.Cfg.Data.FreeSpaceFloorBytes, reported)

	// Free space is read under the lock, so it and the reservations are one snapshot.
	h.uploadMu.Lock()
	defer h.uploadMu.Unlock()
	if _, busy := h.uploads[id]; busy {
		apierr.Write(w, r, apierr.New(errcode.JobInProgress))
		return 0, nil, false
	}
	free, err := h.ctl.Space.Disk.Unreserved(h.Cfg.Data.Root)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return 0, nil, false
	}
	var reserved uint64
	for _, n := range h.uploads {
		reserved += n
	}
	headroom := uint64(0)
	if floor < free && reserved < free-floor {
		headroom = free - floor - reserved
	}
	budget = int64(min(headroom, uint64(UploadLimitBytes)))
	if budget <= 0 || budget < r.ContentLength {
		apierr.Write(w, r, apierr.New(errcode.InsufficientDisk).
			With("free_bytes", free).With("floor_bytes", floor))
		return 0, nil, false
	}
	if h.uploads == nil {
		h.uploads = map[string]uint64{}
	}
	h.uploads[id] = uint64(budget)
	return budget, func() {
		h.uploadMu.Lock()
		defer h.uploadMu.Unlock()
		delete(h.uploads, id)
	}, true
}

// restoreWorldFromDisk is POST /instances/{id}/worlds/{name}/restore: roll the instance's world
// back to another world already in its savedir, without a download-and-reupload round trip.
//
// Its reason for existing is 03 §4.1 rule 5's other half. The game keeps rolling saves beside
// the live world and the panel already lists them, but the only way to go back to one was to
// fetch it off the host and upload it again. They are ordinary worlds to the scanner (ADR-179),
// so the whole of world import applies to them unchanged — validation, the snapshot of what is
// being replaced, and the atomic swap. This handler only fills the staging directory from disk
// instead of from a request body, and then submits that same job.
//
// allow_backup_variant is implied rather than asked: rule 5 exists so a bulk upload does not
// silently restore an older state, and naming one world is the explicit choice it wants.
//
// With "stop" in the optional body, a running server is stopped first, the world is copied once
// it is down, and the server is started again when "start" is set, as one stop_and_restore job.
func (h *Instances) restoreWorldFromDisk(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.WorldImport, id) {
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
	name := r.PathValue("name")
	audit := jobAudit(r.Context(), u.ID, id, store.AuditInstancesWorldsRestore, map[string]string{"world": name})

	var job *store.Job
	var err error
	if around {
		// Checked now so a name that is not there is a 404, not a server stopped for nothing.
		local := filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir)
		world, missing := completeWorld(local, name)
		if missing != nil {
			apierr.Write(w, r, missing)
			return
		}
		if err := h.checkDiskWorld(r.Context(), inst, name, world); err != nil {
			writeJobSubmitError(w, r, err)
			return
		}
		job, err = h.submitAroundStop(r.Context(), inst, &aroundStopJob{
			Kind: jobs.KindStopAndRestore, Start: req.Start, RequestedBy: u.ID, Audit: audit,
			Payload: stopAndRestorePayload{World: name, Start: req.Start},
			Work: control.ChainStep{
				Type: control.StepJob, Label: "load the world " + name,
				Job: func(ctx context.Context, inst *store.Instance) (*store.Job, error) {
					return h.loadWorldFromDisk(ctx, inst, name, u.ID, nil)
				},
			},
		})
	} else {
		job, err = h.loadWorldFromDisk(r.Context(), inst, name, u.ID, audit)
	}
	var reqErr *apierr.Error
	switch {
	case errors.As(err, &reqErr):
		apierr.Write(w, r, err)
	case err != nil:
		writeJobSubmitError(w, r, err)
	default:
		Accepted(w, r, job.ID, toJobView(job))
	}
}

// checkDiskWorld returns a WorldTooNewError when inst's game cannot read world, the one called name in its
// save folder, and an InTheWayError when a folder rules out its import. One whose version cannot be read
// passes: the import reads it again.
func (h *Instances) checkDiskWorld(
	ctx context.Context, inst *store.Instance, name string, world *backup.WorldFiles,
) error {
	if err := control.CheckNothingInTheWay(inst, world.Directory); err != nil {
		return err
	}
	version, err := backup.SavedWorldVersion(instance.WorldsDir(inst.DataDir), name)
	if err != nil {
		return nil //nolint:nilerr // the import reads the world again and says what is wrong with it
	}
	return h.ctl.GameBuilds.CheckImport(ctx, inst, version)
}

// loadWorldFromDisk stages the world name from inst's save folder and submits the import that
// makes it inst's world. A world that is not there, or only half there, is an *apierr.Error.
// audit is the request's entry, nil for a load another job runs.
func (h *Instances) loadWorldFromDisk(
	ctx context.Context, inst *store.Instance, name, requestedBy string, audit *store.AuditEntry,
) (*store.Job, error) {
	staging, err := instance.NewImportStaging(h.Cfg.Data.Root, "restore-*")
	if err != nil {
		return nil, fmt.Errorf("create staging for world %s: %w", name, err)
	}
	if err := stageWorldFromDisk(inst, name, staging); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	job, err := h.submitWorldImport(ctx, inst, staging, instance.AllowBackupVariants, requestedBy, audit)
	if err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	return job, nil
}

// deleteWorld is DELETE /instances/{id}/worlds/{name}: remove one world from the instance's
// savedir, archiving it first. Deleting the loaded world resets the server, which generates a
// fresh one on its next start.
func (h *Instances) deleteWorld(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	// Removing a world is gated by the action that authorizes replacing one: same bytes,
	// same undo (ADR-186a).
	if !h.Authz.Can(r.Context(), u, authz.WorldImport, id) {
		apierr.Write(w, r, apierr.New(errcode.Forbidden))
		return
	}
	inst, ok := h.mustLoadInstance(w, r, id)
	if !ok {
		return
	}
	// C19: the world being removed is the one players would be in.
	if instance.State(inst.State) != instance.StateStopped {
		apierr.Write(w, r, apierr.New(errcode.InstanceMustBeStopped).With("state", inst.State))
		return
	}

	// Matched against the listing rather than joined onto a path: it names a world this
	// instance's savedir holds or it is a 404 (ADR-038, B5).
	name := r.PathValue("name")
	worlds, err := instance.ListWorlds(inst.DataDir)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	idx := slices.IndexFunc(worlds, func(world instance.World) bool { return world.Name == name })
	if idx < 0 {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	world := worlds[idx]

	job, err := h.Engine.Submit(r.Context(), &jobs.Spec{
		Kind: jobs.KindWorldDelete, LockKey: jobs.InstanceLockKey(id),
		InstanceID: &id, InstanceName: inst.Name, RequestedBy: u.ID,
		Payload: control.WorldDeletePayload{World: name},
		Audit:   jobAudit(r.Context(), u.ID, id, store.AuditInstancesWorldsDelete, map[string]string{"world": name}),
		OnClaim: func(ctx context.Context, tx *sql.Tx) error {
			ok, err := instance.HoldStateTx(ctx, tx, id, instance.StateStopped)
			if err != nil {
				return fmt.Errorf("claim world_delete for instance %s: %w", id, err)
			}
			if !ok {
				return fmt.Errorf("instance %s is no longer stopped", id)
			}
			return nil
		},
	}, h.ctl.Worlds.RunWorldDelete(inst, &world))
	if err != nil {
		writeJobSubmitError(w, r, err)
		return
	}
	Accepted(w, r, job.ID, toJobView(job))
}

// stageWorldFromDisk copies one world out of the instance's worlds_local/ into staging, leaving
// the original where it is so the same rollback can be taken twice.
//
// name is looked up as an exact key in the scan rather than joined onto a path, so a traversal
// attempt cannot name anything: it either matches a world the scanner found in this instance's
// own savedir or it is a 404 (ADR-038, B5).
func stageWorldFromDisk(inst *store.Instance, name, staging string) error {
	local := filepath.Join(instance.WorldsDir(inst.DataDir), instance.WorldsLocalDir)
	found, err := completeWorld(local, name)
	if err != nil {
		return err
	}
	for _, rel := range found.Files {
		if err := copyInto(filepath.Join(local, rel), filepath.Join(staging, rel)); err != nil {
			return apierr.New(errcode.Internal).Wrap(err)
		}
	}
	return nil
}

// completeWorld finds the named world under root. A name the scan did not find is a 404 and a
// world missing one of its two halves is a validation failure.
func completeWorld(root, name string) (*backup.WorldFiles, error) {
	scan, err := backup.ScanWorlds(root)
	if err != nil {
		return nil, apierr.New(errcode.Internal).Wrap(err)
	}
	found, ok := scan[name]
	if !ok {
		return nil, apierr.New(errcode.NotFound)
	}
	if !found.Complete() {
		return nil, apierr.New(errcode.ValidationFailed).
			With("world", name).
			With("reason", "half a world: it is missing one of its two halves")
	}
	return found, nil
}

// stagedWorldName is the one world an upload staged, or "" when it holds none or several: the
// import job's own validation rejects those, so the entry then names nothing.
func stagedWorldName(staging string) string {
	scan, err := backup.ScanWorlds(staging)
	if err != nil || len(scan) != 1 {
		return ""
	}
	for name := range scan {
		return name
	}
	return ""
}

// copyInto copies one file, creating the directory a 1.0 world needs above it. src comes from
// walking the instance's own savedir and dst is staging joined with that walk's relative path.
//
//nolint:gosec // G703: neither path carries a caller string.
func copyInto(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dst), err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dst, err)
	}
	return nil
}

// stageUpload streams the request body to disk. It uses MultipartReader rather than
// ParseMultipartForm, which buffers into memory and then into temporary files of its own
// choosing: a world must reach disk without the daemon's RSS following it (11 §8.3).
// A limit below UploadLimitBytes comes from free disk space, so exceeding it is reported as
// insufficient_disk rather than as an oversized upload.
func stageUpload(r *http.Request, staging string, limit int64) error {
	return diskLimited(stageUploadWithLimits(r, staging, limit, uploadEntryLimit), limit)
}

// diskLimited reports a byte budget overrun as insufficient_disk when free space had cut the
// budget below the upload limit, since then the disk is what ran out rather than the request.
// Too many files stays payload_too_large.
func diskLimited(err error, limit int64) error {
	var apiErr *apierr.Error
	if limit < UploadLimitBytes && errors.As(err, &apiErr) && apiErr.Code == errcode.PayloadTooLarge &&
		!errors.Is(err, errTooManyFiles) {
		return apierr.New(errcode.InsufficientDisk).Wrap(err)
	}
	return err
}

func stageUploadWithLimits(r *http.Request, staging string, limit int64, maxEntries int) error {
	mr, err := r.MultipartReader()
	if err != nil {
		return apierr.New(errcode.InvalidParameter).
			With("parameter", "body").
			Wrap(fmt.Errorf("expected a multipart upload: %w", err))
	}

	budget := newUploadBudget(limit, maxEntries)
	wrote := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return apierr.New(errcode.PayloadTooLarge).With("limit_bytes", limit).Wrap(err)
		}
		// The supplied name is carried whole to stagedName, which rebuilds it from at most
		// two components it has taken the base of: a browser uploading a folder sends
		// `Worild1/_main.17.db2`, and that directory is the world's name (ADR-180).
		name := suppliedName(part)
		if base := filepath.Base(name); base == "" || base == "." || base == string(filepath.Separator) {
			_ = part.Close()
			continue
		}
		n, err := stagePart(part, staging, name, budget)
		_ = part.Close()
		if err != nil {
			return err
		}
		wrote += n
	}
	if wrote == 0 {
		return apierr.New(errcode.WorldPairIncomplete)
	}
	return nil
}

// suppliedName is the filename as the client actually wrote it.
//
// `multipart.Part.FileName` cannot be used: it returns `filepath.Base` of what was sent, which
// is the right default for a server that wants one file and wrong here, because the directory
// it removes is a 1.0 world's name. The raw `Content-Disposition` still carries it. Nothing
// downstream trusts the value — stagedName rebuilds a path from at most two components it has
// taken the base of — so reading it back costs no safety (B5).
func suppliedName(part *multipart.Part) string {
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil {
		return part.FileName()
	}
	if name := params["filename"]; name != "" {
		return name
	}
	return part.FileName()
}

// stagedName is where an uploaded entry lands, and it is where the structural safety of the
// whole import lives (B5).
//
// At most **two** components survive, each of them a `filepath.Base` of what the upload said:
// the file, and the one directory above it. No supplied path is ever joined onto the staging
// root, so neither a zip entry nor a browser's directory upload can climb out of it — the
// property the old flatten-to-basename rule had, kept.
//
// The directory has to survive because a 1.0 world *is* a directory and its name is the
// world's name: flattening `Worild1/_main.14.db2` to `_main.14.db2` throws away the only
// record of which world it is, and collides the moment two worlds are in one upload
// (ADR-180). A file with no directory over it stages at the root, which is what a pair
// uploaded as two files has always done. ok is false for a name with no file in it, such as
// one ending in `..`.
func stagedName(staging, supplied string) (path string, ok bool) {
	clean := filepath.FromSlash(strings.ReplaceAll(supplied, `\`, "/"))
	rel := filepath.Base(clean)
	if rel == "." || rel == ".." {
		return "", false
	}
	parent := filepath.Base(filepath.Dir(clean))
	if parent != "." && parent != ".." && parent != string(filepath.Separator) {
		rel = filepath.Join(parent, rel)
	}
	if !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.Join(staging, rel), true
}

// stagePart writes one uploaded file, expanding a zip in place, and returns how many files
// landed. Paths are rebuilt by stagedName, never joined, which makes zip-slip structurally
// impossible rather than merely checked for (B5).
func stagePart(part *multipart.Part, staging, name string, budget *uploadBudget) (int, error) {
	if isTarGz(name) {
		return stageArchive(part, staging, budget)
	}
	if !strings.EqualFold(filepath.Ext(name), ".zip") {
		dst, ok := stagedName(staging, name)
		if !ok {
			return 0, nil
		}
		if err := budget.write(part, dst); err != nil {
			return 0, err
		}
		return 1, nil
	}

	tmp := filepath.Join(staging, ".upload.zip")
	if err := budget.write(part, tmp); err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(tmp) }()

	zr, err := zip.OpenReader(tmp)
	if err != nil {
		return 0, apierr.New(errcode.InvalidParameter).With("parameter", "file").
			Wrap(fmt.Errorf("the uploaded zip could not be read: %w", err))
	}
	defer func() { _ = zr.Close() }()

	wrote := 0
	for _, f := range zr.File {
		dst, ok := stagedName(staging, f.Name)
		if f.FileInfo().IsDir() || !wantedInUpload(f.Name) || !ok {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return 0, apierr.New(errcode.Internal).Wrap(err)
		}
		err = budget.write(rc, dst)
		_ = rc.Close()
		if err != nil {
			return 0, err
		}
		wrote++
	}
	return wrote, nil
}

// isTarGz reports whether an upload's name is a gzipped tar, the format of the panel's own
// world backups.
func isTarGz(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
}

// stageArchive expands a gzipped tar into staging the way stagePart expands a zip, and returns
// how many files landed. It streams, so the budget is charged for what the archive expands to.
//
// Only regular files that wantedInUpload names are staged, and the game's rolling saves are
// left out as a backup leaves them out. Each lands at the path stagedName rebuilds from the
// entry name. The gzip stream is read to its end because its trailer is the only thing that
// tells a download cut short from a whole archive. A damaged archive is invalid_parameter
// wherever in the stream the damage is.
func stageArchive(src io.Reader, staging string, budget *uploadBudget) (int, error) {
	return stageArchiveCapped(src, staging, budget, UploadLimitBytes)
}

// stageArchiveCapped is stageArchive with a limit on everything the archive expands to, the
// entries it skips included: the budget only charges what is staged.
func stageArchiveCapped(src io.Reader, staging string, budget *uploadBudget, expandedLimit int64) (int, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return 0, unreadableArchive(err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(&expansionReader{r: gz, left: expandedLimit + 1})
	body := &trackedReader{r: tr}
	wrote := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, unreadableArchive(err)
		}
		dst, ok := stagedName(staging, hdr.Name)
		if hdr.Typeflag != tar.TypeReg || !wantedInUpload(hdr.Name) || isRollingSave(hdr.Name) || !ok {
			continue
		}
		if err := budget.write(body, dst); err != nil {
			// A read error from the archive reaches here as a write failure, which would
			// answer 500 for what is a bad upload.
			if body.err != nil {
				return 0, unreadableArchive(body.err)
			}
			return 0, err
		}
		wrote++
	}
	// Past the end marker a tar holds at most block padding, so a longer tail is refused
	// rather than decompressed without bound.
	if n, err := io.CopyN(io.Discard, gz, archiveTailLimit+1); err != nil && !errors.Is(err, io.EOF) {
		return 0, unreadableArchive(err)
	} else if n > archiveTailLimit {
		return 0, unreadableArchive(errors.New("data follows the end of the archive"))
	}
	return wrote, nil
}

// archiveTailLimit is the most stageArchive reads past a tar's end marker while it looks for
// the gzip trailer.
const archiveTailLimit = 1 << 20

var errExpandsTooMuch = errors.New("the archive expands to more than the upload limit")

// expansionReader fails a read once more than its limit has come through it. left starts one
// above the limit so that a stream of exactly the limit still ends in io.EOF.
type expansionReader struct {
	r    io.Reader
	left int64
}

func (e *expansionReader) Read(p []byte) (int, error) {
	if e.left <= 0 {
		return 0, errExpandsTooMuch
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	//nolint:wrapcheck // io.Reader: callers compare the error to io.EOF.
	return n, err
}

// trackedReader remembers the first read error that is not io.EOF, so a caller that gets the
// error back wrapped by something else can still tell the source failed.
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && t.err == nil {
		t.err = err
	}
	//nolint:wrapcheck // io.Reader: callers compare the error to io.EOF.
	return n, err
}

// isRollingSave reports whether any component of an archive entry's path is one of the game's
// rolling saves.
func isRollingSave(name string) bool {
	return slices.ContainsFunc(strings.Split(strings.ReplaceAll(name, `\`, "/"), "/"), backup.IsAutoSave)
}

// unreadableArchive is the answer for an upload whose gzip or tar stream is damaged.
func unreadableArchive(err error) error {
	return apierr.New(errcode.InvalidParameter).With("parameter", "file").
		Wrap(fmt.Errorf("the uploaded archive could not be read: %w", err))
}

// wantedInUpload keeps a zip's world files and drops the rest, so a user who zips their whole
// save folder does not spend the upload budget on screenshots. It takes both halves of both
// layouts plus the chunk files and per-save markers a 1.0 world needs to load at all: a world
// directory missing its chunks is a world missing most of itself (ADR-180).
func wantedInUpload(name string) bool {
	base := strings.ToLower(filepath.Base(filepath.FromSlash(name)))
	switch filepath.Ext(base) {
	case worldDBExt, worldFWLExt, ".db2", ".fwl2", ".chunk", ".chunks", ".ok":
		return true
	}
	return false
}

// writeStaged copies src to path with a hard byte cap, so a body that lies about its length
// still cannot fill the disk. It reads one byte past limit, because a reader truncated at the
// cap reports EOF rather than an error and an oversized upload would otherwise land as a
// prefix that validation cannot tell from a whole world.
func writeStaged(src io.Reader, path string, limit int64) error {
	_, err := copyStaged(src, path, limit)
	return err
}

func copyStaged(src io.Reader, path string, limit int64) (int64, error) {
	// A 1.0 world stages one directory deep, and that directory is a name stagedName rebuilt
	// rather than one the upload supplied.
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return 0, apierr.New(errcode.Internal).Wrap(err)
	}
	// path is the staging dir plus at most a directory and a basename, both rebuilt by
	// stagedName; no caller-supplied path reaches it.
	f, err := os.Create(path)
	if err != nil {
		return 0, apierr.New(errcode.Internal).Wrap(err)
	}
	defer func() { _ = f.Close() }()

	n, err := io.CopyN(f, src, limit+1)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, apierr.New(errcode.Internal).Wrap(err)
	}
	if n > limit {
		return n, apierr.New(errcode.PayloadTooLarge).With("limit_bytes", limit)
	}
	if err := f.Close(); err != nil {
		return n, apierr.New(errcode.Internal).Wrap(err)
	}
	return n, nil
}
