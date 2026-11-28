package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance/control"
	modconfig "github.com/valminhq/valmin/internal/mods/config"
	"github.com/valminhq/valmin/internal/store"
)

const seededConfigFile = "com.example.mod.cfg"

const seededConfig = `## Settings file was created by plugin Example v1.2.0
## Plugin GUID: com.example.mod

[General]

## Whether the mod is active.
# Setting type: Boolean
# Default value: true
Enabled = true

## Damage scaling applied to enemies.
# Setting type: Single
# Default value: 1
# Acceptable value range: From 0 to 10
DamageMultiplier = 1.5
`

// seedConfigFile writes the fixture config into the instance's BepInEx config directory and
// returns its path on disk.
func seedConfigFile(t *testing.T, rt *Server) string {
	t.Helper()
	dir := filepath.Join(rt.instances.Cfg.Data.HostRoot,
		"instances", seededInstanceID, "server", "BepInEx", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, seededConfigFile)
	if err := os.WriteFile(path, []byte(seededConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func configURL(suffix string) string {
	return "/api/v1/instances/" + seededInstanceID + "/configs" + suffix
}

// stranger is a user with no grant on inst-a, for asserting D2's 404.
func stranger(t *testing.T, db *store.DB) *store.User {
	t.Helper()
	seed(t, db, `INSERT INTO users (id, username, password_hash, role, created_at)
		VALUES ('u-stranger', 'sam', 'argon2id$stub', 'member', ?)`, store.Now())
	return &store.User{ID: "u-stranger", Username: "sam", Role: store.RoleMember}
}

// TestConfigReadDoesNotGrantRaw asserts the escape hatch has its own capability: raw text
// bypasses every type and range the schema enforces, so config.read alone must not reach it.
func TestConfigReadDoesNotGrantRaw(t *testing.T) {
	t.Parallel()
	rt, db, fake, _, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)

	typed := as(rt, member, httptest.NewRequest(http.MethodGet, configURL("/"+seededConfigFile), http.NoBody))
	if typed.Code != http.StatusOK {
		t.Errorf("typed read = %d, want 200 — viewer holds config.read (%s)", typed.Code, typed.Body)
	}
	// Every route serving bytes rather than a projection, the kept copies included: their
	// text leaves out no less than the live file's does.
	for _, suffix := range []string{"/raw", "/original/raw", "/previous/raw"} {
		raw := as(rt, member, httptest.NewRequest(http.MethodGet, configURL("/"+seededConfigFile+suffix), http.NoBody))
		if raw.Code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403 — viewer does not hold config.raw", suffix, raw.Code)
		}
	}
}

// TestConfigsAreInvisibleWithoutInstanceView asserts D2: an instance the caller cannot see
// returns 404 on every config route, never 403, which would confirm it exists.
func TestConfigsAreInvisibleWithoutInstanceView(t *testing.T) {
	t.Parallel()
	rt, db, fake, _, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)
	sam := stranger(t, db)

	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, configURL("")},
		{http.MethodGet, configURL("/" + seededConfigFile)},
		{http.MethodPatch, configURL("/" + seededConfigFile)},
		{http.MethodGet, configURL("/" + seededConfigFile + "/raw")},
		{http.MethodPut, configURL("/" + seededConfigFile + "/raw")},
		{http.MethodGet, configURL("/" + seededConfigFile + "/original")},
		{http.MethodGet, configURL("/" + seededConfigFile + "/previous")},
		{http.MethodGet, configURL("/" + seededConfigFile + "/original/raw")},
		{http.MethodGet, configURL("/" + seededConfigFile + "/previous/raw")},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := as(rt, sam, httptest.NewRequest(tt.method, tt.path, jsonBody(t, map[string]any{})))
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404 (D2)", rec.Code)
			}
		})
	}
}

// TestConfigFileNameCannotEscapeTheDirectory asserts B5: {file} is user input, and a name
// that resolves outside the config directory is refused rather than read.
func TestConfigFileNameCannotEscapeTheDirectory(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"../../../etc/passwd",
		"../BepInEx.cfg",
		"..",
		".",
		"",
		"/etc/passwd.cfg",
		"sub/dir.cfg",
		`sub\dir.cfg`,
		"doorstop_config.ini",
		"BepInEx.cfg.bak",
	} {
		t.Run(name, func(t *testing.T) {
			if err := control.CheckManifestConfigName(name); err == nil {
				t.Errorf("CheckManifestConfigName(%q) accepted, want an error", name)
			}
		})
	}
	if err := control.CheckManifestConfigName("com.example.mod.cfg"); err != nil {
		t.Errorf("a plain .cfg name was refused: %v", err)
	}
}

// TestASymlinkedConfigDirectoryIsNotFollowed asserts a config directory the game server
// replaced with a symlink out of its tree is neither read nor written through: the outside
// file keeps its bytes and gains no .bak, .orig or .pending beside it.
func TestASymlinkedConfigDirectoryIsNotFollowed(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, instanceStateRunning)
	path := seedConfigFile(t, rt)
	dir := filepath.Dir(path)
	outside := t.TempDir()
	victim := filepath.Join(outside, seededConfigFile)
	if err := os.Rename(path, victim); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}

	if rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL("/"+seededConfigFile),
		http.NoBody)); rec.Code == http.StatusOK {
		t.Errorf("read through the symlink = 200 (%s)", rec.Body)
	}
	if rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.Enabled": false}))); rec.Code == http.StatusOK {
		t.Errorf("write through the symlink = 200 (%s)", rec.Body)
	}
	if got := readFile(t, victim); got != seededConfig {
		t.Error("the file outside the server was rewritten")
	}
	for _, suffix := range []string{".bak", ".orig", modconfig.PendingSuffix} {
		if _, err := os.Lstat(victim + suffix); err == nil {
			t.Errorf("%s was written outside the server", suffix)
		}
	}
}

