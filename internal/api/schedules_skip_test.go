package api

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// updateSchedules is the payload of each schedule that installs updates by itself, by kind.
var updateSchedules = map[string]string{
	"game_update": `{"update_mods":true}`,
	"update_test": `{"apply":true}`,
}

// seedUpdateSchedule gives inst-a a due schedule of one of updateSchedules' kinds.
func seedUpdateSchedule(t *testing.T, db *store.DB, kind string) string {
	t.Helper()
	id := seededInstanceID
	scheduleID := seedScheduleRow(t, db, kind, &id, time.Now().UTC().Add(-time.Minute))
	seed(t, db, `UPDATE scheduled_jobs SET payload = ? WHERE id = ?`, updateSchedules[kind], scheduleID)
	return scheduleID
}

// tickSchedule makes the schedule due and runs the clock once, and returns the job row that left.
func tickSchedule(t *testing.T, rt *Server, db *store.DB, scheduleID string) store.Job {
	t.Helper()
	seen := map[string]bool{}
	rows := jobRowsForSchedule(t, db, scheduleID)
	for i := range rows {
		seen[rows[i].ID] = true
	}
	seed(t, db, `UPDATE scheduled_jobs SET next_run_at = ? WHERE id = ?`,
		store.FormatTime(time.Now().Add(-time.Minute)), scheduleID)
	(&scheduler.Scheduler{DB: db, Enqueue: schedulesOf(rt).Enqueue}).Tick(t.Context(), time.Now().UTC())
	rows = jobRowsForSchedule(t, db, scheduleID)
	for i := range rows {
		if !seen[rows[i].ID] {
			return rows[i]
		}
	}
	t.Fatalf("the tick left no job for schedule %s", scheduleID)
	return store.Job{}
}

// modVersions is the version of each mod installed on inst-a.
func modVersions(t *testing.T, db *store.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	rows, err := db.InstanceMods(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		out[rows[i].FullName] = rows[i].Version
	}
	return out
}

// TestNoScheduleBringsBackWhatWasSkipped asserts that after an undone mod update and a skipped game build neither
// schedule that installs updates starts anything, and that each starts again once a newer build and a newer mod
// version are out, with that version alone.
func TestNoScheduleBringsBackWhatWasSkipped(t *testing.T) {
	t.Parallel()
	for kind := range updateSchedules {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			rt, db, admin, _ := updateWorld(t)
			rt.instances.ctl.UpdateTester.AvailableMemoryMB = func() (int, error) { return 1 << 20, nil }
			seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = 'inst-a'`)
			observePublicBuild(t, db, "200")
			updateAllOK(t, rt, admin)
			undo := automaticSetup(t, db, "Before updating")
			if job := setupTestRestore(
				t,
				rt,
				admin,
				undo,
				setupTestPreview(t, rt, admin, undo).ETag,
			); job.Status != "succeeded" {
				t.Fatalf("undo = %+v, want succeeded", job)
			}
			skipOfferedBuild(t, rt, admin, "200")
			before := modVersions(t, db)
			schedule := seedUpdateSchedule(t, db, kind)

			row := tickSchedule(t, rt, db, schedule)
			if row.Status != "cancelled" || !strings.Contains(deref(row.Error), "game build 200 is skipped") {
				t.Errorf(
					"run with everything skipped = %s %q, want a skip naming build 200",
					row.Status,
					deref(row.Error),
				)
			}
			if after := modVersions(t, db); !maps.Equal(after, before) {
				t.Errorf("the mods went from %v to %v", before, after)
			}
			if testCopy, err := db.InstanceTestCopy(t.Context(), "inst-a"); err != nil || testCopy != nil {
				t.Errorf("test copy = %+v, %v; want none", testCopy, err)
			}

			observePublicBuild(t, db, "300")
			if err := db.UpsertModPackages(t.Context(), []store.ModPackage{{
				Source: source.Thunderstore, FullName: "Ns-Only", Namespace: "Ns", Name: "Only", LatestVersion: "3.0.0",
			}}, []store.ModVersion{{
				Source: source.Thunderstore, FullName: "Ns-Only", Version: "3.0.0", DependenciesJSON: "[]",
			}}); err != nil {
				t.Fatal(err)
			}
			pending, err := rt.instances.ctl.UpdateTester.PendingMods(t.Context(), "inst-a")
			if err != nil || len(pending) != 1 || pending[0].FullName != "Ns-Only" || pending[0].Version != "3.0.0" {
				t.Errorf("pending = %+v, %v; want Ns-Only 3.0.0 alone", pending, err)
			}
			row = tickSchedule(t, rt, db, schedule)
			if row.Kind != "update_test" || row.Status == "cancelled" {
				t.Errorf("run with newer releases = %s %s %q, want an update test started",
					row.Kind, row.Status, deref(row.Error))
			}
			waitJob(t, rt, admin, row.ID)
		})
	}
}
