package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

func restorePath(backupID string) string { return backupsPath + "/" + backupID + "/restore" }

// worldFiles reads the live world back as a map, so a restore can be compared byte for byte
// against what the archive held.
func worldFiles(t *testing.T, db *store.DB) map[string]string {
	t.Helper()
	dir := filepath.Join(worldsDirOf(t, db), "worlds_local")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(data)
	}
	return out
}

// takeBackup runs a real backup job and returns the catalogue id of the archive it wrote, so
// a restore test starts from an archive the panel itself produced.
func takeBackup(t *testing.T, rt *Server, admin *store.User) string {
	t.Helper()
	stub := postBackup(t, rt, admin, "")
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("backup job = %+v", final)
	}
	page := listBackupsAs(t, rt, admin, "")
	if len(page.Items) != 1 {
		t.Fatalf("catalogue has %d archives, want 1", len(page.Items))
	}
	id, _ := page.Items[0]["id"].(string)
	return id
}

func postRestore(t *testing.T, rt *Server, u *store.User, backupID string) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, restorePath(backupID), http.NoBody))
}

// runRestoreJob submits a restore and waits for it, returning the finished job.
func runRestoreJob(t *testing.T, rt *Server, u *store.User, backupID string) jobView {
	t.Helper()
	rec := postRestore(t, rt, u, backupID)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	return waitJob(t, rt, u, stub.JobID)
}

// corruptTheWorld overwrites the live save with something no server could load, which is the
// situation a restore exists for. It is large enough to pass a restore's size floors, so the
// restore that replaces it can be undone.
func corruptTheWorld(t *testing.T, db *store.DB) {
	t.Helper()
	path := filepath.Join(worldsDirOf(t, db), "worlds_local", seededWorldName+".db")
	if err := os.WriteFile(path, bytes.Repeat([]byte("corrupt "), 200), 0o664); err != nil {
		t.Fatal(err)
	}
}

// backupsWithTrigger reports the catalogue ids carrying one trigger value.
func backupsWithTrigger(t *testing.T, rt *Server, admin *store.User, trigger string) []string {
	t.Helper()
	var out []string
	for _, item := range listBackupsAs(t, rt, admin, "").Items {
		if item["trigger"] == trigger {
			id, _ := item["id"].(string)
			out = append(out, id)
		}
	}
	return out
}

// Asserts a world deliberately corrupted comes back byte-identical to what the archive held,
// with no manual filesystem work anywhere in the path.
func TestRestoreBringsTheArchivedWorldBackByteForByte(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	before := worldFiles(t, db)
	corruptTheWorld(t, db)

	if final := runRestoreJob(t, rt, admin, backupID); final.Status != "succeeded" {
		t.Fatalf("restore job = %+v", final)
	}
	if got := worldFiles(t, db); !equalFiles(got, before) {
		t.Errorf("world after restore = %v, want the archived world", keysOf(got))
	}
	if got := stateOf(t, db); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
}

func equalFiles(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for name, body := range want {
		if got[name] != body {
			return false
		}
	}
	return true
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Asserts the swap leaves neither staging directory behind: a stray worlds_local.new sits
// inside the savedir the container binds.
func TestRestoreLeavesNoStagingDirectoryBehind(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	if final := runRestoreJob(t, rt, admin, backupID); final.Status != "succeeded" {
		t.Fatalf("restore job = %+v", final)
	}

	for _, leftover := range []string{"worlds_local.new", "worlds_local.old"} {
		path := filepath.Join(worldsDirOf(t, db), leftover)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived the restore", leftover)
		}
	}
}

// Asserts the mandatory pre-restore snapshot is in the catalogue after a restore that worked.
func TestRestoreSnapshotsTheWorldItReplaces(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	playWorld(t, db, "played since the backup")
	final := runRestoreJob(t, rt, admin, backupID)
	if final.Status != "succeeded" {
		t.Fatalf("restore job = %+v", final)
	}

	snaps := backupsWithTrigger(t, rt, admin, store.TriggerPreRestore)
	if len(snaps) != 1 {
		t.Fatalf("catalogue holds %d pre_restore archives, want 1", len(snaps))
	}
	if final.SnapshotBackupID == nil || *final.SnapshotBackupID != snaps[0] {
		t.Errorf("job snapshot_backup_id = %v, want the pre_restore archive %s",
			final.SnapshotBackupID, snaps[0])
	}
}

