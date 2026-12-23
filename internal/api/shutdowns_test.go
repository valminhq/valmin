package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

const shutdownsPath = "/api/v1/admin/shutdowns"

func shutdownRequestAs(t *testing.T, rt *Server, u *store.User, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return as(rt, u, req)
}

// TestPlannedShutdownRoundTrip asserts an admin can plan a power cut in a time zone, see it with
// its author, and cancel it once.
func TestPlannedShutdownRoundTrip(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, _ := backupsWorld(t)

	rec := shutdownRequestAs(t, rt, admin, http.MethodPost, shutdownsPath,
		`{"local_time":"2099-01-01T14:00","timezone":"Europe/Kyiv"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201 (%s)", rec.Code, rec.Body)
	}
	var created shutdownView
	decodeInto(t, rec, &created)
	if want := time.Date(2099, 1, 1, 12, 0, 0, 0, time.UTC); !created.PowerOffAt.Equal(want) {
		t.Errorf("power_off_at = %v, want %v", created.PowerOffAt, want)
	}
	// The stops must leave room for a whole stop timeout before the cut.
	if lead := created.PowerOffAt.Sub(created.StopAt); lead < rt.instances.Cfg.Game.StopTimeout.Std() {
		t.Errorf("stop_at is %v before the cut, shorter than the stop timeout", lead)
	}
	if created.WarnAt.Add(scheduler.ShutdownWarnSpan) != created.StopAt {
		t.Errorf("warn_at = %v, want %v before stop_at %v", created.WarnAt, scheduler.ShutdownWarnSpan, created.StopAt)
	}

	rec = shutdownRequestAs(t, rt, admin, http.MethodGet, shutdownsPath, "")
	var page Page[shutdownView]
	decodeInto(t, rec, &page)
	if len(page.Items) != 1 || page.Items[0].ID != created.ID ||
		page.Items[0].CreatedByUsername == nil || *page.Items[0].CreatedByUsername != admin.Username {
		t.Fatalf("list = %+v", page.Items)
	}

	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		rec = shutdownRequestAs(t, rt, admin, http.MethodDelete, shutdownsPath+"/"+created.ID, "")
		if rec.Code != want {
			t.Errorf("DELETE = %d, want %d (%s)", rec.Code, want, rec.Body)
		}
	}
}

// TestPlannedShutdownRefusals asserts a member sees no power cuts and cannot plan one, and that
// a past time or an unknown zone is a field error.
func TestPlannedShutdownRefusals(t *testing.T) {
	t.Parallel()
	rt, _, _, admin, member := backupsWorld(t)
	tests := []struct {
		name   string
		u      *store.User
		method string
		body   string
		want   int
	}{
		{"member lists", member, http.MethodGet, "", http.StatusNotFound},
		{
			"member plans",
			member,
			http.MethodPost,
			`{"local_time":"2099-01-01T14:00","timezone":"UTC"}`,
			http.StatusNotFound,
		},
		{
			"past time",
			admin,
			http.MethodPost,
			`{"local_time":"2001-01-01T14:00","timezone":"UTC"}`,
			http.StatusUnprocessableEntity,
		},
		{
			"unreadable time",
			admin,
			http.MethodPost,
			`{"local_time":"soon","timezone":"UTC"}`,
			http.StatusUnprocessableEntity,
		},
		{
			"unknown zone",
			admin,
			http.MethodPost,
			`{"local_time":"2099-01-01T14:00","timezone":"Mars/Base"}`,
			http.StatusUnprocessableEntity,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := shutdownRequestAs(t, rt, tt.u, tt.method, shutdownsPath, tt.body); rec.Code != tt.want {
				t.Errorf("%s = %d, want %d (%s)", tt.method, rec.Code, tt.want, rec.Body)
			}
		})
	}
}

// TestAPlannedShutdownStopsARunningServer asserts the clock's stop hook stops a running server
// cleanly and records the stop as the planned shutdown's.
func TestAPlannedShutdownStopsARunningServer(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	rt, db, admin := w.rt, w.db, w.admin
	now := time.Now().UTC()
	if err := db.CreatePlannedShutdown(t.Context(),
		&store.PlannedShutdown{ID: "cut", PowerOffAt: now.Add(time.Minute)}, nil); err != nil {
		t.Fatal(err)
	}
	h := &Shutdowns{DB: db, Authz: rt.instances.Authz, Instances: rt.instances}

	(&scheduler.Shutdowns{DB: db, Stop: h.Stop, Warn: h.Warn}).Tick(t.Context(), now)

	jobs, err := db.ListJobsForInstance(t.Context(), seededInstanceID, "", "", 10, &store.JobFilter{})
	if err != nil || len(jobs) != 1 || jobs[0].Kind != "stop" {
		t.Fatalf("jobs = %+v, %v; want one stop", jobs, err)
	}
	if final := waitJob(t, rt, admin, jobs[0].ID); final.Status != "succeeded" {
		t.Fatalf("stop = %+v", final)
	}
	if got := stateOf(t, db); got != "stopped" {
		t.Errorf("state = %q, want stopped", got)
	}
	var actor string
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT actor_name FROM audit_log WHERE action = 'instances.stop'`).Scan(&actor); err != nil ||
		actor != "Planned shutdown" {
		t.Errorf("audit actor = %q, %v; want Planned shutdown", actor, err)
	}
}

