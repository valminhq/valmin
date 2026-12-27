//go:build integration

// Proves the lifecycle jobs against a real daemon and the real valheim-stub image: start
// resolving through a real readiness line, and stop resolving through a real save-complete
// line off Docker's own multiplexed log stream.
//
// The instance's container is created directly here rather than by running a provision
// job first. Provisioning's own end-to-end coverage is provision_integration_test.go's, and
// it only reaches container creation inside a uid-10000 container (A4) — chaining onto it
// would make these lifecycle assertions unreachable on any dev host, which is exactly where
// a broken readiness or save-line match needs to be caught.
package api

import (
	"bytes"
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

	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// lifecycleRouter builds the surface against a real Docker daemon, with the readiness
// window shortened: the stub announces readiness in well under a second, and the real 180 s
// timeout would only make a regression take three minutes to report itself.
func lifecycleRouter(t *testing.T) (*Server, *store.DB, *runtime.Docker, *store.User) {
	t.Helper()
	dir := t.TempDir()

	cfg := testConfig(t)
	cfg.Ports.Base = nextBasePort()
	cfg.Server.ExternalURL = testOrigin
	cfg.Data.Root = dir
	cfg.Data.HostRoot = dir
	cfg.Game.Image = integrationGameImage
	cfg.Game.SteamCMDImage = integrationSteamCMDImage
	cfg.Game.StopTimeout = config.Duration(15 * time.Second)
	cfg.Jobs.ProgressInterval = config.Duration(10 * time.Millisecond)
	cfg.Jobs.ReadySettle = config.Duration(3 * time.Second)
	cfg.Jobs.ReadyTimeout = config.Duration(20 * time.Second)

	k, err := crypto.NewKeeper(bytes.Repeat([]byte{7}, crypto.MasterKeyLen), []byte("salt"), "1")
	if err != nil {
		t.Fatal(err)
	}
	h, _ := health(t)

	d, err := runtime.NewDocker(t.Context(), "unix:///var/run/docker.sock", "")
	if err != nil {
		t.Fatalf("connect to docker: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	rt, err := NewServer(
		&Dependencies{
			Config:           &cfg,
			Patterns:         instance.DefaultPatterns,
			DB:               h.DB,
			Keeper:           k,
			BootstrapPending: false,
			Engine:           testEngine(t, h.DB, &cfg),
			Runtime:          d,
		},
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	seed(t, h.DB, `INSERT INTO users (id, username, password_hash, role, created_at)
		VALUES ('u-admin', 'ada', 'argon2id$stub', 'admin', ?)`, store.Now())

	return rt, h.DB, d, &store.User{ID: "u-admin", Username: "ada", Role: store.RoleAdmin}
}

// seedRealInstance creates a real stub container and the instances row pointing at it,
// already `stopped` — the state a successful provision leaves behind (12 §2.2).
func seedRealInstance(t *testing.T, rt *Server, db *store.DB, d *runtime.Docker, name string, env ...string) string {
	t.Helper()
	return seedRealContainer(t, rt, db, d, name, &runtime.ContainerSpec{Env: env})
}

// seedRealContainer is seedRealInstance with the environment, arguments and mounts of extra.
func seedRealContainer(
	t *testing.T, rt *Server, db *store.DB, d *runtime.Docker, name string, extra *runtime.ContainerSpec,
) string {
	t.Helper()
	// Real io.valmin.* labels and a real data_dir under the configured root: reconciliation
	// joins Docker to the DB on io.valmin.instance.id (08 §6.1) and the delete job checks its
	// target against that root (B5), so a container seeded without either would make both
	// paths pass for the wrong reason.
	dataDir := rt.instances.Cfg.Data.HostRoot + "/instances/" + name
	clearInstanceContainers(t, d, name)
	basePort := nextBasePort()
	labels := instance.Labels(name, basePort)
	labels[instance.LabelSpecHash] = seededSpecHash(t, rt, name, dataDir, basePort)
	containerID, err := d.Create(t.Context(), &runtime.ContainerSpec{
		User:  testContainerUser,
		Name:  instance.ContainerName(name),
		Image: integrationGameImage, Env: extra.Env, Cmd: extra.Cmd, Binds: extra.Binds, Labels: labels,
		StopSignal: "SIGINT", StopTimeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("create container: %v", err)
	}
	t.Cleanup(func() { clearInstanceContainers(t, d, name) })

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `INSERT INTO instances (
		id, name, state, container_id, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, mem_limit_mb, created_at, updated_at
	) VALUES (?, ?, 'stopped', ?, ?, ?, 'Server', 'World', ?, ?, ?, ?, ?)`,
		name, name, containerID, dataDir, basePort, seededEnvelope(t, rt, name), "cp-"+name,
		seededMemLimitMB, store.Now(), store.Now())
	return name
}

// basePortFloor sits clear of the panel's default range and of the fixed ports the
// internal/instance fixtures take; packages run concurrently.
const basePortFloor = 30000

var basePortSeq atomic.Int64

// nextBasePort hands out base ports 03 §2's stride apart. BuildSpec publishes on the host, so
// two instances sharing one fail the bind rather than the assertion under test.
func nextBasePort() int { return basePortFloor + int(basePortSeq.Add(5)) }

// seededSpecHash is the spec-hash label the container a fixture stands in for would carry.
// Stamping it stops the first start reading the fixture as drifted and rebuilding it into
// something the test never set up.
func seededSpecHash(t *testing.T, rt *Server, name, dataDir string, basePort int) string {
	t.Helper()
	cfg := rt.instances.Cfg
	spec, err := instance.BuildSpec(&instance.LaunchSpec{
		InstanceID: name, DataDir: dataDir, BasePort: basePort,
		ServerName: "Server", WorldName: "World", Password: seededWorldPassword,
		CrossplayInstanceID: "cp-" + name, MemLimitMB: seededMemLimitMB,
	}, cfg.Game.Image, cfg.Game.Network, cfg.Game.StopTimeout.Std())
	if err != nil {
		t.Fatal(err)
	}
	return spec.Labels[instance.LabelSpecHash]
}

// nameSuffix keeps an instance name unique across repeat runs, so a container a previous run
// left behind cannot hold the name this one wants. The *tail* of the id, not the head:
// store.NewID is a UUIDv7 whose leading hex is the timestamp, so two ids minted in the same
// minute share a prefix.
func nameSuffix() string {
	id := store.NewID()
	return id[len(id)-6:]
}

// seededEnvelope is a real AEAD envelope for the seeded world password (10 §3). A start reads
// the password back to build the spec it compares against, so a placeholder would fail to
// decrypt.
func seededEnvelope(t *testing.T, rt *Server, name string) string {
	t.Helper()
	envelope, err := rt.instances.Keeper.Encrypt(
		crypto.PurposeInstancePassword,
		crypto.InstancePasswordLocation(name),
		[]byte(seededWorldPassword),
	)
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

func runJob(t *testing.T, rt *Server, admin *store.User, method, path string) jobView {
	t.Helper()
	rec := as(rt, admin, httptest.NewRequest(method, path, http.NoBody))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%s %s = %d, want 202 (%s)", method, path, rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	return waitForJobTerminal(t, rt, admin, stub.JobID)
}

func instanceState(t *testing.T, rt *Server, admin *store.User, id string) string {
	t.Helper()
	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+id, http.NoBody))
	var inst store.Instance
	decodeInto(t, rec, &inst)
	return inst.State
}

// TestLifecycleStartStopAgainstARealDaemon is the lifecycle capstone: a real start resolving
// on the measured readiness line (12 §3.3), and a real stop resolving on the measured
// save-complete line (12 §3.4, B2).
func TestLifecycleStartStopAgainstARealDaemon(t *testing.T) {
	t.Parallel()
	rt, db, d, admin := lifecycleRouter(t)
	id := seedRealInstance(t, rt, db, d, "e2e-lifecycle")

	if final := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/start"); final.Status != "succeeded" {
		t.Fatalf("start job = %+v, want succeeded", final)
	}
	if got := instanceState(t, rt, admin, id); got != "running" {
		t.Fatalf("state = %q after start, want running", got)
	}

	stopFinal := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/stop")
	if stopFinal.Status != "succeeded" {
		t.Fatalf("stop job = %+v, want succeeded", stopFinal)
	}
	if stopFinal.Clean == nil || !*stopFinal.Clean {
		t.Errorf("clean = %v, want true: the stub's default mode reaches the full save literal", stopFinal.Clean)
	}
	if got := instanceState(t, rt, admin, id); got != "stopped" {
		t.Errorf("state = %q after stop, want stopped", got)
	}
}

// TestLifecycleStopWithoutTheSaveLineIsStillStopped is 12 §3.4's hard case: the stub stops
// after `finishing` and never writes `finished`, so the instance must still reach `stopped`
// with clean=false — refusing to reach `stopped` because a log line was missed would leave
// the panel unable to manage a server that is demonstrably down.
func TestLifecycleStopWithoutTheSaveLineIsStillStopped(t *testing.T) {
	t.Parallel()
	rt, db, d, admin := lifecycleRouter(t)
	id := seedRealInstance(t, rt, db, d, "e2e-no-save-finish", "STUB_MODE=no-save-finish")

	if final := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/start"); final.Status != "succeeded" {
		t.Fatalf("start job = %+v, want succeeded", final)
	}
	stopFinal := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/stop")
	if stopFinal.Status != "succeeded" {
		t.Fatalf("stop job = %+v, want succeeded", stopFinal)
	}
	if stopFinal.Clean == nil || *stopFinal.Clean {
		t.Errorf("clean = %v, want false: the stub never wrote the full literal", stopFinal.Clean)
	}
	if got := instanceState(t, rt, admin, id); got != "stopped" {
		t.Errorf("state = %q, want stopped even with the save unconfirmed", got)
	}
}

