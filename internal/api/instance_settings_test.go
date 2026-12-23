package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// grantOperatorWith gives u-member the operator role on inst-a plus the named extras.
func grantOperatorWith(t *testing.T, db *store.DB, perms ...string) {
	t.Helper()
	raw, err := json.Marshal(perms)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instance_grants SET role = 'operator', perms = ?
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`, string(raw))
}

func patchInstance(t *testing.T, rt *Server, u *store.User, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return as(rt, u, httptest.NewRequest(http.MethodPatch, "/api/v1/instances/inst-a", jsonBody(t, body)))
}

// TestPatchSettingsRequiresTheGrantedAction is 09 §3.2: operator alone runs the server, it
// does not rename it. The extra has to be granted, and granting it must actually work.
func TestPatchSettingsRequiresTheGrantedAction(t *testing.T) {
	t.Parallel()
	rt, db, _, member := world(t)
	grantOperatorWith(t, db)

	if rec := patchInstance(t, rt, member, map[string]any{"server_name": "Renamed"}); rec.Code != http.StatusForbidden {
		t.Errorf("without the extra = %d, want 403 (%s)", rec.Code, rec.Body)
	}

	grantOperatorWith(t, db, "instance.settings")
	rec := patchInstance(t, rt, member, map[string]any{"server_name": "Renamed"})
	if rec.Code != http.StatusOK {
		t.Fatalf("with the extra = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var updated store.Instance
	decodeInto(t, rec, &updated)
	if updated.ServerName != "Renamed" {
		t.Errorf("server_name = %q, want Renamed", updated.ServerName)
	}
	if !updated.RestartRequired {
		t.Error("restart_required not set; the running server still has the old name")
	}
}

// TestPatchRenamesTheServerWithoutARestart asserts that the panel name changes in place, needs
// instance.settings, asks for no restart, and is recorded as a settings change.
func TestPatchRenamesTheServerWithoutARestart(t *testing.T) {
	t.Parallel()
	rt, db, _, member := world(t)
	grantOperatorWith(t, db)
	if rec := patchInstance(t, rt, member, map[string]any{"name": "Friday Vikings"}); rec.Code != http.StatusForbidden {
		t.Errorf("without instance.settings = %d, want 403 (%s)", rec.Code, rec.Body)
	}

	grantOperatorWith(t, db, "instance.settings")
	rec := patchInstance(t, rt, member, map[string]any{"name": "  Friday Vikings "})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var updated store.Instance
	decodeInto(t, rec, &updated)
	if updated.Name != "Friday Vikings" || updated.RestartRequired {
		t.Errorf("name = %q, restart_required = %v; want the trimmed name and no restart",
			updated.Name, updated.RestartRequired)
	}

	var detail string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT detail FROM audit_log WHERE instance_id = 'inst-a' AND action = 'instances.settings.update'`,
	).Scan(&detail); err != nil {
		t.Fatalf("audit row for the rename: %v", err)
	}
	if want := `{"changes":[{"field":"name","from":"inst-a","to":"Friday Vikings"}]}`; detail != want {
		t.Errorf("audit detail = %s, want %s", detail, want)
	}
}

// TestPatchRefusesATakenOrBlankName asserts that a name in use by another server is a 409
// name_taken and a blank one a 422, and that neither changes the row.
func TestPatchRefusesATakenOrBlankName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		code   string
	}{
		{"inst-b", http.StatusConflict, "name_taken"},
		{"   ", http.StatusUnprocessableEntity, "validation_failed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, map[string]any{"name": tc.name, "public": true})
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.status, rec.Body)
			}
			if got := errCode(t, rec); got != tc.code {
				t.Errorf("code = %q, want %s", got, tc.code)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if inst.Name != "inst-a" || inst.Public {
				t.Errorf("row = name %q, public %v; want it untouched", inst.Name, inst.Public)
			}
		})
	}
}

// TestSettingsExtraDoesNotWidenTheAdminOnlyFields asserts the new grant reaches only the
// fields it names: limits and extra_args shape the container and stay admin-only (D15).
func TestSettingsExtraDoesNotWidenTheAdminOnlyFields(t *testing.T) {
	t.Parallel()
	rt, db, _, member := world(t)
	grantOperatorWith(t, db, "instance.settings")

	for _, body := range []map[string]any{
		{"mem_limit_mb": 8192},
		{"cpu_limit": 2.0},
		{"extra_args": "-crossplay"},
		{"server_name": "Renamed", "mem_limit_mb": 8192},
	} {
		if rec := patchInstance(t, rt, member, body); rec.Code != http.StatusForbidden {
			t.Errorf("patch %v = %d, want 403", body, rec.Code)
		}
	}
}

