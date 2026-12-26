package api

import (
	"encoding/json"
	"fmt"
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
	"github.com/valminhq/valmin/internal/store"
)

func readLogPage(t *testing.T, rec *httptest.ResponseRecorder) []logLine {
	t.Helper()
	var got Page[logLine]
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	return got.Items
}

// TestLogsOfANeverProvisionedInstanceIsEmptyNotAnError: the caller asked what the server
// said, and it has not said anything. That is an empty answer, not a failure.
func TestLogsOfANeverProvisionedInstanceIsEmptyNotAnError(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if lines := readLogPage(t, rec); len(lines) != 0 {
		t.Errorf("lines = %+v, want none", lines)
	}
}

func TestLogTailIsClampedRatherThanRejected(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	// 11 §4's rule for limits, applied to this one: a client asking for more than the panel
	// will serve gets the maximum, not an error it has to special-case.
	for _, tail := range []string{"1", "999999", "0", "-5"} {
		rec := as(rt, admin, httptest.NewRequest(
			http.MethodGet, "/api/v1/instances/inst-a/logs?tail="+tail, http.NoBody))
		if rec.Code != http.StatusOK {
			t.Errorf("tail=%s = %d, want 200", tail, rec.Code)
		}
	}
	// A value that is not a number at all is a malformed request, and says which parameter.
	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs?tail=lots", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("tail=lots = %d, want 400", rec.Code)
	}
}

// Asserts the diagnosis is scoped like the console it quotes, and explains a container the kernel
// killed for memory.
func TestDiagnosisExplainsAnOutOfMemoryKill(t *testing.T) {
	t.Parallel()
	rt, db, admin, member := world(t)
	fake := rt.instances.Runtime.(*runtime.Fake)
	containerID, err := fake.Create(t.Context(), &runtime.ContainerSpec{
		Name: "oom", Image: "test", User: "10000:10000",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), containerID); err != nil {
		t.Fatal(err)
	}
	fake.Get(containerID).OOMKill()
	seed(t, db, `UPDATE instances SET state = 'error', container_id = ?, data_dir = ?, mem_limit_mb = 4096
		WHERE id = 'inst-a'`, containerID, t.TempDir())

	if rec := as(rt, member, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-b/diagnosis", http.NoBody)); rec.Code != http.StatusNotFound {
		t.Errorf("member on an invisible instance = %d, want 404 (%s)", rec.Code, rec.Body)
	}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/diagnosis", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var got diagnosisView
	decodeInto(t, rec, &got)
	if len(got.Findings) != 1 || got.Findings[0].Code != "oom_killed" ||
		got.Findings[0].Target != instance.TargetSettings {
		t.Errorf("findings = %+v, want one oom_killed pointing at settings", got.Findings)
	}
}

// Asserts a server with nothing to explain answers an empty list rather than null.
func TestDiagnosisOfAHealthyServerIsEmpty(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/diagnosis", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"findings":[]`) {
		t.Errorf("body = %s, want an empty findings list", rec.Body)
	}
}

