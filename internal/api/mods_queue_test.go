package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	modconfig "github.com/valminhq/valmin/internal/mods/config"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

func postQueue(t *testing.T, rt *Server, u *store.User, fullName, version string) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/queue",
		jsonBody(t, installBody(fullName, version))))
}

func listQueue(t *testing.T, rt *Server, u *store.User) []queuedModView {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/mods/queue", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("list queue = %d (%s)", rec.Code, rec.Body)
	}
	var view modQueueView
	decodeInto(t, rec, &view)
	return view.Queued
}

func storedState(t *testing.T, db *store.DB) string {
	t.Helper()
	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func countRows(t *testing.T, db *store.DB, query string) int {
	t.Helper()
	var n int
	if err := db.Reader.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// lastJobOfKind is the id of the newest job of kind on inst-a.
func lastJobOfKind(t *testing.T, db *store.DB, kind string) string {
	t.Helper()
	var id string
	if err := db.Reader.QueryRowContext(t.Context(), `
		SELECT id FROM job_runs WHERE instance_id = 'inst-a' AND kind = ?
		ORDER BY created_at DESC, id DESC LIMIT 1`, kind).Scan(&id); err != nil {
		t.Fatalf("no %s job: %v", kind, err)
	}
	return id
}

// loadMember reads the member user every installWorld seeds.
func loadMember(t *testing.T, db *store.DB) *store.User {
	t.Helper()
	u, err := db.UserByID(t.Context(), "u-member")
	if err != nil || u == nil {
		t.Fatalf("load u-member: %v", err)
	}
	return u
}

func postQueueUpdates(
	t *testing.T,
	rt *Server,
	u *store.User,
	targets []manager.UpdateTarget,
) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/updates/queue",
		jsonBody(t, applyUpdatesRequest{Targets: targets})))
}

// queueAllUpdates queues every update the preview offers, as Update all does on a running server.
func queueAllUpdates(t *testing.T, rt *Server, db *store.DB, u *store.User) {
	t.Helper()
	targets := previewUpdatesOf(t, rt, u).Targets
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	rec := postQueueUpdates(t, rt, u, targets)
	if rec.Code != http.StatusCreated {
		t.Fatalf("queue updates = %d (%s)", rec.Code, rec.Body)
	}
	var view modQueueView
	decodeInto(t, rec, &view)
	queued := map[string]string{}
	for _, q := range view.Queued {
		queued[q.FullName] = q.Version
	}
	for _, target := range targets {
		if queued[target.FullName] != target.Version {
			t.Fatalf("queue = %+v, want %s %s in it", view.Queued, target.FullName, target.Version)
		}
	}
}

// TestQueueModUpdatesValidatesEveryTarget asserts the update set is refused whole when one
// target isn't a valid update, and that queueing it needs mods.manage.
func TestQueueModUpdatesValidatesEveryTarget(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	member := loadMember(t, db)
	valid := manager.UpdateTarget{FullName: "Ns-Only", Source: "thunderstore", Version: "2.0.0"}

	if rec := postQueueUpdates(t, rt, member, []manager.UpdateTarget{valid}); rec.Code != http.StatusForbidden {
		t.Errorf("member without mods.manage = %d, want 403 (%s)", rec.Code, rec.Body)
	}
	for name, targets := range map[string][]manager.UpdateTarget{
		"empty":     {},
		"not newer": {valid, {FullName: "Ns-Lib", Source: "thunderstore", Version: "1.0.0"}},
	} {
		if rec := postQueueUpdates(t, rt, admin, targets); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: queue updates = %d, want 422 (%s)", name, rec.Code, rec.Body)
		}
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue after refused requests = %+v, want empty", queued)
	}
}

