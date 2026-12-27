//go:build integration

// Proves the provision job end to end against a real daemon: POST /instances, a real
// SteamCMD run (the stub image, never Steam), a real `cp -a --reflink=auto` clone, and —
// only inside a uid-10000 container, matching production (08 §2) — a real container
// creation. Everywhere else this process runs as some other uid, which is exactly the
// case A4's ownership check exists to catch, so this test asserts whichever outcome the
// environment actually supports rather than assuming one.
package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/config"
	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

const (
	integrationGameImage     = "valmin/valheim-stub:dev"
	integrationSteamCMDImage = "valmin/steamcmd-stub:dev"
)

func waitForJobTerminal(t *testing.T, rt *Server, admin *store.User, jobID string) jobView {
	t.Helper()
	// Every 500 ms: the chain's per-IP limiter is 300 requests a minute (11 §7), and a
	// tighter poll interval can exhaust it before the job finishes, failing the poller
	// itself with a 429 instead of the job it is waiting on.
	deadline := time.Now().Add(3 * time.Minute)
	var last jobView
	for time.Now().Before(deadline) {
		rec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+jobID, http.NoBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("polling job %s: status %d (%s)", jobID, rec.Code, rec.Body)
		}
		decodeInto(t, rec, &last)
		switch last.Status {
		case "succeeded", "failed", "cancelled":
			return last
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("job %s did not reach a terminal status in time, last = %+v", jobID, last)
	return jobView{}
}

// TestCreateInstanceProvisionsEndToEnd is the provisioning capstone.
func TestCreateInstanceProvisionsEndToEnd(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := testConfig(t)
	cfg.Server.ExternalURL = testOrigin
	cfg.Data.Root = dir
	cfg.Data.HostRoot = dir
	cfg.Game.Image = integrationGameImage
	cfg.Game.SteamCMDImage = integrationSteamCMDImage
	cfg.Jobs.ProgressInterval = config.Duration(10 * time.Millisecond)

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
	admin := &store.User{ID: "u-admin", Username: "ada", Role: store.RoleAdmin}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("e2e-provision"))))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var stub jobView
	decodeInto(t, rec, &stub)
	if stub.InstanceID == nil {
		t.Fatal("job stub carries no instance_id")
	}
	instanceID := *stub.InstanceID

	final := waitForJobTerminal(t, rt, admin, stub.JobID)

	instRec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/"+instanceID, http.NoBody))
	var inst store.Instance
	decodeInto(t, instRec, &inst)

	if os.Getuid() == instance.WantCloneUID {
		// Only true inside a uid-10000 container, matching production (08 §2): the full
		// happy path, all the way through a real container.
		assertProvisionSucceeded(t, rt, admin, d, stub.JobID, instanceID, &final, &inst)
		return
	}

	// The common case for a dev/CI host: this test process is not uid 10000, so A4's
	// ownership check must catch the mismatch and fail the job loudly — never silently
	// accept it, and never chown to repair it.
	if final.Status != "failed" {
		t.Fatalf("job = %+v, want failed (a uid mismatch went uncaught)", final)
	}
	if inst.State != "error" {
		t.Errorf("instance state = %q, want error", inst.State)
	}
	if inst.ContainerID != nil {
		t.Error("a job that failed before container creation must not have a container_id")
	}
}

func assertProvisionSucceeded(
	t *testing.T, rt *Server, admin *store.User, d *runtime.Docker,
	jobID, instanceID string, final *jobView, inst *store.Instance,
) {
	t.Helper()
	if final.Status != "succeeded" {
		t.Fatalf("job = %+v, want succeeded\n%s", final, jobBody(t, rt, admin, jobID))
	}
	if inst.State != "stopped" {
		t.Errorf("instance state = %q, want stopped", inst.State)
	}
	if inst.ContainerID == nil {
		t.Fatal("instance has no container_id after a succeeded provision")
	}
	build, err := rt.instances.DB.GameBuild(t.Context(), deref(inst.GameBuildID))
	if err != nil || build.WorldVersion != 42 || !build.Downloaded {
		t.Errorf("the downloaded build = %+v, %v, want world 42 recorded from the download", build, err)
	}
	t.Cleanup(func() { _ = d.ForceRemove(context.Background(), *inst.ContainerID) })

	c, err := d.Inspect(t.Context(), *inst.ContainerID)
	if err != nil {
		t.Fatalf("inspect created container: %v", err)
	}
	if c.Labels["io.valmin.instance.id"] != instanceID {
		t.Errorf("labels = %v, missing the instance id", c.Labels)
	}
	if c.Running {
		t.Error("provision must not start the container — that is the start job's")
	}
}

// jobBody is the job resource as the API serves it, for a failure message. Named apart
// from jobLog (mods_bepinex_test.go), which reads the job's `log` column: two helpers with
// one name compiled fine under `go test` and broke `go test -tags=integration`, which is
// the build nothing runs unless a Docker daemon is up.
func jobBody(t *testing.T, rt *Server, admin *store.User, jobID string) string {
	t.Helper()
	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/jobs/"+jobID, http.NoBody))
	return rec.Body.String()
}
