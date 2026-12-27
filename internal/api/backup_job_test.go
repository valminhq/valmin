package api

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// seedWorldOnDisk writes a world large enough to clear backup.Verify's floors, so an archive
// of it is one.
func seedWorldOnDisk(t *testing.T, db *store.DB) {
	t.Helper()
	seedWorldOnDiskFor(t, db, seededInstanceID)
}

func seedWorldOnDiskFor(t *testing.T, db *store.DB, id string) {
	t.Helper()
	dir := filepath.Join(worldsDirOfID(t, db, id), "worlds_local")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "World.db"), dbBytes(), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "World.fwl"), fwlBytes(37, "World"), 0o664); err != nil {
		t.Fatal(err)
	}
}

// savesOnStop scripts the shutdown a real server performs: the save-complete literal is written
// after the signal arrives, which is the only ordering that confirms the stop (B2). A test that
// writes it before stopping describes a server no one has.
func savesOnStop(fake *runtime.Fake) {
	fake.OnStop = func(c *runtime.FakeContainer) {
		c.Stdout("World save writing starting\n")
		c.Stdout("World save writing finished\n")
	}
}

// backupWorld is a seeded panel: one instance in a known state, with a real world on disk.
type backupWorld struct {
	rt            *Server
	db            *store.DB
	fake          *runtime.Fake
	containerID   string
	admin, member *store.User
}

func newBackupWorld(t *testing.T, state string) backupWorld {
	t.Helper()
	rt, db, fake, admin, member := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, state)
	seedWorldOnDisk(t, db)
	return backupWorld{rt, db, fake, containerID, admin, member}
}

func postBackup(t *testing.T, rt *Server, u *store.User, query string) jobView {
	t.Helper()
	return postBackupOn(t, rt, u, seededInstanceID, query)
}

func postBackupOn(t *testing.T, rt *Server, u *store.User, instanceID, query string) jobView {
	t.Helper()
	path := "/api/v1/instances/" + instanceID + "/backups"
	rec := as(rt, u, httptest.NewRequest(http.MethodPost, path+query, http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create backup = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	return stub
}

// waitUntilRunning polls until the instance is running, since a job's chained start finishes
// after the job itself does.
func waitUntilRunning(t *testing.T, db *store.DB) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		if got = stateOf(t, db); got == "running" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state = %q, want running", got)
}

// playWorld is playWorldFor on the seeded instance.
func playWorld(t *testing.T, db *store.DB, save string) {
	t.Helper()
	playWorldFor(t, db, seededInstanceID, save)
}

// playWorldFor changes instance id's world on disk as a game save would, so the next archive
// holds files no earlier one does.
func playWorldFor(t *testing.T, db *store.DB, id, save string) {
	t.Helper()
	path := filepath.Join(worldsDirOfID(t, db, id), "worlds_local", "played.txt")
	if err := os.WriteFile(path, []byte(save), 0o664); err != nil {
		t.Fatal(err)
	}
}

func archiveFiles(t *testing.T, rt *Server) []string {
	t.Helper()
	return archiveFilesOf(t, rt, seededInstanceID)
}

// settledArchiveFiles is archiveFiles once it holds want files, or as it stands after five seconds.
// An archive its job did not record is removed just after that job reports success.
func settledArchiveFiles(t *testing.T, rt *Server, want int) []string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		files := archiveFiles(t, rt)
		if len(files) == want || time.Now().After(deadline) {
			return files
		}
	}
}

func archiveFilesOf(t *testing.T, rt *Server, instanceID string) []string {
	t.Helper()
	dir := filepath.Join(rt.instances.Cfg.Data.Root, "backups", instanceID)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// waitArchiveGone waits for a pruned archive file to leave the disk. Pruning removes files in
// the job's AfterFinish, so the job reads as succeeded slightly before they are gone.
func waitArchiveGone(t *testing.T, path string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		_, err := os.Stat(path)
		if os.IsNotExist(err) {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("pruned archive %s remains on disk: %v", path, err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// Asserts a backup of a stopped instance archives, records a consistent row, and leaves the
// instance stopped without entering a transient state it never needed.
func TestBackupOfAStoppedInstanceRecordsAConsistentArchive(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	stub := postBackup(t, rt, admin, "")
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("backup job = %+v", final)
	}
	if got := stateOf(t, db); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}

	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 1 {
		t.Fatalf("catalogue has %d archives, want 1", len(page.Items))
	}
	if page.Items[0]["consistent"] != true {
		t.Error("an archive of a stopped server is not marked consistent")
	}
	if files := archiveFiles(t, rt); len(files) != 1 {
		t.Errorf("backups/ holds %v, want exactly the one archive", files)
	}
}

// Asserts the quiesced sequence of 12 §2.3 over a running server: it stops, archives, and is
// started again by the job's own resume.
func TestBackupOfARunningInstanceStopsArchivesAndStartsAgain(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, fake, admin := w.rt, w.db, w.fake, w.admin
	savesOnStop(fake)

	stub := postBackup(t, rt, admin, "")
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("backup job = %+v", final)
	}

	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 1 || page.Items[0]["consistent"] != true {
		t.Fatalf("catalogue = %v, want one consistent archive", page.Items)
	}
	waitUntilRunning(t, db)
}

// Asserts a quiesce that never saw the save line writes no archive and no row. 12 §3.4: a
// backup that degrades to a hot copy when the quiesce fails is worse than no backup, because
// the catalogue then holds a file marked consistent that is not.
func TestBackupRefusesToArchiveWhenTheSaveWasNotConfirmed(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, admin := w.rt, w.db, w.admin
	// Deliberately no "World save writing finished" in the container's log.

	stub := postBackup(t, rt, admin, "")
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("backup job = %+v, want failed", final)
	}
	if final.ErrorCode == nil || *final.ErrorCode != "backup_unverifiable" {
		t.Errorf("error_code = %v, want backup_unverifiable", final.ErrorCode)
	}

	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 0 {
		t.Errorf("the catalogue holds %d archives after a failed quiesce, want none", len(page.Items))
	}
	if files := archiveFiles(t, rt); len(files) != 0 {
		t.Errorf("backups/ holds %v after a failed quiesce, want nothing", files)
	}
	// The operator asked for a backup, not a shutdown.
	waitUntilRunning(t, db)
}

