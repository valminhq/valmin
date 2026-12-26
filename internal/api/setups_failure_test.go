package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/store"
)

// checkServer is a press of Check this server.
func checkServer(t *testing.T, rt *Server, u *store.User) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/acknowledge", http.NoBody))
}

// TestAFailedRollbackSaysHowItLeftTheServer asserts a rollback that fails before its version is recorded
// changes nothing, leaves no files, and starts its message with that and with whether the server runs.
func TestAFailedRollbackSaysHowItLeftTheServer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, state, want string
		breakIt           func(t *testing.T, rt *Server, db *store.DB, saved *store.SavedSetup)
	}{
		{
			"while unpacking", "running", "Nothing was changed, and the server keeps running. Reason: ",
			func(t *testing.T, rt *Server, db *store.DB, saved *store.SavedSetup) {
				t.Helper()
				rt.instances.ctl.SetupJobs.Space.Disk.Free = func(string) (uint64, error) { return 0, errors.New("no disk") }
			},
		},
		{
			"while replacing files", "running", "Nothing was changed, and the server is stopped. Reason: broken",
			func(t *testing.T, rt *Server, _ *store.DB, _ *store.SavedSetup) {
				t.Helper()
				rt.instances.ctl.SetupJobs.Apply = func(i *store.Instance, s string, c, _ control.SetupFiles) error {
					return errors.Join(control.ApplySetupPaths(i, s, c, nil), errors.New("broken"))
				}
			},
		},
		{
			"while recording it", "stopped", "Nothing was changed, and the server is stopped. Reason: ",
			func(t *testing.T, _ *Server, db *store.DB, _ *store.SavedSetup) {
				t.Helper()
				seed(t, db, `CREATE TRIGGER full BEFORE UPDATE OF unfinished_rollback ON instances
					BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _, dataDir := rollbackWorld(t, tt.state)
			saved := setupTestSave(t, rt, db, admin, "known good")
			removeSetupMod(t, db, dataDir)
			writeServerFile(t, dataDir, "BepInEx/config/one.cfg", "a = 2\n")
			before := serverTree(t, dataDir)
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			tt.breakIt(t, rt, db, &saved)

			// Submitted directly, since the request makes the same checks first.
			job, err := rt.instances.ctl.SetupRollback.Submit(t.Context(), &control.RollbackSubmission{
				Instance:    inst,
				Runs:        inst.State == "running",
				RequestedBy: admin.ID,
				Payload: control.RollbackPayload{
					SetupID:        saved.ID,
					RollbackChoice: control.RollbackChoice{Start: true},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := waitJob(t, rt, admin, job.ID)
			if got.Status != "failed" || !strings.HasPrefix(deref(got.Error), tt.want) {
				t.Errorf("rollback = %s %q, want failed %q", got.Status, deref(got.Error), tt.want)
			}
			if after := serverTree(t, dataDir); after != before {
				t.Errorf("server/ is\n%s\nwant\n%s", after, before)
			}
			if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
			wantState := "stopped"
			if strings.Contains(tt.want, "running") {
				wantState = "running"
			}
			if state := instAState(t, db); state != wantState {
				t.Errorf("state = %q, want %q", state, wantState)
			}
			space := rt.instances.ctl.SetupJobs.Space.Disk
			space.Free = func(string) (uint64, error) { return 1 << 30, nil }
			if err := space.Check(dataDir, 1<<30); err != nil {
				t.Errorf("the failed rollback still holds space: %v", err)
			}
		})
	}
}

// TestCheckThisServerSettlesARollback asserts a rollback whose files could not all be put in place, or put back,
// parks the server, that a check is refused while that is still so, and that one afterwards settles it.
func TestCheckThisServerSettlesARollback(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so a move cannot be made to fail")
	}
	for _, tt := range []struct {
		name, step, locked, say, world string
	}{
		{"finishing it", control.RestoreCommitted, "worlds", "The version is restored, but", "then"},
		{"undoing it", control.RestoreFilesReplaced, ".rollback/backup/0/BepInEx/plugins", "could not be put back", "now"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
			seedWorldOnDisk(t, db)
			playWorld(t, db, "then")
			if job := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); job.Status != "succeeded" {
				t.Fatalf("backup job = %+v", job)
			}
			world := newestBackupID(t, db)
			saved := setupTestSave(t, rt, db, admin, "known good")
			writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "changed")
			playWorld(t, db, "now")

			locked := filepath.Join(dataDir, filepath.FromSlash(tt.locked))
			unlock := func() { _ = os.Chmod(locked, 0o755) }
			t.Cleanup(unlock)
			rt.instances.ctl.SetupJobs.Reached = func(step string) {
				if step == tt.step {
					// Without the right to search it, a folder's files cannot be read or moved.
					if err := os.Chmod(locked, 0o600); err != nil {
						t.Error(err)
					}
				}
			}
			if tt.step != control.RestoreCommitted {
				seed(t, db, `CREATE TRIGGER full BEFORE UPDATE OF unfinished_rollback ON instances
					BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
			}
			job := rollbackJob(t, rt, admin, saved.ID, map[string]any{"world_backup_id": world, "start": true})
			if job.Status != "failed" || !strings.Contains(deref(job.Error), tt.say) ||
				!strings.Contains(deref(job.Error), "Choose Check this server") {
				t.Fatalf("rollback = %s %q, want failed saying %q", job.Status, deref(job.Error), tt.say)
			}
			if state := instAState(t, db); state != "error" {
				t.Fatalf("state = %q, want error", state)
			}
			if rec := checkServer(t, rt, admin); rec.Code != http.StatusConflict {
				t.Errorf("check while the folder is locked = %d %s, want 409", rec.Code, rec.Body)
			}
			unlock()
			if rec := checkServer(t, rt, admin); rec.Code != http.StatusOK {
				t.Fatalf("check = %d %s, want 200", rec.Code, rec.Body)
			}
			if state := instAState(t, db); state != "stopped" {
				t.Errorf("state = %q, want stopped", state)
			}
			got, err := os.ReadFile(filepath.Join(dataDir, "worlds", "worlds_local", "played.txt"))
			if err != nil || string(got) != tt.world {
				t.Errorf("world = %q, %v, want %q", got, err, tt.world)
			}
			mod := "one"
			if tt.world == "now" {
				mod = "changed"
			}
			setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), mod)
			if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}

