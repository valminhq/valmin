package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup/remote"
	"github.com/valminhq/valmin/internal/store"
)

func saveRemoteDestination(t *testing.T, db *store.DB) {
	t.Helper()
	err := db.SaveRemoteDestination(t.Context(), &store.RemoteDestination{
		ID: "remote-destination", Kind: "rclone", Enabled: true,
		Credentials: "credential-envelope-secret", RemoteName: "archive", Folder: "valmin",
	}, nil)
	if err != nil {
		t.Fatalf("SaveRemoteDestination: %v", err)
	}
}

func TestRemoteBackupAuthorizationAndCredentialRedaction(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, member := backupsWorld(t)
	saveRemoteDestination(t, db)
	seedArchive(t, db, root, "b-remote", store.TriggerManual, true, time.Now().UTC())

	adminResponse := as(rt, admin, httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/remote-backup-destination", http.NoBody))
	if adminResponse.Code != http.StatusOK {
		t.Fatalf("admin destination read = %d, want 200 (%s)", adminResponse.Code, adminResponse.Body)
	}
	body := adminResponse.Body.String()
	if !strings.Contains(body, `"has_credentials":true`) || strings.Contains(body, "credential-envelope-secret") ||
		strings.Contains(body, `"credentials"`) {
		t.Errorf("destination response does not safely report credential presence: %s", body)
	}

	memberResponse := as(rt, member, httptest.NewRequest(http.MethodGet,
		"/api/v1/admin/remote-backup-destination", http.NoBody))
	if memberResponse.Code != http.StatusNotFound {
		t.Errorf("member destination read = %d, want 404 (%s)", memberResponse.Code, memberResponse.Body)
	}
	upload := as(rt, member, httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/inst-a/backups/b-remote/remote-copy", http.NoBody))
	if upload.Code != http.StatusForbidden {
		t.Errorf("viewer remote-copy request = %d, want 403 (%s)", upload.Code, upload.Body)
	}
}

func TestRemoteDestinationTestSucceedsWithInjectedBackend(t *testing.T) {
	t.Parallel()
	rt, db, _, admin, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	fake := &remoteBackupBackend{objects: make(map[string][]byte)}
	rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) { return fake, nil }

	response := as(rt, admin, httptest.NewRequest(http.MethodPost,
		"/api/v1/admin/remote-backup-destination/test", http.NoBody))
	if response.Code != http.StatusAccepted {
		t.Fatalf("destination test = %d, want 202 (%s)", response.Code, response.Body)
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	decodeInto(t, response, &accepted)
	result := waitJob(t, rt, admin, accepted.JobID)
	if result.Status != "succeeded" {
		t.Fatalf("destination test job = %+v, want success", result)
	}
	fake.mu.Lock()
	puts, stats, deletes := fake.puts, fake.stats, fake.deletes
	fake.mu.Unlock()
	if puts != 1 || stats != 1 || deletes != 1 {
		t.Errorf("fake backend calls = put:%d stat:%d delete:%d, want one each", puts, stats, deletes)
	}
	destination, err := db.RemoteDestination(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if destination == nil || destination.LastTestAt == nil || destination.LastTestError != "" {
		t.Errorf("recorded destination test = %+v, want a successful timestamp and no error", destination)
	}
}

func TestRemoteRetentionKeepsClassesSeparate(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1, remote_keep_hot=1, remote_keep_snapshots=1 WHERE id='inst-a'`)

	type retainedCopy struct {
		id         string
		trigger    string
		consistent bool
		at         time.Time
	}
	now := time.Now().UTC()
	copies := []retainedCopy{
		{id: "cold-old", trigger: store.TriggerScheduled, consistent: true, at: now.Add(-6 * time.Hour)},
		{id: "cold-new", trigger: store.TriggerScheduled, consistent: true, at: now.Add(-5 * time.Hour)},
		{id: "hot-old", trigger: store.TriggerManual, consistent: false, at: now.Add(-4 * time.Hour)},
		{id: "hot-new", trigger: store.TriggerManual, consistent: false, at: now.Add(-3 * time.Hour)},
		{id: "snapshot-old", trigger: store.TriggerPreRestore, consistent: true, at: now.Add(-2 * time.Hour)},
		{id: "snapshot-new", trigger: store.TriggerPreRestore, consistent: true, at: now.Add(-time.Hour)},
		{id: "failed", trigger: store.TriggerScheduled, consistent: true, at: now},
	}
	for _, backup := range copies {
		seedArchive(t, db, root, backup.id, backup.trigger, backup.consistent, backup.at)
		queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", backup.id, nil)
		if err != nil {
			t.Fatalf("queue %s: %v", backup.id, err)
		}
		status := "succeeded"
		if backup.id == "failed" {
			status = "failed"
		}
		seed(t, db, `UPDATE remote_copies SET status=?,archive_created_at=? WHERE id=?`,
			status, store.FormatTime(backup.at), queued.ID)
	}
	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		want bool
	}{
		{id: "cold-old", want: true},
		{id: "cold-new", want: false},
		{id: "hot-old", want: true},
		{id: "hot-new", want: false},
		{id: "snapshot-old", want: true},
		{id: "snapshot-new", want: false},
		{id: "failed", want: false},
	} {
		var got bool
		if err := db.Reader.QueryRowContext(t.Context(),
			`SELECT cleanup_pending FROM remote_copies WHERE backup_id=?`, tc.id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("copy %s cleanup_pending = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestRemoteRetentionRefusesToDeleteUnrelatedObjects(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seedArchive(t, db, root, "b-unrelated", store.TriggerManual, true, time.Now().UTC())
	remoteCopy, err := db.QueueRemoteCopy(t.Context(), "inst-a", "b-unrelated", nil)
	if err != nil {
		t.Fatal(err)
	}
	object, err := json.Marshal(remote.ObjectRef{Key: "other-service/valuable.tar.gz"})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(remote.ObjectRef{Key: "other-service/valuable.tar.gz.json"})
	if err != nil {
		t.Fatal(err)
	}
	remoteCopy.ObjectJSON, remoteCopy.ManifestJSON = string(object), string(manifest)
	fake := &remoteBackupBackend{objects: make(map[string][]byte)}
	rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) { return fake, nil }

	err = rt.remoteBackups.worker.DeleteRemoteObjects(t.Context(), remoteCopy)
	if !errors.Is(err, remote.ErrConfiguration) {
		t.Fatalf("delete unrelated remote keys = %v, want ErrConfiguration", err)
	}
	fake.mu.Lock()
	deletes := fake.deletes
	fake.mu.Unlock()
	if deletes != 0 {
		t.Errorf("delete calls = %d, want zero for unrelated remote objects", deletes)
	}
}

type remoteBackupBackend struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    int
	stats   int
	deletes int
	putErr  error
	entered chan struct{}
	block   bool
}

func (b *remoteBackupBackend) Check(context.Context) error { return nil }

func (b *remoteBackupBackend) Put(ctx context.Context, key, localPath string) (remote.Object, error) {
	if err := ctx.Err(); err != nil {
		return remote.Object{}, err
	}
	b.mu.Lock()
	b.puts++
	putErr, entered, block := b.putErr, b.entered, b.block
	b.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if block {
		<-ctx.Done()
		return remote.Object{}, ctx.Err()
	}
	if putErr != nil {
		return remote.Object{}, putErr
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return remote.Object{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[key] = data
	return remote.Object{Ref: remote.ObjectRef{Key: key}, SizeBytes: int64(len(data))}, nil
}

func (b *remoteBackupBackend) Stat(ctx context.Context, ref remote.ObjectRef) (remote.Object, error) {
	if err := ctx.Err(); err != nil {
		return remote.Object{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stats++
	data, ok := b.objects[ref.Key]
	if !ok {
		return remote.Object{}, fmt.Errorf("stat %s: %w", ref.Key, remote.ErrNotFound)
	}
	return remote.Object{Ref: ref, SizeBytes: int64(len(data))}, nil
}

func (b *remoteBackupBackend) Delete(ctx context.Context, ref remote.ObjectRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deletes++
	delete(b.objects, ref.Key)
	return nil
}

func queueCopyForWorker(t *testing.T, db *store.DB, root, backupID string) *store.RemoteCopy {
	t.Helper()
	saveRemoteDestination(t, db)
	path := seedArchive(t, db, root, backupID, store.TriggerManual, true, time.Now().UTC())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	seed(t, db, `UPDATE backups SET size_bytes=?,sha256=? WHERE id=?`,
		len(data), hex.EncodeToString(digest[:]), backupID)
	remoteCopy, err := db.QueueRemoteCopy(t.Context(), "inst-a", backupID, nil)
	if err != nil {
		t.Fatalf("QueueRemoteCopy: %v", err)
	}
	return remoteCopy
}

func waitRemoteCopy(t *testing.T, db *store.DB, c *store.RemoteCopy) *store.RemoteCopy {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		got, err := db.RemoteCopyByID(t.Context(), c.InstanceID, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "pending" && got.Status != "uploading" {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("remote copy %s did not finish, last status = %s", c.ID, c.Status)
	return nil
}

func TestRemoteCopyWorkerUploadsArchiveAndManifest(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	remoteCopy := queueCopyForWorker(t, db, root, "worker-success")
	fake := &remoteBackupBackend{objects: make(map[string][]byte)}
	rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) {
		return fake, nil
	}

	rt.remoteBackups.worker.DispatchRemote(t.Context())
	got := waitRemoteCopy(t, db, remoteCopy)
	if got.Status != "succeeded" || got.Attempts != 1 || got.SucceededAt == nil {
		t.Fatalf("worker result = %+v, want one successful attempt", got)
	}
	var archiveRef, manifestRef remote.ObjectRef
	if err := json.Unmarshal([]byte(got.ObjectJSON), &archiveRef); err != nil {
		t.Fatalf("decode archive reference %q: %v", got.ObjectJSON, err)
	}
	if err := json.Unmarshal([]byte(got.ManifestJSON), &manifestRef); err != nil {
		t.Fatalf("decode manifest reference %q: %v", got.ManifestJSON, err)
	}
	wantKey := "valmin/remote-destination/inst-a/worker-success.tar.gz"
	if archiveRef.Key != wantKey || manifestRef.Key != wantKey+".json" {
		t.Fatalf("recorded object keys = %q and %q, want archive and manifest", archiveRef.Key, manifestRef.Key)
	}
	fake.mu.Lock()
	archive, archiveOK := fake.objects[archiveRef.Key]
	manifest, manifestOK := fake.objects[manifestRef.Key]
	puts, stats := fake.puts, fake.stats
	fake.mu.Unlock()
	if !archiveOK || !manifestOK || puts != 2 || stats != 2 {
		t.Fatalf("backend objects archive:%v manifest:%v, put:%d stat:%d; want both objects, 2 puts, 2 stats",
			archiveOK, manifestOK, puts, stats)
	}
	if len(archive) != int(got.SizeBytes) {
		t.Errorf("uploaded archive size = %d, want %d", len(archive), got.SizeBytes)
	}
	var manifestBody struct {
		Version  int    `json:"version"`
		BackupID string `json:"backup_id"`
		SHA256   string `json:"sha256"`
		Size     int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(manifest, &manifestBody); err != nil {
		t.Fatalf("decode uploaded manifest: %v", err)
	}
	if manifestBody.Version != 1 || manifestBody.BackupID != remoteCopy.BackupID ||
		manifestBody.SHA256 != remoteCopy.SHA256 || manifestBody.Size != remoteCopy.SizeBytes {
		t.Errorf("uploaded manifest = %+v, want catalogue identity and checksum", manifestBody)
	}
}

func TestRemoteCopyWorkerClassifiesTransferFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		failure *remote.Failure
		status  string
	}{
		{name: "transient", failure: &remote.Failure{Message: "temporary outage", Temporary: true}, status: "retry_wait"},
		{name: "permanent", failure: &remote.Failure{Message: "permission denied"}, status: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, db, root, _, _ := backupsWorld(t)
			remoteCopy := queueCopyForWorker(t, db, root, "worker-"+tc.name)
			fake := &remoteBackupBackend{objects: make(map[string][]byte), putErr: tc.failure}
			rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) {
				return fake, nil
			}

			rt.remoteBackups.worker.DispatchRemote(t.Context())
			got := waitRemoteCopy(t, db, remoteCopy)
			if got.Status != tc.status || got.Attempts != 1 || got.LastError == "" {
				t.Errorf("worker failure result = %+v, want %s after one attempt", got, tc.status)
			}
		})
	}
}

func TestRemoteCopyWorkerCancellationStopsBackend(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	remoteCopy := queueCopyForWorker(t, db, root, "worker-cancel")
	fake := &remoteBackupBackend{
		objects: make(map[string][]byte), entered: make(chan struct{}, 1), block: true,
	}
	rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) {
		return fake, nil
	}
	rt.remoteBackups.worker.DispatchRemote(t.Context())
	select {
	case <-fake.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("worker did not start remote transfer")
	}
	if err := db.CancelRemoteCopy(t.Context(), remoteCopy.InstanceID, remoteCopy.ID, nil); err != nil {
		t.Fatalf("CancelRemoteCopy: %v", err)
	}
	got := waitRemoteCopy(t, db, remoteCopy)
	if got.Status != "cancelled" || !got.CancelRequested {
		t.Fatalf("worker cancellation result = %+v, want cancelled", got)
	}
}

// TestRaisingAKeepCountTakesBackItsMarks asserts that a copy retention marked is no longer due
// for cleanup once the count that marked it is raised.
func TestRaisingAKeepCountTakesBackItsMarks(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1 WHERE id='inst-a'`)
	now := time.Now().UTC()
	for i, id := range []string{"cold-old", "cold-new"} {
		at := now.Add(time.Duration(i-2) * time.Hour)
		seedArchive(t, db, root, id, store.TriggerScheduled, true, at)
		queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", id, nil)
		if err != nil {
			t.Fatal(err)
		}
		seed(t, db, `UPDATE remote_copies SET status='succeeded',archive_created_at=? WHERE id=?`,
			store.FormatTime(at), queued.ID)
	}
	marked := func() bool {
		var got bool
		if err := db.Reader.QueryRowContext(t.Context(),
			`SELECT cleanup_pending FROM remote_copies WHERE backup_id='cold-old'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !marked() {
		t.Fatal("the older copy was not marked at a count of one")
	}
	seed(t, db, `UPDATE instances SET remote_keep_cold=2 WHERE id='inst-a'`)
	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	if marked() {
		t.Error("the older copy is still marked after the count was raised to two")
	}
}

// TestRemoteRetentionKeepsTheLastCopyWhoseWorldPassed asserts that flagged copies past the
// count cannot push out the newest copy whose world passed the world check, even once its local
// archive is gone.
func TestRemoteRetentionKeepsTheLastCopyWhoseWorldPassed(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1 WHERE id='inst-a'`)
	now := time.Now().UTC()
	for i, id := range []string{"older", "good", "bad1", "bad2"} {
		at := now.Add(time.Duration(i-4) * time.Hour)
		seedArchive(t, db, root, id, store.TriggerScheduled, true, at)
		queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", id, nil)
		if err != nil {
			t.Fatal(err)
		}
		seed(t, db, `UPDATE remote_copies SET status='succeeded',archive_created_at=? WHERE id=?`,
			store.FormatTime(at), queued.ID)
	}
	seed(t, db, `UPDATE remote_copies SET world_flagged=TRUE WHERE backup_id IN ('bad1','bad2')`)
	// Local retention may already have removed the good archive; its copy is still the one
	// worth keeping.
	seed(t, db, `DELETE FROM backups WHERE id='good'`)

	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Reader.QueryContext(t.Context(),
		`SELECT backup_id FROM remote_copies WHERE cleanup_pending ORDER BY backup_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var marked []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		marked = append(marked, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(marked, ",") != "bad1,older" {
		t.Errorf("marked for cleanup %v, want bad1 and older: the newest flagged copy by count and "+
			"the good copy kept past it", marked)
	}
}

// TestAFailedCopyThatUploadedIsCleanedUpByItsArchiveKey asserts that a failed copy which
// recorded an uploaded archive is marked for cleanup, and that cleanup deletes only that key.
func TestAFailedCopyThatUploadedIsCleanedUpByItsArchiveKey(t *testing.T) {
	t.Parallel()
	rt, db, root, _, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seedArchive(t, db, root, "b-failed", store.TriggerScheduled, true, time.Now().UTC())
	queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", "b-failed", nil)
	if err != nil {
		t.Fatal(err)
	}
	key := "valmin/" + queued.DestinationID + "/inst-a/b-failed.tar.gz"
	object, err := json.Marshal(remote.ObjectRef{Key: key})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE remote_copies SET status='failed',object_json=? WHERE id=?`, string(object), queued.ID)

	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err := db.RemoteCopyByID(t.Context(), "inst-a", queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CleanupPending {
		t.Fatal("a failed copy with an uploaded archive was not marked for cleanup")
	}
	fake := &remoteBackupBackend{objects: map[string][]byte{key: []byte("archive")}}
	rt.remoteBackups.BackendFor = func(*store.RemoteDestination) (remote.Backend, error) { return fake, nil }
	if err := rt.remoteBackups.worker.DeleteRemoteObjects(t.Context(), c); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if _, left := fake.objects[key]; left || fake.deletes != 1 {
		t.Errorf("after cleanup: archive left = %v, deletes = %d; want removed with one delete", left, fake.deletes)
	}
}

// TestUploadNowRefusesAnArchiveRetentionWouldDelete asserts that a manual upload of an archive
// older than every copy the destination keeps in its class is refused.
func TestUploadNowRefusesAnArchiveRetentionWouldDelete(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1 WHERE id='inst-a'`)
	now := time.Now().UTC()
	seedArchive(t, db, root, "b-old", store.TriggerScheduled, true, now.Add(-2*time.Hour))
	seedArchive(t, db, root, "b-new", store.TriggerScheduled, true, now.Add(-time.Hour))
	queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", "b-new", nil)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE remote_copies SET status='succeeded',archive_created_at=? WHERE id=?`,
		store.FormatTime(now.Add(-time.Hour)), queued.ID)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/inst-a/backups/b-old/remote-copy", http.NoBody))
	if rec.Code != http.StatusConflict {
		t.Errorf("upload of an archive retention would prune = %d (%s), want 409", rec.Code, rec.Body)
	}
}

// TestUploadNowAcceptsTheLastArchiveWhoseWorldPassed asserts that the archive retention would
// keep past the count, as its class's newest unflagged copy, is not refused as pruned on arrival.
func TestUploadNowAcceptsTheLastArchiveWhoseWorldPassed(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1 WHERE id='inst-a'`)
	now := time.Now().UTC()
	seedArchive(t, db, root, "good", store.TriggerScheduled, true, now.Add(-2*time.Hour))
	seedArchive(t, db, root, "bad", store.TriggerScheduled, true, now.Add(-time.Hour))
	seed(t, db, `UPDATE backups SET world_attention='[{"code":"world_shrunk","message":"m"}]' WHERE id='bad'`)
	queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", "bad", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !queued.WorldFlagged {
		t.Fatal("a copy of a flagged archive was queued unflagged")
	}
	seed(t, db, `UPDATE remote_copies SET status='succeeded',archive_created_at=? WHERE id=?`,
		store.FormatTime(now.Add(-time.Hour)), queued.ID)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost,
		"/api/v1/instances/inst-a/backups/good/remote-copy", http.NoBody))
	if rec.Code == http.StatusConflict {
		t.Errorf("upload of the last archive whose world passed = %d (%s), want it accepted", rec.Code, rec.Body)
	}
}

// TestRemoteRetentionKeepsTheLastPassedCopyPastUncheckedOnes asserts that copies whose worlds
// nothing could check cannot push out the newest copy whose world passed, that the newest copy
// without a warning is kept beside it, and that neither is refused as pruned on arrival.
func TestRemoteRetentionKeepsTheLastPassedCopyPastUncheckedOnes(t *testing.T) {
	t.Parallel()
	rt, db, root, admin, _ := backupsWorld(t)
	saveRemoteDestination(t, db)
	seed(t, db, `UPDATE instances SET remote_keep_cold=1 WHERE id='inst-a'`)
	now := time.Now().UTC()
	ids := []string{"older", "passed", "unread1", "unread2", "bad1", "bad2"}
	for i, id := range ids {
		at := now.Add(time.Duration(i-len(ids)) * time.Hour)
		seedArchive(t, db, root, id, store.TriggerScheduled, true, at)
		if i >= 2 {
			seed(t, db, `UPDATE backups SET world_unchecked='Version 43.' WHERE id=?`, id)
		}
		if i >= 4 {
			seed(t, db, `UPDATE backups SET world_attention='[{"code":"world_shrunk","message":"m"}]' WHERE id=?`, id)
		}
		queued, err := db.QueueRemoteCopy(t.Context(), "inst-a", id, nil)
		if err != nil {
			t.Fatal(err)
		}
		seed(t, db, `UPDATE remote_copies SET status='succeeded',archive_created_at=? WHERE id=?`,
			store.FormatTime(at), queued.ID)
	}

	if err := rt.remoteBackups.worker.MarkRetention(t.Context()); err != nil {
		t.Fatal(err)
	}

	copies, err := db.ListRemoteCopies(t.Context(), "inst-a", "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"older": true, "unread1": true, "bad1": true}
	for _, c := range copies {
		if c.CleanupPending != want[c.BackupID] {
			t.Errorf("copy of %s marked for cleanup = %v, want %v", c.BackupID, c.CleanupPending, want[c.BackupID])
		}
	}
	for _, id := range ids[:4] {
		seed(t, db, `DELETE FROM remote_copies WHERE backup_id=?`, id)
		rec := as(rt, admin, httptest.NewRequest(http.MethodPost, backupsPath+"/"+id+"/remote-copy", http.NoBody))
		if refused := rec.Code == http.StatusConflict; refused != want[id] {
			t.Errorf("upload of %s = %d, want refused %v", id, rec.Code, want[id])
		}
		if rec.Code != http.StatusConflict {
			seed(t, db, `UPDATE remote_copies SET status='succeeded' WHERE backup_id=?`, id)
		}
	}
}