// TestRestoringAgainKeepsTheBackupHoldingTheWorld asserts a restore over a world an existing
// backup holds, such as the second of two restores with no play between them, keeps that backup
// as the copy of the world it replaces: no pre_restore archive is recorded or left on disk.
func TestRestoringAgainKeepsTheBackupHoldingTheWorld(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	for range 2 {
		final := runRestoreJob(t, rt, admin, backupID)
		if final.Status != "succeeded" {
			t.Fatalf("restore job = %+v", final)
		}
		if final.SnapshotBackupID == nil || *final.SnapshotBackupID != backupID {
			t.Errorf("job snapshot_backup_id = %v, want the backup holding the world %s",
				final.SnapshotBackupID, backupID)
		}
	}

	if snaps := backupsWithTrigger(t, rt, admin, store.TriggerPreRestore); len(snaps) != 0 {
		t.Errorf("catalogue holds %d pre_restore archives, want none", len(snaps))
	}
	if files := settledArchiveFiles(t, rt, 1); len(files) != 1 {
		t.Errorf("backups/ holds %v, want the restored archive only", files)
	}
	if b, err := db.BackupByID(
		t.Context(),
		seededInstanceID,
		backupID,
	); err != nil || b == nil ||
		b.ConfirmedAt == nil {
		t.Errorf("restored backup = %+v, %v, want it marked current", b, err)
	}
}

// TestRestoreOverAnEmptySaveDirectoryArchivesNothing keeps an empty archive out of the backup
// list: one with no world in it looks restorable and would restore nothing.
func TestRestoreOverAnEmptySaveDirectoryArchivesNothing(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	dir := filepath.Join(worldsDirOf(t, db), "worlds_local")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}

	if final := runRestoreJob(t, rt, admin, backupID); final.Status != "succeeded" {
		t.Fatalf("restore job = %+v", final)
	}
	if snaps := backupsWithTrigger(t, rt, admin, store.TriggerPreRestore); len(snaps) != 0 {
		t.Errorf("catalogue holds %d pre_restore archives of an empty save directory, want none", len(snaps))
	}
}

