package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/valminhq/valmin/internal/crypto"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// provisionWorld is world()'s shape, but with a real, writable Data.Root/HostRoot: the
// provision job's Runner touches the filesystem the moment Submit returns (it runs in its
// own goroutine), and world()'s router points Data.Root at /srv/valmin, which does not
// exist in a test environment.
func provisionWorld(t *testing.T) (rt *Server, db *store.DB, admin, member *store.User) {
	t.Helper()
	dir := t.TempDir()

	cfg := testConfig(t)
	cfg.Server.ExternalURL = testOrigin
	cfg.Data.Root = dir
	cfg.Data.HostRoot = dir

	k, err := crypto.NewKeeper(bytes.Repeat([]byte{7}, crypto.MasterKeyLen), []byte("salt"), "1")
	if err != nil {
		t.Fatal(err)
	}
	h, _ := health(t)

	rt, err = NewServer(
		&Dependencies{
			Config:           &cfg,
			Patterns:         instance.DefaultPatterns,
			DB:               h.DB,
			Keeper:           k,
			BootstrapPending: false,
			Engine:           testEngine(t, h.DB, &cfg),
			Runtime:          runtime.NewFake(),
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

	return rt, h.DB,
		&store.User{ID: "u-admin", Username: "ada", Role: store.RoleAdmin},
		&store.User{ID: "u-member", Username: "mel", Role: store.RoleMember}
}

func validCreateBody(name string) map[string]any {
	return map[string]any{
		"name": name, "server_name": "My Server", "world_name": "MyWorld", "password": "hunter2",
	}
}

// TestCreateInstanceValidatesLaunchConfig is 03 §1.3's three rules, checked at this
// boundary in addition to instance.BuildSpec's own re-check (G2).
func TestCreateInstanceValidatesLaunchConfig(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)
	body := map[string]any{
		"name": "bad-config", "server_name": "same", "world_name": "same", "password": "abc",
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
	}

	var got struct {
		Error struct {
			Details struct {
				Fields []struct {
					Field string `json:"field"`
					Code  string `json:"code"`
				} `json:"fields"`
			} `json:"details"`
		} `json:"error"`
	}
	decodeInto(t, rec, &got)
	if len(got.Error.Details.Fields) < 2 {
		t.Errorf("fields = %+v, want at least password_too_short and world_same_as_server",
			got.Error.Details.Fields)
	}
}

// TestCreateInstanceRefusesAWorldNameThatIsAPath asserts a world name that would put the world's files in
// another folder is refused before a server exists, and one that only looks unusual is not.
func TestCreateInstanceRefusesAWorldNameThatIsAPath(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	for i, tc := range []struct {
		world string
		want  int
	}{
		{"", http.StatusUnprocessableEntity},
		{" ", http.StatusUnprocessableEntity},
		{"a/b", http.StatusUnprocessableEntity},
		{"../b", http.StatusUnprocessableEntity},
		{"/b", http.StatusUnprocessableEntity},
		{"b/", http.StatusUnprocessableEntity},
		{`a\b`, http.StatusUnprocessableEntity},
		{".", http.StatusUnprocessableEntity},
		{"..", http.StatusUnprocessableEntity},
		{"Old World v1.2", http.StatusAccepted},
	} {
		name := fmt.Sprintf("world-name-%d", i)
		body := validCreateBody(name)
		body["world_name"] = tc.world
		rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
		if rec.Code != tc.want {
			t.Errorf("world name %q = %d %s, want %d", tc.world, rec.Code, rec.Body, tc.want)
		}
		if tc.want == http.StatusAccepted {
			continue
		}
		if !strings.Contains(rec.Body.String(), `"field":"world_name"`) {
			t.Errorf("world name %q: %s does not name the field", tc.world, rec.Body)
		}
		if n := countInstancesNamed(t, db, name); n != 0 {
			t.Errorf("world name %q left a server behind", tc.world)
		}
	}
}

func TestCreateInstanceRejectsUnsafeLimits(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{name: "memory", field: "mem_limit_mb", value: 2048},
		{name: "cpu", field: "cpu_limit", value: -0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := validCreateBody("bad-" + tc.name)
			body[tc.field] = tc.value
			rec := as(rt, admin, httptest.NewRequest(
				http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
			}
			if got := errCode(t, rec); got != "validation_failed" {
				t.Errorf("code = %q, want validation_failed", got)
			}
		})
	}
}

