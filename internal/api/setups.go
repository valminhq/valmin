package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	apierr "github.com/valminhq/valmin/internal/api/errors"
	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

type setupModView struct {
	FullName    string `json:"full_name"`
	Source      string `json:"source"`
	Version     string `json:"version"`
	InstalledAs string `json:"installed_as"`
	Side        string `json:"side"`
	Enabled     bool   `json:"enabled"`
	Locked      bool   `json:"locked"`
}

type setupStateView struct {
	Build string `json:"build"`
	// GameVersion is the game version of that build, null for one the panel has not read.
	GameVersion *string                `json:"game_version"`
	Launch      control.ManifestLaunch `json:"launch"`
	Mods        []setupModView         `json:"mods"`
	Configs     []setupConfigView      `json:"configs"`
}

// setupConfigView is one config file of a setup or of the current server, by path under
// BepInEx/config. Content is set for a top-level .cfg file only; the SPA reads any other file
// through the saved-file and config routes.
type setupConfigView struct {
	File      string  `json:"file"`
	Content   *string `json:"content,omitempty"`
	SHA256    string  `json:"sha256"`
	SizeBytes int64   `json:"size_bytes"`
}

type setupBackupView struct {
	ID         string    `json:"id"`
	WorldName  string    `json:"world_name"`
	CreatedAt  time.Time `json:"created_at"`
	Consistent bool      `json:"consistent"`
	Available  bool      `json:"available"`
	SizeBytes  int64     `json:"size_bytes"`
	Trigger    string    `json:"trigger,omitempty"`
	// Linked marks, in world_backups, the backup the setup links.
	Linked bool `json:"linked,omitempty"`
	// ModsMatch, in world_backups, is whether the world was played with the setup's mods: true for
	// the linked backup, null when the backup or the setup recorded no mods.
	ModsMatch *bool `json:"mods_match,omitempty"`
	// FitsGame, in world_backups, is whether the installed game reads the world, or the setup's own in a preview
	// that asks for it, absent when the version of either is not known.
	FitsGame *bool `json:"fits_game,omitempty"`
}

type setupDetailView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// CreatedBy is the username of whoever saved the setup or made the change an automatic one
	// comes before, null for the panel's own or a deleted account.
	CreatedBy   *string `json:"created_by"`
	GameBuildID string  `json:"game_build_id"`
	// GameVersion is the game version of that build, null for one the panel has not read.
	GameVersion *string `json:"game_version"`
	// GameFiles says whether the panel has a copy of that build and whether a cache prune leaves it: "held",
	// "unheld" or "missing", null when the build is not known.
	GameFiles *string                `json:"game_files"`
	WorldName string                 `json:"world_name"`
	Instance  control.ManifestLaunch `json:"instance"`
	Mods      []setupModView         `json:"mods"`
	Configs   []setupConfigView      `json:"configs"`
	// ConfigsDigest is a hash over every config file's path and bytes, so two setups can be
	// told apart by their config files without listing them.
	ConfigsDigest string           `json:"configs_digest"`
	WorldBackup   *setupBackupView `json:"world_backup,omitempty"`
	// WorldBackupsCount counts the backups a rollback to the setup can restore: those taken
	// under its mods, and the linked one. WorldBackupsNewestAt is the newest one's time.
	WorldBackupsCount    int        `json:"world_backups_count"`
	WorldBackupsNewestAt *time.Time `json:"world_backups_newest_at"`
	// WorldBackups lists every backup of the server newest first, each saying whether it was
	// played with the setup's mods. The setup list leaves it out.
	WorldBackups []setupBackupView `json:"world_backups,omitempty"`
	// ConfigTree is false for a setup saved before setups held the whole config tree, which
	// restores only top-level .cfg files.
	ConfigTree bool `json:"config_tree"`
	// ConfigsTruncated reports that the config tree held files past the listing limits, which
	// the setup left out.
	ConfigsTruncated bool `json:"configs_truncated"`
	// Automatic marks a setup the panel saved before a restore or a mod change.
	Automatic bool `json:"automatic"`
	// WorldPending marks a setup waiting to be linked to the world backup the next mod change
	// takes, if its mods are still the server's then.
	WorldPending bool `json:"world_pending"`
	// Kept is true while the operator keeps the setup, and its game build with it.
	Kept bool `json:"kept"`
	// Light marks a setup that keeps only the packages their registry archives cannot
	// reproduce, and downloads the rest on restore.
	Light bool `json:"light"`
}

