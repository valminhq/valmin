package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

const worldNotLoaded = "world_not_loaded"

// capturedBoot is a real server's log from its start to its first save, from the log reader's fixtures.
func capturedBoot(t *testing.T, name string) string {
	t.Helper()
	log, err := os.ReadFile(filepath.Join("..", "instance", "testdata", "worlds", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(log)
}

// recordingWorld is a stopped server whose log is recorded as a running panel does, with files in its save
// folder.
func recordingWorld(t *testing.T, files ...string) (w backupWorld) {
	t.Helper()
	rt, db, fake, admin, member := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "stopped")
	savesOnStop(fake)
	for _, file := range files {
		path := filepath.Join(worldsDirOf(t, db), "worlds_local", filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, dbBytes(), 0o664); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.players.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return backupWorld{rt, db, fake, containerID, admin, member}
}

// bootWith starts the server through the API with a boot that logs the captured one, and waits for the job.
func bootWith(t *testing.T, w *backupWorld, log string) {
	t.Helper()
	bootLogging(t, w, capturedBoot(t, log))
}

// bootLogging starts the server through the API with a boot that logs boot, and waits for the job.
func bootLogging(t *testing.T, w *backupWorld, boot string) {
	t.Helper()
	w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout(boot) }
	rec := postTo(t, w, "/start", nil)
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("start = %+v, want succeeded", final)
	}
}

// reportedWorlds is the inbox's items about a world that was not loaded.
func reportedWorlds(t *testing.T, w *backupWorld) []inboxItem {
	t.Helper()
	return slices.DeleteFunc(inboxItems(t, w.rt, w.admin), func(i inboxItem) bool { return i.Kind != worldNotLoaded })
}

// awaitReport waits for the inbox to report the world.
func awaitReport(t *testing.T, w *backupWorld) inboxItem {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		open, err := w.db.OpenConditions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(open, func(c store.AlertCondition) bool { return c.Kind == worldNotLoaded }) {
			return reportedWorlds(t, w)[0]
		}
	}
	t.Fatal("the world that was not loaded was never reported")
	return inboxItem{}
}

// TestACapturedStartOnANewWorldRaisesTheAlert asserts each measured way a server loses its world opens the
// alert soon after its log says so.
func TestACapturedStartOnANewWorldRaisesTheAlert(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ log, file string }{
		"a world of a newer game":             {"unreadable.log", "World/_main.406.db2"},
		"a 1.0 world on an older game":        {"unreadable-pre-1.0.log", "World/_main.406.db2"},
		"a world the game set aside":          {"set-aside.log", "World/_main.406.db2"},
		"an upgrade that set the world aside": {"upgrade-set-aside.log", "World.db"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := recordingWorld(t, tt.file)
			before := time.Now()
			bootWith(t, &w, tt.log)
			item := awaitReport(t, &w)
			since, err := time.Parse(time.RFC3339, item.Detail["Since"])
			if item.Severity != "critical" || err != nil || since.Before(before.Truncate(time.Second)) {
				t.Errorf("item = %+v, want a critical one since the start", item)
			}
		})
	}
}

// TestALostWorldIsAnnounced asserts the open pages of a server are told once its loss is recorded, which is after
// the start job has ended, and once someone keeps the new world, and then read what is new.
func TestALostWorldIsAnnounced(t *testing.T) {
	t.Parallel()
	w := recordingWorld(t, "World/_main.406.db2")
	told := make(chan bool, 64)
	w.rt.instances.Engine.Announce(func(ctx context.Context, instanceID string) {
		inst, err := w.db.InstanceByID(ctx, instanceID)
		if err != nil {
			t.Error(err)
			return
		}
		told <- inst.WorldNotLoadedAt != nil
	})
	// await waits until act has the pages told whether the world is lost.
	await := func(lost bool, act func()) {
		t.Helper()
		for len(told) > 0 {
			<-told
		}
		act()
		for deadline := time.After(15 * time.Second); ; {
			select {
			case got := <-told:
				if got == lost {
					return
				}
			case <-deadline:
				t.Fatalf("nobody was told that the world is lost: %t", lost)
			}
		}
	}
	boot := capturedBoot(t, "set-aside.log")
	before, _, _ := strings.Cut(boot, "  missing ")
	line := strings.LastIndex(before, "\n") + 1
	bootLogging(t, &w, boot[:line])
	await(true, func() { w.fake.Get(w.containerID).Stdout(boot[line:]) })
	await(false, func() {
		if rec := postTo(t, &w, "/worlds/keep", nil); rec.Code != http.StatusOK {
			t.Fatalf("keep = %d (%s)", rec.Code, rec.Body)
		}
	})
}