// TestCreateInstanceTakesABackupPolicy asserts a create stores the backup policy it carries and
// refuses a negative retention count.
func TestCreateInstanceTakesABackupPolicy(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)

	body := validCreateBody("protected")
	body["backup_keep_cold"], body["backup_keep_hot"], body["backup_on_restart"] = 7, 0, true
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	inst := instanceNamed(t, db, "protected")
	if inst.BackupKeepCold != 7 || inst.BackupKeepHot != 0 || !inst.BackupOnRestart {
		t.Errorf("backup policy = %d/%d/%v, want 7/0/true",
			inst.BackupKeepCold, inst.BackupKeepHot, inst.BackupOnRestart)
	}

	body = validCreateBody("negative")
	body["backup_keep_cold"] = -1
	rec = as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("negative count: status = %d, want 422 (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "backup_keep_cold") {
		t.Errorf("negative count: body %s does not name backup_keep_cold", rec.Body)
	}
}

// TestCreateInstanceAlertsAboutAHungServer asserts a new server reports that it stopped
// responding, without being restarted for it.
func TestCreateInstanceAlertsAboutAHungServer(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("watched"))))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	if inst := instanceNamed(t, db, "watched"); inst.Watchdog != string(instance.WatchdogAlert) {
		t.Errorf("watchdog = %q, want %q", inst.Watchdog, instance.WatchdogAlert)
	}
}

// TestCreateInstanceRequiresAName is the one field 03 §1.3 does not already cover: the
// panel's own unique label, distinct from the in-game server_name.
func TestCreateInstanceRequiresAName(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)
	body := validCreateBody("")
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422 (%s)", rec.Code, rec.Body)
	}
}

// TestCreateInstanceRejectsDuplicateName proves store.ErrInstanceNameTaken reaches the
// wire as 409 name_taken, distinct from a port collision.
func TestCreateInstanceRejectsDuplicateName(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)

	first := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("dupe-name"))))
	if first.Code != http.StatusAccepted {
		t.Fatalf("first create status = %d, want 202 (%s)", first.Code, first.Body)
	}

	second := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("dupe-name"))))
	if second.Code != http.StatusConflict {
		t.Fatalf("second create status = %d, want 409 (%s)", second.Code, second.Body)
	}
	if got := errCode(t, second); got != "name_taken" {
		t.Errorf("code = %q, want name_taken", got)
	}
}

