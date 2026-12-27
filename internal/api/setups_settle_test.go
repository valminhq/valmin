package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/store"
)

// runByHand starts or stops inst-a's container as someone on the host would, without the panel.
func runByHand(t *testing.T, rt *Server, db *store.DB, start bool) {
	t.Helper()
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if start {
		err = rt.instances.Runtime.Start(t.Context(), *inst.ContainerID)
	} else {
		err = rt.instances.Runtime.Stop(t.Context(), *inst.ContainerID, "SIGINT", 0)
	}
	if err != nil {
		t.Error(err)
	}
}

// TestARollbackDoesNotStopAServerStartedMeanwhile asserts a rollback of a stopped server leaves one that someone
// started while the version was unpacked running and unchanged.
func TestARollbackDoesNotStopAServerStartedMeanwhile(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "changed")
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreUnpacked {
			runByHand(t, rt, db, true)
			seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
		}
	}
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	if want := "Nothing was changed, and the server keeps running."; job.Status != "failed" ||
		!strings.HasPrefix(deref(job.Error), want) {
		t.Errorf("rollback = %s %q, want failed with %q", job.Status, deref(job.Error), want)
	}
	if state := instAState(t, db); state != "running" {
		t.Errorf("state = %q, want running", state)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "changed")
	if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestARollbackKeepsItsHandsOffARunningServer asserts a server started outside the panel during a rollback keeps
// the files it runs with, is parked with a message that says how to stop it, and is settled once it is down.
func TestARollbackKeepsItsHandsOffARunningServer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ step, running, settled string }{
		{control.RestoreFilesFlushed, "one", "changed"},
		{control.RestoreCommitted, "one", "one"},
	} {
		t.Run(tt.step, func(t *testing.T) {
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
			rt.instances.ctl.SetupJobs.Reached = func(step string) {
				if step == tt.step {
					runByHand(t, rt, db, true)
				}
			}
			job := rollbackJob(t, rt, admin, saved.ID, map[string]any{"world_backup_id": world})
			if job.Status != "failed" || !strings.Contains(deref(job.Error), "docker stop valmin-") {
				t.Errorf("rollback = %s %q, want failed naming the container to stop", job.Status, deref(job.Error))
			}
			if state := instAState(t, db); state != "error" {
				t.Errorf("state = %q, want error", state)
			}
			played := filepath.Join(dataDir, "worlds", "worlds_local", "played.txt")
			dll := serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")
			setupTestFile(t, dll, tt.running)
			setupTestFile(t, played, "now")
			if rec := checkServer(t, rt, admin); rec.Code != http.StatusConflict {
				t.Errorf("check while it runs = %d %s, want 409", rec.Code, rec.Body)
			}

			runByHand(t, rt, db, false)
			if rec := checkServer(t, rt, admin); rec.Code != http.StatusOK {
				t.Fatalf("check once it is down = %d %s, want 200", rec.Code, rec.Body)
			}
			setupTestFile(t, dll, tt.settled)
			wantWorld := "then"
			if tt.settled == "changed" {
				wantWorld = "now"
			}
			setupTestFile(t, played, wantWorld)
			if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}

// TestARollbackReplacesNothingUnderAServerStartedByHand asserts a server found running before any file is replaced
// keeps all of them, and that nothing has to be settled.
func TestARollbackReplacesNothingUnderAServerStartedByHand(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "changed")
	var did []string
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		did = append(did, step)
		if step == control.RestoreFilesCopied {
			runByHand(t, rt, db, true)
		}
	}
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	if job.Status != "failed" || !strings.HasPrefix(deref(job.Error), "Nothing was changed. Reason: ") {
		t.Errorf("rollback = %s %q, want failed without calling the server stopped", job.Status, deref(job.Error))
	}
	if slices.Contains(did, control.RestoreJournalWritten) {
		t.Errorf("steps = %v, want none after the server was found running", did)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "changed")
	if state := instAState(t, db); state != "stopped" {
		t.Errorf("state = %q, want stopped", state)
	}
	if left, _ := filepath.Glob(filepath.Join(dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestACheckLeavesARunningRollbackAlone asserts a check is refused while a rollback works with its files, which
// then goes on.
func TestACheckLeavesARunningRollbackAlone(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	var code int
	var said string
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreUnpacked {
			seed(t, db, `UPDATE instances SET state = 'error' WHERE id = 'inst-a'`)
			rec := checkServer(t, rt, admin)
			code, said = rec.Code, rec.Body.String()
			seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
		}
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Errorf("rollback = %s %q, want succeeded", job.Status, deref(job.Error))
	}
	if code != http.StatusConflict || !strings.Contains(said, "A job of this server is still running") {
		t.Errorf("check during the rollback = %d %s, want 409 naming the job", code, said)
	}
}

// TestARollbackWaitsForARestoreItCannotRead asserts a rollback does not end, and so does not give up its lock,
// while its restore still runs but cannot be read from the database.
func TestARollbackWaitsForARestoreItCannotRead(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	removeSetupMod(t, db, dataDir)
	seed(t, db, `CREATE TRIGGER unreadable AFTER INSERT ON job_runs WHEN NEW.kind = 'setup_restore'
		BEGIN UPDATE job_runs SET progress = 'x' WHERE id = NEW.id; END`)
	rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step != control.RestoreArchivePlanned {
			return
		}
		for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			held, err := db.HeldLockKeys(t.Context())
			if err != nil || !held["chain:inst-a"] {
				t.Errorf("locks while the restore runs = %v, %v, want the rollback's", held, err)
				return
			}
		}
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Errorf("rollback = %s %q, want succeeded", job.Status, deref(job.Error))
	}
}