// Asserts a hot copy never stops the server, never enters a transient state, and is recorded
// as best-effort (B12).
func TestHotCopyLeavesTheServerRunningAndIsNotConsistent(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, fake, containerID, admin := w.rt, w.db, w.fake, w.containerID, w.admin

	stub := postBackup(t, rt, admin, "?mode=hot")
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("hot copy job = %+v", final)
	}
	if got := stateOf(t, db); got != "running" {
		t.Errorf("state = %q, want running throughout", got)
	}
	if c := fake.Get(containerID); c == nil || !c.Running {
		t.Error("a hot copy stopped the container")
	}

	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 1 {
		t.Fatalf("catalogue has %d archives, want 1", len(page.Items))
	}
	if page.Items[0]["consistent"] != false {
		t.Error("a hot copy of a running server is marked consistent")
	}
}

// Asserts an archive that does not verify is refused, records nothing, and is removed rather
// than left where a later operator reads it as a backup.
func TestBackupRefusesAnArchiveThatDoesNotVerify(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	// Emptied after seeding, so Archive succeeds over a world Verify will not vouch for.
	if err := os.WriteFile(
		filepath.Join(worldsDirOf(t, db), "worlds_local", "World.db"), nil, 0o664); err != nil {
		t.Fatal(err)
	}

	stub := postBackup(t, rt, admin, "")
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("backup job = %+v, want failed", final)
	}
	if final.ErrorCode == nil || *final.ErrorCode != "backup_unverifiable" {
		t.Errorf("error_code = %v, want backup_unverifiable", final.ErrorCode)
	}
	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 0 {
		t.Errorf("the catalogue holds %d archives, want none", len(page.Items))
	}
	if files := archiveFiles(t, rt); len(files) != 0 {
		t.Errorf("backups/ holds %v, want nothing: an unverified archive was left behind", files)
	}
}

// TestBackupRefusesAStoppedServerWithNoWorld asserts a backup of a stopped server whose save
// directory is empty is refused with 409 invalid_state and queues no job.
func TestBackupRefusesAStoppedServerWithNoWorld(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	removeWorldFromDisk(t, w.db)

	path := "/api/v1/instances/" + seededInstanceID + "/backups"
	rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, path, http.NoBody))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Fatalf("create backup = %d %s, want 409 invalid_state", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "no world on disk") {
		t.Errorf("body = %s, want it to say the server has no world on disk", rec.Body)
	}
	jobs, err := w.db.ListJobsForInstance(t.Context(), seededInstanceID, "", "", 10, &store.JobFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Errorf("a refused backup left jobs %+v", jobs)
	}
}