// TestQueuedUpdatesRunAsOneJob asserts the updates queued on a running server install in one
// job once it stops: one archive of the world, every package moved, one audit entry, and the
// queue emptied.
func TestQueuedUpdatesRunAsOneJob(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	installsBefore := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'`)
	queueAllUpdates(t, rt, db, admin)

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
		t.Fatalf("queued update = %+v, want succeeded", got)
	}

	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'`); n != installsBefore+1 {
		t.Errorf("install jobs = %d, want %d: one for every queued update", n, installsBefore+1)
	}
	if got := preUpdateArchives(t, db); got != 1 {
		t.Errorf("pre_update archives = %d, want 1", got)
	}
	rows := installedRows(t, db)
	for name, want := range map[string]string{"Ns-Only": "2.0.0", "Ns-Other": "1.1.0", "Ns-Lib": "1.1.0"} {
		if got := rows[name].Version; got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want empty", queued)
	}
	if entries := modAuditEntries(t, db, "instances.mods.update"); len(entries) != 1 || entries[0].UserID != admin.ID {
		t.Errorf("update audit entries = %+v, want one for the queuing user", entries)
	}
}

// TestAQueuedNewInstallRunsAloneBeforeTheUpdates asserts a head that is not an update runs as
// its own install, leaving the queued updates for the next pass.
func TestAQueuedNewInstallRunsAloneBeforeTheUpdates(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, admin, "Ns-New", "1.0.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}
	queueAllUpdates(t, rt, db, admin)

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
		t.Fatalf("queued install = %+v, want succeeded", got)
	}
	if got := installedRows(t, db)["Ns-New"].Version; got != "1.0.0" {
		t.Errorf("Ns-New = %q, want installed by the head", got)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 3 {
		t.Errorf("queue = %+v, want the three updates left", queued)
	}
}

// TestQueuedUpdatesOfAnotherRequesterDoNotJoinTheBatch asserts entries queued by two users are
// never merged into one job credited to either of them.
func TestQueuedUpdatesOfAnotherRequesterDoNotJoinTheBatch(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	grantModsManage(t, db)
	member := loadMember(t, db)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueueUpdates(t, rt, member, []manager.UpdateTarget{
		{FullName: "Ns-Only", Source: "thunderstore", Version: "2.0.0"},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("member queue = %d (%s)", rec.Code, rec.Body)
	}
	if rec := postQueueUpdates(t, rt, admin, []manager.UpdateTarget{
		{FullName: "Ns-Lib", Source: "thunderstore", Version: "1.1.0"},
		{FullName: "Ns-Other", Source: "thunderstore", Version: "1.1.0"},
	}); rec.Code != http.StatusCreated {
		t.Fatalf("admin queue = %d (%s)", rec.Code, rec.Body)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
		t.Fatalf("first queued job = %+v, want succeeded", got)
	}
	queued := listQueue(t, rt, admin)
	if len(queued) != 2 || queued[0].FullName != "Ns-Lib" || queued[1].FullName != "Ns-Other" {
		t.Errorf("queue = %+v, want the admin's two updates left", queued)
	}
}

// TestTheQueueAnnouncesEachSubmissionAndItsEnd asserts the queue tells clients when it submits
// a job and once more when that job has finished with nothing after it.
func TestTheQueueAnnouncesEachSubmissionAndItsEnd(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	queue := rt.instances.ctl.Supervisor.ModQueue
	var announced []string
	queue.PublishMods = func(id string) { announced = append(announced, id) }
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	queue.Drain(t.Context())
	if len(announced) != 1 {
		t.Fatalf("announcements after the submit = %v, want one", announced)
	}
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
		t.Fatalf("queued install = %+v, want succeeded", got)
	}
	queue.Drain(t.Context())
	if len(announced) != 2 || announced[1] != "inst-a" {
		t.Errorf("announcements = %v, want a second one for inst-a once the job finished", announced)
	}
}

// TestModQueueEndpoints asserts a queued install is listed, that queueing a package again
// replaces its version rather than adding a row, that it can be removed once, and that
// queueing needs mods.manage.
func TestModQueueEndpoints(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := installWorld(t, threeDeep()...)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)

	if rec := postQueue(t, rt, member, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusForbidden {
		t.Errorf("member without mods.manage: status = %d, want 403 (%s)", rec.Code, rec.Body)
	}
	for _, version := range []string{"1.6.0", "1.7.0"} {
		if rec := postQueue(t, rt, admin, "OdinPlus-OdinArchitect", version); rec.Code != http.StatusCreated {
			t.Fatalf("queue %s: status = %d, want 201 (%s)", version, rec.Code, rec.Body)
		}
	}
	queued := listQueue(t, rt, admin)
	if len(queued) != 1 || queued[0].Version != "1.7.0" {
		t.Fatalf("queue = %+v, want OdinArchitect 1.7.0 alone", queued)
	}

	del := func() int {
		return as(rt, admin, httptest.NewRequest(http.MethodDelete,
			"/api/v1/instances/inst-a/mods/queue/OdinPlus-OdinArchitect", http.NoBody)).Code
	}
	if code := del(); code != http.StatusNoContent {
		t.Errorf("first delete = %d, want 204", code)
	}
	if code := del(); code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", code)
	}
}

