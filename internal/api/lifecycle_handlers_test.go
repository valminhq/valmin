package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

func TestJobSubmissionDuringShutdownIsUnavailable(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody)
	writeJobSubmitError(rec, req, jobs.ErrShuttingDown)
	if rec.Code != http.StatusServiceUnavailable || errCode(t, rec) != "unavailable" {
		t.Fatalf("shutdown submission = %d %s, want 503 unavailable", rec.Code, rec.Body.String())
	}
}

// waitJob polls GET /jobs/{id} until it reaches a terminal status, the same wait
// provision_integration_test.go's build-tagged version does — this one runs against the
// fake runtime, so it never needs a real Docker daemon.
func waitJob(t *testing.T, rt *Server, u *store.User, jobID string) jobView {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last jobView
	for time.Now().Before(deadline) {
		rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+jobID, http.NoBody))
		decodeInto(t, rec, &last)
		switch last.Status {
		case "succeeded", "failed", "cancelled":
			return last
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job %s did not reach a terminal status in time, last = %+v", jobID, last)
	return jobView{}
}

// lifecycleWorld is world()'s shape, but it hands the test the *runtime.Fake behind the
// router so containers can be scripted, and it seeds one instance with a real fake
// container already attached — every lifecycle handler requires one. Each configure func
// adjusts the config before the server is built.
func lifecycleWorld(
	t *testing.T, configure ...func(*config.Config),
) (rt *Server, db *store.DB, fake *runtime.Fake, admin, member *store.User) {
	t.Helper()
	dir := t.TempDir()

	cfg := testConfig(t)
	cfg.Server.ExternalURL = testOrigin
	cfg.Data.Root = dir
	cfg.Data.HostRoot = dir
	// ADR-043's fallback only fires once ready_settle elapses; the default (15s) would make
	// every start/restart test here wait it out for real.
	cfg.Jobs.ReadySettle = config.Duration(20 * time.Millisecond)
	cfg.Jobs.ReadyTimeout = config.Duration(2 * time.Second)
	for _, c := range configure {
		c(&cfg)
	}

	k, err := crypto.NewKeeper(bytes.Repeat([]byte{7}, crypto.MasterKeyLen), []byte("salt"), "1")
	if err != nil {
		t.Fatal(err)
	}
	h, _ := health(t)

	fake = runtime.NewFake()
	rt, err = NewServer(
		&Dependencies{
			Config:           &cfg,
			Patterns:         instance.DefaultPatterns,
			DB:               h.DB,
			Keeper:           k,
			BootstrapPending: false,
			Engine:           testEngine(t, h.DB, &cfg),
			Runtime:          fake,
		},
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	for _, u := range []struct {
		id, name string
		role     store.Role
	}{{"u-admin", "ada", store.RoleAdmin}, {"u-member", "mel", store.RoleMember}} {
		seed(t, h.DB, `INSERT INTO users (id, username, password_hash, role, created_at)
			VALUES (?, ?, 'argon2id$stub', ?, ?)`, u.id, u.name, string(u.role), store.Now())
	}
	return rt, h.DB, fake,
		&store.User{ID: "u-admin", Username: "ada", Role: store.RoleAdmin},
		&store.User{ID: "u-member", Username: "mel", Role: store.RoleMember}
}

// The launch fields seedInstance's container and its row must agree on. seededMemLimitMB is
// the instances.mem_limit_mb column default, which the INSERT below does not override.
const (
	seededInstanceID    = "inst-a"
	seededWorldPassword = "a-world-password"
	seededMemLimitMB    = 4096
)

// seedInstance inserts inst-a in state with a real fake container attached, returning the
// container's id so a test can script it. data_dir is built exactly as POST /instances
// builds it — host root, then instances/<id> — because the delete job checks its target
// against that root before removing anything (B5).
func seedInstance(t *testing.T, rt *Server, db *store.DB, fake *runtime.Fake, state string) string {
	t.Helper()
	// Built through instance.BuildSpec so the fixture is a container the panel could have
	// created: reconciliation joins Docker to the DB on io.valmin.instance.id (08 §6.1), and
	// the spec hash must match the row below or the next start rebuilds it as drifted. The
	// launch fields therefore mirror the INSERT exactly.
	dataDir := rt.instances.Cfg.Data.HostRoot + "/instances/inst-a"
	spec, err := instance.BuildSpec(&instance.LaunchSpec{
		InstanceID: "inst-a", DataDir: dataDir, BasePort: 2456,
		ServerName: "Server", WorldName: "World", Password: seededWorldPassword,
		CrossplayInstanceID: "cp-inst-a", MemLimitMB: seededMemLimitMB,
	}, rt.instances.Cfg.Game.Image, rt.instances.Cfg.Game.Network,
		rt.instances.Cfg.Game.StopTimeout.Std())
	if err != nil {
		t.Fatal(err)
	}
	containerID, err := fake.Create(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if state == string(instanceStateRunning) {
		if err := fake.Start(t.Context(), containerID); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A real envelope, not a placeholder: 12 §9.2's resume of an interrupted provision has
	// to decrypt it to rebuild the launch spec, and a fake string would make that path fail
	// for a reason the test never meant to assert.
	envelope, err := rt.instances.Keeper.Encrypt(
		crypto.PurposeInstancePassword,
		crypto.Location{Table: "instances", Column: "password", RowID: "inst-a"},
		[]byte(seededWorldPassword),
	)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `INSERT INTO instances (
		id, name, state, container_id, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES ('inst-a', 'inst-a', ?, ?, ?, 2456, 'Server', 'World', ?, 'cp-inst-a', ?, ?)`,
		state, containerID, dataDir, envelope, store.Now(), store.Now())
	seed(t, db, `INSERT INTO instance_grants (user_id, instance_id, role, perms, granted_at)
		VALUES ('u-member', 'inst-a', 'viewer', '[]', ?)`, store.Now())
	return containerID
}

const instanceStateRunning = "running"

// TestStartMovesStoppedToRunning is 12 §2.2's start row, exercised end to end: the fake
// container never emits the readiness line, so this also proves ADR-043's fallback lands
// the instance in `running` rather than `error`.
func TestStartMovesStoppedToRunning(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}

	var stub jobView
	decodeInto(t, rec, &stub)
	waitJob(t, rt, admin, stub.JobID)

	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "running" {
		t.Errorf("state = %q, want running", state)
	}
}

// TestStartFromErrorIsRejected is 12 §2.4: a parked instance has probable world damage, and
// retrying a start automatically would corrupt it again.
func TestStartFromErrorIsRejected(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "error")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "invalid_state" {
		t.Errorf("code = %q, want invalid_state", got)
	}
}