// TestTraversalThroughTheRouteIsNotFound asserts an escaping name reaching the handler is a
// 404 that reads nothing, rather than an error naming what it refused (D13).
func TestTraversalThroughTheRouteIsNotFound(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)

	canary := filepath.Join(rt.instances.Cfg.Data.HostRoot,
		"instances", seededInstanceID, "server", "BepInEx", "secret.cfg")
	if err := os.WriteFile(canary, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"..%2Fsecret.cfg", "..%2F..%2Fserver.cfg", "%2Fetc%2Fpasswd.cfg"} {
		t.Run(name, func(t *testing.T) {
			rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL("/"+name), http.NoBody))
			if rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404", rec.Code)
			}
		})
	}
	if got, _ := os.ReadFile(canary); string(got) != "untouched" {
		t.Errorf("the file outside the config directory was modified: %q", got)
	}
}

// TestReadConfigRefusesASymlinkThatEscapesTheConfigDirectory: a mod running inside the game
// container can plant a file named like a config under BepInEx/config that is actually a
// symlink elsewhere. The read must refuse it rather than serve whatever it points to.
func TestReadConfigRefusesASymlinkThatEscapesTheConfigDirectory(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	secret := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(secret, []byte("panel-private"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(rt.instances.Cfg.Data.HostRoot,
		"instances", seededInstanceID, "server", "BepInEx", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const planted = "com.example.escape.cfg"
	if err := os.Symlink(secret, filepath.Join(dir, planted)); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL("/"+planted), http.NoBody))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (a mod-planted symlink must not be followed)", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "panel-private") {
		t.Errorf("response leaked the target of an escaping symlink: %s", rec.Body)
	}
}

// TestReadConfigDoesNotBlockOnANamedPipe: a mod can mkfifo a file under BepInEx/config with
// no writer ever attached. The read must return promptly and report it as missing, rather than
// hang the request forever.
func TestReadConfigDoesNotBlockOnANamedPipe(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	dir := filepath.Join(rt.instances.Cfg.Data.HostRoot,
		"instances", seededInstanceID, "server", "BepInEx", "config")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const planted = "com.example.pipe.cfg"
	if err := syscall.Mkfifo(filepath.Join(dir, planted), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder)
	go func() {
		done <- as(rt, admin, httptest.NewRequest(http.MethodGet, configURL("/"+planted), http.NoBody))
	}()

	select {
	case rec := <-done:
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the read blocked opening a named pipe with no writer")
	}
}