// TestKeepingTheNewWorldEndsTheReport asserts someone who may replace the world can keep the new one, which ends
// the report at once and is audited, that doing so again changes nothing, and who is refused.
func TestKeepingTheNewWorldEndsTheReport(t *testing.T) {
	t.Parallel()
	rt, db, admin, member := world(t) // member holds viewer on inst-a and nothing on inst-b
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{"inst-a", "inst-b"} {
		seed(t, db, `UPDATE instances SET world_saved_at = ?, world_not_loaded_at = ? WHERE id = ?`,
			store.FormatTime(at.Add(-time.Hour)), store.FormatTime(at), id)
		openCondition(t, db, worldNotLoaded, id)
	}
	keep := func(u *store.User, id string) *httptest.ResponseRecorder {
		return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/"+id+"/worlds/keep", http.NoBody))
	}
	state := func() (open, audited int) {
		t.Helper()
		if err := db.Reader.QueryRowContext(t.Context(), `SELECT
			(SELECT COUNT(*) FROM alert_conditions WHERE kind = ? AND resolved_at IS NULL),
			(SELECT COUNT(*) FROM audit_log WHERE action = 'instances.worlds.keep' AND user_id = ?)`,
			worldNotLoaded, admin.ID).Scan(&open, &audited); err != nil {
			t.Fatal(err)
		}
		return open, audited
	}

	for id, want := range map[string]int{"inst-a": http.StatusForbidden, "inst-b": http.StatusNotFound} {
		if rec := keep(member, id); rec.Code != want {
			t.Errorf("a viewer keeps the world of %s = %d, want %d (%s)", id, rec.Code, want, rec.Body)
		}
	}
	if open, audited := state(); open != 2 || audited != 0 {
		t.Errorf("after the refusals: %d reports, %d audited, want 2, 0", open, audited)
	}
	type view struct {
		WorldNotLoadedAt *time.Time `json:"world_not_loaded_at"`
	}
	var before, after view
	decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a", http.NoBody)), &before)
	if before.WorldNotLoadedAt == nil || !before.WorldNotLoadedAt.Equal(at) {
		t.Errorf("world_not_loaded_at = %v, want %v", before.WorldNotLoadedAt, at)
	}
	for range 2 {
		rec := keep(admin, "inst-a")
		if rec.Code != http.StatusOK {
			t.Fatalf("keep = %d (%s)", rec.Code, rec.Body)
		}
		after = view{WorldNotLoadedAt: &at}
		decodeInto(t, rec, &after)
		if after.WorldNotLoadedAt != nil {
			t.Errorf("world_not_loaded_at = %v after keeping the world, want null", after.WorldNotLoadedAt)
		}
		if open, audited := state(); open != 1 || audited != 1 {
			t.Errorf("after keeping the world: %d reports, %d audited, want the other server's and one", open, audited)
		}
	}
}