// setupListView is a server's setups, newest first, and the game it runs now.
type setupListView struct {
	Items       []setupDetailView `json:"items"`
	CurrentGame setupGameView     `json:"current_game"`
}

// setupGameView is the game build a server runs, with its version and copy as a setup's are given.
type setupGameView struct {
	Build       string  `json:"build"`
	GameVersion *string `json:"game_version"`
	GameFiles   *string `json:"game_files"`
}

type setupPreviewView struct {
	ETag  string `json:"etag"`
	Ready bool   `json:"ready"`
	// StopRequired reports that the server is not stopped: a restore refuses it, and a rollback
	// stops a running one first.
	StopRequired bool     `json:"stop_required"`
	Problems     []string `json:"problems"`
	// Skips is the mod versions the restore lowers, which automatic updates then leave alone.
	Skips []manager.PackageVersion `json:"skips"`
	// KeepWorldProblem says why a rollback that brings back the setup's game cannot keep the server's world, null
	// when it can or the preview does not ask for the game.
	KeepWorldProblem *string         `json:"keep_world_problem"`
	Current          setupStateView  `json:"current"`
	Setup            setupDetailView `json:"setup"`
}

func setupModsView(mods []control.SetupMod) []setupModView {
	out := make([]setupModView, 0, len(mods))
	for _, m := range mods {
		out = append(out, setupModView{
			FullName: m.FullName, Source: m.Source, Version: m.Version,
			InstalledAs: m.InstalledAs, Side: m.Side, Enabled: m.Enabled, Locked: m.Locked,
		})
	}
	return out
}

func (h *Instances) setupRoutes(rt *routeTable) {
	rt.Handle("GET /api/v1/instances/{id}/setups", http.HandlerFunc(h.listSetups))
	rt.Handle("POST /api/v1/instances/{id}/setups", http.HandlerFunc(h.saveSetup))
	rt.Handle("GET /api/v1/instances/{id}/setups/{sid}", http.HandlerFunc(h.getSetup))
	rt.Handle("GET /api/v1/instances/{id}/setups/{sid}/configs/{file}", http.HandlerFunc(h.readSetupConfig))
	rt.Handle("GET /api/v1/instances/{id}/setups/{sid}/preview", http.HandlerFunc(h.previewSetup))
	rt.Handle("POST /api/v1/instances/{id}/setups/{sid}/restore", http.HandlerFunc(h.restoreSetup))
	rt.Handle("POST /api/v1/instances/{id}/setups/{sid}/rollback", http.HandlerFunc(h.rollbackSetup))
	rt.Handle("PATCH /api/v1/instances/{id}/setups/{sid}", http.HandlerFunc(h.patchSetup))
	rt.Handle("DELETE /api/v1/instances/{id}/setups/{sid}", http.HandlerFunc(h.deleteSetup))
}

// canSeeSetups reports whether u may see the instance id's saved setups and roll it back to one:
// an administrator, or a member who may manage its mods, who rolls back mods and config files
// only.
func (h *Instances) canSeeSetups(ctx context.Context, u *store.User, id string) bool {
	return h.Authz.Can(ctx, u, authz.SetupsManage, id) || h.Authz.Can(ctx, u, authz.ModsManage, id)
}