// TestARollbackAskedToCancelStillEndsWithItsRestore asserts a request to cancel that comes once the restore runs
// neither ends the rollback before it nor keeps it open after it.
func TestARollbackAskedToCancelStillEndsWithItsRestore(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	removeSetupMod(t, db, dataDir)
	seed(t, db, `CREATE TRIGGER asked AFTER INSERT ON job_runs WHEN NEW.kind = 'setup_restore' BEGIN
		UPDATE job_runs SET cancel_requested_at = '2026-01-01T00:00:00Z' WHERE kind = 'setup_rollback'; END`)
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Errorf("rollback = %s %q, want succeeded", job.Status, deref(job.Error))
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
}

// TestJobsStayOpenWhenServersCannotBeRead asserts a start that cannot look for unfinished rollbacks fails rather
// than closing their jobs, and that a server being deleted does not make it fail.
func TestJobsStayOpenWhenServersCannotBeRead(t *testing.T) {
	t.Parallel()
	rt, db, _, _, dataDir := rollbackWorld(t, "stopped")
	id := seedStaleJob(t, db, "setup_rollback", "", `{"one_change":true}`)
	seed(t, db, `UPDATE instances SET base_port = 'x' WHERE id = 'inst-a'`)
	if _, err := rt.supervisor.Sweep(t.Context()); err == nil {
		t.Error("Sweep with an unreadable server = nil, want an error")
	}
	if job := jobRow(t, db, id); job.Status != "running" {
		t.Errorf("job = %s, want it still open", job.Status)
	}
	seed(t, db, `UPDATE instances SET base_port = 2456, state = 'deleting' WHERE id = 'inst-a'`)
	writeJournal(t, dataDir, "{")
	if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
		t.Errorf("Sweep with an unsettled server being deleted = %v", err)
	}
	if job := jobRow(t, db, id); job.Status != "failed" || !strings.Contains(deref(job.Error), "not settled") {
		t.Errorf("job = %s %q, want it closed naming the unsettled files", job.Status, deref(job.Error))
	}
}