// TestStartGoesToErrorWhenTheContainerExits is 12 §2.2's other start row: only the
// container exiting inside the readiness window is a real failure.
func TestStartGoesToErrorWhenTheContainerExits(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	fake.OnStart = func(c *runtime.FakeContainer) { c.Exit(1) }
	installBuild(t, db, "200")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("job status = %q, want failed", final.Status)
	}
	if got, err := db.WorldPlayed(t.Context(), "inst-a"); err != nil || got.GameBuild != "200" {
		t.Errorf("the world's build = %q, %v, want 200, which may have loaded it", got.GameBuild, err)
	}

	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "error" {
		t.Errorf("state = %q, want error", state)
	}
}

// TestRestartStopsThenStarts is 12 §3.1's `stopping`→`starting` row: one job, one lock,
// ending in `running`.
func TestRestartStopsThenStarts(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	savesOnStop(fake)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/restart", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "succeeded" {
		t.Fatalf("job status = %q, want succeeded (%+v)", final.Status, final)
	}
	if final.Clean == nil || !*final.Clean {
		t.Errorf("clean = %v, want true: the save line was written before the restart", final.Clean)
	}

	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "running" {
		t.Errorf("state = %q, want running", state)
	}
	if !fake.Get(containerID).Running {
		t.Error("the fake container was never restarted")
	}
}