// planPowerCut stores a power cut in after from now.
func planPowerCut(t *testing.T, db *store.DB, in time.Duration) {
	t.Helper()
	if err := db.CreatePlannedShutdown(t.Context(),
		&store.PlannedShutdown{ID: store.NewID(), PowerOffAt: time.Now().UTC().Add(in)}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestAScheduledRunIsSkippedBeforeAPowerCut asserts a scheduled restart due shortly before a
// power cut records a skip instead of starting.
func TestAScheduledRunIsSkippedBeforeAPowerCut(t *testing.T) {
	t.Parallel()
	w := newBackupWorld(t, "running")
	db := w.db
	id := seededInstanceID
	scheduleID := seedScheduleRow(t, db, "restart", &id, time.Now().UTC().Add(-time.Minute))
	planPowerCut(t, db, scheduler.ShutdownQuietLead-time.Minute)

	(&scheduler.Scheduler{DB: db, Enqueue: schedulesOf(w.rt).Enqueue}).Tick(t.Context(), time.Now().UTC())

	rows := jobRowsForSchedule(t, db, scheduleID)
	if len(rows) != 1 || rows[0].Status != "cancelled" || rows[0].Error == nil ||
		!strings.Contains(*rows[0].Error, "power cut") {
		t.Fatalf("the tick produced %+v, want one skip naming the power cut", rows)
	}
	if got := stateOf(t, db); got != "running" {
		t.Errorf("state = %q, want the server left running", got)
	}
}

// TestQueuedInstallsWaitUntilAfterAPowerCut asserts a stopped server's queued installs do not
// run while a power cut is near.
func TestQueuedInstallsWaitUntilAfterAPowerCut(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	seed(t, db, `UPDATE instances SET state = 'running' WHERE id = 'inst-a'`)
	if rec := postQueue(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0"); rec.Code != http.StatusCreated {
		t.Fatalf("queue: status = %d (%s)", rec.Code, rec.Body)
	}
	seed(t, db, `UPDATE instances SET state = 'stopped' WHERE id = 'inst-a'`)
	planPowerCut(t, db, scheduler.ShutdownQuietLead-time.Minute)

	rt.instances.ctl.Supervisor.ModQueue.Drain(t.Context())
	if n := countRows(t, db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'mod_install'`); n != 0 {
		t.Fatalf("%d install jobs ran shortly before a power cut", n)
	}
	if queued := listQueue(t, rt, admin); len(queued) != 1 {
		t.Errorf("queue = %+v, want the install still waiting", queued)
	}
}