// TestAnInterruptedRollbackSaysOnlyWhatIsSo asserts a rollback that was cut short says nothing was changed only
// when the panel that ran it restores everything as one change.
func TestAnInterruptedRollbackSaysOnlyWhatIsSo(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, kind, payload string
		unchanged           bool
	}{
		{"rollback", "setup_rollback", `{"setup_id":"s","one_change":true}`, true},
		{"rollback of an earlier version", "setup_rollback", `{"setup_id":"s","world":true}`, false},
		{"restore", "setup_restore", `{"setup_id":"s"}`, true},
		{"restore of an earlier version", "setup_restore", `{"setup_id":"s","staging_dir":"/elsewhere"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, _, _, _ := rollbackWorld(t, "stopped")
			id := seedStaleJob(t, db, tt.kind, "", tt.payload)
			if _, err := rt.supervisor.Sweep(t.Context()); err != nil {
				t.Fatal(err)
			}
			job := jobRow(t, db, id)
			got := strings.Contains(deref(job.Error), "No game, mods, config files or world were changed")
			if got != tt.unchanged {
				t.Errorf("message = %q, want it to say nothing was changed: %v", deref(job.Error), tt.unchanged)
			}
		})
	}
}

// TestARollbackRecordsItIsOneChange asserts the payload tells a later start that nothing was half changed.
func TestARollbackRecordsItIsOneChange(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	var payload control.RollbackPayload
	if err := json.Unmarshal([]byte(jobRow(t, db, job.JobID).Payload), &payload); err != nil || !payload.OneChange {
		t.Errorf("payload = %+v, %v, want one change", payload, err)
	}
}

// TestARollbackFlushesTheCopiesBeforeTheirJournal asserts the copies of the current files are on the disk before
// the journal that undoes from them is written, and the version's files before it is recorded.
func TestARollbackFlushesTheCopiesBeforeTheirJournal(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", "changed")
	var did []string
	setups := rt.instances.ctl.SetupJobs
	setups.Reached = func(step string) { did = append(did, step) }
	setups.Flush = func(string) error {
		dir := instance.RollbackDir(dataDir)
		copied, _ := filepath.Glob(filepath.Join(dir, "backup", "*", "BepInEx", "plugins", "*"))
		journal, _ := filepath.Glob(filepath.Join(dir, "journal.json"))
		switch {
		case len(copied) == 1 && len(journal) == 0:
			did = append(did, "flush of the copies")
		case len(journal) == 1:
			did = append(did, "flush of the version")
		}
		return nil
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Fatalf("rollback = %+v", job)
	}
	last := -1
	for _, step := range []string{
		"flush of the copies", control.RestoreJournalWritten, control.RestoreFilesReplaced, "flush of the version",
		control.RestoreCommitted,
	} {
		at := slices.Index(did, step)
		if at <= last {
			t.Fatalf("%q is not in its place in %v", step, did)
		}
		last = at
	}
}

// TestAnUnrecordedArchiveOfARollbackIsRemoved asserts the world archive goes when its backup is not recorded.
func TestAnUnrecordedArchiveOfARollbackIsRemoved(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	seedWorldOnDisk(t, db)
	saved := setupTestSave(t, rt, db, admin, "known good")
	removeSetupMod(t, db, dataDir)
	seed(t, db, `CREATE TRIGGER full BEFORE INSERT ON backups BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "failed" ||
		!strings.HasPrefix(deref(job.Error), "Nothing was changed") {
		t.Errorf("rollback = %s %q, want failed with nothing changed", job.Status, deref(job.Error))
	}
	if left := archiveFiles(t, rt); len(left) != 0 {
		t.Errorf("archives = %v, want none", left)
	}
}

// TestARollbackCountsEveryDiskAndCopy asserts a rollback needs room for copies of the installed files, and on the
// disks of the worlds and of the backups too.
func TestARollbackCountsEveryDiskAndCopy(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	seedWorldOnDisk(t, db)
	if job := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); job.Status != "succeeded" {
		t.Fatalf("backup job = %+v", job)
	}
	body := map[string]any{"world_backup_id": newestBackupID(t, db)}
	saved := setupTestSave(t, rt, db, admin, "known good")
	const half = 3 << 19
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", strings.Repeat("x", half))
	disabled := filepath.Join(mkdirAllT(t, filepath.Join(instance.ParkedModsDir(dataDir), "Ns-Off")), "off.dll")
	if err := os.WriteFile(disabled, []byte(strings.Repeat("x", half)), 0o644); err != nil {
		t.Fatal(err)
	}
	const installed = 2 * half
	space := rt.instances.ctl.SetupJobs.Space.Disk
	for _, tt := range []struct {
		name, full string
		free       uint64
	}{
		{"installed files", dataDir, 3*installed - 1},
		{"worlds disk", instance.WorldsDir(dataDir), 0},
		{"backups disk", instance.BackupsDir(rt.instances.Cfg.Data.Root), 0},
	} {
		space.Free = func(dir string) (uint64, error) {
			if dir == tt.full {
				return tt.free, nil
			}
			return 1 << 40, nil
		}
		if rec := rollback(t, rt, admin, saved.ID, "", body); rec.Code != http.StatusConflict ||
			errCode(t, rec) != "insufficient_disk" {
			t.Errorf("%s: rollback = %d %s, want insufficient_disk", tt.name, rec.Code, rec.Body)
		}
	}
}

// TestARollbackGivesItsSpaceBackBeforeTheStart asserts the start of the server is not counted against others.
func TestARollbackGivesItsSpaceBackBeforeTheStart(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	const installed = 1 << 20
	writeServerFile(t, dataDir, "BepInEx/plugins/Ns-One.dll", strings.Repeat("x", installed))
	setups := rt.instances.ctl.SetupJobs
	setups.Space.Disk.Free = func(string) (uint64, error) { return 1 << 30, nil }
	var err error
	setups.Reached = func(step string) {
		switch step {
		case control.RestoreUnpacked:
			var full *instance.NotEnoughSpaceError
			errors.As(setups.Space.Disk.Check(dataDir, 1<<30), &full)
			if full == nil || full.ReservedBytes < 3*installed {
				t.Errorf("reserved once unpacked = %+v, want the copies of the installed files", full)
			}
		case control.RollbackRestored:
			err = setups.Space.Disk.Check(dataDir, 1<<30)
		}
	}
	if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Fatalf("rollback = %+v", job)
	}
	if err != nil {
		t.Errorf("space once the version is restored: %v", err)
	}
}