// TestAnExpectedWorldRaisesNoAlert asserts nothing is reported when the saved world loads, or when there was
// none to load.
func TestAnExpectedWorldRaisesNoAlert(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		log   string
		files []string
	}{
		"a new server":           {"first-start.log", nil},
		"a chosen seed":          {"first-start.log", []string{"World.fwl"}},
		"a saved world":          {"loaded.log", []string{"World/_main.406.db2"}},
		"an upgrade":             {"loaded-upgrade.log", []string{"World.db"}},
		"a world on an old game": {"loaded-pre-1.0.log", []string{"World.db"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := recordingWorld(t, tt.files...)
			bootWith(t, &w, tt.log)
			awaitRecorded(t, &w)
			scanNow(t, w.rt)
			if items := reportedWorlds(t, &w); len(items) != 0 {
				t.Errorf("reported %+v, want nothing", items)
			}
		})
	}
}

// awaitRecorded waits until everything the captured boot logged of its world, whose save comes last, is recorded.
// Events are recorded in order, so one of another server that is given after them marks their end.
func awaitRecorded(t *testing.T, w *backupWorld) {
	t.Helper()
	until := func(what string, reached func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); !reached(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("waited too long for %s", what)
			}
		}
	}
	until("the log to be read", func() bool {
		return w.rt.instances.Streams.Reader(seededInstanceID).LastSaved() != nil
	})
	marker := store.NewID()
	seed(t, w.db, `INSERT INTO instances (id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at)
		VALUES (?, ?, 'stopped', '/nowhere', ?, 'Marker', 'Marker', 'v1.k.n.ct', ?, ?, ?)`,
		marker, marker, 9000+markers.Add(10), marker, store.Now(), store.Now())
	w.rt.players.World(marker, instance.WorldEvent{Kind: instance.EventSaveComplete, At: time.Now()})
	until("the events to be recorded", func() bool {
		var saved bool
		if err := w.db.Reader.QueryRowContext(t.Context(),
			`SELECT world_saved_at IS NOT NULL FROM instances WHERE id = ?`, marker).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		return saved
	})
}

// markers keeps the ports of the servers awaitRecorded adds apart.
var markers atomic.Int64

// outwaitBoot lets enough time pass that a boot from now on is told from the one before: the reader allows a
// second for clocks that disagree, and the fake runtime's lines carry no time of their own.
func outwaitBoot() { time.Sleep(1100 * time.Millisecond) }

// TestARestartByDockerIsJudgedToo asserts a server that crashed and that Docker started again, which no job of
// the panel saw, is reported when it then opens a new world. Nothing but its log asks for the scan that does so.
func TestARestartByDockerIsJudgedToo(t *testing.T) {
	t.Parallel()
	w := recordingWorld(t)
	bootWith(t, &w, "first-start.log")
	awaitRecorded(t, &w)
	outwaitBoot()

	boot := capturedBoot(t, "set-aside.log")
	w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout(boot) }
	w.fake.Get(w.containerID).Exit(139)
	if err := w.fake.Start(t.Context(), w.containerID); err != nil {
		t.Fatal(err)
	}
	// The supervisor opens the log of every running container on each pass.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			w.rt.instances.Streams.Open(seededInstanceID, w.containerID)
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	awaitReport(t, &w)
}

// TestTheReportOutlivesTheNextStart asserts the alert stays through a stop and a start that loads the new world:
// the saved one is still not the one being played.
func TestTheReportOutlivesTheNextStart(t *testing.T) {
	t.Parallel()
	w := recordingWorld(t, "World/_main.406.db2")
	bootWith(t, &w, "set-aside.log")
	since := awaitReport(t, &w).Detail["Since"]

	var stub jobView
	decodeInto(t, postTo(t, &w, "/stop", nil), &stub)
	if final := waitJob(t, w.rt, w.admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("stop = %+v, want succeeded", final)
	}
	outwaitBoot()
	bootWith(t, &w, "loaded.log")
	awaitRecorded(t, &w)
	scanNow(t, w.rt)
	if items := reportedWorlds(t, &w); len(items) != 1 || items[0].Detail["Since"] != since {
		t.Errorf("after the next start: %+v, want the same report since %s", items, since)
	}
}