// seedUnrestorableArchive writes an archive that verifies — the pair is in it, at a plausible
// size — but carries no world under worlds_local/, so it fails at staging rather than at the
// check. That is the failure that has to happen after the snapshot has been taken.
func seedUnrestorableArchive(t *testing.T, db *store.DB, root string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{
		"stray/" + seededWorldName + ".db":  dbBytes(),
		"stray/" + seededWorldName + ".fwl": fwlBytes(37, seededWorldName),
	} {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o664, Size: int64(len(body)), Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "backups", "inst-a")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "stray.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o664); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `INSERT INTO backups
		(id, instance_id, path, size_bytes, sha256, world_name, trigger, consistent, created_at)
		VALUES ('b-stray', 'inst-a', ?, ?, 'abc123', ?, 'manual', 1, ?)`,
		path, buf.Len(), seededWorldName, store.Now())
	return "b-stray"
}

// Asserts a restore that fails after its snapshot parks the instance in error, leaves the
// world it was replacing untouched, and keeps the snapshot in the catalogue (B7).
func TestRestoreThatFailsParksInErrorWithItsSnapshotKept(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	root := rt.instances.Cfg.Data.Root

	before := worldFiles(t, db)
	backupID := seedUnrestorableArchive(t, db, root)

	final := runRestoreJob(t, rt, admin, backupID)
	if final.Status != "failed" {
		t.Fatalf("restore job = %+v, want failed", final)
	}
	if got := stateOf(t, db); got != "error" {
		t.Errorf("state = %q, want error (B7)", got)
	}
	if got := worldFiles(t, db); !equalFiles(got, before) {
		t.Error("a failed restore changed the world it was replacing")
	}
	if snaps := backupsWithTrigger(t, rt, admin, store.TriggerPreRestore); len(snaps) != 1 {
		t.Errorf("catalogue holds %d pre_restore archives after a failure, want 1", len(snaps))
	}
}

// Asserts no start is ever chained off a restore, on the succeeding path or the failing one:
// the operator looks at the world that came back before players do (B7, 12 §9.3).
func TestRestoreNeverStartsTheServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		seed  func(t *testing.T, w backupWorld) string
		state string
	}{
		{"succeeded", func(t *testing.T, w backupWorld) string {
			return takeBackup(t, w.rt, w.admin)
		}, "stopped"},
		{"failed", func(t *testing.T, w backupWorld) string {
			return seedUnrestorableArchive(t, w.db, w.rt.instances.Cfg.Data.Root)
		}, "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newBackupWorld(t, "stopped")
			backupID := tt.seed(t, w)

			runRestoreJob(t, w.rt, w.admin, backupID)

			if got := stateOf(t, w.db); got != tt.state {
				t.Errorf("state = %q, want %q", got, tt.state)
			}
			for _, j := range jobsOfKind(t, w.db, "start") {
				t.Errorf("a start job was submitted after a restore: %s", j)
			}
		})
	}
}

// jobsOfKind reports the ids of every job row of one kind.
func jobsOfKind(t *testing.T, db *store.DB, kind string) []string {
	t.Helper()
	rows, err := db.Reader.QueryContext(t.Context(), `SELECT id FROM job_runs WHERE kind = ?`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Asserts a restore of a running instance is refused and the server keeps running: the world
// it would replace is the one players are in (12 §3.1).
func TestRestoreOfARunningInstanceIsRefused(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	backupID := takeBackup(t, rt, admin)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = ?`, seededInstanceID)

	rec := postRestore(t, rt, admin, backupID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("restore of a running instance = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "instance_must_be_stopped" {
		t.Errorf("code = %q, want instance_must_be_stopped", got)
	}
	if got := stateOf(t, db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
}

// postRestoreBody posts a restore of backupID with a JSON body.
func postRestoreBody(
	t *testing.T,
	rt *Server,
	u *store.User,
	backupID string,
	body map[string]any,
) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, restorePath(backupID), jsonBody(t, body)))
}

// runningBackupWorld is a running instance with one backup of its world, taken by a real
// backup job, whose world is then corrupted. before is the world the backup holds.
func runningBackupWorld(t *testing.T) (w backupWorld, backupID string, before map[string]string) {
	t.Helper()
	w = newBackupWorld(t, "running")
	savesOnStop(w.fake)
	backupID = takeBackup(t, w.rt, w.admin)
	waitUntilRunning(t, w.db)
	before = worldFiles(t, w.db)
	corruptTheWorld(t, w.db)
	return w, backupID, before
}