// TestABackupOfAnUnchangedWorldKeepsTheOneHoldingIt asserts a backup of a world an earlier backup
// already holds records no new archive and leaves no second file, says so, marks the earlier one
// current, and keeps it from retention, while a backup of a changed world is recorded.
func TestABackupOfAnUnchangedWorldKeepsTheOneHoldingIt(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1 WHERE id = 'inst-a'`,
	)
	first := takeBackup(t, rt, admin)

	final := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID)

	if final.Status != "succeeded" || final.Message == nil || !strings.Contains(*final.Message, "unchanged") {
		t.Fatalf("backup job = %+v, want succeeded saying the world is unchanged", final)
	}
	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 1 || page.Items[0]["id"] != first {
		t.Fatalf("catalogue = %+v, want only the first backup", page.Items)
	}
	if files := settledArchiveFiles(t, rt, 1); len(files) != 1 {
		t.Errorf("backups/ holds %v, want the first archive only", files)
	}
	if b, err := db.BackupByID(t.Context(), "inst-a", first); err != nil || b == nil || b.ConfirmedAt == nil {
		t.Errorf("first backup = %+v, %v, want it marked current", b, err)
	}

	playWorld(t, db, "played")
	if final := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); final.Status != "succeeded" {
		t.Fatalf("backup job = %+v", final)
	}
	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 1 || page.Items[0]["id"] == first {
		t.Errorf("catalogue = %+v, want the changed world's backup in place of the first", page.Items)
	}
}

// TestABackupRecordsTheWorldWhenTheMatchingArchiveIsDamaged asserts a backup of an unchanged
// world is recorded, not discarded, when the earlier backup holding it no longer has its archive
// on disk as recorded.
func TestABackupRecordsTheWorldWhenTheMatchingArchiveIsDamaged(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	first := takeBackup(t, rt, admin)
	b, err := db.BackupByID(t.Context(), "inst-a", first)
	if err != nil || b == nil {
		t.Fatalf("BackupByID(first) = %+v, %v", b, err)
	}
	if err := os.WriteFile(b.Path, []byte("damaged"), 0o640); err != nil {
		t.Fatal(err)
	}

	if final := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); final.Status != "succeeded" {
		t.Fatalf("backup job = %+v", final)
	}

	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 2 {
		t.Errorf("catalogue has %d archives, want the damaged one and a new one", len(page.Items))
	}
	if files := archiveFiles(t, rt); len(files) != 2 {
		t.Errorf("backups/ holds %v, want both archives", files)
	}
}

// Asserts repeated backups are trimmed to keep_cold, files and rows together. The cross-class
// property — that hot copies cannot evict a cold archive — is TestPruneNeverLetsHotCopies-
// EvictAColdArchive in internal/backup.
func TestBackupPrunesToTheColdRetentionCount(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 2, backup_keep_hot = 1 WHERE id = 'inst-a'`,
	)

	for i := range 4 {
		playWorld(t, db, strconv.Itoa(i))
		stub := postBackup(t, rt, admin, "")
		if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
			t.Fatalf("backup job = %+v", final)
		}
	}
	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 2 {
		t.Fatalf("catalogue has %d archives after four backups with keep_cold=2, want 2", len(page.Items))
	}
	if files := archiveFiles(t, rt); len(files) != 2 {
		t.Errorf("backups/ holds %v, want the two kept archives — pruned rows left their files", files)
	}
}

func TestPruneSelectionDoesNotDeleteBeforeTheCatalogueCommit(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1 WHERE id = ?`,
		seededInstanceID,
	)
	oldPath := seedArchive(
		t, db, root, "b-old", store.TriggerManual, true, time.Now().UTC().Add(-time.Hour),
	)
	seedArchive(t, db, root, "b-new", store.TriggerManual, true, time.Now().UTC())
	inst, err := db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil || inst == nil {
		t.Fatalf("load instance: row=%v err=%v", inst, err)
	}

	doomed, err := (&control.Pruner{DB: rt.instances.DB}).Select(t.Context(), inst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(doomed) != 1 || doomed[0].ID != "b-old" {
		t.Fatalf("selected archives = %+v, want b-old", doomed)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Errorf("retention selection removed the file before the catalogue commit: %v", err)
	}
	row, err := db.BackupByID(t.Context(), seededInstanceID, "b-old")
	if err != nil || row == nil {
		t.Errorf("retention selection changed the catalogue: row=%v err=%v", row, err)
	}
}

// Asserts safety snapshots are retained on a count of their own, so they never evict the
// operator's archives, and that the prune run and the list's prunes_next agree on it.
func TestPruneCountsSafetySnapshotsApartFromBackups(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 2 WHERE id = ?`,
		seededInstanceID,
	)
	now := time.Now().UTC()
	for i, a := range []struct{ id, trigger string }{
		{"b-new", store.TriggerScheduled},
		{"s-import", store.TriggerPreImport},
		{"s-restore", store.TriggerPreRestore},
		{"s-update", store.TriggerPreUpdate},
		{"b-mid", store.TriggerScheduled},
		{"b-old", store.TriggerManual},
	} {
		seedArchive(t, db, root, a.id, a.trigger, true, now.Add(-time.Duration(i)*time.Hour))
	}
	inst, err := db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil || inst == nil {
		t.Fatalf("load instance: row=%v err=%v", inst, err)
	}
	want := map[string]bool{"s-update": true, "b-old": true}

	doomed, err := (&control.Pruner{DB: rt.instances.DB}).Select(t.Context(), inst, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, a := range doomed {
		got[a.ID] = true
	}
	if !maps.Equal(got, want) {
		t.Errorf("prune selected %v, want the oldest snapshot and the oldest backup %v", got, want)
	}

	for _, item := range listBackupsAs(t, rt, admin, "").Items {
		id, _ := item["id"].(string)
		if marked, _ := item["prunes_next"].(bool); marked != want[id] {
			t.Errorf("%s prunes_next = %v, want %v", id, marked, want[id])
		}
	}
}