// withoutContent drops the file text from configs, for a caller who may not read raw config
// files.
func withoutContent(configs []setupConfigView) {
	for i := range configs {
		configs[i].Content = nil
	}
}

func (h *Instances) setupInstance(w http.ResponseWriter, r *http.Request) (*store.Instance, bool) {
	return h.mustLoadInstance(w, r, r.PathValue("id"))
}

func (h *Instances) listSetups(w http.ResponseWriter, r *http.Request) {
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
	if !ok {
		return
	}
	rows, err := h.DB.ListSetups(r.Context(), inst.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	configs, err := h.DB.SetupConfigsOf(r.Context(), inst.ID)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	gameFiles, err := h.ctl.CachePruner.GameFiles(r.Context())
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	view := setupListView{Items: make([]setupDetailView, 0, len(rows))}
	view.CurrentGame.Build = deref(inst.GameBuildID)
	view.CurrentGame.GameFiles = optional(string(gameFiles(view.CurrentGame.Build)))
	if view.CurrentGame.GameVersion, err = gameVersionOf(r.Context(), h.DB, view.CurrentGame.Build); err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	for i := range rows {
		rows[i].Configs = configs[rows[i].ID]
		snap, err := control.DecodeSetupSnapshot(&rows[i])
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		digest := configsDigest(&snap)
		snap.Configs, snap.ConfigFiles = nil, nil
		item, err := h.setupDetail(r.Context(), &rows[i], &snap)
		if err != nil {
			apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
			return
		}
		item.Configs, item.ConfigsDigest = nil, digest
		item.GameFiles = optional(string(gameFiles(item.GameBuildID)))
		view.Items = append(view.Items, item)
	}
	JSON(w, r, http.StatusOK, view)
}

func (h *Instances) getSetup(w http.ResponseWriter, r *http.Request) {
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
	snap, err := control.DecodeSetupSnapshot(row)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	view, err := h.setupDetailWithWorlds(r.Context(), row, &snap, "")
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConfigRaw, id) {
		withoutContent(view.Configs)
	}
	JSON(w, r, http.StatusOK, view)
}