// Asserts a restore asked to stop a running server stops it, restores the backup and starts it
// again, as one stop_and_restore job.
func TestStopAndRestoreOfARunningServer(t *testing.T) {
	t.Parallel()
	w, backupID, before := runningBackupWorld(t)

	rec := postRestoreBody(t, w.rt, w.admin, backupID, map[string]any{"stop": true, "start": true})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if stub.Kind != "stop_and_restore" {
		t.Errorf("kind = %q, want stop_and_restore", stub.Kind)
	}
	final := waitJob(t, w.rt, w.admin, stub.JobID)
	if final.Status != "succeeded" {
		t.Fatalf("stop_and_restore job = %+v", final)
	}
	if final.SnapshotBackupID == nil {
		t.Error("stop_and_restore job names no snapshot; it carries its restore step's")
	}
	if got := worldFiles(t, w.db); !equalFiles(got, before) {
		t.Errorf("world after restore = %v, want the archived world", keysOf(got))
	}
	if got := stateOf(t, w.db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
	if got := len(jobsOfKind(t, w.db, "restore")); got != 1 {
		t.Errorf("restore jobs = %d, want 1", got)
	}
}

// Asserts a stop that never confirms the world was saved ends the job before the restore, so
// neither the world nor its pre-restore archive comes from a world the game may have left torn.
func TestStopAndRestoreRestoresNothingAfterAnUnsavedStop(t *testing.T) {
	t.Parallel()
	w, backupID, _ := runningBackupWorld(t)
	w.fake.OnStop = nil
	preRestores := len(backupsWithTrigger(t, w.rt, w.admin, store.TriggerPreRestore))

	rec := postRestoreBody(t, w.rt, w.admin, backupID, map[string]any{"stop": true, "start": true})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, w.rt, w.admin, stub.JobID)
	if final.Status != "failed" || deref(final.ErrorCode) != "backup_unverifiable" {
		t.Fatalf("stop_and_restore = %s %q, want failed backup_unverifiable", final.Status, deref(final.ErrorCode))
	}
	if n := len(jobsOfKind(t, w.db, "restore")); n != 0 {
		t.Errorf("%d restore jobs after an unsaved stop, want 0", n)
	}
	if got := len(backupsWithTrigger(t, w.rt, w.admin, store.TriggerPreRestore)); got != preRestores {
		t.Errorf("pre_restore archives = %d, want %d", got, preRestores)
	}
	if got := stateOf(t, w.db); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
}

// Asserts a failed restore after the stop starts nothing, so the server stays parked for a
// person to check.
func TestStopAndRestoreStartsNothingAfterAFailedRestore(t *testing.T) {
	t.Parallel()
	w, _, _ := runningBackupWorld(t)
	starts := len(jobsOfKind(t, w.db, "start"))
	backupID := seedUnrestorableArchive(t, w.db, w.rt.instances.Cfg.Data.Root)

	rec := postRestoreBody(t, w.rt, w.admin, backupID, map[string]any{"stop": true, "start": true})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "failed" {
		t.Fatalf("stop_and_restore job = %+v, want failed", final)
	}
	if got := stateOf(t, w.db); got != "error" {
		t.Errorf("state = %q, want error", got)
	}
	if got := len(jobsOfKind(t, w.db, "start")); got != starts {
		t.Errorf("start jobs = %d, want %d: nothing starts after a failed restore", got, starts)
	}
}

// Asserts stopping a running server for a restore needs the right to stop it, besides the right
// to restore.
func TestStopAndRestoreNeedsTheRightToStop(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	backupID := takeBackup(t, w.rt, w.admin)
	seed(t, w.db, `UPDATE instances SET state = 'running' WHERE id = ?`, seededInstanceID)
	seed(t, w.db, `UPDATE instance_grants SET role = 'viewer', perms = '["backups.restore"]'
		WHERE user_id = 'u-member' AND instance_id = ?`, seededInstanceID)

	rec := postRestoreBody(t, w.rt, w.member, backupID, map[string]any{"stop": true})
	if rec.Code != http.StatusForbidden {
		t.Errorf("stop without instance.stop = %d, want 403 (%s)", rec.Code, rec.Body)
	}
	if got := stateOf(t, w.db); got != "running" {
		t.Errorf("state = %q, want running", got)
	}
}

// seedInterruptedSwap puts the instance's worlds directory into one of the states the two
// renames can be interrupted in, each directory carrying a marker naming it.
func seedInterruptedSwap(t *testing.T, db *store.DB, present ...string) string {
	t.Helper()
	root := worldsDirOf(t, db)
	for _, name := range present {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "marker"), []byte(name), 0o664); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Asserts a restore the panel was killed in the middle of is resolved to one world on the next