// TestInstanceSettingsAppearsInAllowedActions asserts the UI can render the screen from
// allowed_actions rather than from a role name (F3, 09 §4.2).
func TestInstanceSettingsAppearsInAllowedActions(t *testing.T) {
	t.Parallel()
	rt, db, _, member := world(t)

	grantOperatorWith(t, db)
	if slices.Contains(allowedActions(t, rt, member), "instance.settings") {
		t.Error("instance.settings is offered without the grant")
	}

	grantOperatorWith(t, db, "instance.settings")
	if !slices.Contains(allowedActions(t, rt, member), "instance.settings") {
		t.Error("instance.settings is granted but absent from allowed_actions, so no UI can show it")
	}
}

func allowedActions(t *testing.T, rt *Server, u *store.User) []string {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/me/permissions", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("permissions = %d (%s)", rec.Code, rec.Body)
	}
	var body struct {
		Instances []struct {
			InstanceID     string   `json:"instance_id"`
			AllowedActions []string `json:"allowed_actions"`
		} `json:"instances"`
	}
	decodeInto(t, rec, &body)
	for _, inst := range body.Instances {
		if inst.InstanceID == "inst-a" {
			return inst.AllowedActions
		}
	}
	t.Fatal("inst-a is absent from the permissions payload")
	return nil
}

// TestPatchRejectsWorldName asserts world_name stays out: renaming a world moves its .db and
// .fwl pair (03 §4.1), so it is a file operation, not a column write. ADR-050 makes an
// unknown field a 400 rather than a silently dropped one, so the caller learns the edit did
// not happen (Q48).
func TestPatchRejectsWorldName(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)

	rec := patchInstance(t, rt, admin, map[string]any{"world_name": "Elsewhere"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (ADR-050) (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "malformed_json") {
		t.Errorf("code is not malformed_json: %s", rec.Body)
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	if inst.WorldName != "Worldinst-a" || inst.RestartRequired {
		t.Error("the rejected world_name still changed the row")
	}
}

// TestPatchEnforcesTheLaunchRules is 03 §1.3, checked against the merged row rather than the
// body: renaming a server can break a password the caller never mentioned.
func TestPatchEnforcesTheLaunchRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"password below the floor", map[string]any{"password": "abc"}, "password"},
		{"password inside the new server name", map[string]any{"server_name": "x pw-inst-a-secret x"}, "password"},
		{"a new password inside the existing world name", map[string]any{"password": "Worldinst-a"}, "password"},
		{
			"a world key set to anything but on",
			map[string]any{"modifiers": map[string]string{"nomap": "off"}},
			"modifiers.nomap",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, tt.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tt.field) {
				t.Errorf("the rejection does not name %s: %s", tt.field, rec.Body)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if inst.RestartRequired {
				t.Error("a rejected patch still marked the instance as changed")
			}
		})
	}
}

// TestTheHandlerAndContainerCreationAgree is G2: the same rule rejects the same value at both
// boundaries. A value the handler accepts but BuildSpec refuses is a server that provisions
// and never boots.
func TestTheHandlerAndContainerCreationAgree(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	const shortPassword = "abc"
	rec := patchInstance(t, rt, admin, map[string]any{"password": shortPassword})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("the handler accepted %q: %d", shortPassword, rec.Code)
	}
	if v := instance.ValidateLaunch("Server inst-a", "Worldinst-a", shortPassword); len(v) == 0 {
		t.Error("container creation accepts a password the handler refused (G2)")
	}
}

// TestPatchCrossplayReachesTheContainerAndKeepsTheInstanceID is Q40's own case: a server
// created without crossplay can be given it. -instanceid is immutable for the instance's
// life (A5, ADR-027), so the rebuild must carry the old one through unchanged.
func TestPatchCrossplayReachesTheContainerAndKeepsTheInstanceID(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, "/api/v1/instances/inst-a",
		jsonBody(t, map[string]any{"crossplay": true, "public": true})))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	startAndWait(t, rt, admin)

	argv := currentContainer(t, db, fake).Spec.Cmd
	if !slices.Contains(argv, "-crossplay") {
		t.Errorf("argv = %v, want -crossplay after the toggle", argv)
	}
	if !containsArgValue(argv, "-public", "1") {
		t.Errorf("argv = %v, want -public 1", argv)
	}
	if !containsArgValue(argv, "-instanceid", "cp-inst-a") {
		t.Errorf("argv = %v, want the original -instanceid preserved (A5)", argv)
	}
}