// TestQueuedInstallRunsOnceTheServerIsStopped asserts the queue leaves a running server alone
// and installs, credited to whoever queued it, once the server is stopped.
func TestQueuedInstallRunsOnceTheServerIsStopped(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	queue := rt.instances.ctl.Supervisor.ModQueue
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	queue.Drain(t.Context())
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'`); n != 0 {
		t.Fatalf("%d install jobs ran against a running server", n)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	queue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "succeeded" {
		t.Fatalf("queued install = %+v, want succeeded", got)
	}
	if rows := installedRows(t, db); len(rows) != 3 {
		t.Errorf("instance_mods = %+v, want the 3-package closure", rows)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want empty", queued)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM audit_log
		WHERE action = 'instances.mods.install' AND user_id = '`+admin.ID+`'`); n != 1 {
		t.Errorf("%d install audit entries for the queuing user, want 1", n)
	}
}

// TestAQueuedInstallIsDroppedWhenItsRequesterLosesAccess asserts the queue checks the
// queuing user's authority again when it runs: a user disabled in the meantime installs
// nothing, and the entry leaves the queue.
func TestAQueuedInstallIsDroppedWhenItsRequesterLosesAccess(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := installWorld(t, threeDeep()...)
	grantModsManage(t, db)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, member, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	seed(t, db, `UPDATE users SET disabled = 1 WHERE id = ?`, member.ID)
	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())

	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'`); n != 0 {
		t.Errorf("%d install jobs ran for a disabled user, want none", n)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want the entry dropped", queued)
	}
}

// TestAPlainStopAppliesEverythingWaitingForTheServerToGoDown asserts a stop, with no restart,
// settles config edits saved while the server ran and runs the queued installs, and starts
// nothing.
func TestAPlainStopAppliesEverythingWaitingForTheServerToGoDown(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, instanceStateRunning)
	savesOnStop(fake)
	path := seedConfigFile(t, rt)
	if rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.Enabled": false}))); rec.Code != http.StatusOK {
		t.Fatalf("patch = %d (%s)", rec.Code, rec.Body)
	}
	if rec := postQueue(t, rt, admin, "Ns-NotIndexed", "1.0.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("stop = %d (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if got := waitJob(t, rt, admin, stub.JobID); got.Status != "succeeded" {
		t.Fatalf("stop = %+v, want succeeded", got)
	}
	if _, err := os.Stat(path + modconfig.PendingSuffix); !os.IsNotExist(err) {
		t.Errorf("pending config copy after the stop: %v, want settled", err)
	}

	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status == "" {
		t.Fatalf("queued install = %+v, want it run", got)
	}
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want empty", queued)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'start'`); n != 0 {
		t.Errorf("%d start jobs after a plain stop, want none", n)
	}
}

// TestRestartWithQueuedInstallsStopsInstallsThenStarts asserts a restart hands a server with
// queued installs to the queue, which starts it again once they ran, even when one failed.
func TestRestartWithQueuedInstallsStopsInstallsThenStarts(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	savesOnStop(fake)
	queue := rt.instances.ctl.Supervisor.ModQueue
	if rec := postQueue(t, rt, admin, "Ns-NotIndexed", "1.0.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if got := waitJob(t, rt, admin, stub.JobID); got.Status != "succeeded" {
		t.Fatalf("restart = %+v, want succeeded", got)
	}
	if got := storedState(t, db); got != "stopped" {
		t.Fatalf("state after restart = %q, want stopped while installs are queued", got)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'restart' AND
		checkpoint = '`+instance.RestartStoppedForMods+`'`); n != 1 {
		t.Errorf("%d restarts marked as stopped for mods, want 1", n)
	}

	queue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_install")); got.Status != "failed" {
		t.Fatalf("install of a package not in the index = %+v, want failed", got)
	}
	queue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "start")); got.Status != "succeeded" {
		t.Fatalf("owed start = %+v, want succeeded", got)
	}
	deadline := time.Now().Add(30 * time.Second)
	for storedState(t, db) != "running" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := storedState(t, db); got != "running" || !fake.Get(containerID).Running {
		t.Errorf("state = %q, container running = %v, want running", got, fake.Get(containerID).Running)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM queued_mod_starts`); n != 0 {
		t.Errorf("%d owed starts left, want none", n)
	}
}