// Asserts a loader log the panel refuses to read, here a symlink out of the instance, costs the
// diagnosis its plugin evidence and not the page.
func TestDiagnosisSurvivesAnUnreadableLoaderLog(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	dataDir := t.TempDir()
	logPath := filepath.Join(dataDir, "server", "BepInEx", "LogOutput.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), logPath); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET data_dir = ? WHERE id = 'inst-a'`, dataDir)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/diagnosis", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
}

// TestStatsOfAStoppedInstanceReportsUnavailableRatherThanZeros is E10's lesson applied to
// the one-shot read: a stopped server has no resource usage, and zeros would be a confident
// number for something the panel does not know.
func TestStatsOfAStoppedInstanceReportsUnavailableRatherThanZeros(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/stats", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}

	var got statsView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Available {
		t.Error("a stopped instance reported stats as available")
	}
	if got.CPUPct != nil || got.MemBytes != nil {
		t.Errorf("a stopped instance reported numbers: %+v", got)
	}
	// And the field says null rather than being absent, on this route as on the socket (E7).
	for _, field := range []string{`"players":null`, `"rx_bytes_per_second":null`, `"tx_bytes_per_second":null`} {
		if !strings.Contains(rec.Body.String(), field) {
			t.Errorf("%s is not in the body: %s", field, rec.Body)
		}
	}
}

// TestJobHistoryIsInstanceScopedAndPaged covers ADR-099's route: D2's 404 for an instance
// this caller cannot see, and the keyset page 11 §4 requires.
//
// The scoping matters more here than on most reads. A job row carries `instance_name`
// denormalised so history stays readable after a delete (C15), so a list that leaked past
// its instance would hand a member the names of servers they cannot otherwise see.
func TestJobHistoryIsInstanceScopedAndPaged(t *testing.T) {
	t.Parallel()
	rt, db, admin, member := world(t)

	base := time.Now()
	for i, id := range []string{"j-1", "j-2", "j-3"} {
		seed(t, db, `
			INSERT INTO job_runs (id, kind, status, lock_key, instance_id, instance_name, payload, created_at)
			VALUES (?, 'start', 'succeeded', ?, 'inst-a', 'a', '{}', ?)`,
			id, "lock-"+id, store.FormatTime(base.Add(time.Duration(i)*time.Second)))
	}
	seed(t, db, `
		INSERT INTO job_runs (id, kind, status, lock_key, instance_id, instance_name, payload, created_at)
		VALUES ('j-b', 'start', 'succeeded', 'lock-j-b', 'inst-b', 'b', '{}', ?)`, store.FormatTime(base))

	if rec := as(rt, member, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-b/jobs", http.NoBody)); rec.Code != http.StatusNotFound {
		t.Errorf("member on an invisible instance = %d, want 404 (%s)", rec.Code, rec.Body)
	}

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/jobs?limit=2", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var first Page[jobView]
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body)
	}
	if len(first.Items) != 2 || first.Items[0].JobID != "j-3" {
		t.Fatalf("first page = %+v, want j-3 then j-2", first.Items)
	}
	if first.NextCursor == nil {
		t.Fatal("a page that left a row behind must carry a next_cursor")
	}

	rec = as(rt, admin, httptest.NewRequest(http.MethodGet,
		"/api/v1/instances/inst-a/jobs?limit=2&cursor="+*first.NextCursor, http.NoBody))
	var second Page[jobView]
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body)
	}
	if len(second.Items) != 1 || second.Items[0].JobID != "j-1" {
		t.Fatalf("second page = %+v, want j-1 alone", second.Items)
	}
	if second.NextCursor != nil {
		t.Error("the last page must end with next_cursor null, not an empty page after it")
	}
	for _, j := range append(first.Items, second.Items...) {
		if j.InstanceID == nil || *j.InstanceID != "inst-a" {
			t.Errorf("job %s belongs to another instance", j.JobID)
		}
	}
}

// Asserts scheduled=true lists only the jobs a schedule started, newest first across pages.
func TestJobHistoryScheduledOnly(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	seed(t, db, `
		INSERT INTO scheduled_jobs (id, instance_id, kind, cron) VALUES ('s-1', 'inst-a', 'backup', '0 3 * * *')`)
	base := time.Now()
	for i, id := range []string{"j-1", "j-2", "j-3", "j-4"} {
		var scheduleID any
		if i%2 == 1 {
			scheduleID = "s-1"
		}
		seed(t, db, `
			INSERT INTO job_runs (id, kind, status, lock_key, instance_id, instance_name, schedule_id, scheduled, payload, created_at)
			VALUES (?, 'backup', 'succeeded', ?, 'inst-a', 'a', ?, ?, '{}', ?)`,
			id, "lock-"+id, scheduleID, scheduleID != nil, store.FormatTime(base.Add(time.Duration(i)*time.Second)))
	}

	var got []string
	path := "/api/v1/instances/inst-a/jobs?scheduled=true&limit=1"
	for cursor := ""; ; {
		rec := as(rt, admin, httptest.NewRequest(http.MethodGet, path+cursor, http.NoBody))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
		}
		var page Page[jobView]
		decodeInto(t, rec, &page)
		for _, j := range page.Items {
			got = append(got, j.JobID)
		}
		if page.NextCursor == nil || len(got) > 4 {
			break
		}
		cursor = "&cursor=" + *page.NextCursor
	}
	if strings.Join(got, ",") != "j-4,j-2" {
		t.Errorf("scheduled history = %v, want j-4 then j-2", got)
	}
}