// TestPatchPasswordReachesTheContainer asserts an edited game password is what the server is
// launched with, which is only true because the start rebuilds a drifted container.
func TestPatchPasswordReachesTheContainer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	const next = "a-brand-new-password"
	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, "/api/v1/instances/inst-a",
		jsonBody(t, map[string]any{"password": next})))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	startAndWait(t, rt, admin)

	if !containsArgValue(currentContainer(t, db, fake).Spec.Cmd, "-password", next) {
		t.Error("the new password did not reach the running container")
	}
}

// auditRecordsFor lists the trail's entries for one action, newest first.
func auditRecordsFor(t *testing.T, db *store.DB, action string) []store.AuditRecord {
	t.Helper()
	rows, err := db.ListAuditLog(t.Context(), &store.AuditFilter{Action: action}, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// TestPatchSettingsAuditsExactlyWhatChanged asserts one entry per PATCH that lists only the
// fields whose value moved, under the names the body uses, and none when nothing moved.
func TestPatchSettingsAuditsExactlyWhatChanged(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body map[string]any
		// want is the entry's detail; empty means no entry is written.
		want string
	}{
		{
			"a renamed server",
			map[string]any{"server_name": "Renamed"},
			`{"changes":[{"field":"server_name","from":"Server inst-a","to":"Renamed"}]}`,
		},
		{
			"a new password is recorded without either value",
			map[string]any{"password": "a-brand-new-password"},
			`{"changes":[{"field":"password","secret":true}]}`,
		},
		{
			"only the fields that differ from the row",
			map[string]any{"server_name": "Server inst-a", "public": true, "crossplay": false},
			`{"changes":[{"field":"public","from":false,"to":true}]}`,
		},
		{
			"the resource limits",
			map[string]any{"mem_limit_mb": 8192, "cpu_limit": 2.0},
			`{"changes":[{"field":"mem_limit_mb","from":4096,"to":8192},{"field":"cpu_limit","to":2}]}`,
		},
		{
			"preset and modifiers",
			map[string]any{"preset": "hard", "modifiers": map[string]string{"combat": "hard"}},
			`{"changes":[{"field":"preset","to":"hard"},{"field":"modifiers","from":{},"to":{"combat":"hard"}}]}`,
		},
		{
			"extra arguments",
			map[string]any{"extra_args": "-crossplay"},
			`{"changes":[{"field":"extra_args","to":"-crossplay"}]}`,
		},
		{
			"retention counts",
			map[string]any{"backup_keep_cold": 3, "backup_keep_hot": 5},
			`{"changes":[{"field":"backup_keep_cold","from":2,"to":3}]}`,
		},
		{
			"one retention tier",
			map[string]any{"backup_keep_daily": 7, "backup_keep_weekly": 0},
			`{"changes":[{"field":"backup_keep_weekly","from":4,"to":0}]}`,
		},
		{
			"the restart archive",
			map[string]any{"backup_on_restart": true},
			`{"changes":[{"field":"backup_on_restart","from":false,"to":true}]}`,
		},
		{
			"launch and retention fields in one entry",
			map[string]any{"server_name": "Renamed", "backup_keep_hot": 0},
			`{"changes":[{"field":"server_name","from":"Server inst-a","to":"Renamed"},` +
				`{"field":"backup_keep_hot","from":5,"to":0}]}`,
		},
		{"values the row already holds", map[string]any{"server_name": "Server inst-a", "mem_limit_mb": 4096}, ""},
		{"the password it already has", map[string]any{"password": worldPasswordFor("inst-a")}, ""},
		{"a cleared limit that was never set", map[string]any{"cpu_limit": nil}, ""},
		{"retention it already has", map[string]any{"backup_keep_cold": 2}, ""},
		{"a status publication alone", map[string]any{"status_published": true}, ""},
		{
			"auto-stop",
			map[string]any{"auto_stop_minutes": 30},
			`{"changes":[{"field":"auto_stop_minutes","from":0,"to":30}]}`,
		},
		{"auto-stop it already has", map[string]any{"auto_stop_minutes": 0}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := world(t)
			if rec := patchInstance(t, rt, admin, tt.body); rec.Code != http.StatusOK {
				t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
			}

			rows := auditRecordsFor(t, db, "instances.settings.update")
			if tt.want == "" {
				if len(rows) != 0 {
					t.Fatalf("audit rows = %d, want none: %s", len(rows), deref(rows[0].Detail))
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("audit rows = %d, want 1", len(rows))
			}
			if got := deref(rows[0].Detail); got != tt.want {
				t.Errorf("detail = %s\nwant     %s", got, tt.want)
			}
			if deref(rows[0].InstanceID) != "inst-a" || deref(rows[0].UserID) != "u-admin" {
				t.Errorf("entry names instance %q and user %q", deref(rows[0].InstanceID), deref(rows[0].UserID))
			}
			if rows[0].IP == nil {
				t.Error("entry carries no client address")
			}
		})
	}
}

// TestPatchSettingsAuditNeverHoldsAPassword asserts neither the old nor the new game password
// reaches the trail.
func TestPatchSettingsAuditNeverHoldsAPassword(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	const next = "a-brand-new-password"
	if rec := patchInstance(t, rt, admin, map[string]any{"password": next}); rec.Code != http.StatusOK {
		t.Fatalf("patch = %d (%s)", rec.Code, rec.Body)
	}
	var dump string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COALESCE(group_concat(detail), '') FROM audit_log`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{next, worldPasswordFor("inst-a")} {
		if strings.Contains(dump, secret) {
			t.Errorf("the trail holds %q: %s", secret, dump)
		}
	}
}

// TestPatchRefusesNegativeRetentionWithoutLaunchFields asserts the retention check applies to a
// body that carries no launch field, and that a refused body changes and records nothing.
func TestPatchRefusesNegativeRetentionWithoutLaunchFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"cold count alone", map[string]any{"backup_keep_cold": -1}, "backup_keep_cold"},
		{"hot count alone", map[string]any{"backup_keep_hot": -3}, "backup_keep_hot"},
		{"days", map[string]any{"backup_keep_daily": -1}, "backup_keep_daily"},
		{"weeks", map[string]any{"backup_keep_weekly": -1}, "backup_keep_weekly"},
		{
			"beside a valid restart flag",
			map[string]any{"backup_keep_hot": -1, "backup_on_restart": true},
			"backup_keep_hot",
		},
		{"beside launch fields", map[string]any{"backup_keep_cold": -1, "server_name": "Renamed"}, "backup_keep_cold"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, tt.body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), tt.field) {
				t.Errorf("the rejection does not name %s: %s", tt.field, rec.Body)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if inst.BackupKeepCold != 2 || inst.BackupKeepHot != 5 || inst.BackupOnRestart ||
				inst.ServerName != "Server inst-a" {
				t.Errorf("a refused patch still changed the row: %+v", inst)
			}
			if rows := auditRecordsFor(t, db, "instances.settings.update"); len(rows) != 0 {
				t.Errorf("a refused patch wrote %d audit rows", len(rows))
			}
		})
	}
}

// TestPatchAutoStopBounds asserts auto_stop_minutes accepts 0 and the 5 to 1440 range, and that
// a refused value leaves the row unchanged.
func TestPatchAutoStopBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		minutes int
		ok      bool
	}{
		{0, true}, {4, false}, {5, true}, {1440, true}, {1441, false}, {-1, false},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.minutes), func(t *testing.T) {
			rt, db, admin, _ := world(t)
			rec := patchInstance(t, rt, admin, map[string]any{"auto_stop_minutes": tt.minutes})
			want := http.StatusUnprocessableEntity
			if tt.ok {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, want, rec.Body)
			}
			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			wantStored := 0
			if tt.ok {
				wantStored = tt.minutes
			}
			if inst.AutoStopMinutes != wantStored {
				t.Errorf("auto_stop_minutes = %d, want %d", inst.AutoStopMinutes, wantStored)
			}
		})
	}
}

// TestPatchGameBackups asserts the rolling backup count is bounded and reaches the container.
func TestPatchGameBackups(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	for _, n := range []int{0, 51} {
		rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, "/api/v1/instances/inst-a",
			jsonBody(t, map[string]any{"game_backups": n})))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("game_backups %d = %d, want 422 (%s)", n, rec.Code, rec.Body)
		}
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, "/api/v1/instances/inst-a",
		jsonBody(t, map[string]any{"game_backups": 12})))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	startAndWait(t, rt, admin)

	if argv := currentContainer(t, db, fake).Spec.Cmd; !containsArgValue(argv, "-backups", "12") {
		t.Errorf("argv = %v, want -backups 12", argv)
	}
}

// TestAutoStopNeedsTheRightToStop asserts auto_stop_minutes needs instance.stop as well as
// instance.settings, since setting it stops the server.
func TestAutoStopNeedsTheRightToStop(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		perms []string
		want  int
	}{
		{"settings alone", []string{"instance.settings"}, http.StatusForbidden},
		{"settings and stop", []string{"instance.settings", "instance.stop"}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, _, member := world(t)
			raw, err := json.Marshal(tt.perms)
			if err != nil {
				t.Fatal(err)
			}
			seed(t, db, `UPDATE instance_grants SET role = 'viewer', perms = ?
				WHERE user_id = 'u-member' AND instance_id = 'inst-a'`, string(raw))
			rec := patchInstance(t, rt, member, map[string]any{"auto_stop_minutes": 30})
			if rec.Code != tt.want {
				t.Fatalf("patch = %d, want %d (%s)", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

// TestPatchSetsOneRetentionTierAndKeepsTheOther asserts each of the days and the weeks to keep is
// stored as sent and leaves the other as it was.
func TestPatchSetsOneRetentionTierAndKeepsTheOther(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	for _, step := range []struct {
		body          map[string]any
		daily, weekly int
	}{
		{map[string]any{}, 7, 4},
		{map[string]any{"backup_keep_daily": 3}, 3, 4},
		{map[string]any{"backup_keep_weekly": 9}, 3, 9},
	} {
		if rec := patchInstance(t, rt, admin, step.body); rec.Code != http.StatusOK {
			t.Fatalf("patch %v = %d, want 200 (%s)", step.body, rec.Code, rec.Body)
		}
		inst, err := db.InstanceByID(t.Context(), "inst-a")
		if err != nil {
			t.Fatal(err)
		}
		if inst.BackupKeepDaily != step.daily || inst.BackupKeepWeekly != step.weekly {
			t.Errorf("after %v: %d days and %d weeks, want %d and %d",
				step.body, inst.BackupKeepDaily, inst.BackupKeepWeekly, step.daily, step.weekly)
		}
	}
}

// TestRetentionNeedsTheRightToDeleteBackups asserts that the local and remote retention counts,
// and turning off remote uploads, need backups.restore rather than instance.settings.
func TestRetentionNeedsTheRightToDeleteBackups(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		perms []string
		body  map[string]any
		want  int
	}{
		{
			"local count with settings",
			[]string{"instance.settings"},
			map[string]any{"backup_keep_cold": 1},
			http.StatusForbidden,
		},
		{
			"remote count with settings",
			[]string{"instance.settings"},
			map[string]any{"remote_keep_cold": 1},
			http.StatusForbidden,
		},
		{
			"remote off with settings",
			[]string{"instance.settings"},
			map[string]any{"remote_backup_enabled": false},
			http.StatusForbidden,
		},
		{
			"days with settings",
			[]string{"instance.settings"},
			map[string]any{"backup_keep_daily": 0},
			http.StatusForbidden,
		},
		{
			"weeks with settings",
			[]string{"instance.settings"},
			map[string]any{"backup_keep_weekly": 0},
			http.StatusForbidden,
		},
		{"days with restore", []string{"backups.restore"}, map[string]any{"backup_keep_daily": 0}, http.StatusOK},
		{"local count with restore", []string{"backups.restore"}, map[string]any{"backup_keep_cold": 1}, http.StatusOK},
		{
			"restart backup with settings",
			[]string{"instance.settings"},
			map[string]any{"backup_on_restart": true},
			http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, _, member := world(t)
			raw, err := json.Marshal(tt.perms)
			if err != nil {
				t.Fatal(err)
			}
			seed(t, db, `UPDATE instance_grants SET role = 'viewer', perms = ?
				WHERE user_id = 'u-member' AND instance_id = 'inst-a'`, string(raw))
			if rec := patchInstance(t, rt, member, tt.body); rec.Code != tt.want {
				t.Fatalf("patch = %d, want %d (%s)", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

// TestAPatchThatFailsLateKeepsNothing asserts that when the last write of a patch fails, the
// fields written before it are not kept: the patch is one transaction.
func TestAPatchThatFailsLateKeepsNothing(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	before, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil || before == nil {
		t.Fatalf("load instance: %v", err)
	}
	if _, err := db.Writer.ExecContext(t.Context(), `
		CREATE TRIGGER reject_rename BEFORE UPDATE OF name ON instances
		BEGIN SELECT RAISE(ABORT, 'rename lost a race'); END`); err != nil {
		t.Fatal(err)
	}

	rec := patchInstance(t, rt, admin, map[string]any{"server_name": "Changed", "name": "Renamed"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("patch = %d, want 500 (%s)", rec.Code, rec.Body)
	}
	after, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil || after == nil {
		t.Fatalf("load instance: %v", err)
	}
	if after.ServerName != before.ServerName || after.RestartRequired != before.RestartRequired {
		t.Errorf("server_name = %q restart_required = %v after a failed patch, want %q %v",
			after.ServerName, after.RestartRequired, before.ServerName, before.RestartRequired)
	}
}