// TestARollbackGoesOnWhenTheServerStopsByItself asserts a server that stops while the version is unpacked is
// rolled back all the same and left stopped, which the result says.
func TestARollbackGoesOnWhenTheServerStopsByItself(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "running")
	saved := setupTestSave(t, rt, db, admin, "known good")
	removeSetupMod(t, db, dataDir)
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step != control.RestoreUnpacked {
			return
		}
		if err := rt.instances.Runtime.Stop(t.Context(), *inst.ContainerID, "SIGINT", 0); err != nil {
			t.Error(err)
		}
		seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	}
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{"start": true})
	if job.Status != "succeeded" || !strings.Contains(deref(job.Message), "was stopped meanwhile") {
		t.Fatalf("rollback = %s %q, want it done and saying why nothing was started", job.Status, deref(job.Message))
	}
	if state := instAState(t, db); state != "stopped" {
		t.Errorf("state = %q, want stopped", state)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
}

// TestAFullDiskRefusesARollbackAtOnce asserts the preview and the request refuse a rollback the disk has no
// room for, also when other jobs have reserved that room, before a job or a file is made.
func TestAFullDiskRefusesARollbackAtOnce(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "running")
	seedWorldOnDisk(t, db)
	saved := setupTestSave(t, rt, db, admin, "known good")
	space := rt.instances.ctl.SetupJobs.Space.Disk
	space.Free = func(string) (uint64, error) { return 1 << 30, nil }
	if p := setupTestPreview(t, rt, admin, saved.ID); !p.Ready {
		t.Fatalf("preview with 1 GiB free = %v, want ready", p.Problems)
	}
	other, err := space.Reserve(dataDir, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	p := setupTestPreview(t, rt, admin, saved.ID)
	if p.Ready || len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "other running tasks need") {
		t.Errorf("preview beside another job's reservation = %v, want a refusal naming it", p.Problems)
	}
	if rec := rollback(t, rt, admin, saved.ID, "", map[string]any{}); rec.Code != http.StatusConflict ||
		errCode(t, rec) != "insufficient_disk" || !strings.Contains(rec.Body.String(), "need_bytes") {
		t.Errorf("rollback without room = %d %s, want insufficient_disk with the bytes", rec.Code, rec.Body)
	}
	other.Release()
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	if job.Status != "succeeded" {
		t.Errorf("rollback once there is room = %+v", job)
	}
	if err := space.Check(dataDir, 1<<30); err != nil {
		t.Errorf("the finished rollback still holds space: %v", err)
	}
}