func postQueueChange(t *testing.T, rt *Server, u *store.User, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/mods/queue", jsonBody(t, body)))
}

// runningModdedWorld is installWorld with OdinArchitect's closure installed and the server running.
func runningModdedWorld(t *testing.T) (rt *Server, db *store.DB, admin, member *store.User, dataDir string) {
	t.Helper()
	rt, db, admin, member, dataDir = installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	return rt, db, admin, member, dataDir
}

// TestAQueuedChangeIsCheckedWhenQueued asserts an uninstall, enable or disable is refused at
// once for what the installed mods do not allow, and that a malformed one names its field.
func TestAQueuedChangeIsCheckedWhenQueued(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := runningModdedWorld(t)
	grantModsManage(t, db)

	tests := []struct {
		name   string
		u      *store.User
		body   map[string]any
		status int
		want   string
	}{
		{
			"an uninstall another mod needs", admin,
			map[string]any{"action": "uninstall", "full_name": "ValheimModding-Jotunn"},
			http.StatusConflict, "required_by",
		},
		{
			"disabling the mod loader", admin,
			map[string]any{"action": "disable", "full_name": manager.BepInExPack},
			http.StatusConflict, "mod loader",
		},
		{
			"disabling a mod an enabled one needs", admin,
			map[string]any{"action": "disable", "full_name": "ValheimModding-Jotunn"},
			http.StatusConflict, "OdinPlus-OdinArchitect",
		},
		{
			"a mod that is not installed", admin,
			map[string]any{"action": "uninstall", "full_name": "Ns-Missing"},
			http.StatusNotFound, "not_found",
		},
		{
			"removing configs without config.edit", member,
			map[string]any{"action": "uninstall", "full_name": "OdinPlus-OdinArchitect", "remove_configs": true},
			http.StatusForbidden, "forbidden",
		},
		{
			"an unknown action", admin,
			map[string]any{"action": "explode", "full_name": "OdinPlus-OdinArchitect"},
			http.StatusUnprocessableEntity, "action",
		},
		{
			"a version on an uninstall", admin,
			map[string]any{"action": "uninstall", "full_name": "OdinPlus-OdinArchitect", "version": "1.7.0"},
			http.StatusUnprocessableEntity, "version",
		},
		{
			"removal options on a disable", admin,
			map[string]any{"action": "disable", "full_name": "OdinPlus-OdinArchitect", "remove_orphans": true},
			http.StatusUnprocessableEntity, "remove_orphans",
		},
		{"no package", admin, map[string]any{"action": "disable"}, http.StatusUnprocessableEntity, "full_name"},
	}
	for _, tc := range tests {
		rec := postQueueChange(t, rt, tc.u, tc.body)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: status = %d (%s), want %d naming %s", tc.name, rec.Code, rec.Body, tc.status, tc.want)
		}
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want nothing queued by refused requests", queued)
	}
}