// TestAReplacedWorldEndsTheReport asserts each way of putting another world in place of a server's own ends the
// report of the one that was not loaded.
func TestAReplacedWorldEndsTheReport(t *testing.T) {
	t.Parallel()
	runs := func(req func(t *testing.T, w *backupWorld) *http.Request) func(*testing.T, *backupWorld) jobView {
		return func(t *testing.T, w *backupWorld) jobView {
			var stub jobView
			decodeInto(t, as(w.rt, w.admin, req(t, w)), &stub)
			return waitJob(t, w.rt, w.admin, stub.JobID)
		}
	}
	for name, replace := range map[string]func(*testing.T, *backupWorld) jobView{
		"restore": func(t *testing.T, w *backupWorld) jobView {
			return runRestoreJob(t, w.rt, w.admin, takeBackup(t, w.rt, w.admin))
		},
		"rollback": func(t *testing.T, w *backupWorld) jobView {
			setupTestMod(t, w.db, dataDirOf(t, w.db), "Ns-One", source.Thunderstore, "1.0.0", "one", false, true, false, "unknown")
			saved := setupTestSave(t, w.rt, w.db, w.admin, "with a world")
			return rollbackJob(t, w.rt, w.admin, saved.ID, map[string]any{
				"world": true, "world_backup_id": takeBackup(t, w.rt, w.admin),
			})
		},
		"import": runs(func(t *testing.T, _ *backupWorld) *http.Request {
			return uploadRequest(t, importPath, map[string][]byte{
				"Uploaded.db": dbBytes(), "Uploaded.fwl": fwlBytes(37, "Uploaded"),
			})
		}),
		"delete": runs(func(*testing.T, *backupWorld) *http.Request {
			return httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a/worlds/World", http.NoBody)
		}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, "stopped")
			seed(t, w.db, `UPDATE instances SET world_saved_at = ?, world_not_loaded_at = ? WHERE id = 'inst-a'`,
				store.Now(), store.Now())
			openCondition(t, w.db, worldNotLoaded, seededInstanceID)
			if job := replace(t, &w); job.Status != "succeeded" {
				t.Fatalf("job = %+v, want succeeded", job)
			}
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil || inst.WorldNotLoadedAt != nil {
				t.Errorf("still reported since %v, %v, want the report gone", inst.WorldNotLoadedAt, err)
			}
			if items := reportedWorlds(t, &w); len(items) != 0 {
				t.Errorf("the inbox still holds %+v before any scan", items)
			}
		})
	}
}

// TestADeleteCutShortIsNoLoss asserts a world someone deleted is not reported at the next start when the panel did
// not live to record the deletion.
func TestADeleteCutShortIsNoLoss(t *testing.T) {
	t.Parallel()
	w := recordingWorld(t)
	seedExistingWorld(t, w.db)
	seed(t, w.db, `UPDATE instances SET world_saved_at = ? WHERE id = 'inst-a'`, store.Now())
	seed(t, w.db, `CREATE TRIGGER die BEFORE UPDATE OF world_game_build ON instances
		BEGIN SELECT RAISE(ABORT, 'the panel stopped'); END`)
	jobID := submitWorldDelete(t, w.rt, w.admin, seededWorldName)
	if final := waitJob(t, w.rt, w.admin, jobID); final.Status != "failed" {
		t.Fatalf("delete = %+v, want it cut short", final)
	}
	if _, err := os.Stat(filepath.Join(worldsDirOf(t, w.db), "worlds_local", "World.db")); !os.IsNotExist(err) {
		t.Fatalf("the world was not deleted: %v", err)
	}
	seed(t, w.db, `DROP TRIGGER die`)

	bootWith(t, &w, "first-start.log")
	awaitRecorded(t, &w)
	scanNow(t, w.rt)
	if items := reportedWorlds(t, &w); len(items) != 0 {
		t.Errorf("reported %+v, want nothing for a world that was deleted", items)
	}
}