// TestPruneRanksAKeptBackupByWhenItWasLastCurrent asserts retention counts a backup a later
// archive found still current from that moment, so it outlasts newer backups of worlds since
// replaced.
func TestPruneRanksAKeptBackupByWhenItWasLastCurrent(t *testing.T) {
	t.Parallel()
	_, db, root, _, _ := backupsWorld(t)
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 2 WHERE id = ?`,
		seededInstanceID,
	)
	now := time.Now().UTC()
	seedArchive(t, db, root, "b-restored", store.TriggerManual, true, now.Add(-3*time.Hour))
	seedArchive(t, db, root, "b-older", store.TriggerManual, true, now.Add(-2*time.Hour))
	seedArchive(t, db, root, "b-newer", store.TriggerManual, true, now.Add(-time.Hour))
	seed(t, db, `UPDATE backups SET confirmed_at = ? WHERE id = 'b-restored'`, store.FormatTime(now))
	inst, err := db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil || inst == nil {
		t.Fatalf("load instance: row=%v err=%v", inst, err)
	}

	doomed, err := (&control.Pruner{DB: db}).Select(t.Context(), inst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(doomed) != 1 || doomed[0].ID != "b-older" {
		t.Errorf("prune selected %+v, want only b-older", doomed)
	}
}

func TestPruneExcludesSavedSetupBackup(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1 WHERE id = ?`,
		seededInstanceID,
	)
	now := time.Now().UTC()
	pinnedPath := seedArchive(t, db, root, "b-pinned", store.TriggerManual, true, now)
	seedArchive(t, db, root, "b-kept", store.TriggerManual, true, now.Add(-time.Hour))
	seedArchive(t, db, root, "b-old", store.TriggerManual, true, now.Add(-2*time.Hour))
	if err := db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "setup-a", InstanceID: seededInstanceID, Name: "Working before update",
		SnapshotJSON: "{}", BackupID: "b-pinned",
	}, nil); err != nil {
		t.Fatal(err)
	}
	inst, err := db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil || inst == nil {
		t.Fatalf("load instance: row=%v err=%v", inst, err)
	}
	doomed, err := (&control.Pruner{DB: rt.instances.DB}).Select(t.Context(), inst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(doomed) != 1 || doomed[0].ID != "b-old" {
		t.Fatalf("prune selected %v, want only b-old", doomed)
	}
	for _, item := range listBackupsAs(t, rt, admin, "").Items {
		if item["id"] == "b-pinned" && item["prunes_next"] != false {
			t.Errorf("linked backup marked for pruning: %v", item)
		}
	}
	if _, err := os.Stat(pinnedPath); err != nil {
		t.Fatalf("linked backup file changed: %v", err)
	}
}

func TestBackupRefusesAnUnknownMode(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, admin := w.rt, w.admin

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, backupsPath+"?mode=fast", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown mode = %d, want 400 (%s)", rec.Code, rec.Body)
	}
}

// Asserts backup_on_restart archives on the way through `stopped` and leaves the instance
// running, and that it does nothing when the instance has not opted in.
func TestRestartArchivesOnlyWhenTheInstanceOptsIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		enabled bool
		want    int
	}{
		{"opted in", true, 1},
		{"not opted in", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newBackupWorld(t, "running")
			rt, db, fake, admin := w.rt, w.db, w.fake, w.admin
			seed(t, db, `UPDATE instances SET backup_on_restart = ? WHERE id = 'inst-a'`, tc.enabled)
			savesOnStop(fake)

			rec := as(rt, admin, httptest.NewRequest(
				http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("restart = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
				t.Fatalf("restart job = %+v", final)
			}

			page := listBackupsAs(t, rt, admin, "")
			if len(page.Items) != tc.want {
				t.Fatalf("catalogue has %d archives, want %d", len(page.Items), tc.want)
			}
			if tc.want == 1 && page.Items[0]["consistent"] != true {
				t.Error("a restart archive taken after a confirmed save is not marked consistent")
			}
			waitUntilRunning(t, db)
		})
	}
}

// Asserts a restart whose stop never confirmed the save takes no archive and still starts the
// server. The archive is opportunistic; the restart is not (12 §3.4).
func TestRestartTakesNoArchiveWhenTheSaveWasNotConfirmed(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, admin := w.rt, w.db, w.admin
	seed(t, db, `UPDATE instances SET backup_on_restart = TRUE WHERE id = 'inst-a'`)
	// Deliberately no save line.

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("restart job = %+v, want succeeded: the archive is opportunistic", final)
	}

	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 0 {
		t.Errorf("the catalogue holds %d archives after an unconfirmed save, want none", len(page.Items))
	}
	waitUntilRunning(t, db)
}

// Asserts a restart whose start fails still catalogues the archive its stop took: a failed
// start is when the operator wants the pre-start world most.
func TestARestartWhoseStartFailsKeepsItsArchive(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, fake, admin := w.rt, w.db, w.fake, w.admin
	seed(t, db, `UPDATE instances SET backup_on_restart = TRUE WHERE id = 'inst-a'`)
	savesOnStop(fake)
	fake.ExitCodes = []int{1}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("restart job = %+v, want failed: the server exited at start", final)
	}

	files := archiveFiles(t, rt)
	if len(files) != 1 {
		t.Fatalf("backups/ holds %v, want the one archive the stop took", files)
	}
	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 1 {
		t.Errorf("the catalogue holds %d archives, want 1: the archive on disk was left uncatalogued",
			len(page.Items))
	}
}