// TestStopRecordsCleanFalseOnTheFullLiteral is B2 at this call site: `finishing` must not
// satisfy the save-complete pattern.
func TestStopRecordsCleanFalseOnTheFullLiteral(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	fake.Get(containerID).Stdout("World save writing finishing\n")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)

	if final.Clean == nil || *final.Clean {
		t.Errorf("clean = %v, want false: the log never carried the full literal", final.Clean)
	}

	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "stopped" {
		t.Errorf("state = %q, want stopped even though the save was not confirmed", state)
	}
}

// TestStopRecordsCleanTrueOnTheFullLiteral is the positive half of the same test.
func TestStopRecordsCleanTrueOnTheFullLiteral(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	savesOnStop(fake)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)

	if final.Clean == nil || !*final.Clean {
		t.Errorf("clean = %v, want true", final.Clean)
	}
}

// TestAStopThatDockerKilledFailsWhateverItTook asserts that a stop ending in SIGKILL, exit 137
// without an OOM kill, fails as force-killed even when it took less than the stop timeout.
func TestAStopThatDockerKilledFailsWhateverItTook(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	fake.OnStop = func(c *runtime.FakeContainer) { c.Exit(137) }

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)

	if final.Status != "failed" || final.Error == nil || !strings.Contains(*final.Error, "force-killed") {
		t.Errorf("job = %s %v, want failed as force-killed", final.Status, final.Error)
	}
}

// TestDeleteWithDefaultsKeepsWorlds is 12 §10: keep_worlds defaults to true, and the panel
// never removes worlds/ outside an explicit keep_worlds=false.
func TestDeleteWithDefaultsKeepsWorlds(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	var dataDir string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT data_dir FROM instances WHERE id = 'inst-a'`).Scan(&dataDir); err != nil {
		t.Fatal(err)
	}
	worldsDir := dataDir + "/worlds"
	if err := os.MkdirAll(worldsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(instance.BackupsDir(rt.instances.Cfg.Data.Root), "inst-a")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	updateStaging := instance.UpdateStaging(dataDir)
	if err := os.MkdirAll(updateStaging, 0o755); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	waitJob(t, rt, admin, stub.JobID)

	if !dirExists(t, worldsDir) {
		t.Error("worlds/ was removed despite keep_worlds defaulting to true")
	}
	if !dirExists(t, backupDir) {
		t.Error("backup archive tree was removed despite keep_worlds defaulting to true")
	}
	if dirExists(t, updateStaging) {
		t.Error("disposable game-update staging survived instance deletion")
	}

	var count int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM instances WHERE id = 'inst-a'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("instance row still exists after a succeeded delete")
	}
}

// TestDeleteWithKeepWorldsFalseRemovesEverything is the explicit opt-out.
func TestDeleteWithKeepWorldsFalseRemovesEverything(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	var dataDir string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT data_dir FROM instances WHERE id = 'inst-a'`).Scan(&dataDir); err != nil {
		t.Fatal(err)
	}
	worldsDir := dataDir + "/worlds"
	if err := os.MkdirAll(worldsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(instance.BackupsDir(rt.instances.Cfg.Data.Root), "inst-a")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodDelete, "/api/v1/instances/inst-a?keep_worlds=false", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	waitJob(t, rt, admin, stub.JobID)

	if dirExists(t, worldsDir) {
		t.Error("worlds/ survived keep_worlds=false")
	}
	if dirExists(t, backupDir) {
		t.Error("backup archive tree survived keep_worlds=false")
	}
}

// TestDeleteOfAnErrorInstanceStopsItsRunningContainerGracefully asserts a delete from error
// sends the stop signal to a still-running container before removing it, so the world is
// saved rather than killed mid-write.
func TestDeleteOfAnErrorInstanceStopsItsRunningContainerGracefully(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	seed(t, db, `UPDATE instances SET state = 'error' WHERE id = 'inst-a'`)
	var stopped atomic.Bool
	fake.OnStop = func(*runtime.FakeContainer) { stopped.Store(true) }

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if final := waitJob(t, rt, admin, stub.JobID); final.Status != "succeeded" {
		t.Fatalf("delete job = %+v, want succeeded", final)
	}
	if !stopped.Load() {
		t.Error("the running container was removed without a graceful stop")
	}
	if fake.Get(containerID) != nil {
		t.Error("the container survived the delete")
	}
}

