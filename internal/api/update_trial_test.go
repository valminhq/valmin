package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/store"
)

const testCopyID = "update-test-copy"

func updateTestPath() string { return "/api/v1/instances/" + seededInstanceID + "/update-test" }

func sendUpdateTest(t *testing.T, rt *Server, u *store.User, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// seedTestCopy inserts the update-test copy of the seeded server in the given state.
func seedTestCopy(t *testing.T, db *store.DB, state string) {
	t.Helper()
	seed(t, db, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, test_of, created_at, updated_at
	) VALUES (?, 'copy', ?, '/srv/valmin/instances/copy', 2461, 'Server', 'World', 'v1.k.n.ct', ?, ?, ?, ?)`,
		testCopyID, state, testCopyID, seededInstanceID, store.Now(), store.Now())
}

func TestStartingAnUpdateTestNeedsSomethingToTest(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")

	rec := sendUpdateTest(t, w.rt, w.admin, http.MethodPost, updateTestPath(), `{}`)

	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"game"`) {
		t.Fatalf("empty update test = %d %s, want 422 naming the field", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, w.db, "update_test")); n != 0 {
		t.Errorf("%d update_test rows were created by a refused request, want 0", n)
	}
}

// TestAnUpdateTestOfNothingPendingIsRefused keeps a full copy of the server from being built
// and booted to test updates that do not exist.
func TestAnUpdateTestOfNothingPendingIsRefused(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")

	rec := sendUpdateTest(t, w.rt, w.admin, http.MethodPost, updateTestPath(), `{"mods":true}`)

	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "nothing to test") {
		t.Fatalf("update test with no mod update = %d %s, want 409 saying there is nothing to test", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, w.db, "update_test")); n != 0 {
		t.Errorf("%d update_test rows were created by a refused request, want 0", n)
	}
}

func TestAnUpdateTestIsRefusedWhenTheHostHasNoMemoryForTheCopy(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	w.rt.instances.ctl.UpdateTester.AvailableMemoryMB = func() (int, error) { return 100, nil }

	rec := sendUpdateTest(t, w.rt, w.admin, http.MethodPost, updateTestPath(), `{"game":true}`)

	if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_memory" {
		t.Fatalf("update test with no memory = %d %s, want 409 insufficient_memory", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"available_mb":100`) {
		t.Errorf("the refusal does not say how much memory there is: %s", rec.Body)
	}
	if n := len(jobsOfKind(t, w.db, "update_test")); n != 0 {
		t.Errorf("%d update_test rows were created by a refused request, want 0", n)
	}
}

func TestAServerHasOneUpdateTestCopyAtATime(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	w.rt.instances.ctl.UpdateTester.AvailableMemoryMB = func() (int, error) { return 1 << 20, nil }
	seedTestCopy(t, w.db, "stopped")

	rec := sendUpdateTest(t, w.rt, w.admin, http.MethodPost, updateTestPath(), `{"game":true}`)

	if rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Fatalf("second update test = %d %s, want 409 invalid_state", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), testCopyID) {
		t.Errorf("the refusal does not name the existing copy: %s", rec.Body)
	}
}

func TestTheReportIsNullWithoutACopyAndNamesTheCopyWithOne(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	type report struct {
		Test *struct {
			CopyID         string `json:"copy_id"`
			CopyState      string `json:"copy_state"`
			MadeBySchedule bool   `json:"made_by_schedule"`
		} `json:"test"`
	}
	read := func() report {
		rec := sendUpdateTest(t, w.rt, w.admin, http.MethodGet, updateTestPath(), "")
		if rec.Code != http.StatusOK {
			t.Fatalf("report = %d %s, want 200", rec.Code, rec.Body)
		}
		var got report
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := read(); got.Test != nil {
		t.Fatalf("report without a copy = %+v, want null", got.Test)
	}

	// A copy whose files are missing, as after a failed clone, is still reported so it can be
	// discarded.
	seedTestCopy(t, w.db, "error")
	got := read()
	if got.Test == nil || got.Test.CopyID != testCopyID || got.Test.CopyState != "error" || got.Test.MadeBySchedule {
		t.Errorf("report with a failed copy = %+v, want the copy in error, made by a person", got.Test)
	}
	seed(t, w.db, `UPDATE instances SET test_scheduled = TRUE WHERE id = ?`, testCopyID)
	if got := read(); got.Test == nil || !got.Test.MadeBySchedule {
		t.Errorf("report of a scheduled copy = %+v, want made_by_schedule", got.Test)
	}
}

func TestApplyNeedsASettledCopy(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	apply := func() *httptest.ResponseRecorder {
		return sendUpdateTest(t, w.rt, w.admin, http.MethodPost, updateTestPath()+"/apply", "")
	}

	if rec := apply(); rec.Code != http.StatusNotFound {
		t.Errorf("apply without a copy = %d %s, want 404", rec.Code, rec.Body)
	}

	seedTestCopy(t, w.db, "provisioning")
	if rec := apply(); rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Errorf("apply of a copy still being created = %d %s, want 409 invalid_state", rec.Code, rec.Body)
	}
	// A copy that is stopped but whose test never ran to the end may hold only part of the update.
	seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = ?`, testCopyID)
	if rec := apply(); rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Errorf("apply of an untested copy = %d %s, want 409 invalid_state", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, w.db, "update_apply")); n != 0 {
		t.Errorf("%d update_apply rows were created by refused requests, want 0", n)
	}
}

