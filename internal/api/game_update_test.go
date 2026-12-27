package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

func updatePath(id string) string { return "/api/v1/instances/" + id + "/update" }

// makeModded plants the Doorstop library the modded test looks for (ADR-107).
func makeModded(t *testing.T, db *store.DB) {
	t.Helper()
	dir := filepath.Join(dataDirOf(t, db), "server", "doorstop_libs")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "libdoorstop_x64.so"), []byte("doorstop"), 0o664); err != nil {
		t.Fatal(err)
	}
}

func postUpdate(t *testing.T, rt *Server, u *store.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, updatePath(seededInstanceID), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// Asserts a modded instance is refused without explicit confirmation, and that the refusal
// creates no job row at all rather than one that fails a moment later (03 §8, ADR-137).
func TestUpdateOfAModdedInstanceNeedsConfirmation(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	makeModded(t, db)

	rec := postUpdate(t, rt, admin, `{}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unconfirmed modded update = %d, want 422 (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "confirm_modded") {
		t.Errorf("the 422 does not name the field to set: %s", rec.Body)
	}
	if n := len(jobsOfKind(t, db, "game_update")); n != 0 {
		t.Errorf("%d game_update rows were created by a refused request, want 0", n)
	}
	if got := stateOf(t, db); got != "stopped" {
		t.Errorf("state = %q, want the instance untouched", got)
	}
}

// Asserts a vanilla instance needs no confirmation: the flag exists for the risk mods carry,
// not as a second click on every update.
func TestUpdateOfAVanillaInstanceNeedsNoConfirmation(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	rec := postUpdate(t, rt, admin, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("update of a vanilla instance = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, db, "game_update")); n != 1 {
		t.Errorf("%d game_update rows, want 1", n)
	}
}

// Asserts the confirmation actually lets the update through: the flag is a question to answer,
// not a wall.
func TestAConfirmedModdedUpdateIsAccepted(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	makeModded(t, db)

	rec := postUpdate(t, rt, admin, `{"confirm_modded":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("confirmed modded update = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, db, "game_update")); n != 1 {
		t.Errorf("%d game_update rows, want 1", n)
	}
}

// Asserts an update of a running instance is refused and the server keeps running: replacing
// the files a live server has open is the one thing this job must never do (12 §3.1).
func TestUpdateOfARunningInstanceIsRefused(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, admin := w.rt, w.db, w.admin

	rec := postUpdate(t, rt, admin, `{}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("update of a running instance = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "instance_must_be_stopped" {
		t.Errorf("code = %q, want instance_must_be_stopped", got)
	}
	if got := stateOf(t, db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
	if n := len(jobsOfKind(t, db, "game_update")); n != 0 {
		t.Errorf("%d game_update rows were created, want 0", n)
	}
}

// Asserts an update with "stop" stops a running server and updates it as one stop_and_update
// job, and that a failed update starts nothing even when a start was asked for.
func TestStopAndUpdateStartsNothingAfterAFailedUpdate(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	savesOnStop(w.fake)
	// The stop is the first container exit; the SteamCMD container's non-zero exit fails the update.
	w.fake.ExitCodes = []int{0, 1}

	rec := postUpdate(t, w.rt, w.admin, `{"stop": true, "start": true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("update = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if stub.Kind != "stop_and_update" {
		t.Errorf("kind = %q, want stop_and_update", stub.Kind)
	}
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("stop_and_update job = %+v, want failed", final)
	}
	if n := len(jobsOfKind(t, w.db, "stop")); n != 1 {
		t.Errorf("%d stop jobs, want 1", n)
	}
	if n := len(jobsOfKind(t, w.db, "game_update")); n != 1 {
		t.Errorf("%d game_update jobs, want 1", n)
	}
	for _, j := range jobsOfKind(t, w.db, "start") {
		t.Errorf("a start job was submitted after a failed update: %s", j)
	}
}

// Asserts stopping a running modded server for an update still needs the update confirmed, and
// nothing stops before it is.
func TestStopAndUpdateOfAModdedServerNeedsConfirmation(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	savesOnStop(w.fake)
	makeModded(t, w.db)

	rec := postUpdate(t, w.rt, w.admin, `{"stop": true}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unconfirmed = %d, want 422 (%s)", rec.Code, rec.Body)
	}
	if got := stateOf(t, w.db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
	if rec := postUpdate(t, w.rt, w.admin, `{"stop": true, "confirm_modded": true}`); rec.Code != http.StatusAccepted {
		t.Errorf("confirmed = %d, want 202 (%s)", rec.Code, rec.Body)
	}
}

// TestAnUpdateWithAFolderInTheWayStopsNoServer asserts an update that server.old rules out is refused at
// once, for a stopped server and for a running one, which keeps running.
func TestAnUpdateWithAFolderInTheWayStopsNoServer(t *testing.T) {
	t.Parallel()
	for state, body := range map[string]string{"stopped": `{}`, "running": `{"stop": true, "start": true}`} {
		w := newBackupWorld(t, state)
		savesOnStop(w.fake)
		if err := os.MkdirAll(instance.ServerDir(dataDirOf(t, w.db))+".old", 0o775); err != nil {
			t.Fatal(err)
		}
		rec := postUpdate(t, w.rt, w.admin, body)
		if rec.Code != http.StatusConflict ||
			!strings.Contains(rec.Body.String(), "server.old in this server's data folder is in the way") {
			t.Errorf("update of a %s server = %d, want 409 naming the folder (%s)", state, rec.Code, rec.Body)
		}
		if got := stateOf(t, w.db); got != state {
			t.Errorf("state = %q, want %s", got, state)
		}
		for _, kind := range []string{"game_update", "stop_and_update"} {
			if queued := jobsOfKind(t, w.db, kind); len(queued) != 0 {
				t.Errorf("%s jobs = %v, want none", kind, queued)
			}
		}
	}
}

// Asserts an update that fails parks the instance in error and starts nothing (B7, ADR-137).
// The fake runtime has no SteamCMD, so the build fetch is what fails here — the earliest
// failure the job can have after it has claimed the instance.
func TestAFailedUpdateParksInErrorAndStartsNothing(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	// The throwaway container SteamCMD runs in exits non-zero, which is the earliest failure
	// the job can have once it has claimed the instance.
	w.fake.ExitCodes = []int{1}

	rec := postUpdate(t, rt, admin, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("update = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("update job = %+v, want failed", final)
	}

	if got := stateOf(t, db); got != "error" {
		t.Errorf("state = %q, want error (B7)", got)
	}
	for _, j := range jobsOfKind(t, db, "start") {
		t.Errorf("a start job was submitted after a failed update: %s", j)
	}
	// The pre-update archive is taken before anything else, so it is in the catalogue even
	// though the update itself got nowhere.
	if got := len(backupsWithTrigger(t, rt, admin, store.TriggerPreUpdate)); got != 1 {
		t.Errorf("%d pre_update archives in the catalogue, want 1", got)
	}
	// And nothing was staged: the tree the job would have replaced is untouched.
	if _, err := os.Stat(instance.StagedServerDir(dataDirOf(t, db))); !os.IsNotExist(err) {
		t.Error("a failed update left a staged server behind")
	}
}

// Asserts an update of a server Docker has running while its row says stopped fails with
// instance_must_be_stopped before it archives anything: the pre-update archive would be a copy
// of a live world catalogued as consistent.
func TestUpdateOfAServerRunningInDockerArchivesNothing(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, admin := w.rt, w.admin
	// Started behind the panel's back: the row still reads `stopped`.
	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}
	// Should the job get as far as the build fetch, it fails there rather than waiting on a
	// SteamCMD the fake does not have.
	w.fake.ExitCodes = []int{1}

	rec := postUpdate(t, rt, admin, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("update = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("update job = %+v, want failed", final)
	}
	if final.ErrorCode == nil || *final.ErrorCode != "instance_must_be_stopped" {
		t.Errorf("error_code = %q, want instance_must_be_stopped", deref(final.ErrorCode))
	}
	if got := len(backupsWithTrigger(t, rt, admin, store.TriggerPreUpdate)); got != 0 {
		t.Errorf("%d pre_update archives of a live world in the catalogue, want 0", got)
	}
}

// Asserts game_update is never resumed after a crash: auto-starting a server whose tree was
// being replaced is what B7 exists to forbid.
func TestGameUpdateIsNeverResumed(t *testing.T) {
	t.Parallel()
	if jobs.ResumeIntentHonoured(jobs.KindGameUpdate) {
		t.Error("game_update is in resumeIntentHonoured; B7 forbids it")
	}
}

// TestUpdatePreviewListsAddedFiles asserts the preview names the files an update keeps and removes,
// samples a large group with its full count, and folds groups past the cap into one.
func TestUpdatePreviewListsAddedFiles(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	const manifest = "\"AppState\"\n{\n\t\"appid\" \"896660\"\n\t\"buildid\" \"21981590\"\n}\n"
	build := filepath.Join(instance.CacheDir(rt.instances.Cfg.Data.Root), "21981590")
	for _, dir := range []string{instance.ServerDir(inst.DataDir), build} {
		for name, body := range map[string]string{
			"steamapps/appmanifest_896660.acf": manifest, "valheim_server.x86_64": "game",
		} {
			full := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := range 7 {
		writeServerFile(t, inst.DataDir, fmt.Sprintf("BepInEx/plugins/Arena/%d.dll", i), "x")
	}
	for i := range maxAddedGroups + 2 {
		writeServerFile(t, inst.DataDir, fmt.Sprintf("extra-%02d", i), "x")
	}
	writeServerFile(t, inst.DataDir, "BepInEx/config/real.cfg", "x")
	if err := os.Symlink("nothing.cfg", serverPath(inst.DataDir, "BepInEx/config/gone.cfg")); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/update-preview", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", rec.Code, rec.Body)
	}
	var got updatePreviewView
	decodeInto(t, rec, &got)
	if len(got.Kept) != 1 || got.Kept[0].Kind != "mod" || got.Kept[0].Name != "Arena" ||
		got.Kept[0].FileCount != 7 || len(got.Kept[0].Files) != maxAddedFiles {
		t.Errorf("kept = %+v, want one mod Arena of 7 files, %d named", got.Kept, maxAddedFiles)
	}
	if !got.RemovedKnown || len(got.Removed) != maxAddedGroups {
		t.Fatalf(
			"removed_known = %v with %d groups, want true with %d",
			got.RemovedKnown,
			len(got.Removed),
			maxAddedGroups,
		)
	}
	if last := got.Removed[maxAddedGroups-1]; last.Name != "" || last.FileCount != 4 {
		t.Errorf("last removed group = %+v, want the 4 groups past the cap folded together", last)
	}
	links := addedGroupView{
		Kind:      "other",
		Name:      "BepInEx/config",
		FileCount: 1,
		Files:     []string{"BepInEx/config/gone.cfg"},
	}
	if !reflect.DeepEqual(got.Removed[0], links) {
		t.Errorf("first removed group = %+v, want the lost link %+v", got.Removed[0], links)
	}
}
