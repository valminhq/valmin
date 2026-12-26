package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

const setupsURL = "/api/v1/instances/inst-a/setups"

func setupTestWorld(t *testing.T) (rt *Server, db *store.DB, admin, member *store.User, dataDir string) {
	t.Helper()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	return rt, db, admin, member, filepath.Join(rt.instances.Cfg.Data.HostRoot, "instances", "inst-a")
}

func setupTestMod(t *testing.T, db *store.DB, dataDir, name string, registry source.Source,
	version, body string, parked, enabled, locked bool, side string,
) {
	t.Helper()
	path := "BepInEx/plugins/" + name + ".dll"
	root := filepath.Join(dataDir, "server")
	if parked {
		root = filepath.Join(instance.ParkedModsDir(dataDir), name)
	}
	fullPath := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	raw, err := json.Marshal([]installer.ManifestEntry{{
		Path: path, SHA256: hex.EncodeToString(sum[:]), Parked: parked,
	}})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, side,
		enabled, locked, file_manifest, installed_at
	) VALUES ('inst-a', ?, ?, ?, 'explicit', ?, ?, ?, ?, ?)`,
		name, registry.String(), version, side, enabled, locked, string(raw), store.Now())
}

func setupTestSave(t *testing.T, rt *Server, db *store.DB, admin *store.User, name string) store.SavedSetup {
	t.Helper()
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]string{"name": name})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	job := waitJob(t, rt, admin, accepted.JobID)
	if job.Status != "succeeded" || job.Message == nil || *job.Message != "setup saved" {
		t.Fatalf("save job = %+v, want succeeded", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("save succeeded without publishing setup")
	}
	return rows[0]
}

func setupTestPreview(t *testing.T, rt *Server, admin *store.User, id string) setupPreviewView {
	t.Helper()
	return setupTestPreviewOf(t, rt, admin, id, "")
}

// previewRecorder is the answer to a preview of setup id with query.
func previewRecorder(t *testing.T, rt *Server, u *store.User, id, query string) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodGet, setupsURL+"/"+id+"/preview"+query, http.NoBody))
}

// setupTestPreviewOf is setupTestPreview with the query of what the restore covers.
func setupTestPreviewOf(t *testing.T, rt *Server, admin *store.User, id, query string) setupPreviewView {
	t.Helper()
	rec := previewRecorder(t, rt, admin, id, query)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s, want 200", rec.Code, rec.Body.String())
	}
	var preview setupPreviewView
	decodeInto(t, rec, &preview)
	return preview
}

func setupTestRestore(t *testing.T, rt *Server, admin *store.User, id, etag string) jobView {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, setupsURL+"/"+id+"/restore", http.NoBody)
	req.Header.Set("If-Match", etag)
	rec := as(rt, admin, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	return waitJob(t, rt, admin, accepted.JobID)
}

func setupTestFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s = %q, want %q", path, got, want)
	}
}

func TestSetupRestoresOfflineModsParkedFilesConfigurationAndSettings(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-Same", source.Thunderstore,
		"1.0.0", "thunderstore bytes", false, true, true, "client_required")
	setupTestMod(t, db, dataDir, "Ns-Off", source.Hexium,
		"2.0.0", "parked bytes", true, false, false, "client_optional")
	writeServerFile(t, dataDir, "BepInEx/config/Mod.cfg", "saved config")
	writeServerFile(t, dataDir, "BepInEx/config/"+command.ConfigFile, "original secret")
	writeServerFile(t, dataDir, "BepInEx/plugins/Operator.dll", "unmanaged")
	seed(t, db, `UPDATE instances SET server_name = 'Saved Server', public = TRUE,
		crossplay = TRUE, mem_limit_mb = 8192, backup_keep_cold = 7,
		backup_keep_hot = 4, backup_on_restart = TRUE, game_build_id = 'saved-build'
		WHERE id = 'inst-a'`)
	saved := setupTestSave(t, rt, db, admin, "Working before update")
	if strings.Contains(saved.SnapshotJSON, command.ConfigFile) {
		t.Fatal("setup included generated RCON credential configuration")
	}
	_, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("artifact references = %d, want 2", len(refs))
	}
	for _, ref := range refs {
		if _, err := setupblob.New(rt.instances.Cfg.Data.Root).Verify(ref.SHA256); err != nil {
			t.Fatalf("retained %s: %v", ref.FullName, err)
		}
	}
	// No registry rows or cache are available during restore.
	if err := os.RemoveAll(filepath.Join(rt.instances.Cfg.Data.Root, "cache")); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
	if err := os.RemoveAll(filepath.Join(dataDir, "server", "BepInEx", "plugins", "Ns-Same.dll")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(instance.ParkedModsDir(dataDir), "Ns-Off")); err != nil {
		t.Fatal(err)
	}
	setupTestMod(t, db, dataDir, "Ns-Same", source.Hexium,
		"9.0.0", "hexium bytes", false, true, false, "server_only")
	setupTestMod(t, db, dataDir, "Ns-New", source.Hexium,
		"1.0.0", "new bytes", false, true, false, "unknown")
	writeServerFile(t, dataDir, "BepInEx/config/Mod.cfg", "changed config")
	writeServerFile(t, dataDir, "BepInEx/config/"+command.ConfigFile, "current secret")
	writeServerFile(t, dataDir, "BepInEx/config/New.cfg", "remove this config")
	seed(t, db, `UPDATE instances SET server_name = 'Changed Server', public = FALSE,
		crossplay = FALSE, mem_limit_mb = 4096, backup_keep_cold = 1,
		backup_keep_hot = 1, backup_on_restart = FALSE, world_name = 'CurrentWorld',
		game_build_id = 'current-build' WHERE id = 'inst-a'`)

	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready || preview.ETag == "" {
		t.Fatalf("preview = %+v, want ready with fingerprint", preview)
	}
	if preview.Setup.GameBuildID != "saved-build" || preview.Setup.WorldName != "World" {
		t.Errorf("saved comparison fields = %+v", preview.Setup)
	}
	if preview.Current.Build != "current-build" || preview.Current.Launch.WorldName != "CurrentWorld" {
		t.Errorf("current comparison fields = %+v", preview.Current)
	}
	if job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}
	rows := installedRows(t, db)
	if len(rows) != 2 {
		t.Fatalf("restored mods = %+v, want 2", rows)
	}
	same := rows["Ns-Same"]
	if same.Source != source.Thunderstore || same.Version != "1.0.0" ||
		!same.Enabled || !same.Locked || same.Side != "client_required" {
		t.Errorf("same-name package = %+v, want saved Thunderstore package", same)
	}
	off := rows["Ns-Off"]
	if off.Source != source.Hexium || off.Version != "2.0.0" ||
		off.Enabled || off.Locked || off.Side != "client_optional" {
		t.Errorf("disabled package = %+v, want saved parked package", off)
	}
	if _, exists := rows["Ns-New"]; exists {
		t.Error("restore retained package added after save")
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-Same.dll"), "thunderstore bytes")
	setupTestFile(t, filepath.Join(instance.ParkedModsDir(dataDir), "Ns-Off",
		"BepInEx", "plugins", "Ns-Off.dll"), "parked bytes")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/Mod.cfg"), "saved config")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/"+command.ConfigFile), "current secret")
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Operator.dll"), "unmanaged")
	for _, path := range []string{"BepInEx/config/New.cfg", "BepInEx/plugins/Ns-New.dll"} {
		if _, err := os.Stat(serverPath(dataDir, path)); !os.IsNotExist(err) {
			t.Errorf("%s after restore: %v, want absent", path, err)
		}
	}
	// Each replaced or removed config is in its history first, and the restored one after.
	for file, want := range map[string][]string{
		"Mod.cfg": {"setup", "found"},
		"New.cfg": {"found"},
	} {
		revs, err := db.ConfigRevisions(t.Context(), "inst-a", file)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i := range revs {
			got = append(got, string(revs[i].Source))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s history = %v, want %v", file, got, want)
		}
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "stopped" || inst.ServerName != "Saved Server" || !inst.Public ||
		!inst.Crossplay || inst.MemLimitMB != 8192 || inst.BackupKeepCold != 7 ||
		inst.BackupKeepHot != 4 || !inst.BackupOnRestart {
		t.Errorf("restored settings = %+v", inst)
	}
	if inst.WorldName != "CurrentWorld" || inst.GameBuildID == nil || *inst.GameBuildID != "current-build" {
		t.Errorf("comparison-only fields changed: world=%q build=%v", inst.WorldName, inst.GameBuildID)
	}
}

func TestSetupPreviewReportsUnmanagedFileConflict(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "saved bytes", false, true, false, "unknown")
	saved := setupTestSave(t, rt, db, admin, "before")
	seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "unmanaged bytes")

	preview := setupTestPreview(t, rt, admin, saved.ID)
	if preview.Ready || !strings.Contains(strings.Join(preview.Problems, " "), "unmanaged file") {
		t.Fatalf("preview = %+v, want an unmanaged file conflict", preview)
	}
}

func TestSetupRestoreRequiresCurrentPreview(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	saved := setupTestSave(t, rt, db, admin, "before")
	preview := setupTestPreview(t, rt, admin, saved.ID)
	writeServerFile(t, dataDir, "BepInEx/config/Change.cfg", "changed after preview")
	req := httptest.NewRequest(http.MethodPost, setupsURL+"/"+saved.ID+"/restore", http.NoBody)
	req.Header.Set("If-Match", preview.ETag)
	rec := as(rt, admin, req)
	if rec.Code != http.StatusPreconditionFailed || errCode(t, rec) != "stale_write" {
		t.Fatalf("stale restore = %d %s, want 412 stale_write", rec.Code, rec.Body.String())
	}
}

func TestSetupPreviewRejectsMissingOrCorruptArtifact(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"remove", "corrupt"} {
		t.Run(change, func(t *testing.T) {
			rt, db, admin, _, dataDir := setupTestWorld(t)
			setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
				"1.0.0", "one", false, true, false, "unknown")
			saved := setupTestSave(t, rt, db, admin, "before")
			_, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID)
			if err != nil || len(refs) != 1 {
				t.Fatalf("setup refs = %+v: %v", refs, err)
			}
			path, err := setupblob.New(rt.instances.Cfg.Data.Root).Verify(refs[0].SHA256)
			if err != nil {
				t.Fatal(err)
			}
			if change == "remove" {
				err = os.Remove(path)
			} else {
				err = os.WriteFile(path, []byte("corrupt"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			preview := setupTestPreview(t, rt, admin, saved.ID)
			if preview.Ready || len(preview.Problems) == 0 {
				t.Fatalf("%s artifact preview = %+v, want blocked", change, preview)
			}
			req := httptest.NewRequest(http.MethodPost, setupsURL+"/"+saved.ID+"/restore", http.NoBody)
			req.Header.Set("If-Match", preview.ETag)
			rec := as(rt, admin, req)
			if rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
				t.Fatalf("%s artifact restore = %d %s, want 409 invalid_state", change, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSetupActionsRequireAnAdministratorAndRestoreAStoppedServer(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	saved := setupTestSave(t, rt, db, admin, "before")
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, setupsURL, nil},
		{http.MethodPost, setupsURL, map[string]string{"name": "new"}},
		{http.MethodGet, setupsURL + "/" + saved.ID, nil},
		{http.MethodGet, setupsURL + "/" + saved.ID + "/preview", nil},
		{http.MethodPost, setupsURL + "/" + saved.ID + "/restore", nil},
		{http.MethodDelete, setupsURL + "/" + saved.ID, nil},
	} {
		var req *http.Request
		if tc.body == nil {
			req = httptest.NewRequest(tc.method, tc.path, http.NoBody)
		} else {
			req = httptest.NewRequest(tc.method, tc.path, jsonBody(t, tc.body))
		}
		rec := as(rt, member, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s by member = %d %s, want 403", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost,
		setupsURL+"/"+saved.ID+"/restore", http.NoBody))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "instance_must_be_stopped" {
		t.Errorf("restore while running = %d %s", rec.Code, rec.Body.String())
	}
}

// TestSetupSaveReadsARunningServer asserts a setup saves from a running server, that taking a
// world backup then is refused, that a server between states cannot save one, and that the
// next-backup link excludes the other two ways to link a world backup.
func TestSetupSaveReadsARunningServer(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	saved := setupTestSave(t, rt, db, admin, "while running")
	if _, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID); err != nil || len(refs) != 1 {
		t.Errorf("setup saved while running holds %+v, %v, want the installed package", refs, err)
	}

	for _, tc := range []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"back up while running", map[string]any{"name": "x", "back_up_world": true}, "back_up_world"},
		{
			"next and now",
			map[string]any{"name": "x", "link_next_world_backup": true, "back_up_world": true},
			"link_next_world_backup",
		},
		{
			"next and existing",
			map[string]any{"name": "x", "link_next_world_backup": true, "world_backup_id": "b"},
			"link_next_world_backup",
		},
	} {
		rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL, jsonBody(t, tc.body)))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), tc.field) {
			t.Errorf("%s = %d %s, want 422 naming %s", tc.name, rec.Code, rec.Body.String(), tc.field)
		}
	}

	seed(t, db, `UPDATE instances SET state = 'starting' WHERE id = 'inst-a'`)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]string{"name": "starting"})))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Errorf("save while starting = %d %s, want 409 invalid_state", rec.Code, rec.Body.String())
	}
}

// TestAConfigOnlyRestoreKeepsSetupsWaiting asserts a restore that changes config files but no
// mods leaves the setups waiting for a world backup still waiting.
func TestAConfigOnlyRestoreKeepsSetupsWaiting(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	writeServerFile(t, dataDir, "BepInEx/config/one.cfg", "a = 1\n")
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "waiting", "link_next_world_backup": true})))
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
		t.Fatalf("save job = %+v, want succeeded", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil || len(rows) != 1 || !rows[0].WorldPending {
		t.Fatalf("setups = %+v, %v, want one waiting", rows, err)
	}
	writeServerFile(t, dataDir, "BepInEx/config/one.cfg", "a = 2\n")

	preview := setupTestPreview(t, rt, admin, rows[0].ID)
	if job := setupTestRestore(t, rt, admin, rows[0].ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/one.cfg"), "a = 1\n")
	if row, _, err := db.SetupByID(t.Context(), "inst-a", rows[0].ID); err != nil || !row.WorldPending {
		t.Errorf("setup after a config-only restore = %+v, %v, want still waiting", row, err)
	}
}

func TestSetupSaveDoesNotPublishMissingInstalledFiles(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]string{"name": "broken"})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want queued job", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "failed" {
		t.Fatalf("missing-file save = %+v, want failed", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Errorf("failed save published %d setups", len(rows))
	}
}

func TestInterruptedSetupRestoreRecoversOriginalFiles(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := setupTestWorld(t)
	original := "before interrupted restore"
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", original)
	staging, err := os.MkdirTemp(mkdirAllT(t, control.SetupStagingRoot(rt.instances.Cfg.Data.Root)), "job-")
	if err != nil {
		t.Fatal(err)
	}
	journal := control.SetupJournal{Roots: []control.SetupRootPaths{{
		Root: "server", Paths: []string{"BepInEx/plugins/Ns-One.dll", "BepInEx/plugins/Ns-New.dll"},
	}}}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := control.BackupSetupPaths(inst, staging, journal); err != nil {
		t.Fatal(err)
	}
	if err := control.WriteSetupJournal(staging, journal); err != nil {
		t.Fatal(err)
	}
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "partial restore")
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-New.dll", "partial new file")
	raw, err := json.Marshal(control.SetupJobPayload{SetupID: "setup-old", StagingDir: staging})
	if err != nil {
		t.Fatal(err)
	}
	// A folder that cannot be emptied stands for a removal that is cut short.
	locked := mkdirAllT(t, filepath.Join(staging, "target", "locked"))
	if err := errors.Join(
		os.WriteFile(filepath.Join(locked, "file"), nil, 0o644), os.Chmod(locked, 0o500),
	); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(staging), "*", "target", "locked"))
		for _, dir := range left {
			_ = os.Chmod(dir, 0o755)
		}
	})
	jobID := seedStaleJob(t, db, "setup_restore", "applied", string(raw))
	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), original)
	if _, err := os.Stat(serverPath(dataDir, "BepInEx/plugins/Ns-New.dll")); !os.IsNotExist(err) {
		t.Errorf("new file after recovery: %v, want absent", err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Errorf("staging after recovery: %v, want absent", err)
	}
	if got := jobRow(t, db, jobID); got.Status != "failed" || got.ErrorCode == nil ||
		*got.ErrorCode != "interrupted" {
		t.Errorf("interrupted restore = %+v", got)
	}
}

// A payload must be present even if its archive was already cached when the setup was saved.
func TestSetupSavePinsAReproducibleCachedArchive(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	cacheDir := filepath.Join(rt.instances.Cfg.Data.Root, "cache", "thunderstore")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(cacheDir, "Ns-One-1.0.0.zip")
	if err := os.WriteFile(archive, modZip(t, map[string]string{"plugins/Ns-One.dll": "one"}), 0o644); err != nil {
		t.Fatal(err)
	}
	saved := setupTestSave(t, rt, db, admin, "cached")
	_, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID)
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs = %+v: %v", refs, err)
	}
	if refs[0].Kind != "zip" {
		t.Errorf("artifact kind = %q, want zip", refs[0].Kind)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready || strings.Contains(strings.Join(preview.Problems, " "), "unavailable") {
		t.Errorf("preview after cache deletion = %+v, want ready", preview)
	}
}

// TestSetupSaveReusesTheNewestSetupsPackages asserts a save keeps the newest setup's payload for
// a package whose files are unchanged, without the cached archive, and captures afresh once the
// files change or that payload no longer verifies.
func TestSetupSaveReusesTheNewestSetupsPackages(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	archive := filepath.Join(rt.instances.Cfg.Data.Root, "cache", "thunderstore", "Ns-One-1.0.0.zip")
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, modZip(t, map[string]string{"plugins/Ns-One.dll": "one"}), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := func(name string) store.SetupArtifactRef {
		t.Helper()
		saved := setupTestSave(t, rt, db, admin, name)
		_, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID)
		if err != nil || len(refs) != 1 {
			t.Fatalf("refs of %s = %+v: %v", name, refs, err)
		}
		return refs[0]
	}

	first := ref("first")
	if first.Kind != "zip" {
		t.Fatalf("first payload kind = %q, want zip", first.Kind)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	if second := ref("unchanged"); second != first {
		t.Errorf("payload of an unchanged package = %+v, want the newest setup's %+v", second, first)
	}

	blob := filepath.Join(setupblob.Dir(rt.instances.Cfg.Data.Root), first.SHA256)
	if err := os.Chmod(blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if third := ref("damaged"); third.SHA256 == first.SHA256 || third.Kind != "files" {
		t.Errorf("payload after the kept one was damaged = %+v, want a fresh files payload", third)
	}

	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "one edited")
	before := ref("before edit")
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "one edited again")
	if edited := ref("edited"); edited.SHA256 == before.SHA256 {
		t.Errorf("payload after the files changed = %+v, want a fresh capture", edited)
	}
}

func TestSetupRestoreRollsBackAfterFileWriteFailure(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-Saved", source.Thunderstore,
		"1.0.0", "saved bytes", false, true, true, "client_required")
	seed(t, db, `UPDATE instances SET server_name = 'Saved Server' WHERE id = 'inst-a'`)
	saved := setupTestSave(t, rt, db, admin, "before")
	seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-Saved.dll")); err != nil {
		t.Fatal(err)
	}
	setupTestMod(t, db, dataDir, "Ns-Current", source.Hexium,
		"2.0.0", "current bytes", false, true, false, "server_only")
	seed(t, db, `UPDATE instances SET server_name = 'Current Server' WHERE id = 'inst-a'`)
	before := serverTree(t, dataDir)
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready {
		t.Fatalf("preview = %+v, want ready", preview)
	}
	rt.instances.ctl.SetupJobs.Apply = func(inst *store.Instance, staging string,
		current, _ control.SetupFiles,
	) error {
		first := control.SetupFiles{
			control.SetupRoot{}: {"BepInEx/plugins/Ns-Saved.dll": true},
		}
		if err := control.ApplySetupPaths(inst, staging, current, first); err != nil {
			return err
		}
		return errors.New("injected file-write failure after first placement")
	}
	job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag)
	if job.Status != "failed" || job.Progress < 80 {
		t.Fatalf("restore = %+v, want failure after file placement", job)
	}
	if after := serverTree(t, dataDir); after != before {
		t.Errorf("server after failed restore:\n%s\nwant:\n%s", after, before)
	}
	rows := installedRows(t, db)
	if len(rows) != 1 || rows["Ns-Current"].Source != source.Hexium {
		t.Errorf("mods after failed restore = %+v, want original row", rows)
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if inst.State != "stopped" || inst.ServerName != "Current Server" {
		t.Errorf("settings after failed restore = %+v, want original stopped settings", inst)
	}
}

// makeSetupLegacy turns saved into a version from before setups held the whole config tree, with Mod.cfg as its config.
func makeSetupLegacy(t *testing.T, db *store.DB, saved *store.SavedSetup) {
	t.Helper()
	var snap map[string]any
	if err := json.Unmarshal([]byte(saved.SnapshotJSON), &snap); err != nil {
		t.Fatal(err)
	}
	delete(snap, "config_tree")
	snap["configs"] = []map[string]string{{"file": "Mod.cfg", "content": "saved config"}}
	legacy, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `DELETE FROM saved_setup_configs WHERE setup_id = ?`, saved.ID)
	seed(t, db, `UPDATE saved_setups SET snapshot_json = ? WHERE id = ?`, string(legacy), saved.ID)
}

// TestLegacySetupRestoreLeavesSubfolderConfigs asserts a setup saved before setups held the
// whole config tree restores only its top-level .cfg files and leaves every other config file
// as it is.
func TestLegacySetupRestoreLeavesSubfolderConfigs(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	writeServerFile(t, dataDir, "BepInEx/config/Mod.cfg", "saved config")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml", "saved yaml")
	saved := setupTestSave(t, rt, db, admin, "legacy")
	makeSetupLegacy(t, db, &saved)

	writeServerFile(t, dataDir, "BepInEx/config/Mod.cfg", "changed config")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml", "changed yaml")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/new.yaml", "new yaml")
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready {
		t.Fatalf("preview = %+v, want ready", preview)
	}
	for _, c := range preview.Current.Configs {
		if c.File != "Mod.cfg" {
			t.Errorf("legacy comparison lists current %s, want top-level .cfg files only", c.File)
		}
	}
	if job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/Mod.cfg"), "saved config")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EWD/a.yaml"), "changed yaml")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EWD/new.yaml"), "new yaml")
}

// TestSetupRestoresTheWholeConfigTree asserts a setup holds every config file the editor lists
// apart from the RCON file, stores their bytes as blobs rather than in its snapshot, restores
// them, removes config files created after it, and leaves an automatic setup that undoes the
// restore.
func TestSetupRestoresTheWholeConfigTree(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	writeServerFile(t, dataDir, "BepInEx/config/Mod.cfg", "saved config")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml", "saved yaml")
	writeServerFile(t, dataDir, "BepInEx/config/EpicLoot/patches/b.json", "{}")
	writeServerFile(t, dataDir, "BepInEx/config/"+command.ConfigFile, "secret")
	saved := setupTestSave(t, rt, db, admin, "tree")
	if strings.Contains(saved.SnapshotJSON, "saved yaml") {
		t.Error("snapshot holds config bytes, want them stored as blobs")
	}
	row, _, err := db.SetupByID(t.Context(), "inst-a", saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	files := make([]string, 0, len(row.Configs))
	for _, c := range row.Configs {
		files = append(files, c.File)
	}
	if want := []string{"EWD/a.yaml", "EpicLoot/patches/b.json", "Mod.cfg"}; !slices.Equal(files, want) {
		t.Errorf("saved config files = %v, want %v", files, want)
	}

	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml", "changed yaml")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml.pending", "pending edit")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/new.yaml", "new yaml")
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready {
		t.Fatalf("preview = %+v, want ready", preview)
	}
	if job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EWD/a.yaml"), "saved yaml")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EpicLoot/patches/b.json"), "{}")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/"+command.ConfigFile), "secret")
	for _, path := range []string{"BepInEx/config/EWD/new.yaml", "BepInEx/config/EWD/a.yaml.pending"} {
		if _, err := os.Stat(serverPath(dataDir, path)); !os.IsNotExist(err) {
			t.Errorf("%s after restore: %v, want absent", path, err)
		}
	}
	for file, want := range map[string][]string{
		"EWD/a.yaml":   {"setup", "found"},
		"EWD/new.yaml": {"found"},
	} {
		revs, err := db.ConfigRevisions(t.Context(), "inst-a", file)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i := range revs {
			got = append(got, string(revs[i].Source))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s history = %v, want %v", file, got, want)
		}
	}

	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !rows[0].Automatic || rows[0].Name != "Before rolling back" {
		t.Fatalf("setups after restore = %+v, want an automatic one first", rows)
	}
	undo := setupTestPreview(t, rt, admin, rows[0].ID)
	if job := setupTestRestore(t, rt, admin, rows[0].ID, undo.ETag); job.Status != "succeeded" {
		t.Fatalf("undo job = %+v, want succeeded", job)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EWD/a.yaml"), "changed yaml")
	setupTestFile(t, serverPath(dataDir, "BepInEx/config/EWD/new.yaml"), "new yaml")
}

// TestSetupSavesShareUnchangedConfigBlobs asserts a second setup stores only the config files
// that changed since the first.
func TestSetupSavesShareUnchangedConfigBlobs(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	writeServerFile(t, dataDir, "BepInEx/config/EWD/a.yaml", "a")
	writeServerFile(t, dataDir, "BepInEx/config/EWD/b.yaml", "b")
	blobs := func() int {
		entries, err := os.ReadDir(setupblob.Dir(rt.instances.Cfg.Data.Root))
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	setupTestSave(t, rt, db, admin, "first")
	first := blobs()
	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, setupsURL, http.NoBody))
	var list struct{ Items []setupDetailView }
	decodeInto(t, rec, &list)
	if len(list.Items) != 1 || deref(list.Items[0].CreatedBy) != admin.Username {
		t.Errorf("listed setups = %+v, want one created by %s", list.Items, admin.Username)
	}
	writeServerFile(t, dataDir, "BepInEx/config/EWD/b.yaml", "b changed")
	setupTestSave(t, rt, db, admin, "second")
	if got := blobs(); got != first+1 {
		t.Errorf("blobs after a second save = %d, want %d", got, first+1)
	}
	setupTestSave(t, rt, db, admin, "third")
	rec = as(rt, admin, httptest.NewRequest(http.MethodGet, setupsURL, http.NoBody))
	decodeInto(t, rec, &list)
	if len(list.Items) != 3 {
		t.Fatalf("listed setups = %d, want 3", len(list.Items))
	}
	third, second, firstSetup := list.Items[0], list.Items[1], list.Items[2]
	if third.ConfigsDigest != second.ConfigsDigest || second.ConfigsDigest == firstSetup.ConfigsDigest {
		t.Errorf("configs digests = %q, %q, %q, want the last two equal and the first different",
			firstSetup.ConfigsDigest, second.ConfigsDigest, third.ConfigsDigest)
	}
}

// TestLightSetupRestoresPackagesFromTheCache asserts a light setup keeps no payload for a
// package its cached registry archive reproduces, restores that package from the cache, and
// reports it once neither the cache nor the registry has it.
func TestLightSetupRestoresPackagesFromTheCache(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	cacheDir := filepath.Join(rt.instances.Cfg.Data.Root, "cache", "thunderstore")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(cacheDir, "Ns-One-1.0.0.zip")
	if err := os.WriteFile(archive, modZip(t, map[string]string{"plugins/Ns-One.dll": "one"}), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "light", "light": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
		t.Fatalf("save job = %+v, want succeeded", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil || len(rows) != 1 {
		t.Fatalf("setups = %+v, %v", rows, err)
	}
	saved := rows[0]
	if _, refs, err := db.SetupByID(t.Context(), "inst-a", saved.ID); err != nil || len(refs) != 0 {
		t.Fatalf("light setup payloads = %+v, %v, want none", refs, err)
	}

	seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	setupTestMod(t, db, dataDir, "Ns-Two", source.Hexium,
		"2.0.0", "two", false, true, false, "unknown")
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if !preview.Ready || !preview.Setup.Light {
		t.Fatalf("preview = %+v, want a ready light setup", preview)
	}
	if job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "one")

	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	preview = setupTestPreview(t, rt, admin, saved.ID)
	if preview.Ready ||
		!strings.Contains(strings.Join(preview.Problems, " "), "Ns-One 1.0.0 is not in the download cache") {
		t.Errorf("preview without the archive = %+v, want it reported", preview)
	}
}

// TestSetupSaveBacksUpTheWorldAndLinksIt asserts a save with back_up_world takes a verified world
// backup and links it, that the backup list marks it for everyone but names the setup only to those who
// may manage setups, and that naming an existing backup as well is refused.
func TestSetupSaveBacksUpTheWorldAndLinksIt(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := setupTestWorld(t)
	seedWorldOnDisk(t, db)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "both", "back_up_world": true, "world_backup_id": "bk"})))
	if rec.Code != http.StatusUnprocessableEntity || errCode(t, rec) != "validation_failed" {
		t.Fatalf("save naming two backups = %d %s, want 422", rec.Code, rec.Body.String())
	}
	rec = as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "with world", "back_up_world": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
		t.Fatalf("save job = %+v, want succeeded", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil || len(rows) != 1 || rows[0].BackupID == "" {
		t.Fatalf("setups = %+v, %v, want one linked to a backup", rows, err)
	}
	b, err := db.BackupByID(t.Context(), "inst-a", rows[0].BackupID)
	if err != nil || b == nil || !b.Consistent || b.Trigger != store.TriggerManual || b.WorldBytes == nil {
		t.Fatalf("linked backup = %+v, %v, want a consistent manual backup the world check measured", b, err)
	}

	for _, tc := range []struct {
		user  *store.User
		names []setupLinkView
	}{
		{admin, []setupLinkView{{ID: rows[0].ID, Name: "with world"}}},
		{member, nil},
	} {
		rec := as(rt, tc.user, httptest.NewRequest(http.MethodGet, backupsPath, http.NoBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("list as %s = %d %s", tc.user.Username, rec.Code, rec.Body.String())
		}
		var list backupList
		decodeInto(t, rec, &list)
		if len(list.Items) != 1 || !list.Items[0].KeptForSetup ||
			!slices.Equal(list.Items[0].LinkedSetups, tc.names) {
			t.Errorf("backups as %s = %+v, want kept for setup with names %v",
				tc.user.Username, list.Items, tc.names)
		}
	}
}

// TestSetupSaveFailsOnAWorldBackupThatDoesNotVerify asserts a save whose world backup fails its
// check, here a world with no .fwl, fails as a manual backup does, publishes no setup and leaves
// no archive behind.
func TestSetupSaveFailsOnAWorldBackupThatDoesNotVerify(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	world := filepath.Join(instance.WorldsDir(dataDir), "worlds_local", "World.db")
	if err := os.MkdirAll(filepath.Dir(world), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(world, []byte("not a world"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "bad world", "back_up_world": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	job := waitJob(t, rt, admin, accepted.JobID)
	if job.Status != "failed" || job.ErrorCode == nil || *job.ErrorCode != "backup_unverifiable" {
		t.Fatalf("save job = %+v, want failed as backup_unverifiable", job)
	}
	if rows, err := db.ListSetups(t.Context(), "inst-a"); err != nil || len(rows) != 0 {
		t.Errorf("setups = %+v, %v, want none", rows, err)
	}
	archives, err := filepath.Glob(filepath.Join(instance.BackupsDir(rt.instances.Cfg.Data.Root), "inst-a", "*"))
	if err != nil || len(archives) != 0 {
		t.Errorf("archives left = %v, %v, want none", archives, err)
	}
}

// TestSetupSaveWithoutASavedWorldLinksNoBackup asserts a server whose world was never saved, but
// which holds a player list, saves its setup unlinked.
func TestSetupSaveWithoutASavedWorldLinksNoBackup(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	list := filepath.Join(instance.WorldsDir(dataDir), "adminlist.txt")
	if err := os.MkdirAll(filepath.Dir(list), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(list, []byte("player-id\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "no world", "back_up_world": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	job := waitJob(t, rt, admin, accepted.JobID)
	if job.Status != "succeeded" || job.Message == nil ||
		*job.Message != "setup saved without a world backup: the world was never saved" {
		t.Fatalf("save job = %+v, want succeeded and to say no backup was taken", job)
	}
	rows, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil || len(rows) != 1 || rows[0].BackupID != "" {
		t.Errorf("setups = %+v, %v, want one with no backup", rows, err)
	}
}

// TestSetupSaveBacksUpAWorldFolder asserts a save finds a world the game keeps as a folder, links
// its backup, and fails rather than skipping one whose main files are gone.
func TestSetupSaveBacksUpAWorldFolder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		files     map[string][]byte
		status    string
		errorCode string
		linked    bool
	}{
		{"a whole world", oneZeroUpload("World"), "succeeded", "", true},
		{"a world without its main files", map[string][]byte{
			"World/00_00__0_0.chunk": []byte("chunk"),
		}, "failed", "backup_unverifiable", false},
		{"an empty folder", nil, "succeeded", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _, dataDir := setupTestWorld(t)
			worlds := filepath.Join(instance.WorldsDir(dataDir), "worlds_local")
			if err := os.MkdirAll(filepath.Join(worlds, "World"), 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range tt.files {
				if err := os.WriteFile(filepath.Join(worlds, filepath.FromSlash(name)), body, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
				jsonBody(t, map[string]any{"name": "folder", "back_up_world": true})))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body.String())
			}
			var accepted jobView
			decodeInto(t, rec, &accepted)
			job := waitJob(t, rt, admin, accepted.JobID)
			code := ""
			if job.ErrorCode != nil {
				code = *job.ErrorCode
			}
			if job.Status != tt.status || code != tt.errorCode {
				t.Fatalf("save job = %+v, want %s %q", job, tt.status, tt.errorCode)
			}
			rows, err := db.ListSetups(t.Context(), "inst-a")
			if err != nil || len(rows) > 1 || (len(rows) == 1 && rows[0].BackupID != "") != tt.linked {
				t.Errorf("setups = %+v, %v, want linked to a backup: %v", rows, err, tt.linked)
			}
		})
	}
}

// TestSetupRestoreLinksTheWorldItBacksUp asserts a restore that changes mods links the
// automatic setup it saves to the world backup it takes first, so undoing it brings both back.
func TestSetupRestoreLinksTheWorldItBacksUp(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := setupTestWorld(t)
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore,
		"1.0.0", "one", false, true, false, "unknown")
	giveWorld(t, dataDir)
	saved := setupTestSave(t, rt, db, admin, "one")

	seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	setupTestMod(t, db, dataDir, "Ns-Two", source.Thunderstore,
		"2.0.0", "two", false, true, false, "unknown")
	preview := setupTestPreview(t, rt, admin, saved.ID)
	if job := setupTestRestore(t, rt, admin, saved.ID, preview.ETag); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v, want succeeded", job)
	}

	backups := preUpdateBackupIDs(t, db)
	setups := automaticSetups(t, db)
	if len(backups) != 1 || len(setups) != 1 {
		t.Fatalf("pre_update backups = %v, automatic setups = %+v, want one of each", backups, setups)
	}
	if setups[0].Name != "Before rolling back" || setups[0].BackupID != backups[0] {
		t.Errorf("automatic setup = %q linked to %q, want \"Before rolling back\" linked to %q",
			setups[0].Name, setups[0].BackupID, backups[0])
	}
}

// TestKeepingASetup asserts a setup is kept and released by PATCH, listed as kept, refused deletion until it is
// released, can be saved as kept, and that each change is in the audit log.
func TestKeepingASetup(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := setupTestWorld(t)
	saved := setupTestSave(t, rt, db, admin, "Working setup")
	send := func(method, id, body string) int {
		t.Helper()
		return as(rt, admin, httptest.NewRequest(method, setupsURL+"/"+id, strings.NewReader(body))).Code
	}
	kept := func(id string) bool {
		t.Helper()
		var view setupDetailView
		decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodGet, setupsURL+"/"+id, http.NoBody)), &view)
		return view.Kept
	}
	for _, tt := range []struct {
		id, body string
		want     int
	}{
		{saved.ID, `{}`, 422},
		{saved.ID, `{"kept":"yes"}`, 400},
		{"missing", `{"kept":true}`, 404},
		{saved.ID, `{"kept":true}`, 204},
	} {
		if got := send(http.MethodPatch, tt.id, tt.body); got != tt.want {
			t.Fatalf("PATCH %s %s = %d, want %d", tt.id, tt.body, got, tt.want)
		}
	}
	if !kept(saved.ID) {
		t.Error("the setup does not read as kept")
	}
	if got := send(http.MethodDelete, saved.ID, ""); got != http.StatusConflict {
		t.Fatalf("DELETE of a kept setup = %d, want 409", got)
	}
	if got := send(http.MethodPatch, saved.ID, `{"kept":false}`); got != http.StatusNoContent {
		t.Fatalf("PATCH to stop keeping = %d, want 204", got)
	}
	if got := send(http.MethodDelete, saved.ID, ""); got != http.StatusAccepted {
		t.Errorf("DELETE once released = %d, want 202", got)
	}
	if rows := auditRecordsFor(t, db, "instances.setups.keep"); len(rows) != 2 {
		t.Errorf("audit rows = %d, want one for each change", len(rows))
	}
}

// TestSetupsSayWhatBecameOfTheirGame asserts the list, a setup and its preview say whether the panel holds the
// game a setup was saved on, and the list also which game the server runs now.
func TestSetupsSayWhatBecameOfTheirGame(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := setupTestWorld(t)
	cached := func(build string) {
		t.Helper()
		dir := filepath.Join(instance.CacheDir(rt.instances.Cfg.Data.Root), build)
		for rel, body := range map[string]string{
			"steamapps/appmanifest_" + instance.AppID + ".acf": fmt.Sprintf(
				`"AppState" { "appid" %q "buildid" %q }`, instance.AppID, build),
			"valheim_server.x86_64": "game",
		} {
			path := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed(t, db, `UPDATE instances SET game_build_id = '100', game_builds_kept = 1`)
	saved := setupTestSave(t, rt, db, admin, "On the old game")
	seed(t, db, `UPDATE instances SET game_build_id = '200'`)
	seed(t, db, `INSERT INTO instance_builds (instance_id, build_id, left_at) VALUES ('inst-a', '100', ?)`, store.Now())
	cached("200")
	check := func(want string) {
		t.Helper()
		var list setupListView
		rec := as(rt, admin, httptest.NewRequest(http.MethodGet, setupsURL, http.NoBody))
		if !strings.Contains(rec.Body.String(), `"current_game":{"build":"200"`) {
			t.Errorf("list = %s, want current_game", rec.Body)
		}
		decodeInto(t, rec, &list)
		if len(list.Items) != 1 {
			t.Fatalf("setups = %d, want 1", len(list.Items))
		}
		var one setupDetailView
		decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodGet, setupsURL+"/"+saved.ID, http.NoBody)), &one)
		preview := setupTestPreview(t, rt, admin, saved.ID)
		for route, got := range map[string]*string{
			"list": list.Items[0].GameFiles, "setup": one.GameFiles, "preview": preview.Setup.GameFiles,
		} {
			if deref(got) != want {
				t.Errorf("game files in the %s = %q, want %q", route, deref(got), want)
			}
		}
		if now := list.CurrentGame; now.Build != "200" || deref(now.GameFiles) != "held" {
			t.Errorf("current game = build %s, %q; want build 200, held", now.Build, deref(now.GameFiles))
		}
	}
	check("missing")
	cached("100")
	check("held")
	seed(t, db, `UPDATE instances SET game_builds_kept = 0`)
	check("unheld")
}

// TestSavingAKeptSetup asserts a setup saved with kept set is kept from the start.
func TestSavingAKeptSetup(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := setupTestWorld(t)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, setupsURL,
		jsonBody(t, map[string]any{"name": "Before the big change", "kept": true})))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("save = %d %s, want 202", rec.Code, rec.Body)
	}
	var accepted jobView
	decodeInto(t, rec, &accepted)
	waitJob(t, rt, admin, accepted.JobID)
	setups, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil || len(setups) != 1 || !setups[0].Kept {
		t.Errorf("setups = %+v, %v; want one, kept", setups, err)
	}
}