// Asserts the window holds jobs by when they finished, or were created while unfinished: since
// includes and until excludes a job exactly on the bound.
func TestJobHistoryWindow(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	at := func(minutes float64) string {
		return store.FormatTime(base.Add(time.Duration(minutes * float64(time.Minute))))
	}
	for _, j := range []struct {
		id       string
		created  float64
		finished any
	}{
		{"j-0", 0, nil},
		{"j-1", 1, nil},
		{"j-2", 2, nil},
		{"j-3", 3, nil},
		{"j-early", 0.5, at(2.5)},
		{"j-late", 2.5, at(3.5)},
	} {
		seed(t, db, `
			INSERT INTO job_runs (id, kind, status, lock_key, instance_id, instance_name, payload, created_at, finished_at)
			VALUES (?, 'backup', 'succeeded', ?, 'inst-a', 'a', '{}', ?, ?)`,
			j.id, "lock-"+j.id, at(j.created), j.finished)
	}

	path := "/api/v1/instances/inst-a/jobs?since=2026-05-01T12:01:00Z&until=2026-05-01T12:03:00Z"
	rec := as(rt, admin, httptest.NewRequest(http.MethodGet, path, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var page Page[jobView]
	decodeInto(t, rec, &page)
	got := make([]string, 0, len(page.Items))
	for _, j := range page.Items {
		got = append(got, j.JobID)
	}
	if strings.Join(got, ",") != "j-2,j-1,j-early" {
		t.Errorf("windowed history = %v, want j-2, j-1, j-early", got)
	}
}

// Asserts an unreadable filter is 400 invalid_parameter naming the parameter.
func TestJobHistoryRefusesAnUnreadableFilter(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	for _, tc := range []struct{ query, parameter string }{
		{"scheduled=maybe", "scheduled"},
		{"nested=maybe", "nested"},
		{"since=yesterday", "since"},
		{"until=2026-05-01", "until"},
	} {
		rec := as(rt, admin, httptest.NewRequest(
			http.MethodGet, "/api/v1/instances/inst-a/jobs?"+tc.query, http.NoBody))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400 (%s)", tc.query, rec.Code, rec.Body)
		}
		var env struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		decodeInto(t, rec, &env)
		if env.Error.Code != "invalid_parameter" || env.Error.Details["parameter"] != tc.parameter {
			t.Errorf("%s: error = %+v, want invalid_parameter on %s", tc.query, env.Error, tc.parameter)
		}
	}
}

// An instance that was never provisioned has no server/ and no backups. That measures as
// zero rather than failing: the caller asked how much space it uses, and the answer is none.
func TestDiskOfANeverProvisionedInstanceIsZeroNotAnError(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/disk", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var got diskView
	decodeInto(t, rec, &got)
	if got.TotalBytes != 0 {
		t.Errorf("total = %d, want 0", got.TotalBytes)
	}
	if got.MeasuredAt.IsZero() {
		t.Error("a reading must say when it was taken — it is a walk, not a live sample")
	}
}

// Asserts the disk reading answers "how much room is left", not only "how much is taken". Below
// the game's own floor the server runs normally and stops persisting the world silently, so
// footprint is the one number that does not move when it happens (03 §3.4).
func TestDiskReportsFreeSpaceAndAnAlarmFarAboveTheGamesOwnFloor(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/disk", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var got diskView
	decodeInto(t, rec, &got)

	if got.FreeBytes == 0 {
		t.Error("free_bytes = 0; the filesystem under the test has room")
	}
	// The game stops saving below ~6.4 MB and warns below ~12.7 MB. An alarm anywhere near
	// those is an alarm that fires after the world has already stopped being written.
	const gameWarnFloor = 13330492
	if got.AlarmBytes <= gameWarnFloor {
		t.Errorf("alarm_bytes = %d, want far above the game's own %d (03 §3.4)",
			got.AlarmBytes, gameWarnFloor)
	}
	if got.Low != (got.FreeBytes < got.AlarmBytes) {
		t.Errorf("low = %v with free %d and alarm %d", got.Low, got.FreeBytes, got.AlarmBytes)
	}
}

// Asserts the panel takes the server's own floor when it is higher than the configured one. The
// thresholds are computed at runtime, so a future build can move them above a static number —
// and an alarm below the point the server has already stopped saving says everything is fine
// while the world is being lost.
func TestTheAlarmFollowsTheServersOwnReportedFloor(t *testing.T) {
	t.Parallel()
	const configured = 2 << 30
	for _, tc := range []struct {
		name     string
		reported *instance.DiskThresholds
		want     uint64
	}{
		{"the server has said nothing", nil, configured},
		{"the server's floor is lower", &instance.DiskThresholds{BlockedBelowBytes: 6665246}, configured},
		{"the server's floor is higher", &instance.DiskThresholds{BlockedBelowBytes: 8 << 30}, 8 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := alarmFloor(configured, tc.reported); got != tc.want {
				t.Errorf("alarmFloor = %d, want %d", got, tc.want)
			}
		})
	}
}