// readSetupConfig handles GET /instances/{id}/setups/{sid}/configs/{file}: the saved bytes of
// one config file of a setup, as text. file is a path under BepInEx/config with its slashes
// escaped; a file the setup does not hold is a 404.
func (h *Instances) readSetupConfig(w http.ResponseWriter, r *http.Request) {
	u, ok := caller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !h.Authz.Can(r.Context(), u, authz.InstanceView, id) {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConfigRaw, id) {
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
	snap, err := control.DecodeSetupSnapshot(row)
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	raw, found, err := savedConfig(setupblob.New(h.Cfg.Data.Root), &snap, r.PathValue("file"))
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !found {
		apierr.Write(w, r, apierr.New(errcode.NotFound))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	//nolint:gosec // served as text/plain, never interpreted
	_, _ = w.Write(raw)
}

// savedConfig returns the saved bytes of the config file at name in snap, reporting whether
// snap holds it.
func savedConfig(
	blobs *setupblob.Store, snap *control.SetupSnapshot, name string,
) (raw []byte, found bool, err error) {
	for _, c := range snap.Configs {
		if c.File == name {
			return []byte(c.Content), true, nil
		}
	}
	for _, c := range snap.ConfigFiles {
		if c.File == name {
			raw, err = control.ReadSetupConfig(blobs, c)
			return raw, err == nil, err
		}
	}
	return nil, false, nil
}

func (h *Instances) setupDetail(
	ctx context.Context, row *store.SavedSetup, snap *control.SetupSnapshot,
) (setupDetailView, error) {
	view := setupDetailView{
		ID: row.ID, Name: row.Name, CreatedAt: row.CreatedAt, CreatedBy: optional(row.CreatedByName),
		GameBuildID: row.GameBuildID, WorldName: row.WorldName,
		Instance: snap.Instance, Mods: setupModsView(snap.Mods),
		Configs:       savedConfigViews(setupblob.New(h.Cfg.Data.Root), snap),
		ConfigsDigest: configsDigest(snap),
		ConfigTree:    snap.ConfigTree, ConfigsTruncated: snap.ConfigsTruncated, Automatic: row.Automatic,
		WorldPending: row.WorldPending, Kept: row.Kept,
		Light: snap.Light, WorldBackupsCount: row.WorldBackups,
	}
	var err error
	if view.GameVersion, err = gameVersionOf(ctx, h.DB, row.GameBuildID); err != nil {
		return view, err
	}
	if !row.WorldBackupsNewest.IsZero() {
		view.WorldBackupsNewestAt = &row.WorldBackupsNewest
	}
	if row.BackupID == "" {
		return view, nil
	}
	b, err := h.DB.BackupByID(ctx, row.InstanceID, row.BackupID)
	if err != nil {
		return view, fmt.Errorf("read linked backup %s: %w", row.BackupID, err)
	}
	if b == nil {
		view.WorldBackup = &setupBackupView{ID: row.BackupID}
		return view, nil
	}
	available, err := setupBackupAvailable(h.Cfg.Data.Root, b.Path)
	view.WorldBackup = &setupBackupView{
		ID: b.ID, WorldName: b.WorldName, CreatedAt: b.CreatedAt,
		Consistent: b.Consistent, Available: available, SizeBytes: b.SizeBytes, Trigger: b.Trigger,
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return view, fmt.Errorf("inspect linked backup %s: %w", b.ID, err)
	}
	return view, nil
}

// setupDetailWithWorlds is setupDetail with the state of the copy of row's game and the backups a rollback to
// row, with the game build game unless it is "", can restore.
func (h *Instances) setupDetailWithWorlds(
	ctx context.Context, row *store.SavedSetup, snap *control.SetupSnapshot, game string,
) (setupDetailView, error) {
	view, err := h.setupDetail(ctx, row, snap)
	if err != nil {
		return view, err
	}
	gameFiles, err := h.ctl.CachePruner.GameFiles(ctx)
	if err != nil {
		return view, err
	}
	view.GameFiles = optional(string(gameFiles(view.GameBuildID)))
	view.WorldBackups, err = h.setupWorldBackups(ctx, row, game)
	return view, err
}

// setupWorldBackups lists the backups a rollback to row can restore, newest first: every backup
// of its server, marked with whether its world was played with row's mods and whether the game build game, or the
// installed one when that is "", reads it.
func (h *Instances) setupWorldBackups(
	ctx context.Context, row *store.SavedSetup, game string,
) ([]setupBackupView, error) {
	rows, err := h.DB.SetupWorldBackups(ctx, row)
	if err != nil {
		return nil, err
	}
	reads := h.ctl.GameBuilds.Installed(ctx, instance.DataDir(h.Cfg.Data.Root, row.InstanceID)).WorldVersion
	out := make([]setupBackupView, 0, len(rows))
	for i := range rows {
		b := &rows[i]
		available, err := setupBackupAvailable(h.Cfg.Data.Root, b.Path)
		if err != nil {
			return nil, fmt.Errorf("inspect backup %s: %w", b.ID, err)
		}
		fits := instance.FitWorld(deref(b.WorldVersion), reads).Known()
		if game != "" {
			fits = h.ctl.GameBuilds.FitsRollback(ctx, game, b)
		}
		out = append(out, setupBackupView{
			ID: b.ID, WorldName: b.WorldName, CreatedAt: b.CreatedAt, Consistent: b.Consistent,
			Available: available, SizeBytes: b.SizeBytes, Trigger: b.Trigger, Linked: b.ID == row.BackupID,
			ModsMatch: worldModsMatch(b, row), FitsGame: fits,
		})
	}
	return out, nil
}

// worldModsMatch is whether b's world was played with setup's mods: true when setup links it, nil
// when either recorded no mods.
func worldModsMatch(b *store.Backup, setup *store.SavedSetup) *bool {
	match := b.ID == setup.BackupID
	if !match && (b.ModsFingerprint == "" || setup.ModsFingerprint == "") {
		return nil
	}
	match = match || b.ModsFingerprint == setup.ModsFingerprint
	return &match
}

func setupBackupAvailable(dataRoot, path string) (bool, error) {
	rootPath := instance.BackupsDir(dataRoot)
	rel, err := filepath.Rel(rootPath, path)
	if err != nil || !filepath.IsLocal(rel) {
		return false, nil
	}
	root, err := os.OpenRoot(rootPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open backup directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	_, err = root.Stat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect backup archive: %w", err)
	}
	return true, nil
}

func (h *Instances) previewSetup(w http.ResponseWriter, r *http.Request) {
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
	if !ok {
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
	preview, err := h.setupPreview(r.Context(), inst, row, refs, &previewScope{
		ModsOnly: r.URL.Query().Get("mods_only") == "true" || !h.Authz.Can(r.Context(), u, authz.SetupsManage, id),
		Game:     r.URL.Query().Get("game") == "true",
	})
	if err != nil {
		apierr.Write(w, r, apierr.New(errcode.Internal).Wrap(err))
		return
	}
	if !h.Authz.Can(r.Context(), u, authz.ConfigRaw, id) {
		withoutContent(preview.Current.Configs)
		withoutContent(preview.Setup.Configs)
	}
	w.Header().Set("ETag", preview.ETag)
	JSON(w, r, http.StatusOK, preview)
}

// restoreSkips is the versions a restore from the mods current to those of target makes the server skip.
func restoreSkips(current, target []control.SetupMod) []manager.PackageVersion {
	out := []manager.PackageVersion{}
	for _, m := range control.RestoreMoves(current, target) {
		if m.LoweredFrom != "" {
			out = append(out, manager.PackageVersion{FullName: m.FullName, Version: m.LoweredFrom})
		}
	}
	return out
}

// previewScope is what the previewed restore covers. ModsOnly keeps the current launch and backup settings, so the
// saved ones are not checked, and Game brings back the setup's game.
type previewScope struct{ ModsOnly, Game bool }

// setupPreview compares row with inst's current setup and lists what keeps a restore of it from
// running.
func (h *Instances) setupPreview(
	ctx context.Context, inst *store.Instance, row *store.SavedSetup, refs []store.SetupArtifactRef,
	scope *previewScope,
) (setupPreviewView, error) {
	snap, err := control.DecodeSetupSnapshot(row)
	if err != nil {
		return setupPreviewView{}, err
	}
	game := ""
	if scope.Game {
		game = control.GameToRestore(inst, row)
	}
	detail, err := h.setupDetailWithWorlds(ctx, row, &snap, game)
	if err != nil {
		return setupPreviewView{}, err
	}
	current, currentSnap, etag, err := h.currentSetupState(ctx, inst, &snap)
	if err != nil {
		return setupPreviewView{}, err
	}
	p := setupPreviewView{
		ETag: etag, Problems: []string{},
		Skips: restoreSkips(currentSnap.Mods, snap.Mods), Current: current, Setup: detail,
	}
	p.StopRequired = inst.State != string(instance.StateStopped)
	if !p.StopRequired {
		if err := h.assertStopped(ctx, inst); errors.Is(err, instance.ErrServerRunning) {
			p.Problems = append(p.Problems, "The game container is running. Stop it before restoring.")
		} else if err != nil {
			return p, err
		}
	}
	if err := h.ctl.SetupJobs.ValidateSettings(ctx, inst, &snap.Instance); err != nil && !scope.ModsOnly {
		p.Problems = append(p.Problems, err.Error())
	}
	files, err := setupFileProblems(inst, &currentSnap, &snap)
	if err != nil {
		return p, err
	}
	p.Problems = append(p.Problems, files...)
	if err := control.ValidateSetupRefs(&snap, refs); err != nil {
		p.Problems = append(p.Problems, "A saved package payload is missing or invalid.")
	}
	if scope.Game {
		if err := h.previewGame(ctx, inst, row, game, &p); err != nil {
			return p, err
		}
	}
	more, err := h.setupResourceProblems(ctx, inst, &snap, refs, game)
	if err != nil {
		return p, err
	}
	p.Problems = append(p.Problems, more...)
	p.Problems = append(p.Problems, unavailableSetupBlobs(setupblob.New(h.Cfg.Data.Root), refs, &snap)...)
	p.Ready = len(p.Problems) == 0
	return p, nil
}

// setupFileProblems says what keeps the files of target from replacing those of current on inst.
func setupFileProblems(inst *store.Instance, current, target *control.SetupSnapshot) ([]string, error) {
	targetPaths, err := control.SetupPaths(target.Mods, target.ConfigPaths())
	if err != nil {
		return []string{fmt.Sprintf("This version's files or configuration are invalid: %v", err)}, nil
	}
	currentPaths, err := control.SetupPaths(current.Mods, current.ConfigPaths())
	if err != nil {
		return nil, err
	}
	if err := control.PreflightSetupTargets(inst, currentPaths, targetPaths); err != nil {
		return []string{fmt.Sprintf("Restore target conflicts with current files: %v", err)}, nil
	}
	return nil, nil
}

// previewGame adds to p what keeps a rollback of inst to row from bringing back its game build game, "" when inst
// runs it already, or from keeping the server's world with it.
func (h *Instances) previewGame(
	ctx context.Context, inst *store.Instance, row *store.SavedSetup, game string, p *setupPreviewView,
) error {
	var refused *control.GameNotRestorableError
	if err := h.ctl.SetupRollback.CheckGame(ctx, inst, row); errors.As(err, &refused) {
		p.Problems = append(p.Problems, refused.Error())
		return nil
	} else if err != nil || game == "" {
		return err
	}
	var tooNew *control.WorldTooNewError
	err := h.ctl.GameBuilds.CheckRollback(ctx, inst, game, nil)
	if errors.As(err, &refused) || errors.As(err, &tooNew) {
		p.KeepWorldProblem = optional(err.Error())
		return nil
	}
	return err
}

// setupResourceProblems says what a restore of snap on inst, with the game build game unless it is "", would lack:
// a package no registry has, and disk space.
func (h *Instances) setupResourceProblems(
	ctx context.Context, inst *store.Instance, snap *control.SetupSnapshot, refs []store.SetupArtifactRef, game string,
) ([]string, error) {
	missing, err := h.ctl.SetupJobs.UnavailableArchives(ctx, snap, refs)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, name := range missing {
		problems = append(problems, fmt.Sprintf("%s is not in the download cache and no enabled "+
			"registry lists it, so this light setup cannot restore it.", name))
	}
	var noSpace *instance.NotEnoughSpaceError
	if err := h.ctl.SetupJobs.CheckSpace(inst, snap, refs, nil, game); errors.As(err, &noSpace) {
		problems = append(problems, noSpace.Error())
	} else if err != nil {
		return nil, err
	}
	return problems, nil
}

// unavailableSetupBlobs names each saved package and config file of a setup whose blob is
// missing or no longer matches its digest.
func unavailableSetupBlobs(
	blobs *setupblob.Store, refs []store.SetupArtifactRef, snap *control.SetupSnapshot,
) []string {
	var problems []string
	for _, ref := range refs {
		if _, err := blobs.Verify(ref.SHA256); err != nil {
			problems = append(problems, fmt.Sprintf("Package files for %s are unavailable.", ref.FullName))
		}
	}
	for _, c := range snap.ConfigFiles {
		if _, err := blobs.Verify(c.SHA256); err != nil {
			problems = append(problems, fmt.Sprintf("The saved %s is unavailable.", c.File))
		}
	}
	return problems
}

// currentSetupState captures inst's setup as a restore of target would compare it: with only
// the config files that restore manages. It returns the view, the full capture cut to that
// scope, and the capture's ETag.
func (h *Instances) currentSetupState(
	ctx context.Context, inst *store.Instance, target *control.SetupSnapshot,
) (setupStateView, control.SetupSnapshot, string, error) {
	snap, etag, err := h.ctl.SetupState.Current(ctx, inst)
	if err != nil {
		return setupStateView{}, control.SetupSnapshot{}, "", err
	}
	snap = snap.ScopedTo(target)
	configs, err := currentConfigViews(inst, snap.ConfigFiles)
	if err != nil {
		return setupStateView{}, control.SetupSnapshot{}, "", err
	}
	build := deref(inst.GameBuildID)
	version, err := gameVersionOf(ctx, h.DB, build)
	if err != nil {
		return setupStateView{}, control.SetupSnapshot{}, "", err
	}
	return setupStateView{
		Build: build, GameVersion: version, Launch: snap.Instance,
		Mods: setupModsView(snap.Mods), Configs: configs,
	}, snap, etag, nil
}

// configsDigest hashes the path and bytes of every config file snap holds, in path order.
func configsDigest(snap *control.SetupSnapshot) string {
	files := make([]string, 0, len(snap.Configs)+len(snap.ConfigFiles))
	for _, c := range snap.Configs {
		sum := sha256.Sum256([]byte(c.Content))
		files = append(files, c.File+"\x00"+hex.EncodeToString(sum[:]))
	}
	for _, c := range snap.ConfigFiles {
		files = append(files, c.File+"\x00"+c.SHA256)
	}
	slices.Sort(files)
	h := sha256.New()
	for _, f := range files {
		_, _ = io.WriteString(h, f+"\x00")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// savedConfigViews lists the config files of a saved setup, with the content of each top-level
// .cfg file. A saved file whose blob cannot be read is listed without content; the preview
// reports it.
func savedConfigViews(blobs *setupblob.Store, snap *control.SetupSnapshot) []setupConfigView {
	views := make([]setupConfigView, 0, len(snap.Configs)+len(snap.ConfigFiles))
	for _, c := range snap.Configs {
		sum := sha256.Sum256([]byte(c.Content))
		content := c.Content
		views = append(views, setupConfigView{
			File: c.File, Content: &content,
			SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(c.Content)),
		})
	}
	for _, c := range snap.ConfigFiles {
		v := setupConfigView{File: c.File, SHA256: c.SHA256, SizeBytes: c.SizeBytes}
		if control.CarriedConfig(c.File) {
			if raw, err := control.ReadSetupConfig(blobs, c); err == nil {
				content := string(raw)
				v.Content = &content
			}
		}
		views = append(views, v)
	}
	return views
}

// currentConfigViews lists the server's captured config files, with the content of each
// top-level .cfg file read from disk.
func currentConfigViews(inst *store.Instance, configs []store.SetupConfigRef) ([]setupConfigView, error) {
	views := make([]setupConfigView, 0, len(configs))
	if len(configs) == 0 {
		return views, nil
	}
	dir, err := instance.OpenConfigDir(inst.DataDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	for _, c := range configs {
		v := setupConfigView{File: c.File, SHA256: c.SHA256, SizeBytes: c.SizeBytes}
		if control.CarriedConfig(c.File) {
			raw, _, err := fsutil.ReadRegularIn(dir, c.File)
			if err != nil {
				return nil, fmt.Errorf("read configuration %s: %w", c.File, err)
			}
			content := string(raw)
			v.Content = &content
		}
		views = append(views, v)
	}
	return views, nil
}
