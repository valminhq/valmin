package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// killed is what a test panics with to stand for the panel dying at that point.
const killed = "the panel was killed"

// dyingRuntime is a Docker that the panel dies asking about a container.
type dyingRuntime struct{ runtime.Runtime }

func (dyingRuntime) Inspect(context.Context, string) (runtime.Container, error) { panic(killed) }

// absentDocker is a Docker that does not answer about a container.
type absentDocker struct{ runtime.Runtime }

func (absentDocker) Inspect(context.Context, string) (runtime.Container, error) {
	return runtime.Container{}, errors.New("cannot connect to the Docker daemon")
}

// untilKilled runs f up to the point where the panel dies in it, and fails the test when it does not.
func untilKilled(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != killed {
			t.Fatalf("stopped with %v, want the panel to die", got)
		}
	}()
	f()
}

// interruptedRestore seeds a restore of a backup played on build 90 that was cut between its two renames, on
// a server whose own world was last played on build 100. It returns the job and the live world's folder.
func interruptedRestore(t *testing.T, w *world) (jobID, live string) {
	t.Helper()
	seedInstance(t, w, string(instance.StateRestoring))
	live = worldsLocalDir(&store.Instance{DataDir: instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID)})
	for _, dir := range []string{live + backup.StagedSuffix, live + backup.SupersededSuffix} {
		writeFile(t, filepath.Join(dir, filepath.Base(dir)))
	}
	if err := backup.MarkStaged(live); err != nil {
		t.Fatal(err)
	}
	if err := w.db.CreateBackup(t.Context(), &store.Backup{
		ID: "b-1", InstanceID: seededInstanceID, Path: filepath.Join(t.TempDir(), "b-1.tar.gz"), SHA256: "b-1",
		WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
	}); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE backups SET game_build = '90', mods_fingerprint = 'mods on 90' WHERE id = 'b-1'`)
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = ?`, seededInstanceID)
	return seedStaleJob(t, w.db, jobs.KindRestore.String(), "staged", `{"backup_id":"b-1"}`), live
}

// playedOn reads the game build the seeded instance's world was last played on.
func playedOn(t *testing.T, db *store.DB) string {
	t.Helper()
	var build string
	row := db.Reader.QueryRowContext(t.Context(),
		`SELECT COALESCE(world_game_build, '') FROM instances WHERE id = ?`, seededInstanceID)
	if err := row.Scan(&build); err != nil {
		t.Fatal(err)
	}
	return build
}

// TestARepairThePanelDiesInRunsAgain asserts an interrupted job stays open, with its lock, until its files
// are repaired, so a panel that dies during the repair finishes it at the next start.
func TestARepairThePanelDiesInRunsAgain(t *testing.T) {
	w := newWorld(t)
	jobID, live := interruptedRestore(t, w)
	sup := w.c.Supervisor

	docker := sup.recovery.Runtime
	sup.recovery.Runtime = dyingRuntime{docker}
	untilKilled(t, func() { _, _ = sup.Sweep(t.Context()) })
	if j := jobRow(t, w.db, jobID); j.Status != "running" {
		t.Errorf("job = %s while its repair is unfinished, want it still open", j.Status)
	}

	sup.recovery.Runtime = docker
	if _, err := sup.Sweep(t.Context()); err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if !exists(filepath.Join(live, "worlds_local.new")) {
		t.Error("the restored world is not in place after the second start")
	}
	for _, left := range []string{live + backup.StagedSuffix, live + backup.SupersededSuffix} {
		if exists(left) {
			t.Errorf("%s was left behind", filepath.Base(left))
		}
	}
	if j := jobRow(t, w.db, jobID); j.Status != jobs.StatusFailed || deref(j.ErrorCode) != "interrupted" {
		t.Errorf("job = %s/%s, want failed/interrupted", j.Status, deref(j.ErrorCode))
	}
	if held, err := w.db.HeldLockKeys(t.Context()); err != nil || held[jobs.InstanceLockKey(seededInstanceID)] {
		t.Errorf("lock held = %v (%v), want it released", held, err)
	}
}