// TestPatchConfigBacksUpAndFlagsARestart asserts the write path: the previous bytes land in
// <file>.bak exactly, one line changes, and the instance is marked as needing a restart.
func TestPatchConfigBacksUpAndFlagsARestart(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.DamageMultiplier": 2.5})))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	after := readFile(t, path)
	if !strings.Contains(after, "DamageMultiplier = 2.5") {
		t.Errorf("the edit did not reach the file:\n%s", after)
	}
	if !strings.Contains(after, "## Damage scaling applied to enemies.") {
		t.Error("the comments did not survive the write (B10)")
	}
	if got := readHistory(t, rt, admin); len(got) != 2 || got[1].Source != "found" || got[0].Source != "edit" {
		t.Errorf("history = %+v, want the file as found and the edit", got)
	}
	if _, err := os.Lstat(path + modconfig.BackupSuffix); !os.IsNotExist(err) {
		t.Errorf("a .bak copy was written beside the file (err %v)", err)
	}

	var required, pending bool
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT restart_required, pending_restart FROM instances WHERE id = ?`,
		seededInstanceID).Scan(&required, &pending); err != nil {
		t.Fatal(err)
	}
	if !pending {
		t.Error("pending_restart was not set; the running server still has the old settings")
	}
	if required {
		t.Error("restart_required was set; a config edit is pending, not an alert")
	}
}

// TestTheTwoCopiesAnswerDifferentQuestions asserts the two copies answer different
// questions: /previous follows the last write, /original stays where the panel found the file.
func TestTheTwoCopiesAnswerDifferentQuestions(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	originalURL := configURL("/" + seededConfigFile + "/original")

	before := as(rt, admin, httptest.NewRequest(http.MethodGet, originalURL, http.NoBody))
	if before.Code != http.StatusNotFound {
		t.Errorf("before any write = %d, want 404 — nothing has been replaced yet", before.Code)
	}

	for _, value := range []float64{2.5, 3.5} {
		rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
			jsonBody(t, map[string]any{"General.DamageMultiplier": value})))
		if rec.Code != http.StatusOK {
			t.Fatalf("patch %v = %d, want 200 (%s)", value, rec.Code, rec.Body)
		}
	}

	if got := readFile(t, path); !strings.Contains(got, "DamageMultiplier = 3.5") {
		t.Errorf("the second write did not reach the file:\n%s", got)
	}

	// The two reference points must not converge: after two edits /original is the file as
	// found and /previous is what the last write replaced.
	if got := copyValue(t, rt, admin, "/original"); got != 1.5 {
		t.Errorf("original DamageMultiplier = %v, want the pre-edit 1.5", got)
	}
	if got := copyValue(t, rt, admin, "/previous"); got != 2.5 {
		t.Errorf("previous DamageMultiplier = %v, want the first edit's 2.5", got)
	}

	// Gated on config.read, not config.raw: the same projection of the same file.
	rec := as(rt, member, httptest.NewRequest(http.MethodGet, originalURL, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("original read = %d, want 200 — viewer holds config.read (%s)", rec.Code, rec.Body)
	}
	if decodeCopy(t, rec).CapturedAt.IsZero() {
		t.Error("captured_at is empty, so the screen cannot say how old a copy is")
	}
}

// configCopy mirrors the fields of a copy response this package asserts on.
type configCopy struct {
	CapturedAt time.Time `json:"captured_at"`
	Sections   []struct {
		Settings []struct {
			Key     string `json:"key"`
			Current any    `json:"current"`
		} `json:"settings"`
	} `json:"sections"`
}

func decodeCopy(t *testing.T, rec *httptest.ResponseRecorder) configCopy {
	t.Helper()
	var view configCopy
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

// copyValue reads DamageMultiplier out of one of the copy endpoints.
func copyValue(t *testing.T, rt *Server, u *store.User, suffix string) any {
	t.Helper()
	url := configURL("/" + seededConfigFile + suffix)
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, url, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d, want 200 (%s)", suffix, rec.Code, rec.Body)
	}
	for _, section := range decodeCopy(t, rec).Sections {
		for _, setting := range section.Settings {
			if setting.Key == "DamageMultiplier" {
				return setting.Current
			}
		}
	}
	t.Fatalf("%s served no DamageMultiplier", suffix)
	return nil
}

// TestPatchConfigByState asserts a stopped or running server takes a config write, that only
// the running one leaves a pending copy for the stop to settle, and that a server in
// transition is refused before the file is touched.
func TestPatchConfigByState(t *testing.T) {
	t.Parallel()
	tests := []struct {
		state       string
		wantCode    int
		wantPending bool
	}{
		{"stopped", http.StatusOK, false},
		{instanceStateRunning, http.StatusOK, true},
		{"starting", http.StatusConflict, false},
	}
	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, tt.state)
			path := seedConfigFile(t, rt)

			rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
				jsonBody(t, map[string]any{"General.Enabled": false})))
			if rec.Code != tt.wantCode {
				t.Fatalf("patch = %d, want %d (%s)", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.wantCode != http.StatusOK {
				if got := readFile(t, path); got != seededConfig {
					t.Error("the file was modified despite the refusal")
				}
				if _, err := os.Stat(path + ".bak"); err == nil {
					t.Error("a .bak was written for an edit that was refused")
				}
			}
			pending, err := os.ReadFile(path + modconfig.PendingSuffix)
			switch {
			case tt.wantPending && err != nil:
				t.Fatalf("no pending copy: %v", err)
			case tt.wantPending && string(pending) != readFile(t, path):
				t.Error("the pending copy differs from the file written")
			case !tt.wantPending && !os.IsNotExist(err):
				t.Errorf("unexpected pending copy: %v", err)
			}
		})
	}
}

// TestPatchConfigRefusedWhileAJobHoldsTheServer asserts that a config write to a stopped server
// whose lock a job holds is refused with job_in_progress and leaves the file alone.
func TestPatchConfigRefusedWhileAJobHoldsTheServer(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	seed(t, db, `INSERT INTO job_locks (lock_key, job_id, acquired_at) VALUES (?, ?, ?)`,
		"instance:"+seededInstanceID, "job-restore", store.Now())

	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.Enabled": false})))
	if rec.Code != http.StatusConflict || errCode(t, rec) != "job_in_progress" {
		t.Fatalf("patch under a held lock = %d %s, want 409 job_in_progress", rec.Code, rec.Body)
	}
	if got := readFile(t, path); got != seededConfig {
		t.Error("the file was modified despite the refusal")
	}
}

// TestPatchConfigReportsEveryProblemAndWritesNothing asserts 11 §2.4: one request, one
// response, all the problems — and a patch mixing valid and invalid keys writes neither.
func TestPatchConfigReportsEveryProblemAndWritesNothing(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)

	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{
			"General.Enabled":          false,
			"General.DamageMultiplier": 99.0,
			"General.Missing":          "x",
		})))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch = %d, want 422 (%s)", rec.Code, rec.Body)
	}

	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Fields []struct {
					Field string `json:"field"`
					Code  string `json:"code"`
				} `json:"fields"`
			} `json:"details"`
		} `json:"error"`
	}
	decodeInto(t, rec, &body)
	if body.Error.Code != "validation_failed" {
		t.Errorf("code = %q, want validation_failed", body.Error.Code)
	}
	if n := len(body.Error.Details.Fields); n != 2 {
		t.Fatalf("got %d field errors, want 2: %+v", n, body.Error.Details.Fields)
	}
	want := map[string]string{
		"General.DamageMultiplier": "out_of_range",
		"General.Missing":          "unknown_setting",
	}
	for _, f := range body.Error.Details.Fields {
		if want[f.Field] != f.Code {
			t.Errorf("%s: code = %q, want %q", f.Field, f.Code, want[f.Field])
		}
	}
	if got := readFile(t, path); got != seededConfig {
		t.Error("the valid field was written even though the patch failed")
	}
}

// TestRawPutNeedsAFreshETag asserts G1: a full replacement without If-Match is a client bug
// (400), and with a stale one is a real concurrent edit (412 stale_write).
func TestRawPutNeedsAFreshETag(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	rawURL := configURL("/" + seededConfigFile + "/raw")

	get := as(rt, admin, httptest.NewRequest(http.MethodGet, rawURL, http.NoBody))
	if get.Code != http.StatusOK {
		t.Fatalf("raw get = %d, want 200", get.Code)
	}
	etag := get.Header().Get("ETag")
	if etag == "" {
		t.Fatal("the raw read served no ETag, so a client cannot write safely")
	}

	edited := strings.Replace(seededConfig, "Enabled = true", "Enabled = false", 1)

	missing := as(rt, admin, rawPut(rawURL, edited, ""))
	if missing.Code != http.StatusBadRequest {
		t.Errorf("without If-Match = %d, want 400 (%s)", missing.Code, missing.Body)
	}

	stale := rawPut(rawURL, edited, `"0000000000000000000000000000000000000000000000000000000000000000"`)
	if rec := as(rt, admin, stale); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("with a stale If-Match = %d, want 412 (%s)", rec.Code, rec.Body)
	}
	if got := readFile(t, path); got != seededConfig {
		t.Fatal("a refused write reached the file")
	}

	if rec := as(rt, admin, rawPut(rawURL, edited, etag)); rec.Code != http.StatusOK {
		t.Fatalf("with a fresh If-Match = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if got := readFile(t, path); got != edited {
		t.Error("the accepted write did not reach the file")
	}
	if got := copyValue(t, rt, admin, "/previous"); got != 1.5 {
		t.Errorf("previous DamageMultiplier = %v, want the bytes the raw write replaced", got)
	}
}

// TestConfigListEmptyStateSpeaksForItself asserts ADR-110: the daemon composes the sentence,
// because the SPA holds no Valheim knowledge to compose it with (F2).
func TestConfigListEmptyStateSpeaksForItself(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL(""), http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var body configListView
	decodeInto(t, rec, &body)
	if len(body.Items) != 0 {
		t.Errorf("items = %+v, want none", body.Items)
	}
	if body.Note == "" {
		t.Error("no note; the screen has nothing to render but a blank page")
	}
}

// TestConfigListNamesThePluginBehindEachFile asserts the list carries the plugin name from
// each file's own header, which is the only link a `.cfg` holds.
func TestConfigListNamesThePluginBehindEachFile(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)

	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL(""), http.NoBody))
	var body configListView
	decodeInto(t, rec, &body)
	if len(body.Items) != 1 {
		t.Fatalf("items = %+v, want 1", body.Items)
	}
	if body.Items[0].File != seededConfigFile || body.Items[0].Plugin != "Example 1.2.0" {
		t.Errorf("item = %+v", body.Items[0])
	}
	if body.Note != "" {
		t.Errorf("note = %q on a list that has files", body.Note)
	}
}

// rawPut builds a raw config write: the body is the file itself, as 04 §3 specifies.
func rawPut(url, content, ifMatch string) *http.Request {
	r := httptest.NewRequest(http.MethodPut, url, strings.NewReader(content))
	r.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	return r
}

// TestRawPutRefusesAJSONBody asserts the escape hatch takes the file, not an envelope: a
// JSON body would be written into the config verbatim.
func TestRawPutRefusesAJSONBody(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)

	req := httptest.NewRequest(http.MethodPut, configURL("/"+seededConfigFile+"/raw"),
		jsonBody(t, map[string]string{"content": "x"}))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"whatever"`)
	if rec := as(rt, admin, req); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("status = %d, want 415 (%s)", rec.Code, rec.Body)
	}
	if got := readFile(t, path); got != seededConfig {
		t.Error("the refused body reached the file")
	}
}