// Asserts a restart whose archive fails verification still starts the server, writes no
// catalogue row, leaves no file behind, and says on the job why there is no archive. This is
// the branch the save-line case does not reach: the save was confirmed and the archive was
// taken, and it is Verify that refuses it. A restart is not opportunistic (12 §3.4), so a
// failure here costs the archive and nothing else.
func TestARestartWhoseArchiveFailsVerificationStillStartsTheServer(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, fake, admin := w.rt, w.db, w.fake, w.admin
	seed(t, db, `UPDATE instances SET backup_on_restart = TRUE WHERE id = 'inst-a'`)
	savesOnStop(fake)
	// Emptied after seeding, so Archive succeeds over a world Verify will not vouch for.
	if err := os.WriteFile(
		filepath.Join(worldsDirOf(t, db), "worlds_local", "World.db"), nil, 0o664); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "succeeded" {
		t.Fatalf("restart job = %+v, want succeeded: an unverifiable archive must not fail it", final)
	}

	if page := listBackupsAs(t, rt, admin, ""); len(page.Items) != 0 {
		t.Errorf("the catalogue holds %d archives, want none: an unverified archive was recorded",
			len(page.Items))
	}
	if files := archiveFiles(t, rt); len(files) != 0 {
		t.Errorf("backups/ holds %v, want nothing: an unverified archive was left behind", files)
	}

	var log *string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT log FROM job_runs WHERE id = ?`, stub.JobID).Scan(&log); err != nil {
		t.Fatal(err)
	}
	if log == nil || !strings.Contains(*log, "no archive was taken on this restart") {
		t.Errorf("the job log does not say why there is no archive: %v", log)
	}
	waitUntilRunning(t, db)
}

// Asserts that consistency is a claim about the world, checked against Docker, not a reading
// of instances.state. The lock excludes panel jobs; it does not exclude an operator with a
// docker CLI, and the column can say `stopped` while the server is writing (B2, B12).
func TestBackupDoesNotCallALiveWorldConsistent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, query string
		wantStatus  string
	}{
		// The default mode promises the consistent archive and cannot deliver one here: the
		// claim transaction never entered `stopping`, so nothing owes this server a restart.
		{"quiesced", "", "failed"},
		// A hot copy is a defined operation over a live world. It just cannot claim
		// consistency, whatever the column says.
		{"hot", "?mode=hot", "succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newBackupWorld(t, "stopped")
			rt, db, admin := w.rt, w.db, w.admin
			// Started behind the panel's back, between the observer's passes.
			if err := w.fake.Start(t.Context(), w.containerID); err != nil {
				t.Fatal(err)
			}

			stub := postBackup(t, rt, admin, tc.query)
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != tc.wantStatus {
				t.Fatalf("backup job = %+v, want %s", final, tc.wantStatus)
			}
			if !w.fake.Get(w.containerID).Running {
				t.Error("the container was stopped; nothing here is authorized to stop it")
			}
			if got := stateOf(t, db); got != "stopped" {
				t.Errorf("state = %q, want stopped: the observer owns that correction", got)
			}

			for _, item := range listBackupsAs(t, rt, admin, "").Items {
				if item["consistent"] == true {
					t.Error("an archive taken while the server was running is marked consistent")
				}
			}
		})
	}
}

// Asserts a world that shrank to under half between backups is flagged rather than refused,
// that retention keeps the last archive whose world passed even past the count, and that
// acknowledging the flagged archive moves that protection to it.
func TestBackupFlagsAShrunkWorldAndKeepsTheLastOneThatPassed(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1 WHERE id = 'inst-a'`,
	)
	backup := func() {
		t.Helper()
		stub := postBackup(t, rt, admin, "")
		if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
			t.Fatalf("backup job = %+v", final)
		}
	}

	backup()
	// Still above Verify's floor, so the archive is taken; under half, so it is flagged.
	if err := os.WriteFile(filepath.Join(worldsDirOf(t, db), "worlds_local", "World.db"),
		[]byte(strings.Repeat("w", 1100)), 0o664); err != nil {
		t.Fatal(err)
	}
	backup()
	backup()

	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 2 {
		t.Fatalf("catalogue has %d archives, want the newest and the last one that passed", len(page.Items))
	}
	newest, good := page.Items[0], page.Items[1]
	attention, _ := newest["world_attention"].([]any)
	if len(attention) != 1 || attention[0].(map[string]any)["code"] != "world_shrunk" {
		t.Fatalf("newest world_attention = %v, want world_shrunk", newest["world_attention"])
	}
	if got, _ := good["world_attention"].([]any); len(got) != 0 || good["prunes_next"] != false {
		t.Fatalf("the last good archive = %v, want unflagged and kept", good)
	}
	if good["world_bytes"].(float64) <= 2*newest["world_bytes"].(float64) {
		t.Errorf("world_bytes %v then %v do not describe a halving", good["world_bytes"], newest["world_bytes"])
	}

	path := backupsPath + "/" + newest["id"].(string) + "/acknowledge"
	if rec := as(rt, admin, httptest.NewRequest(http.MethodPost, path, http.NoBody)); rec.Code != http.StatusNoContent {
		t.Fatalf("acknowledge = %d, want 204 (%s)", rec.Code, rec.Body)
	}
	page = listBackupsAs(t, rt, admin, "")
	if got, _ := page.Items[0]["world_attention"].([]any); len(got) != 0 {
		t.Errorf("world_attention after acknowledging = %v, want empty", got)
	}
	if page.Items[1]["prunes_next"] != true {
		t.Error("the older archive is still protected after the newer one was acknowledged")
	}

	missing := backupsPath + "/does-not-exist/acknowledge"
	if rec := as(
		rt,
		admin,
		httptest.NewRequest(http.MethodPost, missing, http.NoBody),
	); rec.Code != http.StatusNotFound {
		t.Errorf("acknowledge of an unknown archive = %d, want 404", rec.Code)
	}
}