// TestDeleteFailureLeavesTheInstanceForRetry asserts a delete whose files cannot be removed
// fails and leaves the row in deleting, so the delete can be retried.
func TestDeleteFailureLeavesTheInstanceForRetry(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root ignores the directory mode this test relies on")
	}
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	row, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(instance.ServerDir(row.DataDir), "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, "/api/v1/instances/inst-a", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)
	if final.Status != "failed" {
		t.Fatalf("delete job = %+v, want failed", final)
	}
	row, err = db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if row == nil || row.State != string(instance.StateDeleting) {
		t.Fatalf("instance after failed delete = %+v, want deleting row for retry", row)
	}
}

func dirExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("stat %s: %v", path, err)
	return false
}

// TestStopHoldsTheSignalUntilTheServerFinishedStarting is Q57 at this call site.
//
// A SIGINT delivered before the game installs its handler does not reach the shutdown path:
// measured on l-1.0.12, one sent at the `Setting -savedir` line killed the process with exit 0
// and no save, while one sent six seconds later at the first chunk-load line saved cleanly
// (evidence/stop-timeout-2026-09-14.md). The panel reaches that window without an operator
// doing anything unusual, because `unless-stopped` restarts a crashed server underneath a row
// that still reads `running` (ADR-020) and the next stop then signals a boot seconds old.
func TestStopHoldsTheSignalUntilTheServerFinishedStarting(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	c := fake.Get(containerID)
	// A boot seconds old whose log carries no ready line yet: exactly what Docker's restart
	// policy leaves behind.
	c.StartedAt = time.Now()

	ready := make(chan struct{})
	var signalled time.Time
	fake.OnStop = func(c *runtime.FakeContainer) {
		signalled = time.Now()
		c.Stdout("World save writing finished\n")
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		c.Stdout("Game server connected\n")
		close(ready)
	}()

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)

	<-ready
	if signalled.IsZero() {
		t.Fatal("the container was never signalled")
	}
	// The assertion is ordering, not duration: the signal must follow the evidence that this
	// boot reached the point where the game honours it.
	if elapsed := signalled.Sub(c.StartedAt); elapsed < 200*time.Millisecond {
		t.Errorf("signalled %s into the boot, before the ready line: a stop must not race startup", elapsed)
	}
	if final.Status != "succeeded" {
		t.Errorf("status = %q, want succeeded", final.Status)
	}
}

// TestStopDoesNotWaitForAServerThatHasBeenUp is the other half: the wait above must not
// become a delay on every ordinary stop, nor strand a container whose ready line the panel
// never saw — an adopted one, or one that started on ADR-043's unconfirmed fallback.
func TestStopDoesNotWaitForAServerThatHasBeenUp(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	containerID := seedInstance(t, rt, db, fake, "running")
	// Up for an hour, and its log carries no ready line at all.
	fake.Get(containerID).StartedAt = time.Now().Add(-time.Hour)
	savesOnStop(fake)

	start := time.Now()
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/stop", http.NoBody))
	var stub jobView
	decodeInto(t, rec, &stub)
	final := waitJob(t, rt, admin, stub.JobID)

	if elapsed := time.Since(start); elapsed > rt.instances.Cfg.Jobs.ReadyTimeout.Std() {
		t.Errorf("stop took %s: a server past the startup window must not be waited on", elapsed)
	}
	if final.Status != "succeeded" {
		t.Errorf("status = %q, want succeeded", final.Status)
	}
}

// lifecycleAuditRow is an audit_log row with its nullable columns read as empty strings.
type lifecycleAuditRow struct {
	UserID, ActorName, InstanceID, InstanceName string
	Action, Detail, IP, JobID, Outcome          string
}