// TestAPanelKilledAfterTheSwapStillRecordsTheWorld asserts the server is recorded as holding the restored
// backup's world when the panel dies right after a repair put that world in place.
func TestAPanelKilledAfterTheSwapStillRecordsTheWorld(t *testing.T) {
	w := newWorld(t)
	jobID, live := interruptedRestore(t, w)
	sup := w.c.Supervisor
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}

	// The new world is already in place, with the old one still beside it.
	if err := os.Rename(live+backup.StagedSuffix, live); err != nil {
		t.Fatal(err)
	}
	swap := sup.recovery.restoreSwap(jobRow(t, w.db, jobID), inst)
	resolve := swap.resolve
	swap.resolve = func() (string, error) {
		if _, err := resolve(); err != nil {
			t.Errorf("resolve: %v", err)
		}
		panic(killed)
	}
	untilKilled(t, func() { sup.recovery.sweepWorldSwap(t.Context(), jobRow(t, w.db, jobID), inst, swap) })

	if _, err := sup.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if !exists(filepath.Join(live, "worlds_local.new")) {
		t.Fatal("the restored world is not in place")
	}
	if got := playedOn(t, w.db); got != "90" {
		t.Errorf("world recorded as played on %q, want the restored backup's 90", got)
	}
}

// TestASwapLeftUnresolvedKeepsTheRecordOfTheOldWorld asserts a repair that cannot ask Docker whether the
// server is stopped moves no world, names the folder the old one is in, and records nothing about the new.
func TestASwapLeftUnresolvedKeepsTheRecordOfTheOldWorld(t *testing.T) {
	w := newWorld(t)
	jobID, live := interruptedRestore(t, w)
	w.c.Supervisor.recovery.Runtime = absentDocker{w.c.Supervisor.recovery.Runtime}

	if _, err := w.c.Supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if !exists(live+backup.StagedSuffix) || !exists(live+backup.SupersededSuffix) {
		t.Error("a world was moved without knowing that the server is stopped")
	}
	if got := playedOn(t, w.db); got != "100" {
		t.Errorf("world recorded as played on %q, want the old world's 100", got)
	}
	if got := deref(jobRow(t, w.db, jobID).Error); !strings.Contains(got, "worlds_local.old") {
		t.Errorf("job error = %q, want it to name the folder the world is in", got)
	}
}

// TestAStartRemovesWhatACutRemovalLeft asserts a staging folder whose removal was cut short is gone after the
// next start, though no open job names it.
func TestAStartRemovesWhatACutRemovalLeft(t *testing.T) {
	w := newWorld(t)
	root := SetupStagingRoot(w.c.Supervisor.DataRoot)
	writeFile(t, filepath.Join(root, "job-1.trash", "backup", "One.dll"))
	writeFile(t, filepath.Join(root, "job-2", "backup", "Two.dll"))

	if _, err := w.c.Supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if exists(filepath.Join(root, "job-1.trash")) {
		t.Error("the folder being removed is still there")
	}
	if !exists(filepath.Join(root, "job-2", "backup", "Two.dll")) {
		t.Error("a staging folder in use was removed")
	}
}

// TestAWorldLeftSetAsideIsNamedOnTheJob asserts a job whose repair leaves a server without its world says
// where the world is, also when closing the job failed the first time, and that the old world, which the
// message says to put back, keeps its record.
func TestAWorldLeftSetAsideIsNamedOnTheJob(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	w := newWorld(t)
	jobID, live := interruptedRestore(t, w)
	worlds := filepath.Dir(live)
	if err := os.Chmod(worlds, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(worlds, 0o755) })

	seed(t, w.db, `CREATE TRIGGER no_close BEFORE UPDATE OF status ON job_runs
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if _, err := w.c.Supervisor.Sweep(t.Context()); err == nil {
		t.Fatal("the job was closed in spite of the trigger")
	}
	seed(t, w.db, `DROP TRIGGER no_close`)
	if _, err := w.c.Supervisor.Sweep(t.Context()); err != nil {
		t.Fatalf("second sweep: %v", err)
	}

	if got := stateOf(t, w.db); got != string(instance.StateError) {
		t.Errorf("state = %q, want error", got)
	}
	if got := deref(jobRow(t, w.db, jobID).Error); !strings.Contains(got, "worlds_local.old") {
		t.Errorf("job error = %q, want it to name the folder the world is in", got)
	}
	if got := playedOn(t, w.db); got != "100" {
		t.Errorf("world recorded as played on %q, want the old world's 100", got)
	}
}