func TestOnlyAnAdministratorCanTestAnUpdate(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")

	rec := sendUpdateTest(t, w.rt, w.member, http.MethodPost, updateTestPath(), `{"game":true}`)

	if rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Errorf("member's update test = %d %s, want 403 or 404", rec.Code, rec.Body)
	}
	if n := len(jobsOfKind(t, w.db, "update_test")); n != 0 {
		t.Errorf("%d update_test rows were created for a member, want 0", n)
	}
}

type copyReport struct {
	Test *struct {
		CopyID     string `json:"copy_id"`
		Applicable bool   `json:"applicable"`
	} `json:"test"`
}

func readCopyReport(t *testing.T, rt *Server, u *store.User) copyReport {
	t.Helper()
	rec := sendUpdateTest(t, rt, u, http.MethodGet, updateTestPath(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s, want 200", rec.Code, rec.Body)
	}
	var got copyReport
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestOnlyThoseWhoCanSeeTheCopyAreToldAboutIt asserts a member with a view grant on the server,
// which the copy does not inherit, is told the server has no copy.
func TestOnlyThoseWhoCanSeeTheCopyAreToldAboutIt(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seedTestCopy(t, w.db, "stopped")

	if got := readCopyReport(t, w.rt, w.member); got.Test != nil {
		t.Errorf("a viewer's report = %+v, want null", got.Test)
	}
	if got := readCopyReport(t, w.rt, w.admin); got.Test == nil || got.Test.CopyID != testCopyID {
		t.Errorf("the administrator's report = %+v, want the copy", got.Test)
	}
}

// TestACopyIsApplicableOnceItsTestRanToTheEnd asserts the recorded pass, not the job history,
// decides it, so it stays true however many jobs the server runs afterwards.
func TestACopyIsApplicableOnceItsTestRanToTheEnd(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seedTestCopy(t, w.db, "stopped")

	if got := readCopyReport(t, w.rt, w.admin); got.Test == nil || got.Test.Applicable {
		t.Fatalf("report of an untested copy = %+v, want it not applicable", got.Test)
	}
	seed(t, w.db, `UPDATE instances SET test_passed_at = ? WHERE id = ?`, store.Now(), testCopyID)
	if got := readCopyReport(t, w.rt, w.admin); got.Test == nil || !got.Test.Applicable {
		t.Errorf("report of a tested copy = %+v, want it applicable", got.Test)
	}
}

// TestTheReportListsTheModsThatCrashed asserts the report names each plugin that threw while loading
// on the copy and what the server's own last start said about it.
func TestTheReportListsTheModsThatCrashed(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "stopped")
	seedTestCopy(t, w.db, "stopped")
	log := `[Info   :   BepInEx] 1 plugin to load
[Info   :   BepInEx] Loading [Mod 2.0]
[Error  : Unity Log] BoomException: boom
Stack trace:
Mod.Plugin.Awake () (at <aa>:0)
UnityEngine.GameObject:AddComponent(Type)
BepInEx.Bootstrap.Chainloader:Start()

[Message:   BepInEx] Chainloader startup complete
`
	for id, files := range map[string]map[string]string{
		seededInstanceID: {},
		testCopyID: {
			"server/doorstop_libs/libdoorstop_x64.so": "",
			"server/BepInEx/LogOutput.log":            log,
		},
	} {
		dir := t.TempDir()
		files["server/steamapps/appmanifest_896660.acf"] = `"AppState" { "appid" "896660" "buildid" "100" }`
		for name, body := range files {
			file := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		seed(t, w.db, `UPDATE instances SET data_dir = ? WHERE id = ?`, dir, id)
	}
	seed(t, w.db, `UPDATE instances SET test_passed_at = ? WHERE id = ?`, store.Now(), testCopyID)

	rec := sendUpdateTest(t, w.rt, w.admin, http.MethodGet, updateTestPath(), "")

	want := `"crashed":[{"name":"Mod","version":"2.0","load_error":"BoomException: boom","before":"unknown"}]`
	if !strings.Contains(rec.Body.String(), want) || !strings.Contains(rec.Body.String(), `"result":"needs_look"`) {
		t.Errorf("report = %s, want %s and a look needed", rec.Body, want)
	}
}

// TestTheReportSaysHowTheTestCameOut asserts the report carries the test's result with what speaks
// against it, and none while a person's test has not run to the end.
func TestTheReportSaysHowTheTestCameOut(t *testing.T) {
	t.Parallel()
	manifest := `"AppState" { "appid" "896660" "buildid" "100" }`
	tests := []struct {
		name, columns string
		result        string
		problems      int
		newWorld      bool
	}{
		{"not finished", "test_doubt = NULL", "", 0, false},
		{"stopped short by a schedule", "test_failed = TRUE", "failed", 0, false},
		{"passed", "test_passed_at = '2026-01-01T00:00:00Z'", "passed", 0, false},
		{"doubted", "test_passed_at = '2026-01-01T00:00:00Z', test_doubt = 'not_saved'", "needs_look", 1, false},
		{"a new world", "test_passed_at = '2026-01-01T00:00:00Z', test_doubt = 'new_world'", "failed", 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newBackupWorld(t, "stopped")
			seedTestCopy(t, w.db, "stopped")
			for _, id := range []string{seededInstanceID, testCopyID} {
				dir := t.TempDir()
				file := filepath.Join(dir, "server", "steamapps", "appmanifest_896660.acf")
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(manifest), 0o644); err != nil {
					t.Fatal(err)
				}
				seed(t, w.db, `UPDATE instances SET data_dir = ? WHERE id = ?`, dir, id)
			}
			seed(t, w.db, `UPDATE instances SET `+tt.columns+` WHERE id = ?`, testCopyID)

			rec := sendUpdateTest(t, w.rt, w.admin, http.MethodGet, updateTestPath(), "")

			var got struct {
				Test struct {
					CopyBuildID string   `json:"copy_build_id"`
					Result      *string  `json:"result"`
					Problems    []string `json:"problems"`
					NewWorld    bool     `json:"new_world"`
				} `json:"test"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("report = %d %s: %v", rec.Code, rec.Body, err)
			}
			if got.Test.NewWorld != tt.newWorld {
				t.Errorf("new_world = %v, want %v", got.Test.NewWorld, tt.newWorld)
			}
			result := ""
			if got.Test.Result != nil {
				result = *got.Test.Result
			}
			if got.Test.CopyBuildID != "100" || result != tt.result || got.Test.Problems == nil ||
				len(got.Test.Problems) != tt.problems {
				t.Errorf("report = %s, want result %q with %d problems", rec.Body, tt.result, tt.problems)
			}
		})
	}
}