// boot, that the instance is parked in `error` rather than started, and that the world is recorded as
// played on what its own backup says exactly when it is the restored one.
func TestRecoverResolvesAnInterruptedRestoreSwap(t *testing.T) {
	t.Parallel()
	// staged marks the `.new` tree the way the restore job does once it has verified it, which
	// is what recovery reads. A row without it is a staging a crash cut in half.
	tests := []struct {
		name    string
		present []string
		staged  bool
		want    string
		build   string
	}{
		{"between the two renames", []string{"worlds_local.old", "worlds_local.new"}, true, "worlds_local.new", "90"},
		{"before either rename", []string{"worlds_local", "worlds_local.new"}, true, "worlds_local", "100"},
		{"after the second rename", []string{"worlds_local", "worlds_local.old"}, false, "worlds_local", "90"},
		{"staging cut in half", []string{"worlds_local.old", "worlds_local.new"}, false, "worlds_local.old", "100"},
		{"into a server with no world", []string{"worlds_local.new"}, true, "worlds_local.new", "90"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, fake := supervisorWorld(t)
			seedInstance(t, rt, db, fake, "restoring")
			root := seedInterruptedSwap(t, db, tt.present...)
			if tt.staged {
				if err := backup.MarkStaged(filepath.Join(root, "worlds_local")); err != nil {
					t.Fatal(err)
				}
			}
			seedStaleJob(t, db, "restore", "staged", `{"backup_id":"b-1"}`)
			seedPlayedBackup(t, db)

			if err := rt.supervisor.Recover(t.Context()); err != nil {
				t.Fatalf("Recover: %v", err)
			}
			wantPlayedOn(t, db, tt.build)

			data, err := os.ReadFile(filepath.Join(root, "worlds_local", "marker"))
			if err != nil {
				t.Fatalf("no world under worlds_local after recovery: %v", err)
			}
			if string(data) != tt.want {
				t.Errorf("worlds_local holds %q, want %q", data, tt.want)
			}
			for _, leftover := range []string{"worlds_local.new", "worlds_local.old"} {
				if _, err := os.Stat(filepath.Join(root, leftover)); !os.IsNotExist(err) {
					t.Errorf("%s survived recovery", leftover)
				}
			}
			if got := stateOf(t, db); got != "error" {
				t.Errorf("state = %q, want error (B7)", got)
			}
			for _, j := range jobsOfKind(t, db, "start") {
				t.Errorf("recovery started a server after an interrupted restore: %s", j)
			}
		})
	}
}

// A restore into an instance that has no world yet has no live directory while the archive is
// being unpacked, so a crash mid-extraction leaves a staged tree with nothing beside it. By
// directory shape alone that is indistinguishable from a staging the panel finished, and
// publishing it hands the server a truncated world and reports a recovery (ADR-177).
func TestRecoveryDiscardsAStagingItCannotShowIsComplete(t *testing.T) {
	t.Parallel()
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "restoring")
	root := seedInterruptedSwap(t, db, "worlds_local.new")
	seedStaleJob(t, db, "restore", "staged", `{"backup_id":"b-1"}`)

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if _, err := os.Stat(filepath.Join(root, "worlds_local")); !os.IsNotExist(err) {
		t.Error("an unfinished extraction was published as the instance's world")
	}
	if _, err := os.Stat(filepath.Join(root, "worlds_local.new")); !os.IsNotExist(err) {
		t.Error("the unfinished extraction survived recovery")
	}
	if got := stateOf(t, db); got != "error" {
		t.Errorf("state = %q, want error (B7)", got)
	}
}

// Asserts that crash recovery leaves an interrupted swap exactly as it found it when the
// container is running. Recovery runs before reconciliation, so the row is not yet parked, and
// an `error` row does not contain a process: a rename under a live server is the same
// unrecoverable move the restore runner itself refuses (B7, 12 §9.4).
func TestRecoveryLeavesAnInterruptedSwapAloneWhileTheServerRuns(t *testing.T) {
	t.Parallel()
	rt, db, fake := supervisorWorld(t)
	containerID := seedInstance(t, rt, db, fake, "restoring")
	root := seedInterruptedSwap(t, db, "worlds_local.old", "worlds_local.new")
	seedStaleJob(t, db, "restore", "staged", `{"backup_id":"b-1"}`)
	// Started behind the panel's back, before the panel came up.
	if err := fake.Start(t.Context(), containerID); err != nil {
		t.Fatal(err)
	}

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	for _, evidence := range []string{"worlds_local.old", "worlds_local.new"} {
		if _, err := os.Stat(filepath.Join(root, evidence)); err != nil {
			t.Errorf("%s was resolved away under a running server: %v", evidence, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "worlds_local")); !os.IsNotExist(err) {
		t.Error("recovery published a world while the server was running")
	}
}

// Asserts a restore in flight cannot be cancelled: it replaces a world, and there is no
// interruptible half of that (12 §8).
func TestRestoreIsNeverCancellable(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin
	jobID := seedStaleJob(t, db, "restore", "staged", `{"backup_id":"b-1"}`)
	seed(t, db, `UPDATE job_runs SET lease_owner = ? WHERE id = ?`,
		rt.instances.Engine.Owner(), jobID)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/jobs/"+jobID+"/cancel", http.NoBody))
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel of a running restore = %d, want 409 (%s)", rec.Code, rec.Body)
	}
}

