package api

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// The builds these tests install: olderGame reads worlds up to 37 and newerGame up to 42. The 1.0
// worlds writeWorldDir and oneZeroUpload make are of version 41.
const (
	olderGame = "100"
	newerGame = "200"
)

// installGame puts build id under dir with the code of its fixture.
func installGame(t *testing.T, dir, id string) {
	t.Helper()
	fixture := map[string]string{olderGame: "pre-one-zero.dll", newerGame: "one-zero.dll"}[id]
	code, err := os.ReadFile(filepath.Join("..", "gameversion", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"valheim_server_Data/Managed/assembly_valheim.dll": code,
		"valheim_server.x86_64":                            []byte("game " + id),
		"steamapps/appmanifest_896660.acf": []byte(
			"\"AppState\"\n{\n\t\"appid\" \"896660\"\n\t\"buildid\" \"" + id + "\"\n}\n"),
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// filesUnder maps every file under dir to its bytes.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(path)
		files[strings.TrimPrefix(path, dir)] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// unreadableWorld is a server in state whose game reads worlds up to 37 and whose world is of version
// 41. It returns the server's files as they are.
func unreadableWorld(t *testing.T, state string) (w backupWorld, dataDir string, before map[string]string) {
	t.Helper()
	rt, db, fake, admin, member := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, state)
	savesOnStop(fake)
	dataDir = instance.DataDir(rt.instances.Cfg.Data.Root, seededInstanceID)
	installGame(t, instance.ServerDir(dataDir), olderGame)
	writeWorldDir(t, filepath.Join(worldsDirOf(t, db), "worlds_local", seededWorldName), 7, "played on 1.0")
	return backupWorld{rt, db, fake, containerID, admin, member}, dataDir, filesUnder(t, dataDir)
}

// wantTooNew asserts rec refuses a world of version 41 to a game that reads up to 37, naming both. The
// game that saved the world is null in it unless savedBy names one.
func wantTooNew(t *testing.T, what string, rec *httptest.ResponseRecorder, savedBy ...string) {
	t.Helper()
	if rec.Code != http.StatusConflict {
		t.Fatalf("%s = %d, want 409 (%s)", what, rec.Code, rec.Body)
	}
	var body struct {
		Error struct {
			Code, Message string
			Details       map[string]any
		}
	}
	decodeInto(t, rec, &body)
	d := body.Error.Details
	if body.Error.Code != "world_too_new" || d["world_version"] != 41.0 || d["reads_up_to"] != 37.0 ||
		d["game_version"] != "0.221.12" || !strings.Contains(body.Error.Message, "Valheim 0.221.12 reads up to 37") {
		t.Errorf("%s = %+v, want world_too_new naming version 41 and game 0.221.12", what, body.Error)
	}
	var want any
	if len(savedBy) > 0 {
		want = savedBy[0]
	}
	if got, given := d["world_game_version"]; !given || got != want {
		t.Errorf("%s: world_game_version = %v (given %v), want %v", what, got, given, want)
	}
}

// wantUntouched asserts a refusal left the server in state with its files as they were and queued none
// of the job kinds.
func wantUntouched(
	t *testing.T, what string, w *backupWorld, state, dataDir string, before map[string]string, kinds ...string,
) {
	t.Helper()
	if got := stateOf(t, w.db); got != state {
		t.Errorf("%s: state = %q, want %q", what, got, state)
	}
	if c := w.fake.Get(w.containerID); c == nil || c.Running != (state == "running") {
		t.Errorf("%s: container = %+v, want running %v", what, c, state == "running")
	}
	if !equalFiles(filesUnder(t, dataDir), before) {
		t.Errorf("%s: the server's files changed", what)
	}
	for _, kind := range kinds {
		if got := jobsOfKind(t, w.db, kind); len(got) != 0 {
			t.Errorf("%s: %s jobs = %v, want none", what, kind, got)
		}
	}
}

// postTo sends body to a path under the seeded server as the administrator.
func postTo(t *testing.T, w *backupWorld, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a"+path, jsonBody(t, body)))
}

// TestAStartOnAWorldTheGameCannotReadIsRefused asserts neither the endpoint nor a start queued without
// it, such as the one a server is owed, runs an older game on a newer world.
func TestAStartOnAWorldTheGameCannotReadIsRefused(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = ? WHERE id = 'inst-a'`, newerGame)
	if err := w.db.SaveGameBuild(t.Context(), &store.GameBuild{
		BuildID: newerGame, GameVersion: "1.0.32", WorldVersion: 42, NetworkVersion: 42, Downloaded: true,
	}); err != nil {
		t.Fatal(err)
	}
	wantTooNew(t, "start", postTo(t, &w, "/start", nil), "1.0.32")
	wantUntouched(t, "start", &w, "stopped", dataDir, before, "start")

	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.rt.instances.ctl.Starter.Submit(t.Context(), &control.StartSubmission{
		Instance: inst, ContainerID: w.containerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, w.rt, w.admin, job.ID)
	if final.Status != "failed" || deref(final.ErrorCode) != "world_too_new" {
		t.Errorf("start job = %s %q, want failed world_too_new", final.Status, deref(final.ErrorCode))
	}
	wantUntouched(t, "start job", &w, "stopped", dataDir, before)
}

// TestARestartOnAWorldTheGameCannotReadIsRefused asserts the server keeps running: by hand, after
// waiting for players, and on a schedule, which records why it was skipped.
func TestARestartOnAWorldTheGameCannotReadIsRefused(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "running")
	wantTooNew(t, "restart", postTo(t, &w, "/restart", nil))
	wantTooNew(t, "restart after players leave", postTo(t, &w, "/restart", map[string]any{"wait_minutes": 5}))
	wantUntouched(t, "restart", &w, "running", dataDir, before, "restart", "chain")

	id := seededInstanceID
	scheduleID := seedScheduleRow(t, w.db, "restart", &id, time.Now().UTC().Add(-time.Minute))
	(&scheduler.Scheduler{DB: w.db, Enqueue: schedulesOf(w.rt).Enqueue}).Tick(t.Context(), time.Now().UTC())
	rows := jobRowsForSchedule(t, w.db, scheduleID)
	if len(rows) != 1 || rows[0].Status != "cancelled" || deref(rows[0].ErrorCode) != "world_too_new" ||
		!strings.Contains(deref(rows[0].Error), "world version 41") {
		t.Errorf("scheduled restart = %+v, want one world_too_new skip that names the world's version", rows)
	}
	wantUntouched(t, "scheduled restart", &w, "running", dataDir, before)
}

// TestABackupTheServerWouldNotComeBackFromIsRefused asserts nothing stops a running server whose game
// cannot read its world only to start it again: not a backup by hand, after waiting for players or on a
// schedule, nor a clone. A backup that does not stop it still runs.
func TestABackupTheServerWouldNotComeBackFromIsRefused(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "running")
	wantTooNew(t, "backup", postTo(t, &w, "/backups", nil))
	wantTooNew(t, "backup after players leave", postTo(t, &w, "/backups", map[string]any{"wait_minutes": 5}))
	wantTooNew(t, "clone", postTo(t, &w, "/clone", map[string]any{"name": "copy", "stop": true, "start": true}))

	id := seededInstanceID
	scheduleID := seedScheduleRow(t, w.db, "backup", &id, time.Now().UTC().Add(-time.Minute))
	(&scheduler.Scheduler{DB: w.db, Enqueue: schedulesOf(w.rt).Enqueue}).Tick(t.Context(), time.Now().UTC())
	rows := jobRowsForSchedule(t, w.db, scheduleID)
	if len(rows) != 1 || rows[0].Status != "cancelled" || deref(rows[0].ErrorCode) != "world_too_new" {
		t.Errorf("scheduled backup = %+v, want one world_too_new skip", rows)
	}
	wantUntouched(t, "backup", &w, "running", dataDir, before, "stop", "chain", "stop_and_clone", "start")

	var stub jobView
	decodeInto(t, postTo(t, &w, "/backups?mode=hot", nil), &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "succeeded" {
		t.Errorf("backup without stopping = %+v, want succeeded", final)
	}
	wantUntouched(t, "backup without stopping", &w, "running", dataDir, before, "start")
}

// TestARefusalSaysNullForAnUnknownGameVersion asserts a build that states no game version is null in the
// refusal's details.
func TestARefusalSaysNullForAnUnknownGameVersion(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	writeJobSubmitError(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody),
		&control.WorldTooNewError{World: 41, Reads: 37})
	if !strings.Contains(rec.Body.String(), `"game_version":null`) {
		t.Errorf("refusal = %s, want a null game_version", rec.Body)
	}
}

// TestARestoreOfAWorldTheGameCannotReadIsRefused asserts a backup of a newer world is marked in the
// list and changes nothing, on a stopped and on a running server, whether its version is recorded or
// read from the archive.
func TestARestoreOfAWorldTheGameCannotReadIsRefused(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stopped", "running"} {
		w, dataDir, _ := unreadableWorld(t, "stopped")
		backupID := takeBackup(t, w.rt, w.admin)
		if err := os.RemoveAll(filepath.Join(worldsDirOf(t, w.db), "worlds_local", seededWorldName)); err != nil {
			t.Fatal(err)
		}
		seedWorldOnDisk(t, w.db)
		if state == "running" {
			if err := w.fake.Start(t.Context(), w.containerID); err != nil {
				t.Fatal(err)
			}
			seed(t, w.db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
		}
		before := filesUnder(t, dataDir)
		if got := listBackupsAs(t, w.rt, w.admin, "").Items[0]["fits_game"]; got != false {
			t.Errorf("fits_game = %v, want false", got)
		}
		path := "/backups/" + backupID + "/restore"
		body := map[string]any{"stop": state == "running", "start": state == "running"}
		wantTooNew(t, state+" restore", postTo(t, &w, path, body))
		seed(t, w.db, `UPDATE backups SET world_version = NULL`)
		if got := listBackupsAs(t, w.rt, w.admin, "").Items[0]["fits_game"]; got != nil {
			t.Errorf("fits_game of an unread backup = %v, want null", got)
		}
		wantTooNew(t, state+" restore of an unread backup", postTo(t, &w, path, body))
		wantUntouched(t, state+" restore", &w, state, dataDir, before, "restore", "stop_and_restore")

		if state == "running" {
			continue
		}
		inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		b, err := w.db.BackupByID(t.Context(), seededInstanceID, backupID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := w.rt.instances.ctl.Restorer.Submit(t.Context(), inst, b, w.admin.ID, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		final := waitJob(t, w.rt, w.admin, job.ID)
		if final.Status != "failed" || deref(final.ErrorCode) != "world_too_new" {
			t.Errorf("restore job = %s %q, want failed world_too_new", final.Status, deref(final.ErrorCode))
		}
		wantUntouched(t, "restore job", &w, "stopped", dataDir, before)
		if got := len(listBackupsAs(t, w.rt, w.admin, "").Items); got != 1 {
			t.Errorf("backups = %d, want no safety copy of a world that was not replaced", got)
		}
	}
}

// TestAnImportOfAWorldTheGameCannotReadIsRefused asserts an uploaded world and one in the save folder
// leave the world, the backups and a running server as they were.
func TestAnImportOfAWorldTheGameCannotReadIsRefused(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	dataDir := instance.DataDir(w.rt.instances.Cfg.Data.Root, seededInstanceID)
	installGame(t, instance.ServerDir(dataDir), olderGame)
	writeWorldDir(t, filepath.Join(worldsDirOf(t, w.db), "worlds_local", "Newer"), 3, "another world")
	before := filesUnder(t, dataDir)
	for what, req := range map[string]*http.Request{
		"upload":          uploadRequest(t, importPath, oneZeroUpload("Worild1")),
		"the save folder": httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/worlds/Newer/restore", http.NoBody),
	} {
		rec := as(w.rt, w.admin, req)
		var stub jobView
		decodeInto(t, rec, &stub)
		if stub.JobID == "" {
			t.Fatalf("%s = %d %s", what, rec.Code, rec.Body)
		}
		final := waitJob(t, w.rt, w.admin, stub.JobID)
		if final.Status != "failed" || deref(final.ErrorCode) != "world_too_new" {
			t.Errorf("%s = %s %q, want failed world_too_new", what, final.Status, deref(final.ErrorCode))
		}
		wantUntouched(t, what, &w, "stopped", dataDir, before)
	}
	if got := len(listBackupsAs(t, w.rt, w.admin, "").Items); got != 0 {
		t.Errorf("backups = %d, want none for a world that was not replaced", got)
	}

	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	rec := postTo(t, &w, "/worlds/Newer/restore", map[string]any{"stop": true, "start": true})
	wantTooNew(t, "the save folder of a running server", rec)
	wantUntouched(t, "the save folder", &w, "running", dataDir, before, "stop_and_restore")
}

// TestAnUpdateToAGameThatCannotReadTheWorldIsRefused asserts the update status says which of the two
// builds reads the world, and that an update to a downloaded one that does not stops nothing.
func TestAnUpdateToAGameThatCannotReadTheWorldIsRefused(t *testing.T) {
	t.Parallel()
	w, dataDir, _ := unreadableWorld(t, "running")
	installGame(t, instance.ServerDir(dataDir), newerGame)
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = 'inst-a'`, newerGame)
	if err := w.db.KVSet(t.Context(), instance.PublicBuildKey,
		instance.PublicBuild{BuildID: olderGame, ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	before := filesUnder(t, dataDir)
	if v := readUpdateStatus(t, w.rt, w.admin); v.WorldFitsInstalled == nil || !*v.WorldFitsInstalled ||
		v.WorldFitsBranch != nil {
		t.Errorf("fits = %v and %v, want true and unknown before a download", v.WorldFitsInstalled, v.WorldFitsBranch)
	}
	installGame(t, filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), olderGame), olderGame)
	if v := readUpdateStatus(t, w.rt, w.admin); v.WorldFitsBranch == nil || *v.WorldFitsBranch {
		t.Errorf("world_fits_branch = %v, want false", v.WorldFitsBranch)
	}
	rec := postTo(t, &w, "/update", map[string]any{"confirm_modded": true, "stop": true, "start": true})
	wantTooNew(t, "update", rec)
	wantUntouched(t, "update", &w, "running", dataDir, before, "game_update", "stop_and_update")

	installGame(t, instance.ServerDir(dataDir), olderGame)
	if v := readUpdateStatus(t, w.rt, w.admin); v.WorldFitsInstalled == nil || *v.WorldFitsInstalled {
		t.Errorf("world_fits_installed = %v, want false", v.WorldFitsInstalled)
	}
}

// TestAnUpdateIsJudgedByTheBuildItInstalls asserts a branch head that reads no such world refuses nothing
// when the update may not install it: a server still to be rebuilt from an export gets the build it had,
// and a head seen long ago may have moved. One the server already runs is judged by the server's copy.
func TestAnUpdateIsJudgedByTheBuildItInstalls(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		pending, cached bool
		seen            time.Duration
		fits            any
	}{
		"a rebuild":               {pending: true, cached: true},
		"an old check":            {cached: true, seen: 4 * time.Hour},
		"a recent check":          {cached: true, fits: false},
		"the build it runs again": {fits: false},
	} {
		w, dataDir, _ := unreadableWorld(t, "stopped")
		cache := instance.CacheDir(w.rt.instances.Cfg.Data.Root)
		if tt.cached {
			installGame(t, filepath.Join(cache, olderGame), olderGame)
		}
		seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = 'inst-a'`, olderGame)
		if err := w.db.KVSet(t.Context(), instance.PublicBuildKey, instance.PublicBuild{
			BuildID: olderGame, ObservedAt: time.Now().UTC().Add(-tt.seen),
		}); err != nil {
			t.Fatal(err)
		}
		if tt.pending {
			if err := instance.MarkRestorePending(dataDir); err != nil {
				t.Fatal(err)
			}
		}
		var fits any
		if v := readUpdateStatus(t, w.rt, w.admin); v.WorldFitsBranch != nil {
			fits = *v.WorldFitsBranch
		}
		if fits != tt.fits {
			t.Errorf("%s: world_fits_branch = %v, want %v", name, fits, tt.fits)
		}
		inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.rt.instances.checkBranchBuild(t.Context(), inst); (err != nil) != (tt.fits == false) {
			t.Errorf("%s: checkBranchBuild = %v, want it refused: %v", name, err, tt.fits == false)
		}
	}
}

// TestARollbackToAWorldTheGameCannotReadIsRefused asserts a rollback that would restore such a world,
// or only start the server on one, leaves the setup and a running server alone.
func TestARollbackToAWorldTheGameCannotReadIsRefused(t *testing.T) {
	t.Parallel()
	w, dataDir, _ := unreadableWorld(t, "stopped")
	saved := setupTestSave(t, w.rt, w.db, w.admin, "saved")
	backupID := takeBackup(t, w.rt, w.admin)
	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	before := filesUnder(t, dataDir)
	worlds := setupTestPreview(t, w.rt, w.admin, saved.ID).Setup.WorldBackups
	if len(worlds) != 1 || worlds[0].FitsGame == nil || *worlds[0].FitsGame {
		t.Errorf("world backups = %+v, want one the game cannot read", worlds)
	}
	for what, body := range map[string]map[string]any{
		"a rollback with the world": {"world_backup_id": backupID},
		"a rollback that starts":    {"start": true},
	} {
		wantTooNew(t, what, rollback(t, w.rt, w.admin, saved.ID, "", body))
	}
	wantUntouched(t, "rollback", &w, "running", dataDir, before, "setup_rollback")

	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.rt.instances.ctl.SetupRollback.Submit(t.Context(), &control.RollbackSubmission{
		Instance: inst, Runs: true, RequestedBy: w.admin.ID,
		Payload: control.RollbackPayload{SetupID: saved.ID, RollbackChoice: control.RollbackChoice{
			World: true, WorldBackupID: backupID,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, w.rt, w.admin, job.ID)
	if final.Status != "failed" || deref(final.ErrorCode) != "world_too_new" {
		t.Errorf("rollback job = %s %q, want failed world_too_new", final.Status, deref(final.ErrorCode))
	}
	wantUntouched(t, "rollback job", &w, "running", dataDir, before, "stop", "restore", "setup_restore")
}

// startAnyway posts a start of the seeded server as u, with the confirmation of a world its game cannot
// read and with a backup first when backUp.
func startAnyway(t *testing.T, w *backupWorld, u *store.User, backUp bool) *httptest.ResponseRecorder {
	t.Helper()
	return as(w.rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start",
		jsonBody(t, map[string]any{"allow_new_world": true, "back_up_first": backUp})))
}

// stopSeeded marks the seeded server stopped, as a stop job would leave it.
func stopSeeded(t *testing.T, w *backupWorld) {
	t.Helper()
	if err := w.fake.Stop(t.Context(), w.containerID, "SIGINT", time.Second); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
}

// TestAnAdministratorStartsAWorldTheGameCannotReadOnce asserts a confirmed start runs, is on record, and
// confirms nothing for the restart or the start after it.
func TestAnAdministratorStartsAWorldTheGameCannotReadOnce(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "stopped")
	var stub jobView
	decodeInto(t, startAnyway(t, &w, w.admin, false), &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); stub.Kind != "start" || final.Status != "succeeded" {
		t.Fatalf("start anyway = %+v, want a start that succeeds", final)
	}
	wantUntouched(t, "start anyway", &w, "running", dataDir, before, "backup")
	var detail string
	if err := w.db.Reader.QueryRowContext(t.Context(),
		`SELECT detail FROM audit_log WHERE action = 'instances.start'`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if detail != `{"allow_new_world":true}` {
		t.Errorf("audit detail = %s, want the confirmation", detail)
	}

	wantTooNew(t, "the restart after", postTo(t, &w, "/restart", nil))
	stopSeeded(t, &w)
	wantTooNew(t, "the next start", postTo(t, &w, "/start", nil))
	wantUntouched(t, "the next start", &w, "stopped", dataDir, before, "restart")
}

// TestStartAnywayBacksUpFirst asserts the backup taken before a confirmed start holds the original world,
// is kept, and is what the server is started after.
func TestStartAnywayBacksUpFirst(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "stopped")
	var stub jobView
	decodeInto(t, startAnyway(t, &w, w.admin, true), &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); stub.Kind != "chain" || final.Status != "succeeded" {
		t.Fatalf("start anyway = %+v, want a chain that succeeds", final)
	}
	items := listBackupsAs(t, w.rt, w.admin, "").Items
	if len(items) != 1 || items[0]["kept"] != true || items[0]["world_version"] != 41.0 ||
		items[0]["trigger"] != "manual" {
		t.Errorf("backups = %+v, want one kept manual backup of the version 41 world", items)
	}
	wantUntouched(t, "start anyway", &w, "running", dataDir, before)
}

// TestAFailedBackupLeavesTheServerStopped asserts a confirmed start does not run when the backup asked for
// before it fails.
func TestAFailedBackupLeavesTheServerStopped(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "stopped")
	backups := filepath.Join(w.rt.instances.Cfg.Data.Root, "backups")
	if err := os.RemoveAll(backups); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backups, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var stub jobView
	decodeInto(t, startAnyway(t, &w, w.admin, true), &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "failed" {
		t.Errorf("start anyway = %+v, want failed with its backup", final)
	}
	if got := len(jobsOfKind(t, w.db, "backup")); got != 1 {
		t.Errorf("backup jobs = %d, want the one that failed", got)
	}
	wantUntouched(t, "start anyway", &w, "stopped", dataDir, before, "start")
}

// TestOnlyAnAdministratorStartsAnyway asserts a member who may start the server cannot confirm a world its
// game cannot read, and that asking for the backup alone is refused.
func TestOnlyAnAdministratorStartsAnyway(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "stopped")
	grantOperatorWith(t, w.db)
	wantTooNew(t, "an operator's start", as(w.rt, w.member,
		httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody)))
	for _, backUp := range []bool{false, true} {
		if rec := startAnyway(t, &w, w.member, backUp); rec.Code != http.StatusForbidden {
			t.Errorf("an operator's start anyway = %d %s, want 403", rec.Code, rec.Body)
		}
	}
	rec := postTo(t, &w, "/start", map[string]any{"back_up_first": true})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a backup without the confirmation = %d %s, want 422", rec.Code, rec.Body)
	}
	wantUntouched(t, "a refused start", &w, "stopped", dataDir, before, "start", "backup", "chain")
}

// TestARefusedStartNamesAReadableBackup asserts the refusal names the newest backup the game reads to
// someone who may restore it, and null to anyone else or when there is none.
func TestARefusedStartNamesAReadableBackup(t *testing.T) {
	t.Parallel()
	w, _, _ := unreadableWorld(t, "stopped")
	grantOperatorWith(t, w.db)
	named := func(u *store.User) any {
		t.Helper()
		rec := as(w.rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
		wantTooNew(t, "start", rec)
		var body struct {
			Error struct{ Details map[string]any }
		}
		decodeInto(t, rec, &body)
		b, given := body.Error.Details["backup"]
		if !given {
			t.Error("the refusal says nothing about a backup, want null at least")
		}
		if b, ok := b.(map[string]any); ok {
			return b["id"]
		}
		return b
	}
	if got := named(w.admin); got != nil {
		t.Errorf("backup = %v with none taken, want null", got)
	}
	for id, version := range map[string]int{"readable": 37, "too-new": 41} {
		if err := w.db.CreateBackup(t.Context(), &store.Backup{
			ID: id, InstanceID: seededInstanceID, Path: id, SHA256: id, WorldName: seededWorldName,
			Trigger: store.TriggerManual, Consistent: true, WorldVersion: &version,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got := named(w.admin); got != "readable" {
		t.Errorf("backup = %v, want the readable one", got)
	}
	if got := named(w.member); got != nil {
		t.Errorf("backup = %v for someone who may not restore, want null", got)
	}
}

// TestAConfirmedUpdateDoesNotConfirmTheStartAfterIt asserts the start behind an action that stops a
// running server is checked although the action itself was confirmed, and leaves the server stopped.
func TestAConfirmedUpdateDoesNotConfirmTheStartAfterIt(t *testing.T) {
	t.Parallel()
	w, dataDir, before := unreadableWorld(t, "running")
	h := w.rt.instances
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := h.submitAroundStop(t.Context(), inst, &aroundStopJob{
		Kind: jobs.KindStopAndUpdate, Start: true, RequestedBy: w.admin.ID, Payload: stopAndUpdatePayload{Start: true},
		Work: control.ChainStep{
			Type: control.StepJob, Label: "stand in for the update", AllowNewWorld: true,
			Job: func(ctx context.Context, stopped *store.Instance) (*store.Job, error) {
				return h.submitBackup(ctx, stopped, "", control.BackupQuiesced, w.admin.ID, "")
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	final := waitJob(t, w.rt, w.admin, job.ID)
	if final.Status != "failed" || deref(final.ErrorCode) != "world_too_new" {
		t.Errorf("job = %s %q, want failed world_too_new at its start", final.Status, deref(final.ErrorCode))
	}
	wantUntouched(t, "the start after a confirmed update", &w, "stopped", dataDir, before)
}

// TestAnAdministratorConfirmsAnOlderBuild asserts a confirmed update is accepted for a build known not to
// read the world, on a stopped and on a running server, and is on record.
func TestAnAdministratorConfirmsAnOlderBuild(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"stopped", "running"} {
		w, dataDir, _ := unreadableWorld(t, state)
		installGame(t, instance.ServerDir(dataDir), newerGame)
		installGame(t, filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), olderGame), olderGame)
		seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = 'inst-a'`, newerGame)
		if err := w.db.KVSet(t.Context(), instance.PublicBuildKey,
			instance.PublicBuild{BuildID: olderGame, ObservedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"confirm_modded": true, "stop": state == "running"}
		wantTooNew(t, state+" update", postTo(t, &w, "/update", body))
		body["allow_new_world"] = true
		if rec := postTo(t, &w, "/update", body); rec.Code != http.StatusAccepted {
			t.Errorf("%s: confirmed update = %d %s, want it queued", state, rec.Code, rec.Body)
		}
		var detail string
		if err := w.db.Reader.QueryRowContext(t.Context(),
			`SELECT detail FROM audit_log WHERE action = 'instances.game.update'`).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		if detail != `{"allow_new_world":true}` {
			t.Errorf("%s: audit detail = %s, want the confirmation", state, detail)
		}
	}
}