// TestQueuingTheCurrentStateCancelsAQueuedToggle asserts "disable, then enable again" leaves
// nothing queued, and a newer change replaces an older one for the same mod.
func TestQueuingTheCurrentStateCancelsAQueuedToggle(t *testing.T) {
	t.Parallel()
	rt, _, admin, _, _ := runningModdedWorld(t)

	rec := postQueueChange(t, rt, admin, map[string]any{"action": "disable", "full_name": "OdinPlus-OdinArchitect"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("queue disable = %d (%s)", rec.Code, rec.Body)
	}
	var view queuedModView
	decodeInto(t, rec, &view)
	if view.Action != store.ModQueueDisable || view.Version != "" {
		t.Errorf("queued view = %+v, want a disable with no version", view)
	}
	rec = postQueueChange(t, rt, admin, map[string]any{"action": "enable", "full_name": "OdinPlus-OdinArchitect"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("queue enable of an enabled mod = %d (%s), want 204", rec.Code, rec.Body)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Fatalf("queue = %+v, want the disable cancelled", queued)
	}

	if rec := postQueue(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue install = %d (%s)", rec.Code, rec.Body)
	}
	rec = postQueueChange(t, rt, admin, map[string]any{"action": "uninstall", "full_name": "OdinPlus-OdinArchitect"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("queue uninstall = %d (%s)", rec.Code, rec.Body)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 1 || queued[0].Action != store.ModQueueUninstall {
		t.Errorf("queue = %+v, want the uninstall alone", queued)
	}
}

// TestAQueuedDisableRunsOnceTheServerIsStopped asserts the queue leaves a running server alone
// and disables the mod, credited to whoever queued it, once the server is stopped.
func TestAQueuedDisableRunsOnceTheServerIsStopped(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := runningModdedWorld(t)
	queue := rt.instances.ctl.Supervisor.ModQueue
	if rec := postQueueChange(t, rt, admin, map[string]any{
		"action": "disable", "full_name": "OdinPlus-OdinArchitect",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	queue.Drain(t.Context())
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_toggle'`); n != 0 {
		t.Fatalf("%d toggle jobs ran against a running server", n)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	queue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_toggle")); got.Status != "succeeded" {
		t.Fatalf("queued disable = %+v, want succeeded", got)
	}
	if installedRows(t, db)["OdinPlus-OdinArchitect"].Enabled {
		t.Error("OdinArchitect is still enabled")
	}
	if exists(serverPath(dataDir, odinDLL)) {
		t.Errorf("%s is still where BepInEx loads it", odinDLL)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want empty", queued)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM audit_log
		WHERE action = 'instances.mods.disable' AND user_id = '`+admin.ID+`'`); n != 1 {
		t.Errorf("%d disable audit entries for the queuing user, want 1", n)
	}
}

// TestAQueuedUninstallRemovesItsConfigsWhenAsked asserts a queued uninstall plans its config
// files when it runs and removes them with the package.
func TestAQueuedUninstallRemovesItsConfigsWhenAsked(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := runningModdedWorld(t)
	const own = "BepInEx/config/com.odinplus.odinarchitect.cfg"
	writeServerFile(t, dataDir, own, "## Settings file was created by plugin OdinArchitect v1.7.0\n")
	writeServerFile(t, dataDir, "BepInEx/config/Operator.cfg", "written by hand")
	if rec := postQueueChange(t, rt, admin, map[string]any{
		"action": "uninstall", "full_name": "OdinPlus-OdinArchitect", "remove_configs": true,
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_uninstall")); got.Status != "succeeded" {
		t.Fatalf("queued uninstall = %+v, want succeeded", got)
	}
	if _, ok := installedRows(t, db)["OdinPlus-OdinArchitect"]; ok {
		t.Error("OdinArchitect is still installed")
	}
	if exists(serverPath(dataDir, own)) {
		t.Errorf("%s survived the uninstall", own)
	}
	if !exists(serverPath(dataDir, "BepInEx/config/Operator.cfg")) {
		t.Error("the operator's own config was removed")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM audit_log WHERE action = 'instances.mods.uninstall'
		AND detail LIKE '%com.odinplus.odinarchitect.cfg%'`); n != 1 {
		t.Errorf("%d uninstall audit entries naming the config, want 1", n)
	}
}

// TestAQueuedChangeThatNoLongerAppliesIsDropped asserts the queue checks a change again when it
// runs: one the installed mods refuse, or one its requester may no longer make, runs no job and
// leaves the queue.
func TestAQueuedChangeThatNoLongerAppliesIsDropped(t *testing.T) {
	t.Parallel()
	rt, db, admin, member, _ := runningModdedWorld(t)
	seed(t, db, `UPDATE instance_grants SET perms = '["mods.manage","config.edit"]'
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)
	if rec := postQueueChange(t, rt, member, map[string]any{
		"action": "uninstall", "full_name": "OdinPlus-OdinArchitect", "remove_configs": true,
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue uninstall: status = %d (%s)", rec.Code, rec.Body)
	}
	// Queued behind the handler's back: Jotunn is needed by an enabled mod.
	if err := db.QueueModInstall(t.Context(), &store.QueuedModInstall{
		InstanceID: "inst-a", FullName: "ValheimModding-Jotunn", Action: store.ModQueueDisable, RequestedBy: admin.ID,
	}); err != nil {
		t.Fatal(err)
	}

	grantModsManage(t, db)
	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	queue := rt.instances.ctl.Supervisor.ModQueue
	queue.Drain(t.Context())
	queue.Drain(t.Context())

	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind IN ('mod_uninstall', 'mod_toggle')`); n != 0 {
		t.Errorf("%d jobs ran for changes that no longer apply, want none", n)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want both entries dropped", queued)
	}
}

// startModdedServer starts the fake container of a stopped runningModdedWorld server, marks it
// running and has its stops save the world.
func startModdedServer(t *testing.T, rt *Server, db *store.DB) *runtime.FakeContainer {
	t.Helper()
	fake := rt.instances.ctl.Supervisor.Runtime.(*runtime.Fake)
	var containerID string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT container_id FROM instances WHERE id = 'inst-a'`).Scan(&containerID); err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), containerID); err != nil {
		t.Fatal(err)
	}
	savesOnStop(fake)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	return fake.Get(containerID)
}

// restartAfterPlayers posts a restart that waits for players and returns its chain job.
func restartAfterPlayers(t *testing.T, rt *Server, u *store.User) string {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/restart",
		strings.NewReader(`{"wait_minutes":5}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restart = %d (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	return stub.JobID
}

// drainUntilRunning drains the queue until the server's owed start has it running again.
func drainUntilRunning(t *testing.T, rt *Server, db *store.DB) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for storedState(t, db) != "running" {
		if time.Now().After(deadline) {
			t.Fatalf("state = %q, want running after the queue", storedState(t, db))
		}
		rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
		time.Sleep(20 * time.Millisecond)
	}
}

// TestARestartThatWaitsForPlayersAppliesTheQueue asserts a restart that waits for an empty
// server still hands it to the queue: the chain ends with the server stopped, and the queue
// disables the mod and starts it again.
func TestARestartThatWaitsForPlayersAppliesTheQueue(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	container := startModdedServer(t, rt, db)
	container.Stdout("Connections 0 ZDOS:1  sent:0 recv:0\n")
	if rec := postQueueChange(t, rt, admin, map[string]any{
		"action": "disable", "full_name": "OdinPlus-OdinArchitect",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}

	if got := waitJob(t, rt, admin, restartAfterPlayers(t, rt, admin)); got.Status != "succeeded" {
		t.Fatalf("restart chain = %+v, want succeeded", got)
	}
	if got := storedState(t, db); got != "stopped" {
		t.Fatalf("state after the chain = %q, want stopped while a change is queued", got)
	}
	drainUntilRunning(t, rt, db)
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_toggle")); got.Status != "succeeded" {
		t.Fatalf("queued disable = %+v, want succeeded", got)
	}
	if installedRows(t, db)["OdinPlus-OdinArchitect"].Enabled {
		t.Error("OdinArchitect is still enabled after the restart")
	}
}

// TestAChangeQueuedWhileARestartWaitsIsApplied asserts the queue is read when the restart stops
// the server, not when it was asked for, so a change queued during the wait is applied by it.
func TestAChangeQueuedWhileARestartWaitsIsApplied(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	container := startModdedServer(t, rt, db)
	container.Stdout("Connections 2 ZDOS:1  sent:0 recv:0\n")

	chain := restartAfterPlayers(t, rt, admin)
	time.Sleep(200 * time.Millisecond)
	if row, err := db.JobByID(t.Context(), chain); err != nil || row.Status != "running" {
		t.Fatalf("chain = %+v, %v, want it waiting while two players are connected", row, err)
	}
	if rec := postQueueChange(t, rt, admin, map[string]any{
		"action": "uninstall", "full_name": "OdinPlus-OdinArchitect",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue during the wait: status = %d (%s)", rec.Code, rec.Body)
	}
	container.Stdout("Connections 0 ZDOS:1  sent:0 recv:0\n")

	if got := waitJob(t, rt, admin, chain); got.Status != "succeeded" {
		t.Fatalf("restart chain = %+v, want succeeded", got)
	}
	drainUntilRunning(t, rt, db)
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_uninstall")); got.Status != "succeeded" {
		t.Fatalf("queued uninstall = %+v, want succeeded", got)
	}
	if _, ok := installedRows(t, db)["OdinPlus-OdinArchitect"]; ok {
		t.Error("OdinArchitect is still installed after the restart")
	}
}

// TestQueuedUpdatesLeaveAQueuedRemoval asserts Update all on a running server keeps a removal
// already queued for one of its mods, and the removal runs on its own ahead of the updates.
func TestQueuedUpdatesLeaveAQueuedRemoval(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	targets := previewUpdatesOf(t, rt, admin).Targets
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueueChange(
		t,
		rt,
		admin,
		map[string]any{"action": "uninstall", "full_name": "Ns-Only"},
	); rec.Code != http.StatusCreated {
		t.Fatalf("queue uninstall = %d (%s)", rec.Code, rec.Body)
	}
	if rec := postQueueUpdates(t, rt, admin, targets); rec.Code != http.StatusCreated {
		t.Fatalf("queue updates = %d (%s)", rec.Code, rec.Body)
	}
	queued := listQueue(t, rt, admin)
	if len(queued) == 0 || queued[0].FullName != "Ns-Only" || queued[0].Action != store.ModQueueUninstall {
		t.Fatalf("queue = %+v, want Ns-Only's uninstall kept at the head", queued)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if got := waitJob(t, rt, admin, lastJobOfKind(t, db, "mod_uninstall")); got.Status != "succeeded" {
		t.Fatalf("queued uninstall = %+v, want succeeded", got)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'
		AND created_at > (SELECT created_at FROM job_runs WHERE kind = 'mod_uninstall')`); n != 0 {
		t.Errorf("%d install jobs submitted with the uninstall, want the updates left for the next pass", n)
	}
	if _, ok := installedRows(t, db)["Ns-Only"]; ok {
		t.Error("Ns-Only is still installed")
	}
}

// TestQueuedUpdatesDoNotJumpAQueuedRemoval asserts an update queued behind a removal waits for
// it: the update at the head runs alone, and the one behind the removal stays queued.
func TestQueuedUpdatesDoNotJumpAQueuedRemoval(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := updateWorld(t)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, admin, "Ns-Other", "1.1.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue Ns-Other = %d (%s)", rec.Code, rec.Body)
	}
	if rec := postQueueChange(
		t,
		rt,
		admin,
		map[string]any{"action": "uninstall", "full_name": "Ns-Only"},
	); rec.Code != http.StatusCreated {
		t.Fatalf("queue uninstall = %d (%s)", rec.Code, rec.Body)
	}
	if rec := postQueue(t, rt, admin, "Ns-Lib", "1.1.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue Ns-Lib = %d (%s)", rec.Code, rec.Body)
	}

	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())

	queued := listQueue(t, rt, admin)
	if len(queued) != 2 || queued[0].FullName != "Ns-Only" || queued[1].FullName != "Ns-Lib" {
		t.Errorf("queue after one pass = %+v, want Ns-Only's uninstall then Ns-Lib's update", queued)
	}
}

// TestADirectSwitchWithdrawsAQueuedOne asserts enabling or disabling a mod on a stopped server
// takes any switch queued for it off the queue, so the queue cannot undo it later.
func TestADirectSwitchWithdrawsAQueuedOne(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := runningModdedWorld(t)
	if rec := postQueueChange(t, rt, admin, map[string]any{
		"action": "disable", "full_name": "OdinPlus-OdinArchitect",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("queue disable = %d (%s)", rec.Code, rec.Body)
	}
	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)

	rec := patchMod(t, rt, admin, "OdinPlus-OdinArchitect", map[string]any{"enabled": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("enable an enabled mod = %d (%s), want 200 with the row", rec.Code, rec.Body)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 0 {
		t.Errorf("queue = %+v, want the queued disable withdrawn", queued)
	}
}
