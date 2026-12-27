package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// sendUpdateSkip sends method to the seeded server's update-skip, with body unless it is empty.
func sendUpdateSkip(rt *Server, u *store.User, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/instances/"+seededInstanceID+"/update-skip", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// skipOfferedBuild skips build on the seeded server and requires it was accepted.
func skipOfferedBuild(t *testing.T, rt *Server, admin *store.User, build string) {
	t.Helper()
	if rec := sendUpdateSkip(rt, admin, http.MethodPut, `{"build_id":"`+build+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("skip build %s = %d %s, want 204", build, rec.Code, rec.Body)
	}
}

// offersUpdate reports whether the inbox of u says the seeded server has a game update.
func offersUpdate(t *testing.T, rt *Server, u *store.User) bool {
	t.Helper()
	return slices.ContainsFunc(inboxItems(t, rt, u), func(i inboxItem) bool { return i.Kind == "update_available" })
}

// awaitOffer waits for the inbox of u to say, or to stop saying, that the server has a game update.
func awaitOffer(t *testing.T, rt *Server, u *store.User, want bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); offersUpdate(t, rt, u) != want; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the inbox did not change to offer the update: %v", want)
		}
	}
}

// TestSkippingAGameBuild asserts a running server's offered build can be skipped and allowed again: the update
// status and the inbox follow at once, the next build is offered, and both changes are in the audit log.
func TestSkippingAGameBuild(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
	observeBranches(t, db)
	rt.instances.rescanAlerts(t.Context())
	awaitOffer(t, rt, admin, true)

	skipOfferedBuild(t, rt, admin, "200")
	if v := readUpdateStatus(t, rt, admin); !v.UpdateSkipped || v.UpdateAvailable == nil || *v.UpdateAvailable ||
		deref(v.BranchBuildID) != "200" {
		t.Errorf("status = %+v, want build 200 skipped and not available", v)
	}
	awaitOffer(t, rt, admin, false)

	if rec := sendUpdateSkip(rt, admin, http.MethodDelete, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("allow again = %d %s, want 204", rec.Code, rec.Body)
	}
	if v := readUpdateStatus(t, rt, admin); v.UpdateSkipped || v.UpdateAvailable == nil || !*v.UpdateAvailable {
		t.Errorf("status after allowing it again = %+v, want it available", v)
	}
	awaitOffer(t, rt, admin, true)

	skipOfferedBuild(t, rt, admin, "200")
	observePublicBuild(t, db, "300")
	if v := readUpdateStatus(t, rt, admin); v.UpdateSkipped || v.UpdateAvailable == nil || !*v.UpdateAvailable {
		t.Errorf("status with a newer build = %+v, want it available", v)
	}

	skips := auditRecordsFor(t, db, "instances.game.skip")
	if len(skips) != 2 || !strings.Contains(deref(skips[0].Detail), `"build_id":"200"`) ||
		len(auditRecordsFor(t, db, "instances.game.allow")) != 1 {
		t.Errorf("audit = %+v, want two skips naming the build and one allow", skips)
	}
}

// TestASkipNamesABuild asserts a skip of anything but a Steam build number is refused and changes nothing.
func TestASkipNamesABuild(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	for _, build := range []string{"", "latest", "0", "0200", "-5", "1.0.32"} {
		rec := sendUpdateSkip(rt, admin, http.MethodPut, `{"build_id":"`+build+`"}`)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "build_id") {
			t.Errorf("skip %q = %d %s, want 422 naming build_id", build, rec.Code, rec.Body)
		}
	}
	if skips, err := db.UpdateSkips(t.Context(), seededInstanceID); err != nil || skips.BuildAfter("") {
		t.Errorf("skips = %+v, %v; want none", skips, err)
	}
}