// TestCreateInstanceReturns202AndMovesInstanceToProvisioning is 11 §3's contract end to
// end: the response is a job, never the instance, and by the time it is written the
// instance row already exists and has already been claimed into `provisioning` — both
// happen synchronously before Submit returns (12 §6's Claim phase).
func TestCreateInstanceReturns202AndMovesInstanceToProvisioning(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody("fresh-instance"))))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/api/v1/jobs/") {
		t.Errorf("Location = %q, want /api/v1/jobs/...", loc)
	}

	var stub struct {
		JobID  string `json:"job_id"`
		Kind   string `json:"kind"`
		Status string `json:"status"`
	}
	decodeInto(t, rec, &stub)
	if stub.JobID == "" {
		t.Error("job_id is empty")
	}
	if stub.Kind != "provision" {
		t.Errorf("kind = %q, want provision", stub.Kind)
	}
	if stub.Status != "running" {
		t.Errorf("status = %q, want running (claim already committed, 11 §3)", stub.Status)
	}

	var state string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT state FROM instances WHERE name = ?`, "fresh-instance").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "provisioning" {
		t.Errorf("instance state = %q, want provisioning", state)
	}
}

// TestCreateInstanceWritesAnAuditEntryLinkedToTheProvisionJob asserts that the claim records who
// created the server and whether it came from a blank definition or a manifest.
func TestCreateInstanceWritesAnAuditEntryLinkedToTheProvisionJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, source, ip string
		create           func(t *testing.T, rt *Server, admin *store.User, name string) *httptest.ResponseRecorder
	}{
		{
			"new", "new", "192.0.2.1",
			func(t *testing.T, rt *Server, admin *store.User, name string) *httptest.ResponseRecorder {
				return as(rt, admin, httptest.NewRequest(
					http.MethodPost, "/api/v1/instances", jsonBody(t, validCreateBody(name))))
			},
		},
		{
			"manifest", "manifest", "",
			func(t *testing.T, rt *Server, admin *store.User, name string) *httptest.ResponseRecorder {
				body := createInstanceRequest{
					Name: name, ServerName: "My Server", WorldName: "MyWorld", Password: "hunter2",
				}
				rec := httptest.NewRecorder()
				rt.instances.createInstance(rec, httptest.NewRequest(
					http.MethodPost, "/api/v1/instances/import", http.NoBody),
					admin, &body, control.OperationImport, &control.OperationPlan{})
				return rec
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, db, admin, _ := provisionWorld(t)
			name := "audited-" + tc.name

			rec := tc.create(t, rt, admin, name)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}
			var stub jobView
			decodeInto(t, rec, &stub)

			want := lifecycleAuditRow{
				UserID: admin.ID, ActorName: admin.Username,
				InstanceID: instanceNamed(t, db, name).ID, InstanceName: name,
				Action: "instances.create", IP: tc.ip, JobID: stub.JobID, Outcome: store.AuditRequested,
				Detail: `{"name":"` + name + `","source":"` + tc.source + `"}`,
			}
			if got := lifecycleAuditRows(t, db, want.Action); len(got) != 1 || got[0] != want {
				t.Errorf("audit rows = %+v, want exactly %+v", got, want)
			}
		})
	}
}

// TestCreateInstanceRejectsAnUnresolvableMod is Q42's request-time check. The whole point
// of validating here rather than in the job is that the caller is told before anything is
// provisioned — so the assertion is not only the 409 but the *absence* of a row: a create
// that failed on its mod list must leave no half-made server and no port claimed.
func TestCreateInstanceRejectsAnUnresolvableMod(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)

	body := validCreateBody("modded-nope")
	body["mods"] = []map[string]any{{"full_name": "Nobody-Home", "version": "1.0.0"}}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "dependency_unresolved" {
		t.Errorf("code = %q, want dependency_unresolved", got)
	}

	var rows int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM instances WHERE name = ?`, "modded-nope").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("%d instance rows survived a rejected create, want 0", rows)
	}
}

// TestCreateInstanceRejectsAModWithNoVersion keeps the field validation with the rest of
// the body's, so a malformed mod entry is a 422 listing the field rather than a resolver
// error about a package named "".
func TestCreateInstanceRejectsAModWithNoVersion(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := provisionWorld(t)

	body := validCreateBody("modded-blank")
	body["mods"] = []map[string]any{{"full_name": "Some-Thing", "version": "  "}}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
	}
	if got := errCode(t, rec); got != "validation_failed" {
		t.Errorf("code = %q, want validation_failed", got)
	}
}

// TestCreateInstanceCarriesModsOntoTheOperation is the half of Q42 the fast suite can reach:
// the wizard's list has to survive onto the definition operation, which is what the chain's
// remaining steps are driven from and what outlives the provision job. A create whose mods
// were validated and then dropped would provision, start, and generate the world vanilla.
func TestCreateInstanceCarriesModsOntoTheOperation(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	seedResolvablePackage(t, db, "Someone-Thing", "1.2.3")

	body := validCreateBody("modded-yes")
	body["mods"] = []map[string]any{{"full_name": "Someone-Thing", "version": "1.2.3"}}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
	}

	var plan, steps string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT o.plan, o.steps FROM instance_operations o JOIN instances i ON i.id = o.instance_id
		 WHERE i.name = ?`, "modded-yes").Scan(&plan, &steps); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "Someone-Thing") {
		t.Errorf("operation plan = %s, want the chosen mod on it", plan)
	}
	if !strings.Contains(steps, "mod_install") {
		t.Errorf("operation steps = %s, want an install step for the chosen mod", steps)
	}
}

// operationPlan is the stored plan and steps of the definition operation of the instance called
// name.
func operationPlan(t *testing.T, db *store.DB, name string) (plan, steps string) {
	t.Helper()
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT o.plan, o.steps FROM instance_operations o JOIN instances i ON i.id = o.instance_id
		 WHERE i.name = ?`, name).Scan(&plan, &steps); err != nil {
		t.Fatal(err)
	}
	return plan, steps
}