// putRawConfig replaces the seeded config with content through the raw route, reading the
// ETag first the way a client does.
func putRawConfig(t *testing.T, rt *Server, u *store.User, content string) *httptest.ResponseRecorder {
	t.Helper()
	rawURL := configURL("/" + seededConfigFile + "/raw")
	get := as(rt, u, httptest.NewRequest(http.MethodGet, rawURL, http.NoBody))
	if get.Code != http.StatusOK {
		t.Fatalf("raw get = %d (%s)", get.Code, get.Body)
	}
	return as(rt, u, rawPut(rawURL, content, get.Header().Get("ETag")))
}

// configAudit is the detail of an instances.configs.write entry.
type configAudit struct {
	File      string           `json:"file"`
	Bytes     int              `json:"bytes"`
	Raw       bool             `json:"raw"`
	Changes   []map[string]any `json:"changes"`
	Truncated bool             `json:"truncated"`
}

// writeAuditOf returns the one config write entry the trail holds, with the detail decoded and
// as stored.
func writeAuditOf(t *testing.T, db *store.DB) (detail configAudit, stored string) {
	t.Helper()
	rows := auditRecordsFor(t, db, "instances.configs.write")
	if len(rows) != 1 {
		t.Fatalf("config write audit rows = %d, want 1", len(rows))
	}
	stored = deref(rows[0].Detail)
	if err := json.Unmarshal([]byte(stored), &detail); err != nil {
		t.Fatalf("detail %q is not the contract's object: %v", stored, err)
	}
	if rows[0].IP == nil {
		t.Error("entry carries no client address")
	}
	return detail, stored
}