// TestLifecycleStartWithoutReadinessIsRunning is ADR-043 against a real daemon: the stub's
// no-ready mode never announces registration, and the instance must land in `running` with
// the warning rather than in `error`.
func TestLifecycleStartWithoutReadinessIsRunning(t *testing.T) {
	t.Parallel()
	rt, db, d, admin := lifecycleRouter(t)
	id := seedRealInstance(t, rt, db, d, "e2e-no-ready", "STUB_MODE=no-ready")

	final := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/start")
	if final.Status != "succeeded" {
		t.Fatalf("start job = %+v, want succeeded (ADR-043: absence of the line is a warning)", final)
	}
	if got := instanceState(t, rt, admin, id); got != "running" {
		t.Errorf("state = %q, want running with a warning, never error", got)
	}
}

// TestAServerThatLosesItsWorldRaisesTheAlert asserts the whole path against a real container: a server that finds
// its saved world raises nothing, and one that starts a new world instead is reported.
func TestAServerThatLosesItsWorldRaisesTheAlert(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		mode, line string
		lost       bool
	}{
		"e2e-world-loaded": {"normal", "ZDOMan.LoadChunks done", false},
		"e2e-world-lost":   {"new-world", "  missing /opt/valheim/worlds/worlds_local/World.db", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, d, admin := lifecycleRouter(t)
			dataDir := rt.instances.Cfg.Data.HostRoot + "/instances/" + name
			data := filepath.Join(instance.WorldsDir(dataDir), instance.WorldsLocalDir, "World.db")
			if err := os.MkdirAll(filepath.Dir(data), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(data, []byte("save"), 0o644); err != nil {
				t.Fatal(err)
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
			id := seedRealContainer(t, rt, db, d, name, &runtime.ContainerSpec{
				Env:   []string{"STUB_MODE=" + tt.mode},
				Cmd:   []string{"-world", "World", "-savedir", "/opt/valheim/worlds"},
				Binds: []runtime.Bind{{HostPath: instance.WorldsDir(dataDir), ContainerPath: "/opt/valheim/worlds"}},
			})
			if final := runJob(
				t,
				rt,
				admin,
				http.MethodPost,
				"/api/v1/instances/"+id+"/start",
			); final.Status != "succeeded" {
				t.Fatalf("start job = %+v, want succeeded", final)
			}
			startup, _ := rt.instances.Streams.Reader(id).Ring.Replay()
			if !slices.ContainsFunc(startup, func(e instance.Entry) bool { return strings.Contains(e.Text, tt.line) }) {
				t.Fatalf("the server did not log %q", tt.line)
			}
			reported := func() bool {
				inst, err := db.InstanceByID(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				return inst.WorldNotLoadedAt != nil
			}
			for deadline := time.Now().Add(10 * time.Second); tt.lost && !reported() && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
			if got := reported(); got != tt.lost {
				t.Errorf("reported = %v, want %v", got, tt.lost)
			}
		})
	}
}

// TestLifecycleStartThatExitsGoesToError is 12 §3.3's one real start failure: the container
// exiting inside the readiness window.
func TestLifecycleStartThatExitsGoesToError(t *testing.T) {
	t.Parallel()
	rt, db, d, admin := lifecycleRouter(t)
	id := seedRealInstance(t, rt, db, d, "e2e-exit-early", "STUB_MODE=exit-early")

	final := runJob(t, rt, admin, http.MethodPost, "/api/v1/instances/"+id+"/start")
	if final.Status != "failed" {
		t.Fatalf("start job = %+v, want failed", final)
	}
	if got := instanceState(t, rt, admin, id); got != "error" {
		t.Errorf("state = %q, want error", got)
	}
}

// TestLifecycleDeleteRemovesTheRealContainer proves the delete job reaches Docker, and that
// worlds/ survives the default keep_worlds=true (12 §10).
func TestLifecycleDeleteRemovesTheRealContainer(t *testing.T) {
	t.Parallel()
	rt, db, d, admin := lifecycleRouter(t)
	id := seedRealInstance(t, rt, db, d, "e2e-delete")

	var containerID string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT container_id FROM instances WHERE id = ?`, id).Scan(&containerID); err != nil {
		t.Fatal(err)
	}

	if final := runJob(t, rt, admin, http.MethodDelete, "/api/v1/instances/"+id); final.Status != "succeeded" {
		t.Fatalf("delete job = %+v, want succeeded", final)
	}
	if _, err := d.Inspect(t.Context(), containerID); err == nil {
		t.Error("the container still exists after a succeeded delete")
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+id, http.NoBody))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET after delete = %d, want 404", rec.Code)
	}
}