// TestCreateInstanceWritesTheSeedConfigAfterTheMods asserts a seed puts the custom seed config on
// the operation, applied after the mod installs, whether the package is picked directly or comes
// with a pack that depends on it.
func TestCreateInstanceWritesTheSeedConfigAfterTheMods(t *testing.T) {
	t.Parallel()
	seedMod := instance.CustomSeed.FullName()
	tests := []struct {
		name string
		pick string
	}{
		{"direct", seedMod},
		{"in-a-pack", "Someone-Pack"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := provisionWorld(t)
			seedResolvablePackage(t, db, seedMod, "1.0.0")
			if err := db.UpsertModPackages(t.Context(),
				[]store.ModPackage{{
					Source: source.Thunderstore, FullName: "Someone-Pack", Namespace: "Someone", Name: "Pack",
					LatestVersion: "2.0.0",
				}},
				[]store.ModVersion{{
					Source: source.Thunderstore, FullName: "Someone-Pack", Version: "2.0.0",
					DependenciesJSON: `["` + seedMod + `-1.0.0"]`,
				}},
			); err != nil {
				t.Fatal(err)
			}
			version := "1.0.0"
			if tt.pick != seedMod {
				version = "2.0.0"
			}

			body := validCreateBody("seeded-" + tt.name)
			body["mods"] = []map[string]any{{"full_name": tt.pick, "version": version}}
			body["seed"] = "Abc123"
			rec := as(rt, admin, httptest.NewRequest(
				http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202 (%s)", rec.Code, rec.Body)
			}

			plan, steps := operationPlan(t, db, "seeded-"+tt.name)
			if !strings.Contains(plan, instance.CustomSeedConfig) || !strings.Contains(plan, `custom_seed = Abc123`) {
				t.Errorf("operation plan = %s, want the seed config on it", plan)
			}
			install, apply := strings.Index(steps, "mod_install"), strings.Index(steps, "config_apply")
			if install < 0 || apply < install {
				t.Errorf("operation steps = %s, want config_apply after mod_install", steps)
			}
		})
	}
}

// TestCreateInstanceRejectsABadSeed asserts a seed that is malformed, or has no custom seed
// package to read it, answers 422 on the seed field and creates nothing.
func TestCreateInstanceRejectsABadSeed(t *testing.T) {
	t.Parallel()
	seedMod := instance.CustomSeed.FullName()
	tests := []struct {
		name string
		seed string
		mods []map[string]any
	}{
		{"no-mod", "Abc123", nil},
		{"other-mod", "Abc123", []map[string]any{{"full_name": "Someone-Thing", "version": "1.2.3"}}},
		{"too-long", "Abcdefghijk", []map[string]any{{"full_name": seedMod, "version": "1.0.0"}}},
		{"space", "two words", []map[string]any{{"full_name": seedMod, "version": "1.0.0"}}},
		{"newline", "Abc\nx = 1", []map[string]any{{"full_name": seedMod, "version": "1.0.0"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := provisionWorld(t)
			seedResolvablePackage(t, db, seedMod, "1.0.0")
			seedResolvablePackage(t, db, "Someone-Thing", "1.2.3")

			body := validCreateBody("bad-seed")
			body["seed"] = tt.seed
			if tt.mods != nil {
				body["mods"] = tt.mods
			}
			rec := as(rt, admin, httptest.NewRequest(
				http.MethodPost, "/api/v1/instances", jsonBody(t, body)))
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), `"field":"seed"`) {
				t.Errorf("body = %s, want an error on the seed field", rec.Body)
			}
			var rows int
			if err := db.Reader.QueryRowContext(t.Context(),
				`SELECT COUNT(*) FROM instances WHERE name = ?`, "bad-seed").Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 0 {
				t.Errorf("%d instance rows survived a rejected create, want 0", rows)
			}
		})
	}
}

// seedResolvablePackage puts a package in the catalogue with no dependencies, plus the
// framework package the resolver adds to any closure on a vanilla instance — without that
// second row every create-with-mods resolves to dependency_unresolved on the framework
// rather than on anything the test named.
func seedResolvablePackage(t *testing.T, db *store.DB, fullName, version string) {
	t.Helper()
	packages := []store.ModPackage{
		{Source: source.Thunderstore, FullName: fullName, Namespace: "Someone", Name: "Thing", LatestVersion: version},
		{
			Source:   source.Thunderstore,
			FullName: manager.BepInExPack, Namespace: "denikson", Name: "BepInExPack_Valheim",
			LatestVersion: "5.4.2333",
		},
	}
	versions := []store.ModVersion{
		{Source: source.Thunderstore, FullName: fullName, Version: version, DependenciesJSON: "[]"},
		{Source: source.Thunderstore, FullName: manager.BepInExPack, Version: "5.4.2333", DependenciesJSON: "[]"},
	}
	if err := db.UpsertModPackages(t.Context(), packages, versions); err != nil {
		t.Fatal(err)
	}
}