// TestRestoreRefusesAWorldThatIsRunningInDocker is B7 at the boundary that actually decides it.
// The state column and the instance lock both say the server is down; neither can say anything
// about a container `unless-stopped` brought back after a host reboot, or one an operator
// started with a docker CLI. Renaming a world out from under a running server is unrecoverable,
// so the runner asks Docker rather than the database.
func TestRestoreRefusesAWorldThatIsRunningInDocker(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	rt, db, admin := w.rt, w.db, w.admin

	backupID := takeBackup(t, rt, admin)
	corruptTheWorld(t, db)
	corrupted := worldFiles(t, db)

	// Started behind the panel's back: the row still reads `stopped`.
	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}

	final := runRestoreJob(t, rt, admin, backupID)
	if final.Status == "succeeded" {
		t.Fatal("restore succeeded over a running server")
	}
	if final.ErrorCode == nil || *final.ErrorCode != "instance_must_be_stopped" {
		t.Errorf("error_code = %q, want instance_must_be_stopped", deref(final.ErrorCode))
	}
	if got := worldFiles(t, db); !equalFiles(got, corrupted) {
		t.Error("the world on disk was replaced while the server was running")
	}
	if got := backupsWithTrigger(t, rt, admin, store.TriggerPreRestore); len(got) != 0 {
		t.Errorf("catalogued %d pre_restore archives of a live world, want none", len(got))
	}
}