// Asserts the console download carries the container's whole log, one timestamped line per line
// with its stream, as an attachment named after the server.
func TestConsoleLogDownloadStreamsTheWholeLog(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	fake := rt.instances.Runtime.(*runtime.Fake)
	containerID, err := fake.Create(t.Context(), &runtime.ContainerSpec{
		Name: "dl", Image: "test", User: "10000:10000",
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.Get(containerID).Stdout("2026-12-06T10:00:00Z Game server connected\n")
	fake.Get(containerID).Stderr("2026-12-06T10:00:01.5Z Fallback handler\n")
	seed(t, db, `UPDATE instances SET container_id = ? WHERE id = 'inst-a'`, containerID)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs/download", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	want := "2026-12-06T10:00:00Z stdout Game server connected\n" +
		"2026-12-06T10:00:01.5Z stderr Fallback handler\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") ||
		!strings.HasSuffix(cd, `-console.log"`) {
		t.Errorf("Content-Disposition = %q, want a -console.log attachment", cd)
	}
}

// Asserts a server that never had a container downloads an empty console log, not an error.
func TestConsoleLogDownloadOfANeverProvisionedInstanceIsEmpty(t *testing.T) {
	t.Parallel()
	rt, _, admin, _ := world(t)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs/download", http.NoBody))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("status = %d, body = %q; want 200 and empty", rec.Code, rec.Body)
	}
}

// Asserts the loader log download is the file as the game wrote it, and that a server without
// one downloads an empty file.
func TestLoaderLogDownloadServesTheFileVerbatim(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	dataDir := t.TempDir()
	seed(t, db, `UPDATE instances SET data_dir = ? WHERE id = 'inst-a'`, dataDir)

	get := func() *httptest.ResponseRecorder {
		return as(rt, admin, httptest.NewRequest(
			http.MethodGet, "/api/v1/instances/inst-a/loader-log", http.NoBody))
	}
	if rec := get(); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("no log: status = %d, body = %q; want 200 and empty", rec.Code, rec.Body)
	}

	content := "[Info   :   BepInEx] 1 plugin to load\r\n[Error  :Jotunn] boom\r\n"
	logPath := filepath.Join(dataDir, "server", "BepInEx", "LogOutput.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := get()
	if rec.Code != http.StatusOK || rec.Body.String() != content {
		t.Errorf("status = %d, body = %q; want 200 and %q", rec.Code, rec.Body, content)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasSuffix(cd, `-LogOutput.log"`) {
		t.Errorf("Content-Disposition = %q, want a -LogOutput.log attachment", cd)
	}
}

// Asserts a loader log that is a symlink out of the instance is refused, never followed.
func TestLoaderLogDownloadRefusesASymlink(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	dataDir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("not yours"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dataDir, "server", "BepInEx", "LogOutput.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, logPath); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET data_dir = ? WHERE id = 'inst-a'`, dataDir)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/loader-log", http.NoBody))
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "not yours") {
		t.Errorf("status = %d, body = %q; want the symlink refused", rec.Code, rec.Body)
	}
}

// Asserts a log search reads past the tail, ignores case, and answers only the last tail matches.
func TestLogSearchKeepsTheLastMatchesOfTheWholeLog(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	fake := rt.instances.Runtime.(*runtime.Fake)
	containerID, err := fake.Create(t.Context(), &runtime.ContainerSpec{
		Name: "search", Image: "test", User: "10000:10000",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := fake.Get(containerID)
	for i := range 7 {
		c.Stdout(fmt.Sprintf("2026-12-06T10:00:0%dZ Loading [Jotunn %d]\n", i, i))
		c.Stdout(fmt.Sprintf("2026-12-06T10:00:0%dZ unrelated %d\n", i, i))
	}
	seed(t, db, `UPDATE instances SET container_id = ? WHERE id = 'inst-a'`, containerID)

	rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs?q=JOTUNN&tail=3", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	page := readLogPage(t, rec)
	got := make([]string, 0, len(page))
	for _, l := range page {
		got = append(got, l.Line)
	}
	want := []string{"Loading [Jotunn 4]", "Loading [Jotunn 5]", "Loading [Jotunn 6]"}
	if !slices.Equal(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}

	long := strings.Repeat("x", maxLogQuery+1)
	if rec := as(rt, admin, httptest.NewRequest(
		http.MethodGet, "/api/v1/instances/inst-a/logs?q="+long, http.NoBody)); rec.Code != http.StatusBadRequest {
		t.Errorf("an over-long q = %d, want 400", rec.Code)
	}
}