// useModEngine routes both the create pre-check and a definition chain's installs to e.
func useModEngine(h *Instances, e *fakeModEngine) {
	h.Mods = e
	h.ctl.Operations.Mods = e
}

// fakeModEngine records what the create chain asked for and, when told to succeed, advances
// the operation and runs the continuation the way a finished mod_install job would.
type fakeModEngine struct {
	t         *testing.T
	h         *Instances
	db        *store.DB
	installed []string
	failOn    string
	// onInstall runs before the step's finish, where a real install has committed its rows.
	onInstall func(resolveRequest)
}

func (f *fakeModEngine) CheckResolvable(context.Context, *store.Instance, manager.PackageRequest) error {
	return nil
}

// StageReplay is what a game update calls; the create chain never does, so this fake records
// nothing and succeeds.

func (f *fakeModEngine) SubmitInstall(
	ctx context.Context, inst *store.Instance, req manager.PackageRequest,
	_ string, afterFinish func(context.Context),
) (*store.Job, error) {
	if req.FullName == f.failOn {
		return nil, errors.New("install refused")
	}
	f.installed = append(f.installed, req.FullName)
	if f.onInstall != nil {
		f.onInstall(resolveRequest{FullName: req.FullName, Version: req.Version, Source: req.Source})
	}
	if f.db != nil {
		finishStep(f.t, f.h, f.db, ctx, inst.ID, jobs.KindModInstall,
			manager.InstallPayload{FullName: req.FullName})
	}
	if afterFinish != nil {
		afterFinish(ctx)
	}
	return &store.Job{ID: store.NewID(), Kind: jobs.KindModInstall.String()}, nil
}