// lifecycleAuditRows returns every audit row with this action, oldest first.
func lifecycleAuditRows(t *testing.T, db *store.DB, action string) []lifecycleAuditRow {
	t.Helper()
	rows, err := db.Reader.QueryContext(t.Context(), `
		SELECT COALESCE(user_id, ''), COALESCE(actor_name, ''), COALESCE(instance_id, ''),
		       COALESCE(instance_name, ''), action, COALESCE(detail, ''), COALESCE(ip, ''),
		       COALESCE(job_id, ''), COALESCE(outcome, '')
		FROM audit_log WHERE action = ? ORDER BY created_at, id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []lifecycleAuditRow
	for rows.Next() {
		var r lifecycleAuditRow
		if err := rows.Scan(&r.UserID, &r.ActorName, &r.InstanceID, &r.InstanceName,
			&r.Action, &r.Detail, &r.IP, &r.JobID, &r.Outcome); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestOperatorJobsWriteAnAuditEntryLinkedToTheJob asserts that each operator-requested job
// records who asked, for which instance, from where, with the action's detail and the job id.
func TestOperatorJobsWriteAnAuditEntryLinkedToTheJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, state, method, target, action, detail string
	}{
		{"start", "stopped", http.MethodPost, "/api/v1/instances/inst-a/start", "instances.start", `{}`},
		{"stop", "running", http.MethodPost, "/api/v1/instances/inst-a/stop", "instances.stop", `{}`},
		{"restart", "running", http.MethodPost, "/api/v1/instances/inst-a/restart", "instances.restart", `{}`},
		{
			"delete", "stopped", http.MethodDelete, "/api/v1/instances/inst-a?keep_worlds=false",
			"instances.delete", `{"keep_worlds":false}`,
		},
		{
			"backup", "stopped", http.MethodPost, "/api/v1/instances/inst-a/backups",
			"instances.backups.create", `{}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, tc.state)
			seedWorldOnDisk(t, db)
			savesOnStop(fake)

			rec := as(rt, admin, httptest.NewRequest(tc.method, tc.target, http.NoBody))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			waitJob(t, rt, admin, stub.JobID)

			got := lifecycleAuditRows(t, db, tc.action)
			want := lifecycleAuditRow{
				UserID: admin.ID, ActorName: admin.Username,
				InstanceID: seededInstanceID, InstanceName: "inst-a",
				Action: tc.action, Detail: tc.detail, IP: "192.0.2.1",
				JobID: stub.JobID, Outcome: store.AuditRequested,
			}
			if len(got) != 1 || got[0] != want {
				t.Errorf("audit rows = %+v, want exactly %+v", got, want)
			}
		})
	}
}

// TestAWaitForPlayersQueuesACancellableChain asserts a stop, restart or consistent backup of a
// running server asked to wait for players is one chain job, audited under the action with the
// wait, and that cancelling it during the wait leaves the server running.
func TestAWaitForPlayersQueuesACancellableChain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, target, action string }{
		{"stop", "/api/v1/instances/inst-a/stop", "instances.stop"},
		{"restart", "/api/v1/instances/inst-a/restart", "instances.restart"},
		{"backup", "/api/v1/instances/inst-a/backups", "instances.backups.create"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "running")

			rec := as(
				rt,
				admin,
				httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(`{"wait_minutes":5}`)),
			)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)
			if stub.Kind != jobs.KindChain.String() {
				t.Errorf("job kind = %s, want chain", stub.Kind)
			}
			if got := lifecycleAuditRows(t, db, tc.action); len(got) != 1 || got[0].Detail != `{"wait_minutes":5}` {
				t.Errorf("audit rows = %+v, want one with the wait", got)
			}

			cancel := as(
				rt,
				admin,
				httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+stub.JobID+"/cancel", http.NoBody),
			)
			if cancel.Code >= http.StatusBadRequest {
				t.Fatalf("cancel status = %d (%s)", cancel.Code, cancel.Body)
			}
			if final := waitJob(t, rt, admin, stub.JobID); final.Status != "cancelled" {
				t.Errorf("job status = %q, want cancelled", final.Status)
			}
			var state string
			if err := db.Reader.QueryRowContext(t.Context(),
				`SELECT state FROM instances WHERE id = 'inst-a'`).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != "running" {
				t.Errorf("state = %q, want running: nothing stops during the wait", state)
			}
		})
	}
}