// Asserts the list names the archives the next consistent and the next best-effort backup would
// remove: retention runs over the whole catalogue after either, a pinned archive is never named,
// and a class with no limit keeps all of its own.
func TestListBackupsNamesWhatTheNextBackupRemoves(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	seed(
		t,
		db,
		`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 2, backup_keep_hot = 0 WHERE id = ?`,
		seededInstanceID,
	)
	now := time.Now().UTC()
	for i, a := range []struct {
		id         string
		consistent bool
	}{
		{"c-new", true}, {"c-mid", true}, {"c-pin", true}, {"c-old", true}, {"h-new", false},
	} {
		seedArchive(t, db, root, a.id, store.TriggerManual, a.consistent,
			now.Add(-time.Duration(i)*time.Hour))
	}
	if err := db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "setup-a", InstanceID: seededInstanceID, Name: "Pinned",
		SnapshotJSON: "{}", BackupID: "c-pin",
	}, nil); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, backupsPath, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("list backups = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var page struct {
		Consistent []struct {
			ID        string `json:"id"`
			CreatedAt string `json:"created_at"`
		} `json:"removed_by_next_consistent"`
		BestEffort []struct {
			ID string `json:"id"`
		} `json:"removed_by_next_best_effort"`
	}
	decodeInto(t, rec, &page)

	got := make([]string, 0, len(page.Consistent))
	for _, a := range page.Consistent {
		got = append(got, a.ID)
		if a.CreatedAt == "" {
			t.Errorf("%s names no creation time", a.ID)
		}
	}
	if want := []string{"c-mid", "c-old"}; !slices.Equal(got, want) {
		t.Errorf("next consistent backup removes %v, want %v (the pinned one stays)", got, want)
	}
	if len(page.BestEffort) != 1 || page.BestEffort[0].ID != "c-old" {
		t.Errorf("next best-effort backup removes %v, want only c-old (hot has no limit)", page.BestEffort)
	}
}

// installBuild makes build the game build the seeded server's installation holds.
func installBuild(t *testing.T, db *store.DB, build string) {
	t.Helper()
	dir := filepath.Join(filepath.Dir(worldsDirOf(t, db)), "server", "steamapps")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`"AppState" { "appid" "896660" "buildid" %q }`, build)
	if err := os.WriteFile(filepath.Join(dir, "appmanifest_896660.acf"), []byte(manifest), 0o664); err != nil {
		t.Fatal(err)
	}
}

// TestABackupRecordsTheBuildTheWorldWasPlayedWith asserts a backup records the build the server
// last ran, not one installed since, and that a restore brings back its archive's build.
func TestABackupRecordsTheBuildTheWorldWasPlayedWith(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	savesOnStop(w.fake)
	run := func() {
		t.Helper()
		for _, action := range []string{"start", "stop"} {
			rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/"+action, http.NoBody))
			var accepted jobView
			decodeInto(t, rec, &accepted)
			if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "succeeded" {
				t.Fatalf("%s job = %+v, want succeeded", action, job)
			}
		}
	}
	backUp := func(save string) (id, build string) {
		t.Helper()
		playWorld(t, db, save)
		if job := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); job.Status != "succeeded" {
			t.Fatalf("backup job = %+v", job)
		}
		b, err := db.BackupByID(t.Context(), "inst-a", newestBackupID(t, db))
		if err != nil || b == nil {
			t.Fatalf("BackupByID = %+v, %v", b, err)
		}
		return b.ID, b.GameBuild
	}

	installBuild(t, db, "100")
	run()
	installBuild(t, db, "200")
	first, build := backUp("updated, not started")
	if build != "100" {
		t.Errorf("a backup before the updated server started records build %q, want 100", build)
	}
	run()
	if _, build = backUp("played on the update"); build != "200" {
		t.Errorf("a backup after the updated server ran records build %q, want 200", build)
	}
	if job := runRestoreJob(t, rt, admin, first); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v", job)
	}
	if _, build = backUp("restored"); build != "100" {
		t.Errorf("a backup of the restored world records build %q, want its archive's 100", build)
	}
}