// finishStep runs the engine's finish hook for one succeeded step, as its finish transaction
// would.
func finishStep(
	t *testing.T, h *Instances, db *store.DB, ctx context.Context,
	instanceID string, kind jobs.Kind, payload any,
) {
	t.Helper()
	tx, err := db.Writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	err = h.ctl.Operations.OnJobFinished(ctx, tx, &jobs.FinishedJob{
		ID: store.NewID(), Kind: kind, InstanceID: &instanceID,
		Payload: payload, Status: "succeeded",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// seedChain persists a definition operation whose provision step has already completed, which
// is where the create wizard's chain picks up.
func seedChain(t *testing.T, h *Instances, db *store.DB, instanceID string, plan *control.OperationPlan) {
	t.Helper()
	if err := h.ctl.Operations.Create(t.Context(), instanceID, control.OperationCreate, "", plan); err != nil {
		t.Fatal(err)
	}
	finishStep(t, h, db, t.Context(), instanceID, jobs.KindProvision, control.ProvisionPayload{})
}

// TestAfterProvisionInstallsEveryModThenStarts is Q42's ordering, which is the whole
// feature: every chosen package goes on, in the order it was chosen, and only then is the
// server started. The world is written on that first boot, so a start that overtook the
// installs would generate it vanilla and look entirely successful doing it.
func TestAfterProvisionInstallsEveryModThenStarts(t *testing.T) {
	t.Parallel()
	rt, db, _, _ := provisionWorld(t)
	h := rt.instances
	engine := &fakeModEngine{}
	useModEngine(h, engine)

	inst := seedStoppedInstance(t, db, "chain-order")
	setContainerID(t, db, inst.ID, "container-1")
	engine.t, engine.h, engine.db = t, h, db
	seedChain(t, h, db, inst.ID, &control.OperationPlan{Mods: []manager.PackageRequest{
		{FullName: "A-One", Version: "1.0.0"},
		{FullName: "B-Two", Version: "2.0.0"},
	}, Start: true})
	h.ctl.Operations.Advance(t.Context(), inst.ID)

	if !reflect.DeepEqual(engine.installed, []string{"A-One", "B-Two"}) {
		t.Fatalf("installed %v, want both in order", engine.installed)
	}
	if !hasJobOfKind(t, db, inst.ID, "start") {
		t.Error("no start job after the chain finished; the wizard asked for one")
	}
}

// TestAfterProvisionDoesNotStartWhenAModFails is the other half, and the one worth the most.
// Starting anyway would hand the operator a running server with a freshly generated vanilla
// world and no sign that the mods they asked for are missing — the silent success CLAUDE.md
// §9 says to design against.
func TestAfterProvisionDoesNotStartWhenAModFails(t *testing.T) {
	t.Parallel()
	rt, db, _, _ := provisionWorld(t)
	h := rt.instances
	inst := seedStoppedInstance(t, db, "chain-broken")
	setContainerID(t, db, inst.ID, "container-1")
	useModEngine(h, &fakeModEngine{t: t, h: h, db: db, failOn: "B-Two"})
	seedChain(t, h, db, inst.ID, &control.OperationPlan{Mods: []manager.PackageRequest{
		{FullName: "A-One", Version: "1.0.0"},
		{FullName: "B-Two", Version: "2.0.0"},
	}, Start: true})
	h.ctl.Operations.Advance(t.Context(), inst.ID)

	if hasJobOfKind(t, db, inst.ID, "start") {
		t.Error("the server was started even though a mod failed to install")
	}
}

// TestAfterProvisionRefusesWithNoModEngine covers the wiring going missing: a panel that
// cannot install the mods must not start the server as though it had.
func TestAfterProvisionRefusesWithNoModEngine(t *testing.T) {
	t.Parallel()
	rt, db, _, _ := provisionWorld(t)
	h := rt.instances
	h.Mods = nil
	h.ctl.Operations.Mods = nil

	inst := seedStoppedInstance(t, db, "chain-unwired")
	setContainerID(t, db, inst.ID, "container-1")
	seedChain(t, h, db, inst.ID, &control.OperationPlan{
		Mods:  []manager.PackageRequest{{FullName: "A-One", Version: "1.0.0"}},
		Start: true,
	})
	h.ctl.Operations.Advance(t.Context(), inst.ID)

	if hasJobOfKind(t, db, inst.ID, "start") {
		t.Error("the server was started with no mod engine to install what was asked for")
	}
}

// setContainerID records a container on a seeded instance, which the chain's start step needs.
func setContainerID(t *testing.T, db *store.DB, instanceID, containerID string) {
	t.Helper()
	seed(t, db, `UPDATE instances SET container_id = ? WHERE id = ?`, containerID, instanceID)
}

func seedStoppedInstance(t *testing.T, db *store.DB, name string) *store.Instance {
	t.Helper()
	id := store.NewID()
	seed(t, db, `INSERT INTO instances
		(id, name, data_dir, base_port, server_name, world_name, password, public, crossplay,
		 crossplay_instance_id, state, mem_limit_mb, created_at, updated_at)
		VALUES (?, ?, ?, 2456, 'S', 'W', 'enc', 0, 0, ?, 'stopped', 2048, ?, ?)`,
		id, name, t.TempDir(), id, store.Now(), store.Now())
	inst, err := db.InstanceByID(t.Context(), id)
	if err != nil || inst == nil {
		t.Fatalf("read seeded instance: %v", err)
	}
	return inst
}

func hasJobOfKind(t *testing.T, db *store.DB, instanceID, kind string) bool {
	t.Helper()
	var n int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM job_runs WHERE instance_id = ? AND kind = ?`,
		instanceID, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// Asserts a burst of simultaneous creates each gets its own port range, rather than most being told
// the host has no range left because they all picked the same one.
func TestConcurrentCreatesEachGetAPortRange(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := provisionWorld(t)
	rt.instances.ctl.Space.Disk.Free = func(string) (uint64, error) { return 1 << 40, nil }

	const creates = 15
	codes := make([]int, creates)
	var wg sync.WaitGroup
	for i := range creates {
		wg.Go(func() {
			codes[i] = as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances",
				jsonBody(t, validCreateBody(fmt.Sprintf("burst-%d", i))))).Code
		})
	}
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusAccepted {
			t.Errorf("create %d = %d, want 202", i, code)
		}
	}
	var distinct int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(DISTINCT base_port) FROM instances`).Scan(&distinct); err != nil {
		t.Fatal(err)
	}
	if distinct != creates {
		t.Errorf("%d distinct base ports, want %d", distinct, creates)
	}
}
