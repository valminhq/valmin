package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// TestAFullDiskDoesNotStopTheServer asserts a request that would stop a running server for a job the disk has no
// room for is refused with the bytes, before any job exists and with the server running.
func TestAFullDiskDoesNotStopTheServer(t *testing.T) {
	t.Parallel()
	for name, ask := range map[string]func(*testing.T, *backupWorld, string) *httptest.ResponseRecorder{
		"game update": func(t *testing.T, w *backupWorld, _ string) *httptest.ResponseRecorder {
			t.Helper()
			return postUpdate(t, w.rt, w.admin, `{"stop": true, "confirm_modded": true}`)
		},
		"restore": func(t *testing.T, w *backupWorld, backupID string) *httptest.ResponseRecorder {
			t.Helper()
			return postRestoreBody(t, w.rt, w.admin, backupID, map[string]any{"stop": true})
		},
		"copy": func(t *testing.T, w *backupWorld, _ string) *httptest.ResponseRecorder {
			t.Helper()
			return postCloneOf(t, w.rt, w.admin, map[string]any{"name": "copy", "stop": true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, "running")
			job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "?mode=hot").JobID)
			if job.Status != "succeeded" {
				t.Fatalf("backup = %+v", job)
			}
			backupID := newestBackupID(t, w.db)
			w.rt.instances.ctl.Space.Disk.Free = func(string) (uint64, error) { return 0, nil }
			before := countJobs(t, w.db)
			rec := ask(t, &w, backupID)
			if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
				t.Errorf("request on a full disk = %d %s, want 409 insufficient_disk", rec.Code, rec.Body)
			}
			if after := countJobs(t, w.db); after != before {
				t.Errorf("jobs = %d, want the %d there were", after, before)
			}
			if state := instAState(t, w.db); state != string(instance.StateRunning) {
				t.Errorf("state = %q, want running", state)
			}
		})
	}
}

// countJobs is how many jobs were ever made.
func countJobs(t *testing.T, db *store.DB) int {
	t.Helper()
	var n int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM job_runs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAFullDiskCreatesNoServer asserts a new server and a copy that the disk has no room for are refused with the
// bytes and leave no server behind.
func TestAFullDiskCreatesNoServer(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	rt.instances.ctl.Space.Disk.Free = func(string) (uint64, error) { return 0, nil }
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("new"))))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
		t.Errorf("create on a full disk = %d %s, want 409 insufficient_disk", rec.Code, rec.Body)
	}
	if n := countServers(t, db); n != 0 {
		t.Errorf("%d servers after a refused create, want none", n)
	}

	w := newBackupWorld(t, "stopped")
	w.rt.instances.ctl.Space.Disk.Free = func(string) (uint64, error) { return 0, nil }
	rec = postCloneOf(t, w.rt, w.admin, map[string]any{"name": "copy"})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
		t.Errorf("copy on a full disk = %d %s, want 409 insufficient_disk", rec.Code, rec.Body)
	}
	if n := countServers(t, w.db); n != 1 {
		t.Errorf("%d servers after a refused copy, want the one there was", n)
	}
}

// countServers is how many servers the panel lists.
func countServers(t *testing.T, db *store.DB) int {
	t.Helper()
	servers, err := db.ListInstances(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return len(servers)
}

// TestAScheduledBackupWithoutRoomIsSkippedOnce asserts a scheduled backup the disk has no room for is recorded as
// skipped for that reason, leaves the server as it was, and is not tried again before its next time.
func TestAScheduledBackupWithoutRoomIsSkippedOnce(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	w.rt.instances.ctl.Space.Disk.Free = func(string) (uint64, error) { return 0, nil }
	id, now := seededInstanceID, time.Now().UTC()
	scheduleID := seedScheduleRow(t, w.db, "backup", &id, now.Add(-time.Minute))
	clock := &scheduler.Scheduler{DB: w.db, Enqueue: schedulesOf(w.rt).Enqueue}
	clock.Tick(t.Context(), now)
	clock.Tick(t.Context(), now.Add(time.Second))

	rows := jobRowsForSchedule(t, w.db, scheduleID)
	if len(rows) != 1 {
		t.Fatalf("two ticks produced %d runs, want one skip", len(rows))
	}
	want := "This scheduled run was skipped: There is not enough free disk space"
	if rows[0].Status != "cancelled" || deref(rows[0].ErrorCode) != "insufficient_disk" ||
		!strings.HasPrefix(deref(rows[0].Error), want) {
		t.Errorf("run = %s %s %q, want it skipped as insufficient_disk with %q",
			rows[0].Status, deref(rows[0].ErrorCode), deref(rows[0].Error), want)
	}
	if state := instAState(t, w.db); state != string(instance.StateRunning) {
		t.Errorf("state = %q, want running", state)
	}
}

// TestAServerIsNotStoppedForSpaceThatIsTakenMeanwhile asserts a job that stops a server first holds its space during
// the stop, so that it still runs, and starts the server again, when others then take all the rest.
func TestAServerIsNotStoppedForSpaceThatIsTakenMeanwhile(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "?mode=hot").JobID); job.Status != "succeeded" {
		t.Fatalf("backup = %+v", job)
	}
	disk := w.rt.instances.ctl.Space.Disk
	disk.Free = func(string) (uint64, error) { return 1 << 30, nil }
	root := w.rt.instances.Cfg.Data.Root
	w.fake.OnStop = func(c *runtime.FakeContainer) {
		c.Stdout("World save writing finished\n")
		left, err := disk.Unreserved(root)
		if err != nil {
			t.Error(err)
		}
		if _, err := disk.Reserve(root, int64(left)); err != nil {
			t.Error(err)
		}
	}
	rec := postRestoreBody(t, w.rt, w.admin, newestBackupID(t, w.db), map[string]any{"stop": true, "start": true})
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, w.rt, w.admin, accepted.JobID); job.Status != "succeeded" {
		t.Errorf("restore on a disk that filled up during the stop = %s %q, want succeeded",
			job.Status, deref(job.Error))
	}
	if state := instAState(t, w.db); state != string(instance.StateRunning) {
		t.Errorf("state = %q, want the server running again", state)
	}
}