// TestNoScheduleBringsBackASkippedBuild asserts a due game update and a due update test with apply leave a
// running server and its skipped build alone and say why, and that both start once a newer build is out.
func TestNoScheduleBringsBackASkippedBuild(t *testing.T) {
	t.Parallel()
	const skipped = "This scheduled run was skipped: game build 200 is skipped for this server"
	for kind, reason := range map[string]string{
		"game_update": skipped, "update_test": skipped + ", and no mod updates are pending",
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			rt.instances.ctl.UpdateTester.AvailableMemoryMB = func() (int, error) { return 1 << 20, nil }
			seedInstance(t, rt, db, fake, "running")
			seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
			observePublicBuild(t, db, "200")
			skipOfferedBuild(t, rt, admin, "200")
			id := seededInstanceID
			scheduleID := seedScheduleRow(t, db, kind, &id, time.Now().UTC().Add(-time.Minute))
			seed(t, db, `UPDATE scheduled_jobs SET payload = '{"apply":true}' WHERE id = ? AND kind = 'update_test'`,
				scheduleID)
			tick := func() []store.Job {
				seed(t, db, `UPDATE scheduled_jobs SET next_run_at = ? WHERE id = ?`,
					store.FormatTime(time.Now().UTC().Add(-time.Minute)), scheduleID)
				(&scheduler.Scheduler{DB: db, Enqueue: schedulesOf(rt).Enqueue}).Tick(t.Context(), time.Now().UTC())
				return jobRowsForSchedule(t, db, scheduleID)
			}

			rows := tick()
			if len(rows) != 1 || rows[0].Status != "cancelled" ||
				deref(rows[0].Error) != reason {
				t.Fatalf("the tick produced %+v, want one skip saying %q", rows, reason)
			}
			if rec := runSchedule(t, rt, admin, scheduleID); rec.Code != http.StatusConflict ||
				!strings.Contains(rec.Body.String(), "game build 200 is skipped for this server") {
				t.Errorf("run now = %d %s, want 409 naming the build", rec.Code, rec.Body)
			}
			if inst, err := db.InstanceByID(t.Context(), id); err != nil || inst.State != "running" {
				t.Errorf("server = %+v, %v; want it left running", inst, err)
			}

			observePublicBuild(t, db, "300")
			if rows = tick(); len(rows) != 2 || !slices.ContainsFunc(rows, func(j store.Job) bool {
				return j.Kind == "update_test" && j.Status != "cancelled"
			}) {
				t.Errorf("a newer build produced %+v, want an update test", rows)
			}
		})
	}
}

// TestAnUpdateTestOfASkippedBuildIsRefused asserts a person's test of the game alone says that its build is
// skipped rather than that the game is current.
func TestAnUpdateTestOfASkippedBuildIsRefused(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
	observePublicBuild(t, db, "200")
	skipOfferedBuild(t, rt, admin, "200")
	rec := sendUpdateTest(t, rt, admin, http.MethodPost, updateTestPath(), `{"game":true}`)
	if rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "There is nothing to test: game build 200 is skipped for this server.") {
		t.Errorf("update test = %d %s, want 409 naming the skipped build", rec.Code, rec.Body)
	}
}

// putBuild puts a game installation that states only its build id under dir.
func putBuild(t *testing.T, dir, id string) {
	t.Helper()
	path := filepath.Join(dir, "steamapps", "appmanifest_"+instance.AppID+".acf")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "\"AppState\"\n{\n\t\"appid\" \"" + instance.AppID + "\"\n\t\"buildid\" \"" + id + "\"\n}\n"
	for name, body := range map[string]string{path: manifest, filepath.Join(dir, "valheim_server.x86_64"): id} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAPersonInstallsASkippedBuild asserts POST update installs a build the server skips, on a stopped server
// and around a stop of a running one.
func TestAPersonInstallsASkippedBuild(t *testing.T) {
	t.Parallel()
	const head = "21981590" // what steamReply names for the public branch
	for _, state := range []string{"stopped", "running"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, state)
			savesOnStop(w.fake)
			skipOfferedBuild(t, w.rt, w.admin, head)
			dataDir := filepath.Dir(worldsDirOf(t, w.db))
			putBuild(t, instance.ServerDir(dataDir), "100")
			putBuild(t, filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), head), head)
			reply := steamReply(t)
			w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout(reply); c.Exit(0) }

			rec := postTo(t, &w, "/update", map[string]any{"confirm_modded": true, "stop": state == "running"})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("update = %d %s", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			final := waitJob(t, w.rt, w.admin, stub.JobID)
			// As the panel's own uid the build is placed; otherwise placing it is what fails.
			if final.Status != "succeeded" && !strings.Contains(deref(final.Error), "verify the staged clone") {
				t.Errorf("update = %s %q, want the build placed", final.Status, deref(final.Error))
			}
		})
	}
}