// TestAStartOnAnUnreadableBuildForgetsTheWorldsBuild asserts a start whose installed build is not
// a build number records it as unknown instead of keeping the one before.
func TestAStartOnAnUnreadableBuildForgetsTheWorldsBuild(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = ?`, seededInstanceID)
	installBuild(t, w.db, "public-test")

	rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, w.rt, w.admin, accepted.JobID); job.Status != "succeeded" {
		t.Fatalf("start job = %+v", job)
	}
	if got, err := w.db.WorldPlayed(t.Context(), seededInstanceID); err != nil || got.GameBuild != "" {
		t.Errorf("the world's build = %q, %v, want unknown", got.GameBuild, err)
	}
}

// TestABackupOfAnUnknownWorldVersionIsListedAsUnchecked asserts a world in a save format nothing
// measured is still archived, and is listed as unchecked with that format as the reason.
func TestABackupOfAnUnknownWorldVersionIsListedAsUnchecked(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	dir := filepath.Join(worldsDirOf(t, db), "worlds_local", seededWorldName)
	writeWorldDir(t, dir, 7, "a later save format")
	if err := os.WriteFile(filepath.Join(dir, "_main.7.ok"), []byte{43, 0, 0, 0}, 0o664); err != nil {
		t.Fatal(err)
	}

	takeBackup(t, rt, admin)

	item := listBackupsAs(t, rt, admin, "").Items[0]
	reason, _ := item["world_unchecked"].(string)
	if item["world_check"] != "unchecked" || !strings.Contains(reason, "43") {
		t.Errorf("world_check = %v with reason %q, want unchecked naming version 43", item["world_check"], reason)
	}
}

// TestSafetyCopiesAreListedAsUnchecked asserts the copy a restore takes first is listed as
// unchecked with a reason, while a backup of a sound world is listed as passed.
func TestSafetyCopiesAreListedAsUnchecked(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	id := takeBackup(t, w.rt, w.admin)
	corruptTheWorld(t, w.db)
	if job := runRestoreJob(t, w.rt, w.admin, id); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v", job)
	}

	want := map[string]string{store.TriggerManual: "passed", store.TriggerPreRestore: "unchecked"}
	items := listBackupsAs(t, w.rt, w.admin, "").Items
	if len(items) != len(want) {
		t.Fatalf("catalogue holds %d archives, want %d", len(items), len(want))
	}
	for _, item := range items {
		trigger, _ := item["trigger"].(string)
		if item["world_check"] != want[trigger] {
			t.Errorf("%s world_check = %v, want %s", trigger, item["world_check"], want[trigger])
		}
		if _, given := item["world_unchecked"].(string); given != (want[trigger] == "unchecked") {
			t.Errorf("%s world_unchecked = %v", trigger, item["world_unchecked"])
		}
	}
}

// TestListBackupsExpectsAnUncheckedBackupToRemoveNoCheckedOne asserts that while backups of a kind
// go unchecked, the list does not announce the removal of the last one whose world passed, which
// the next backup would keep. A safety copy and the other kind say nothing about the next backup.
func TestListBackupsExpectsAnUncheckedBackupToRemoveNoCheckedOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		consistent bool
		unchecked  string
		want       []string
	}{
		{"consistent backups go unchecked", true, "b-new", []string{"b-new"}},
		{"best-effort backups go unchecked", false, "b-new", []string{"b-new"}},
		{"only the safety copy is unchecked", true, "s-new", []string{"b-new", "b-passed"}},
		{"only the other kind is unchecked", true, "other", []string{"b-new", "b-passed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, root, admin, _ := backupsWorld(t)
			seed(
				t,
				db,
				`UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1, backup_keep_hot = 1 WHERE id = ?`,
				seededInstanceID,
			)
			now := time.Now().UTC()
			seedArchive(t, db, root, "s-new", store.TriggerPreUpdate, true, now)
			seedArchive(t, db, root, "other", store.TriggerManual, !tc.consistent, now.Add(-time.Hour))
			seedArchive(t, db, root, "b-new", store.TriggerManual, tc.consistent, now.Add(-2*time.Hour))
			seedArchive(t, db, root, "b-passed", store.TriggerManual, tc.consistent, now.Add(-3*time.Hour))
			seed(t, db, `UPDATE backups SET world_unchecked = 'Version 43.' WHERE id = ?`, tc.unchecked)

			rec := as(rt, admin, httptest.NewRequest(http.MethodGet, backupsPath, http.NoBody))
			type removal struct {
				ID string `json:"id"`
			}
			var page struct {
				Consistent []removal `json:"removed_by_next_consistent"`
				BestEffort []removal `json:"removed_by_next_best_effort"`
			}
			decodeInto(t, rec, &page)
			removed := page.BestEffort
			if tc.consistent {
				removed = page.Consistent
			}
			got := make([]string, 0, len(removed))
			for _, a := range removed {
				got = append(got, a.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the next backup is said to remove %v, want %v", got, tc.want)
			}
		})
	}
}

// TestAKeptBackupOutlastsRetentionAndDeletion asserts a kept backup uses no slot of the count, is
// not announced for removal, survives the next backup and cannot be deleted until it is no longer
// kept, and that each change is in the audit log.
func TestAKeptBackupOutlastsRetentionAndDeletion(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	seed(t, db, `UPDATE instances SET backup_keep_daily = 0, backup_keep_weekly = 0, backup_keep_cold = 1`)
	kept := takeBackup(t, rt, admin)
	send := func(method, body string) int {
		t.Helper()
		return as(rt, admin, httptest.NewRequest(method, backupsPath+"/"+kept, strings.NewReader(body))).Code
	}

	for body, want := range map[string]int{`{}`: 422, `{"kept":"yes"}`: 400, `{"kept":true}`: 204} {
		if got := send(http.MethodPatch, body); got != want {
			t.Fatalf("PATCH %s = %d, want %d", body, got, want)
		}
	}
	for _, save := range []string{"second", "third"} {
		playWorld(t, db, save)
		if job := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); job.Status != "succeeded" {
			t.Fatalf("backup job = %+v", job)
		}
	}
	items := listBackupsAs(t, rt, admin, "").Items
	if len(items) != 2 || items[1]["id"] != kept || items[1]["kept"] != true || items[1]["prunes_next"] != false {
		t.Fatalf("catalogue = %v, want the newest and %s, kept", items, kept)
	}
	if got := send(http.MethodDelete, ""); got != http.StatusConflict {
		t.Fatalf("DELETE of a kept backup = %d, want 409", got)
	}
	if files := archiveFiles(t, rt); len(files) != 2 {
		t.Errorf("backups/ holds %v, want both archives", files)
	}

	if got := send(http.MethodPatch, `{"kept":false}`); got != http.StatusNoContent {
		t.Fatalf("PATCH to stop keeping = %d, want 204", got)
	}
	if got := send(http.MethodDelete, ""); got != http.StatusNoContent {
		t.Errorf("DELETE once no longer kept = %d, want 204", got)
	}
	rows := auditRecordsFor(t, db, "instances.backups.keep")
	if len(rows) != 2 {
		t.Errorf("audit rows = %d, want one for each change", len(rows))
	}
}

// TestRetentionKeepsYesterdaysBackup asserts a backup job and the list's announcement both count
// the backup being made as today's, so it uses no daily slot and yesterday's stays.
func TestRetentionKeepsYesterdaysBackup(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET backup_keep_daily = 1, backup_keep_weekly = 0, backup_keep_cold = 1`)
	root := w.rt.instances.Cfg.Data.Root
	now := time.Now().UTC()
	seedArchive(t, w.db, root, "today", store.TriggerManual, true, now)
	seedArchive(t, w.db, root, "yesterday", store.TriggerManual, true, now.AddDate(0, 0, -1))
	seedArchive(t, w.db, root, "before", store.TriggerManual, true, now.AddDate(0, 0, -2))

	t.Cleanup(func() {
		if t.Failed() && time.Now().UTC().YearDay() != now.YearDay() {
			t.Log("midnight UTC passed during the test, which makes today's backup yesterday's")
		}
	})

	var page struct {
		Removed []struct {
			ID string `json:"id"`
		} `json:"removed_by_next_consistent"`
	}
	decodeInto(t, as(w.rt, w.admin, httptest.NewRequest(http.MethodGet, backupsPath, http.NoBody)), &page)
	if len(page.Removed) != 2 || page.Removed[0].ID != "today" || page.Removed[1].ID != "before" {
		t.Errorf("the next backup is said to remove %v, want today and before", page.Removed)
	}
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != "succeeded" {
		t.Fatalf("backup job = %+v", job)
	}
	items := listBackupsAs(t, w.rt, w.admin, "").Items
	if len(items) != 2 || items[1]["id"] != "yesterday" {
		t.Errorf("catalogue = %v, want the new backup and yesterday's", items)
	}
}