// TestAWaitForPlayersIsBoundedAndOnlyForWhatStopsTheServer asserts a wait outside 0 to 60
// minutes is refused before anything is queued, and a backup that stops nothing ignores it.
func TestAWaitForPlayersIsBoundedAndOnlyForWhatStopsTheServer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	for _, body := range []string{`{"wait_minutes":61}`, `{"wait_minutes":-1}`} {
		rec := as(
			rt,
			admin,
			httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/restart", strings.NewReader(body)),
		)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "wait_minutes") {
			t.Errorf("%s: status = %d (%s), want 422 naming wait_minutes", body, rec.Code, rec.Body)
		}
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/backups?mode=hot",
		strings.NewReader(`{"wait_minutes":5}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("hot backup status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if stub.Kind != jobs.KindBackup.String() {
		t.Errorf("hot backup job kind = %s, want backup: a copy that stops nothing does not wait", stub.Kind)
	}
	waitJob(t, rt, admin, stub.JobID)
}

// TestJobsNobodyRequestedWriteNoAuditEntry asserts that the submit paths the scheduler and crash
// recovery share with the endpoints leave the trail alone when no user is behind them.
func TestJobsNobodyRequestedWriteNoAuditEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, state, action string
		submit              func(h *Instances, inst *store.Instance, containerID string) (*store.Job, error)
	}{
		{
			"restart", "running", "instances.restart",
			func(h *Instances, inst *store.Instance, containerID string) (*store.Job, error) {
				return h.submitRestart(context.Background(), inst, containerID, "", "")
			},
		},
		{
			"backup", "stopped", "instances.backups.create",
			func(h *Instances, inst *store.Instance, containerID string) (*store.Job, error) {
				return h.submitBackup(context.Background(), inst, containerID, control.BackupQuiesced, "", "")
			},
		},
		{
			"delete", "stopped", "instances.delete",
			func(h *Instances, inst *store.Instance, _ string) (*store.Job, error) {
				return h.submitDelete(context.Background(), inst, true, "")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			containerID := seedInstance(t, rt, db, fake, tc.state)
			seedWorldOnDisk(t, db)
			savesOnStop(fake)
			inst, err := db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil || inst == nil {
				t.Fatalf("read seeded instance: %v", err)
			}

			job, err := tc.submit(rt.instances, inst, containerID)
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			waitJob(t, rt, admin, job.ID)

			if got := lifecycleAuditRows(t, db, tc.action); len(got) != 0 {
				t.Errorf("audit rows = %+v, want none for a job nobody requested", got)
			}
		})
	}
}

// TestAStartThatSucceedsScansForAlerts asserts a successful start submits an alert scan, so a
// mod that failed to load is reported at once, and a failed start submits none.
func TestAStartThatSucceedsScansForAlerts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		exits bool
		want  int
	}{
		{"start succeeds", false, 1},
		{"start fails", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			if tc.exits {
				fake.OnStart = func(c *runtime.FakeContainer) { c.Exit(1) }
			}

			rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/start", http.NoBody))
			var stub jobView
			decodeInto(t, rec, &stub)
			waitJob(t, rt, admin, stub.JobID)

			// The scan is submitted after the start's finish commits, so it may land a moment later.
			var scans int
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if err := db.Reader.QueryRowContext(t.Context(),
					`SELECT COUNT(*) FROM job_runs WHERE kind = 'alert_scan'`).Scan(&scans); err != nil {
					t.Fatal(err)
				}
				if scans >= tc.want || time.Now().After(deadline) {
					break
				}
			}
			if scans != tc.want {
				t.Errorf("alert scans = %d, want %d", scans, tc.want)
			}
		})
	}
}