// TestDeletingAServerTakesItsRollbackFolder asserts a delete that keeps the worlds removes what a rollback left,
// also when that cannot be settled.
func TestDeletingAServerTakesItsRollbackFolder(t *testing.T) {
	t.Parallel()
	for name, journal := range map[string]string{"settled": `{"roots":[]}`, "unreadable": `{`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
			seedWorldOnDisk(t, db)
			mkdirAllT(t, filepath.Join(instance.RollbackDir(dataDir), "target"))
			mkdirAllT(t, instance.RollbackDir(dataDir)+".trash")
			writeJournal(t, dataDir, journal)
			rec := as(rt, admin, httptest.NewRequest(
				http.MethodDelete, "/api/v1/instances/inst-a?keep_worlds=true", http.NoBody))
			var accepted jobView
			decodeInto(t, rec, &accepted)
			if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
				t.Fatalf("delete = %+v", job)
			}
			if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "worlds", "worlds_local", "World.db")); err != nil {
				t.Errorf("the world was not kept: %v", err)
			}
		})
	}
}

// writeJournal writes content as the journal of an unfinished rollback of the server in dataDir.
func writeJournal(t *testing.T, dataDir, content string) {
	t.Helper()
	path := filepath.Join(mkdirAllT(t, instance.RollbackDir(dataDir)), "journal.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestARollbackIsRecordedDurably asserts a power cut undoes neither the record of a restored version nor, once
// its backup is being written, the job that names that backup's file.
func TestARollbackIsRecordedDurably(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	seedWorldOnDisk(t, db)
	saved := setupTestSave(t, rt, db, admin, "known good")
	removeSetupMod(t, db, dataDir)
	seed(t, db, `CREATE TABLE flushes (checkpoint TEXT, synchronous INTEGER)`)
	seed(t, db, `CREATE TRIGGER note_flush AFTER UPDATE OF checkpoint ON job_runs BEGIN
		INSERT INTO flushes SELECT NEW.checkpoint, synchronous FROM pragma_synchronous; END`)
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Fatalf("rollback = %+v", job)
	}
	const full = 2
	for _, checkpoint := range []string{"backing_up", control.RestoreCommitted} {
		var least int
		if err := db.Reader.QueryRowContext(t.Context(), `SELECT MIN(synchronous) FROM flushes WHERE checkpoint = ?`,
			checkpoint).Scan(&least); err != nil || least != full {
			t.Errorf("synchronous at %s = %d, %v; want %d", checkpoint, least, err, full)
		}
	}
}

// TestARollbackIsNotSettledUnderARunningServer asserts files of a cut rollback are not moved while the server
// runs, which parks it, and that one with nothing left to move is settled all the same.
func TestARollbackIsNotSettledUnderARunningServer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, mark string
		files      []string
		wantState  string
	}{
		{"files to undo", "", []string{"journal.json"}, "error"},
		{"a world to put in place", "job", []string{"journal.json", "world"}, "error"},
		{"nothing to move", "job", []string{"journal.json"}, "running"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, _, _, dataDir := rollbackWorld(t, "running")
			dir := mkdirAllT(t, instance.RollbackDir(dataDir))
			for _, name := range tt.files {
				content := []byte(`{"job":"job","roots":[]}`)
				if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tt.mark != "" {
				seed(t, db, `UPDATE instances SET unfinished_rollback = ? WHERE id = 'inst-a'`, tt.mark)
			}
			if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := instAState(t, db); got != tt.wantState {
				t.Errorf("state = %q, want %q", got, tt.wantState)
			}
			if _, err := os.Stat(dir); (err == nil) != (tt.wantState == "error") {
				t.Errorf("rollback folder: %v; want it kept exactly while it is needed", err)
			}
		})
	}
}

// TestARollbackFolderThatStaysKeepsTheRollbackOpen asserts a rollback is not closed while its folder keeps its
// name, since the journal in it would undo the rollback at the next start.
func TestARollbackFolderThatStaysKeepsTheRollbackOpen(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the rename cannot be made to fail")
	}
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	unlock := func() { _ = os.Chmod(dataDir, 0o755) }
	t.Cleanup(unlock)
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreCommitted {
			if err := os.Chmod(dataDir, 0o500); err != nil {
				t.Error(err)
			}
		}
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "failed" {
		t.Errorf("rollback = %+v, want failed while its folder stays", job)
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil || inst.UnfinishedRollback == "" || inst.State != "error" {
		t.Errorf("instance = %+v, %v, want it parked with the rollback open", inst, err)
	}
	unlock()
	if rec := checkServer(t, rt, admin); rec.Code != http.StatusOK {
		t.Errorf("check = %d %s, want 200", rec.Code, rec.Body)
	}
}

// TestDeletingWaitsForARollback asserts a server is not deleted while a rollback writes in its folder.
func TestDeletingWaitsForARollback(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	var code int
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreUnpacked {
			code = as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a", http.NoBody)).Code
		}
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Errorf("rollback = %+v", job)
	}
	if code != http.StatusConflict {
		t.Errorf("delete during the rollback = %d, want 409", code)
	}
}