// seedPlayedBackup records backup b-1 of inst-a, of a world played on build 90, on an instance whose own
// world was last played on build 100.
func seedPlayedBackup(t *testing.T, db *store.DB) {
	t.Helper()
	if err := db.CreateBackup(t.Context(), &store.Backup{
		ID: "b-1", InstanceID: "inst-a", Path: filepath.Join(t.TempDir(), "b-1.tar.gz"), SHA256: "b-1",
		WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
	}); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE backups SET game_build = '90', mods_fingerprint = 'mods on 90' WHERE id = 'b-1'`)
	seed(t, db, `UPDATE instances SET world_game_build = '100', world_mods_fingerprint = 'mods on 100'
		WHERE id = 'inst-a'`)
}

// wantPlayedOn fails unless inst-a's world is recorded as last played on build, with the mods seedPlayedBackup
// gave that build.
func wantPlayedOn(t *testing.T, db *store.DB, build string) {
	t.Helper()
	got, err := db.WorldPlayed(t.Context(), "inst-a")
	if want := (store.WorldPlayed{ModsFingerprint: "mods on " + build, GameBuild: build}); err != nil || got != want {
		t.Errorf("the world is recorded as played with %+v, %v, want %+v", got, err, want)
	}
}

// TestRecoveryForgetsTheOldWorldWhenTheBackupIsGone asserts a restored world whose backup is no longer listed
// is not recorded as played with what the replaced one was.
func TestRecoveryForgetsTheOldWorldWhenTheBackupIsGone(t *testing.T) {
	t.Parallel()
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "restoring")
	seedInterruptedSwap(t, db, "worlds_local", "worlds_local.old")
	seedStaleJob(t, db, "restore", "staged", `{"backup_id":"gone"}`)
	seedPlayedBackup(t, db)

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got, err := db.WorldPlayed(t.Context(), "inst-a"); err != nil || got.GameBuild != "" ||
		got.ModsFingerprint == "mods on 100" {
		t.Errorf("the world is recorded as played with %+v, %v, want nothing of the replaced one", got, err)
	}
}

// TestRecoveryLeavesFoldersARestoreDidNotMake asserts a restore stopped before its first checkpoint, which
// had moved nothing, does not cost a copy somebody keeps beside the worlds folder.
func TestRecoveryLeavesFoldersARestoreDidNotMake(t *testing.T) {
	t.Parallel()
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "restoring")
	root := seedInterruptedSwap(t, db, "worlds_local", "worlds_local.old")
	seedStaleJob(t, db, "restore", "", `{"backup_id":"b-1"}`)
	seedPlayedBackup(t, db)

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got, want := namesIn(t, root), []string{"worlds_local", "worlds_local.old"}; !slices.Equal(got, want) {
		t.Errorf("worlds holds %v, want %v", got, want)
	}
	wantPlayedOn(t, db, "100")
}

// TestRecoverySaysWhereAWorldStaysSetAside asserts the job of a restore whose worlds folder recovery could
// not put back names the folder to rename.
func TestRecoverySaysWhereAWorldStaysSetAside(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	rt, db, fake := supervisorWorld(t)
	seedInstance(t, rt, db, fake, "restoring")
	root := seedInterruptedSwap(t, db, "worlds_local.old")
	jobID := seedStaleJob(t, db, "restore", "staged", `{"backup_id":"b-1"}`)
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o775) })

	if err := rt.supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	var reason string
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT error FROM job_runs WHERE id = ?`, jobID).
		Scan(&reason); err != nil || !strings.Contains(reason, "worlds_local.old") {
		t.Errorf("the job's error = %q, %v, want it to name the folder", reason, err)
	}
	if got := stateOf(t, db); got != "error" {
		t.Errorf("state = %q, want error", got)
	}
}

// TestRestoreRecordsItsBackupAndItsWorldAtOnce asserts the backup of the replaced world is listed by the
// restore's first checkpoint, and what the restored world was played with by the end of the job, before the
// job's own finish step: a panel stopped in between keeps both.
func TestRestoreRecordsItsBackupAndItsWorldAtOnce(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	backupID := takeBackup(t, w.rt, w.admin)
	corruptTheWorld(t, w.db)
	seed(t, w.db, `UPDATE backups SET game_build = '90' WHERE id = ?`, backupID)
	seed(t, w.db, `UPDATE instances SET world_game_build = '100' WHERE id = 'inst-a'`)
	seed(t, w.db, `CREATE TABLE seen (line TEXT)`)
	seed(t, w.db, `CREATE TRIGGER backed_up AFTER UPDATE OF checkpoint ON job_runs
		WHEN NEW.kind = 'restore' AND NEW.checkpoint = 'pre_backup_taken' BEGIN INSERT INTO seen
		SELECT 'backups ' || count(*) FROM backups WHERE trigger = 'pre_restore' AND id = NEW.snapshot_backup_id; END`)
	seed(t, w.db, `CREATE TRIGGER ended AFTER UPDATE OF status ON job_runs
		WHEN NEW.kind = 'restore' AND NEW.status = 'succeeded' BEGIN INSERT INTO seen
		SELECT 'build ' || world_game_build FROM instances WHERE id = 'inst-a'; END`)

	if final := runRestoreJob(t, w.rt, w.admin, backupID); final.Status != "succeeded" {
		t.Fatalf("restore = %+v", final)
	}
	var seen string
	if err := w.db.Reader.QueryRowContext(t.Context(), `SELECT group_concat(line) FROM seen`).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if seen != "backups 1,build 90" {
		t.Errorf("recorded along the way = %q, want the backup, then the build", seen)
	}
}