// TestConfigWriteAuditListsTheSettingsThatChanged asserts both write paths record the file, its
// new size, which path wrote it and the key-level diff, and that a secret-looking key is
// recorded without its value.
func TestConfigWriteAuditListsTheSettingsThatChanged(t *testing.T) {
	t.Parallel()
	const secretURL = "https://example.invalid/hook/abc123"
	type writer func(t *testing.T, rt *Server, u *store.User) *httptest.ResponseRecorder
	raw := func(content string) writer {
		return func(t *testing.T, rt *Server, u *store.User) *httptest.ResponseRecorder {
			return putRawConfig(t, rt, u, content)
		}
	}
	edited := strings.Replace(seededConfig, "Enabled = true", "Enabled = false", 1)
	edited = strings.Replace(edited, "DamageMultiplier = 1.5", "Extra = 1", 1)

	tests := []struct {
		name   string
		write  writer
		raw    bool
		want   []map[string]any
		absent string
	}{
		{
			name: "a patch names the key it changed",
			write: func(t *testing.T, rt *Server, u *store.User) *httptest.ResponseRecorder {
				return as(rt, u, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
					jsonBody(t, map[string]any{"General.DamageMultiplier": 2.5})))
			},
			want: []map[string]any{{"field": "General.DamageMultiplier", "from": "1.5", "to": "2.5"}},
		},
		{
			name:  "a raw write records the keys it changed, removed and added",
			write: raw(edited),
			raw:   true,
			want: []map[string]any{
				{"field": "General.Enabled", "from": "true", "to": "false"},
				{"field": "General.DamageMultiplier", "from": "1.5"},
				{"field": "General.Extra", "to": "1"},
			},
		},
		{
			name:   "a secret key is recorded without a value",
			write:  raw(seededConfig + "\n[Notifications]\nWebhookUrl = " + secretURL + "\n"),
			raw:    true,
			want:   []map[string]any{{"field": "Notifications.WebhookUrl", "secret": true}},
			absent: secretURL,
		},
		{
			name:  "an edit outside any value lists no settings",
			write: raw(strings.Replace(seededConfig, "## Whether the mod is active.", "## Reworded.", 1)),
			raw:   true,
			want:  []map[string]any{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt, db, fake, admin, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, "stopped")
			path := seedConfigFile(t, rt)

			if rec := tt.write(t, rt, admin); rec.Code != http.StatusOK {
				t.Fatalf("write = %d, want 200 (%s)", rec.Code, rec.Body)
			}

			detail, stored := writeAuditOf(t, db)
			if detail.File != seededConfigFile || detail.Raw != tt.raw || detail.Truncated {
				t.Errorf("detail = %s", stored)
			}
			if written := readFile(t, path); detail.Bytes != len(written) {
				t.Errorf("bytes = %d, want the written file's %d", detail.Bytes, len(written))
			}
			if !reflect.DeepEqual(detail.Changes, tt.want) {
				t.Errorf("changes = %v\nwant      %v", detail.Changes, tt.want)
			}
			if tt.absent != "" && strings.Contains(stored, tt.absent) {
				t.Errorf("the entry holds %q: %s", tt.absent, stored)
			}
		})
	}
}