// TestBackupsStateWhatTheirWorldWasSavedBy asserts a backup and a safety copy carry their world's save
// version and the game version it was last played with, and null for what is not known.
func TestBackupsStateWhatTheirWorldWasSavedBy(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = ?`, seededInstanceID)
	id := takeBackup(t, w.rt, w.admin)
	corruptTheWorld(t, w.db)
	if job := runRestoreJob(t, w.rt, w.admin, id); job.Status != "succeeded" {
		t.Fatalf("restore job = %+v", job)
	}
	list := func() map[string]map[string]any {
		t.Helper()
		out := map[string]map[string]any{}
		for _, item := range listBackupsAs(t, w.rt, w.admin, "").Items {
			trigger, _ := item["trigger"].(string)
			out[trigger] = item
		}
		if len(out) != 2 {
			t.Fatalf("backups = %v, want one manual and one safety copy", out)
		}
		return out
	}
	for trigger, item := range list() {
		if item["world_version"] != 37.0 || item["game_version"] != nil {
			t.Errorf("%s: world_version = %v, game_version = %v, want 37 and null",
				trigger, item["world_version"], item["game_version"])
		}
	}

	if err := w.db.SaveGameBuild(t.Context(), &store.GameBuild{
		BuildID: "100", GameVersion: "0.221.12", WorldVersion: 37, NetworkVersion: 36, Downloaded: true,
	}); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE backups SET world_version = 0 WHERE id = ?`, id)
	got := list()[store.TriggerManual]
	if got["world_version"] != nil || got["game_version"] != "0.221.12" {
		t.Errorf("world_version = %v, game_version = %v, want null and 0.221.12",
			got["world_version"], got["game_version"])
	}
}