// TestRestoreWorksWhenTheReplacedWorldsCannotBeDeleted asserts a restore that put the worlds in place succeeds
// and names what it could not delete, and that the next one, also a queued one, is refused until that is gone.
func TestRestoreWorksWhenTheReplacedWorldsCannotBeDeleted(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	w := newBackupWorld(t, "stopped")
	backupID := takeBackup(t, w.rt, w.admin)
	want := worldFiles(t, w.db)
	corruptTheWorld(t, w.db)
	root := worldsDirOf(t, w.db)
	if err := os.MkdirAll(filepath.Join(root, "worlds_local", "locked", "inside"), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "worlds_local", "locked"), 0o555); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(root, "worlds_local.old")
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(left, "locked"), 0o775) })

	final := runRestoreJob(t, w.rt, w.admin, backupID)
	if final.Status != "succeeded" || !strings.Contains(deref(final.Message), "worlds_local.old") {
		t.Errorf("restore = %s %q %q, want success naming what is left",
			final.Status, deref(final.Message), deref(final.Error))
	}
	if got := worldFiles(t, w.db); !equalFiles(got, want) {
		t.Errorf("world after restore = %v, want the archived one", keysOf(got))
	}

	if rec := postRestore(t, w.rt, w.admin, backupID); rec.Code != http.StatusConflict {
		t.Errorf("the next restore = %d %s, want 409", rec.Code, rec.Body)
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
	final = waitJob(t, w.rt, w.admin, job.ID)
	if final.Status != "failed" || !strings.Contains(deref(final.Error), "worlds_local.old is in the way") {
		t.Errorf("a restore queued anyway = %s %q, want a refusal naming the folder", final.Status, deref(final.Error))
	}
	if got := stateOf(t, w.db); got != "stopped" {
		t.Errorf("state after the refusal = %q, want stopped", got)
	}
	if err := errors.Join(os.Chmod(filepath.Join(left, "locked"), 0o775), os.RemoveAll(left)); err != nil {
		t.Fatal(err)
	}
	if final = runRestoreJob(t, w.rt, w.admin, backupID); final.Status != "succeeded" {
		t.Errorf("restore once the folder is gone = %s %q", final.Status, deref(final.Error))
	}
}

// TestAFolderInTheWayStopsNoServer asserts a restore, a rollback with a world and a load of a world from disk
// that a kept folder rules out are refused at once: a running server keeps running and nothing changes.
func TestAFolderInTheWayStopsNoServer(t *testing.T) {
	t.Parallel()
	w, dataDir, _ := unreadableWorld(t, "stopped")
	installGame(t, instance.ServerDir(dataDir), newerGame)
	writeWorldDir(t, filepath.Join(worldsDirOf(t, w.db), "worlds_local", "Other"), 3, "another world")
	saved := setupTestSave(t, w.rt, w.db, w.admin, "saved")
	backupID := takeBackup(t, w.rt, w.admin)
	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	stop := map[string]any{"stop": true, "start": true}

	for _, tt := range []struct {
		what, folder string
		post         func() *httptest.ResponseRecorder
	}{
		{"a restore", "worlds_local.old", func() *httptest.ResponseRecorder {
			return postRestoreBody(t, w.rt, w.admin, backupID, stop)
		}},
		{"a rollback", "worlds_local.old", func() *httptest.ResponseRecorder {
			return rollback(t, w.rt, w.admin, saved.ID, "", map[string]any{"world": true, "world_backup_id": backupID})
		}},
		{"a load from disk", "worlds_local/World.old", func() *httptest.ResponseRecorder {
			return postTo(t, &w, "/worlds/Other/restore", stop)
		}},
	} {
		kept := filepath.Join(worldsDirOf(t, w.db), tt.folder)
		if err := os.MkdirAll(kept, 0o775); err != nil {
			t.Fatal(err)
		}
		before := filesUnder(t, dataDir)
		rec := tt.post()
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tt.folder+" is in the way") {
			t.Errorf("%s = %d %s, want 409 naming the folder", tt.what, rec.Code, rec.Body)
		}
		wantUntouched(t, tt.what, &w, "running", dataDir, before, "stop_and_restore", "setup_rollback")
		if err := os.Remove(kept); err != nil {
			t.Fatal(err)
		}
	}
}