// TestConfigWriteAuditCapsTheChangeList asserts a write of many keys records the first
// maxAuditedConfigChanges of them and says the list was cut.
func TestConfigWriteAuditCapsTheChangeList(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)

	var bulk strings.Builder
	bulk.WriteString(seededConfig + "\n[Bulk]\n")
	for i := range maxAuditedConfigChanges + 10 {
		fmt.Fprintf(&bulk, "Key%02d = %d\n", i, i)
	}
	if rec := putRawConfig(t, rt, admin, bulk.String()); rec.Code != http.StatusOK {
		t.Fatalf("write = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	detail, _ := writeAuditOf(t, db)
	if len(detail.Changes) != maxAuditedConfigChanges || !detail.Truncated {
		t.Errorf("changes = %d, truncated = %v; want %d and true",
			len(detail.Changes), detail.Truncated, maxAuditedConfigChanges)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// seedExampleMod installs a mod whose plugin name matches the seeded config's header.
func seedExampleMod(t *testing.T, db *store.DB) {
	t.Helper()
	seed(t, db, `INSERT INTO instance_mods (
		instance_id, full_name, version, installed_as, side, enabled, file_manifest, installed_at
	) VALUES (?, 'Someone-Example', '1.2.0', 'explicit', 'server_only', TRUE, '[]', ?)`,
		seededInstanceID, store.Now())
}

func pendingRestart(t *testing.T, db *store.DB) bool {
	t.Helper()
	var pending bool
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT pending_restart FROM instances WHERE id = ?`, seededInstanceID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	return pending
}

// TestDeleteConfigRemovesTheFileAndItsCopies asserts a config no installed mod claims goes with
// every copy the panel kept, is audited, and asks for no restart.
func TestDeleteConfigRemovesTheFileAndItsCopies(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	for _, suffix := range []string{modconfig.BackupSuffix, modconfig.OriginalSuffix, modconfig.PendingSuffix} {
		if err := os.WriteFile(path+suffix, []byte(seededConfig), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, configURL("/"+seededConfigFile), http.NoBody))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204 (%s)", rec.Code, rec.Body)
	}
	for _, suffix := range []string{"", modconfig.BackupSuffix, modconfig.OriginalSuffix, modconfig.PendingSuffix} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("%s still exists (err %v)", filepath.Base(path+suffix), err)
		}
	}
	var audits int
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM audit_log WHERE action = 'instances.configs.delete'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Errorf("audit entries = %d, want 1", audits)
	}
	if pendingRestart(t, db) {
		t.Error("pending_restart was set for a file no installed mod reads")
	}
}

// TestDeleteConfigOfAnInstalledModNeedsConsent asserts a config an installed mod claims is
// refused with that mod named, and goes only with allow_installed, flagging a restart.
func TestDeleteConfigOfAnInstalledModNeedsConsent(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	seedExampleMod(t, db)

	rec := as(rt, admin, httptest.NewRequest(http.MethodDelete, configURL("/"+seededConfigFile), http.NoBody))
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete = %d, want 409 (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "Someone-Example") {
		t.Errorf("the refusal does not name the installed mod: %s", rec.Body)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("a refused delete removed the file: %v", err)
	}

	rec = as(rt, admin, httptest.NewRequest(http.MethodDelete,
		configURL("/"+seededConfigFile+"?allow_installed=true"), http.NoBody))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete with allow_installed = %d, want 204 (%s)", rec.Code, rec.Body)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the file still exists (err %v)", err)
	}
	if !pendingRestart(t, db) {
		t.Error("pending_restart was not set; the installed mod reads its defaults on the next start")
	}
}

// TestDeleteConfigRefusals asserts the answers a delete gives without touching the file.
func TestDeleteConfigRefusals(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)

	tests := []struct {
		name string
		user *store.User
		url  string
		want int
	}{
		{"a viewer lacks config.edit", member, configURL("/" + seededConfigFile), http.StatusForbidden},
		{"a missing file", admin, configURL("/absent.cfg"), http.StatusNotFound},
		{"not a .cfg name", admin, configURL("/notes.txt"), http.StatusNotFound},
		{
			"a malformed flag",
			admin,
			configURL("/" + seededConfigFile + "?allow_installed=maybe"),
			http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := as(rt, tt.user, httptest.NewRequest(http.MethodDelete, tt.url, http.NoBody))
			if rec.Code != tt.want {
				t.Errorf("DELETE %s = %d, want %d (%s)", tt.url, rec.Code, tt.want, rec.Body)
			}
		})
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("a refused delete removed the file: %v", err)
	}
}

// TestDeleteTextOnlyConfigNeedsRaw asserts a member holding config.edit but not config.raw can
// delete a `.cfg` but not a text-only file, matching who may write one.
func TestDeleteTextOnlyConfigNeedsRaw(t *testing.T) {
	t.Parallel()
	rt, db, fake, _, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	cfgPath := seedConfigFile(t, rt)
	textPath := filepath.Join(filepath.Dir(cfgPath), "notes.yaml")
	if err := os.WriteFile(textPath, []byte("a: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instance_grants SET perms = '["config.edit"]'
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)

	rec := as(rt, member, httptest.NewRequest(http.MethodDelete, configURL("/notes.yaml"), http.NoBody))
	if rec.Code != http.StatusForbidden {
		t.Errorf("delete of a text-only file = %d, want 403 (%s)", rec.Code, rec.Body)
	}
	if _, err := os.Lstat(textPath); err != nil {
		t.Errorf("a refused delete removed the file: %v", err)
	}
	rec = as(rt, member, httptest.NewRequest(http.MethodDelete, configURL("/"+seededConfigFile), http.NoBody))
	if rec.Code != http.StatusNoContent {
		t.Errorf("delete of a .cfg = %d, want 204 (%s)", rec.Code, rec.Body)
	}
}

// TestConfigListNamesTheInstalledModsBehindEachFile asserts the list says which installed mod
// a file belongs to, and an empty list for one no installed mod claims.
func TestConfigListNamesTheInstalledModsBehindEachFile(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)

	list := func() []string {
		var body configListView
		decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodGet, configURL(""), http.NoBody)), &body)
		if len(body.Items) != 1 {
			t.Fatalf("items = %+v, want 1", body.Items)
		}
		return body.Items[0].InstalledMods
	}
	if got := list(); got == nil || len(got) != 0 {
		t.Errorf("installed_mods = %#v before any mod is installed, want []", got)
	}
	seedExampleMod(t, db)
	if got := list(); !reflect.DeepEqual(got, []string{"Someone-Example"}) {
		t.Errorf("installed_mods = %v, want [Someone-Example]", got)
	}
}

// TestRootConfigOfAnInstalledModIsEditable asserts a `.cfg` at the root of the game installation
// is listed and editable once an installed mod claims it by name, and invisible before.
func TestRootConfigOfAnInstalledModIsEditable(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	const file = "Example_BotToken.cfg"
	path := filepath.Join(rt.instances.Cfg.Data.HostRoot, "instances", seededInstanceID, "server", file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# token\nBotToken = \n"), 0o644); err != nil {
		t.Fatal(err)
	}

	list := func() []configFileView {
		var body configListView
		decodeInto(t, as(rt, admin, httptest.NewRequest(http.MethodGet, configURL(""), http.NoBody)), &body)
		return body.Items
	}
	if got := list(); len(got) != 0 {
		t.Errorf("items = %+v before any mod claims the file, want none", got)
	}
	if rec := as(
		rt,
		admin,
		httptest.NewRequest(http.MethodGet, configURL("/"+file), http.NoBody),
	); rec.Code != http.StatusNotFound {
		t.Errorf("read before any mod claims the file = %d, want 404", rec.Code)
	}

	seedExampleMod(t, db)
	got := list()
	if len(got) != 1 || got[0].File != file || got[0].Dir != "" {
		t.Fatalf("items = %+v, want %s at the root", got, file)
	}
	req := httptest.NewRequest(http.MethodPatch, configURL("/"+file), strings.NewReader(`{"BotToken": "abc"}`))
	req.Header.Set("Content-Type", "application/json")
	if rec := as(rt, admin, req); rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "# token\nBotToken = abc\n" {
		t.Errorf("file = %q, want the token written in place", raw)
	}
}

// historyEntry mirrors the fields of a history item this package asserts on.
type historyEntry struct {
	ID            string  `json:"id"`
	Source        string  `json:"source"`
	User          *string `json:"user"`
	ReplacedEdits bool    `json:"replaced_edits"`
	Baseline      bool    `json:"baseline"`
	SizeBytes     int     `json:"size_bytes"`
}

// readHistory lists the seeded config's history, newest first.
func readHistory(t *testing.T, rt *Server, u *store.User) []historyEntry {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, configURL("/"+seededConfigFile+"/history"), http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("history = %d (%s)", rec.Code, rec.Body)
	}
	var view struct {
		Items []historyEntry `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view.Items
}

// TestConfigHistoryRecordsEditsAndOutsideChanges asserts each save records the bytes it
// replaced and the bytes it wrote, a change made outside the panel shows up as one, and a save
// that changes nothing writes nothing.
func TestConfigHistoryRecordsEditsAndOutsideChanges(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	patch := func(value float64) {
		t.Helper()
		rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
			jsonBody(t, map[string]any{"General.DamageMultiplier": value})))
		if rec.Code != http.StatusOK {
			t.Fatalf("patch %v = %d (%s)", value, rec.Code, rec.Body)
		}
	}

	patch(2.5)
	outside := strings.Replace(readFile(t, path), "DamageMultiplier = 2.5", "DamageMultiplier = 3", 1)
	if err := os.WriteFile(path, []byte(outside), 0o644); err != nil {
		t.Fatal(err)
	}
	patch(4)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	patch(4)
	if again, err := os.Stat(path); err != nil || !again.ModTime().Equal(info.ModTime()) {
		t.Errorf("a save that changes nothing rewrote the file (err %v)", err)
	}

	got := readHistory(t, rt, admin)
	sources := make([]string, 0, len(got))
	for _, e := range got {
		sources = append(sources, e.Source)
	}
	if want := []string{"edit", "outside", "edit", "found"}; !slices.Equal(sources, want) {
		t.Fatalf("history sources = %v, want %v", sources, want)
	}
	if got[0].User == nil || *got[0].User != admin.Username || got[1].User != nil {
		t.Errorf("users = %v, %v; want the editor on an edit and none on an outside change", got[0].User, got[1].User)
	}
	if !got[3].Baseline || got[0].Baseline {
		t.Errorf("baseline = %+v, want the file as found", got)
	}

	revURL := configURL("/" + seededConfigFile + "/history/" + got[1].ID)
	if rec := as(
		rt,
		admin,
		httptest.NewRequest(http.MethodGet, revURL+"/raw", http.NoBody),
	); rec.Body.String() != outside {
		t.Errorf("revision raw = %d %q, want the outside bytes", rec.Code, rec.Body)
	}
	if rec := as(
		rt,
		member,
		httptest.NewRequest(http.MethodGet, revURL+"/raw", http.NoBody),
	); rec.Code != http.StatusForbidden {
		t.Errorf("revision raw as viewer = %d, want 403", rec.Code)
	}
	if rec := as(rt, member, httptest.NewRequest(http.MethodGet, revURL, http.NoBody)); rec.Code != http.StatusOK {
		t.Errorf("revision as viewer = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	other := stranger(t, db)
	if rec := as(rt, other, httptest.NewRequest(http.MethodGet, revURL, http.NoBody)); rec.Code != http.StatusNotFound {
		t.Errorf("revision as stranger = %d, want 404", rec.Code)
	}
	if rec := as(rt, admin, httptest.NewRequest(http.MethodGet,
		configURL("/"+seededConfigFile+"/history/no-such-revision"), http.NoBody)); rec.Code != http.StatusNotFound {
		t.Errorf("unknown revision = %d, want 404", rec.Code)
	}
}

// TestConfigHistoryTakesTheCopiesEarlierReleasesKept asserts a file with `.orig` and `.bak`
// beside it starts its history from them, so /original still answers with the file as first
// found.
func TestConfigHistoryTakesTheCopiesEarlierReleasesKept(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	first := strings.Replace(seededConfig, "DamageMultiplier = 1.5", "DamageMultiplier = 0.5", 1)
	last := strings.Replace(seededConfig, "DamageMultiplier = 1.5", "DamageMultiplier = 1", 1)
	for suffix, body := range map[string]string{modconfig.OriginalSuffix: first, modconfig.BackupSuffix: last} {
		if err := os.WriteFile(path+suffix, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path+modconfig.OriginalSuffix, old, old); err != nil {
		t.Fatal(err)
	}

	rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.DamageMultiplier": 2.5})))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d (%s)", rec.Code, rec.Body)
	}
	if got := readHistory(t, rt, admin); len(got) != 4 {
		t.Fatalf("history = %+v, want the two kept copies, the file as found and the edit", got)
	}
	if got := copyValue(t, rt, admin, "/original"); got != 0.5 {
		t.Errorf("original DamageMultiplier = %v, want the .orig copy's 0.5", got)
	}
	if got := copyValue(t, rt, admin, "/previous"); got != 1.5 {
		t.Errorf("previous DamageMultiplier = %v, want what the edit replaced", got)
	}
}

// TestConfigListMarksAFileAModUpdateReplaced asserts the list names the mod update whose
// version of a file replaced edits, until a newer version of the file is recorded.
func TestConfigListMarksAFileAModUpdateReplaced(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	seedConfigFile(t, rt)
	err := db.RecordConfigRevisions(t.Context(), []store.ConfigRevision{{
		InstanceID: seededInstanceID, File: seededConfigFile, Source: store.ConfigMod,
		Mod: "Ns-Example", FromVersion: "1.0.0", ToVersion: "2.0.0", ReplacedEdits: true,
		Content: []byte(seededConfig),
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, configURL(""), http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d (%s)", rec.Code, rec.Body)
	}
	var view struct {
		Items []struct {
			File     string           `json:"file"`
			Replaced *modReplacedView `json:"mod_replaced_edits"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Items) != 1 || view.Items[0].Replaced == nil ||
		view.Items[0].Replaced.Mod != "Ns-Example" || view.Items[0].Replaced.Version != "2.0.0" {
		t.Errorf("items = %+v, want the file marked as replaced by Ns-Example 2.0.0", view.Items)
	}
}

// TestConfigReadsWithholdCredentialsFromNonEditors asserts a reader without config.edit gets no
// credential from the typed reads, kept versions included, and that an editor gets every value.
func TestConfigReadsWithholdCredentialsFromNonEditors(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, member := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	path := seedConfigFile(t, rt)
	dir := filepath.Dir(path)
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "[General]\nRaidSize = 4\nDiscordWebhook = hook\nTarget = https://example.com/x\n")
	write(filepath.Join(dir, command.ConfigFile), "[rcon]\nport = 2458\n")
	write(filepath.Join(filepath.Dir(filepath.Dir(dir)), "Example_BotToken.cfg"), "Prefix = !\n")
	seedExampleMod(t, db)
	// A write leaves the file as found in history and behind /original.
	if rec := as(rt, admin, httptest.NewRequest(http.MethodPatch, configURL("/"+seededConfigFile),
		jsonBody(t, map[string]any{"General.RaidSize": "5"}))); rec.Code != http.StatusOK {
		t.Fatalf("patch = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	revs := readHistory(t, rt, admin)
	file := "/" + seededConfigFile
	urls := map[string]map[string]bool{
		file:               {"RaidSize": false, "DiscordWebhook": true, "Target": true},
		file + "/original": {"RaidSize": false, "DiscordWebhook": true, "Target": true},
		file + "/history/" + revs[len(revs)-1].ID: {"RaidSize": false, "DiscordWebhook": true, "Target": true},
		"/" + command.ConfigFile:                  {"port": true},
		"/Example_BotToken.cfg":                   {"Prefix": true},
	}

	withheld := func(u *store.User, url string) map[string]bool {
		t.Helper()
		rec := as(rt, u, httptest.NewRequest(http.MethodGet, configURL(url), http.NoBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200 (%s)", url, rec.Code, rec.Body)
		}
		var body struct {
			Sections []struct {
				Settings []struct {
					Key     string `json:"key"`
					Current any    `json:"current"`
					Secret  bool   `json:"secret"`
				} `json:"settings"`
			} `json:"sections"`
		}
		decodeInto(t, rec, &body)
		out := map[string]bool{}
		for _, s := range body.Sections {
			for _, item := range s.Settings {
				if item.Secret != (item.Current == nil) {
					t.Errorf("GET %s: %s secret = %v with current %v", url, item.Key, item.Secret, item.Current)
				}
				out[item.Key] = item.Secret
			}
		}
		return out
	}

	for url, want := range urls {
		if got := withheld(member, url); !maps.Equal(got, want) {
			t.Errorf("viewer GET %s withheld %v, want %v", url, got, want)
		}
	}
	etag := func() string {
		return as(rt, member, httptest.NewRequest(http.MethodGet, configURL(file), http.NoBody)).Header().Get("ETag")
	}
	if got := etag(); got != "" {
		t.Errorf("viewer ETag = %q, want none: it would confirm a guessed value", got)
	}
	seed(t, db, `UPDATE instance_grants SET perms = '["config.edit"]'
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)
	if etag() == "" {
		t.Error("editor read carries no ETag")
	}
	for url, want := range urls {
		for key := range want {
			want[key] = false
		}
		if got := withheld(member, url); !maps.Equal(got, want) {
			t.Errorf("editor GET %s withheld %v, want nothing", url, got)
		}
	}
}