// TestARefusedCreateHoldsNoSpace asserts a new server that is refused for its name gives back what was reserved.
func TestARefusedCreateHoldsNoSpace(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	seedTestInstance(t, db, "taken", 2466)
	disk := rt.instances.ctl.Space.Disk
	const free = 1 << 40
	disk.Free = func(string) (uint64, error) { return free, nil }
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances",
		jsonBody(t, validCreateBody("taken"))))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "name_taken" {
		t.Errorf("a second server of the same name = %d %s, want name_taken", rec.Code, rec.Body)
	}
	if left, err := disk.Unreserved(rt.instances.Cfg.Data.Root); err != nil || left != free {
		t.Errorf("unreserved after the refusal = %d, %v, want %d", left, err, uint64(free))
	}
}

// TestCreatesBesideEachOtherLeaveNoServerBehind asserts that of new servers asked for at once only those with room
// exist afterwards.
func TestCreatesBesideEachOtherLeaveNoServerBehind(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	space := rt.instances.ctl.Space
	space.SharesBlocks = func(_, _ string) bool { return false }
	// One download, and a copy each for two servers.
	space.Disk.Free = func(string) (uint64, error) { return 6 << 30, nil }
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances",
				jsonBody(t, validCreateBody(fmt.Sprintf("beside-%d", i)))))
			switch {
			case rec.Code == http.StatusAccepted:
				accepted.Add(1)
			case errCode(t, rec) != "insufficient_disk":
				t.Errorf("create = %d %s, want it accepted or insufficient_disk", rec.Code, rec.Body)
			}
		})
	}
	wg.Wait()
	if n := countServers(t, db); n != int(accepted.Load()) || n == 0 {
		t.Errorf("%d servers for %d accepted creates", n, accepted.Load())
	}
}

// TestAnUploadLeavesReservedSpaceAlone asserts an upload is refused when other jobs need the room it would take.
func TestAnUploadLeavesReservedSpaceAlone(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	w.rt.instances.Cfg.Data.FreeSpaceFloorBytes = 0
	disk := w.rt.instances.ctl.Space.Disk
	disk.Free = func(string) (uint64, error) { return 1 << 30, nil }
	all, err := disk.Reserve(w.rt.instances.Cfg.Data.Root, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	upload := func() *httptest.ResponseRecorder {
		return as(w.rt, w.admin, uploadRequest(t, importPath, map[string][]byte{
			"Uploaded.db": dbBytes(), "Uploaded.fwl": fwlBytes(37, "Uploaded"),
		}))
	}
	if rec := upload(); rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
		t.Errorf("upload beside a reservation of it all = %d %s, want insufficient_disk", rec.Code, rec.Body)
	}
	all.Release()
	if rec := upload(); rec.Code != http.StatusAccepted {
		t.Errorf("upload once it is free = %d %s, want 202", rec.Code, rec.Body)
	}
}

// TestAnExportLeavesReservedSpaceAlone asserts an export stops when other jobs need the room it would take.
func TestAnExportLeavesReservedSpaceAlone(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, _ := lifecycleWorld(t, func(cfg *config.Config) { cfg.Data.FreeSpaceFloorBytes = 1 })
	disk := rt.instances.ctl.Space.Disk
	disk.Free = func(string) (uint64, error) { return 1 << 40, nil }
	if _, err := disk.Reserve(rt.instances.Cfg.Data.Root, 1<<40); err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/admin/export",
		jsonBody(t, map[string]string{"mode": "full"})))
	var accepted jobView
	decodeInto(t, rec, &accepted)
	if job := waitJob(t, rt, admin, accepted.JobID); job.Status != "failed" ||
		!strings.Contains(deref(job.Error), "below its floor") {
		t.Errorf("export beside a reservation of it all = %s %q, want it stopped", job.Status, deref(job.Error))
	}
}
