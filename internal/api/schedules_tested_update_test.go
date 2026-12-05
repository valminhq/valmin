package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/scheduler"
	"github.com/valminhq/valmin/internal/store"
)

// gameUpdateScheduleBody is a create body for a game_update schedule on the seeded instance.
func gameUpdateScheduleBody(extra string) string {
	return `{"kind":"game_update","instance_id":"` + seededInstanceID + `","cron":"0 4 * * *"` + extra + `}`
}

// observePublicBuild records an update check that saw head on the public branch.
func observePublicBuild(t *testing.T, db *store.DB, head string) {
	t.Helper()
	if err := db.KVSet(t.Context(), instance.PublicBuildKey,
		instance.PublicBuild{BuildID: head, ObservedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

// TestAScheduledGameUpdateRunsAsATestedUpdate asserts a due game_update schedule records a skip
// when there is no newer build to test or a mod release it waits for, and otherwise queues an
// update_test job made of the tested update's steps, from a stopped or a running server.
func TestAScheduledGameUpdateRunsAsATestedUpdate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, state, head, payload string
		wantSkip                   string
	}{
		{"no update check yet", "stopped", "", "{}", "not known yet"},
		{"game current", "running", "100", "{}", "the game is current"},
		{"waiting for a mod release", "stopped", "200", `{"wait_for_mod_release":true}`, "went live"},
		{"newer build, stopped", "stopped", "200", "{}", ""},
		{"newer build, running", "running", "200", `{"update_mods":true}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, _, _ := lifecycleWorld(t)
			seedInstance(t, rt, db, fake, tt.state)
			seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
			makeModded(t, db)
			if tt.head != "" {
				observePublicBuild(t, db, tt.head)
			}
			id := seededInstanceID
			scheduleID := seedScheduleRow(t, db, "game_update", &id, time.Now().UTC().Add(-time.Minute))
			seed(t, db, `UPDATE scheduled_jobs SET payload = ?, wait_for_empty = TRUE,
				max_deferral_seconds = 600 WHERE id = ?`, tt.payload, scheduleID)

			(&scheduler.Scheduler{DB: db, Enqueue: schedulesOf(rt).Enqueue}).Tick(t.Context(), time.Now().UTC())

			rows := jobRowsForSchedule(t, db, scheduleID)
			if len(rows) != 1 || rows[0].Kind != "update_test" {
				t.Fatalf("the tick produced %+v, want one update_test row", rows)
			}
			if tt.wantSkip != "" {
				if rows[0].Status != "cancelled" || !strings.Contains(deref(rows[0].Error), tt.wantSkip) {
					t.Errorf("row = %s %q, want a skip saying %q", rows[0].Status, deref(rows[0].Error), tt.wantSkip)
				}
				return
			}
			if rows[0].RequestedBy != nil {
				t.Errorf("requested_by = %v, want NULL for a scheduled run", *rows[0].RequestedBy)
			}
			steps, err := control.ParseChainPayload(rows[0].Payload)
			if err != nil {
				t.Fatal(err)
			}
			want := control.TestedUpdateSteps(strings.Contains(tt.payload, "update_mods"), 10*time.Minute)
			if len(steps) != len(want) || steps[0].Type != control.StepTestUpdate ||
				steps[0].UpdateMods != want[0].UpdateMods || steps[len(steps)-1].Type != control.StepGameUpdate {
				t.Errorf("steps = %+v, want %+v", steps, want)
			}
		})
	}
}

// TestAGameUpdateScheduleCarriesItsOptions asserts a game_update schedule waits for players by
// default, at most an hour, and stores, shows, merges and audits update_mods and
// wait_for_mod_release, which other kinds refuse.
func TestAGameUpdateScheduleCarriesItsOptions(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")

	rec := postSchedule(t, rt, admin, gameUpdateScheduleBody(`,"update_mods":true`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201 (%s)", rec.Code, rec.Body)
	}
	var created scheduleView
	decodeInto(t, rec, &created)
	if !created.WaitForEmpty || created.MaxDeferralSeconds != control.MaxWaitSeconds {
		t.Errorf(
			"policy = %v/%d, want waiting up to an hour by default",
			created.WaitForEmpty,
			created.MaxDeferralSeconds,
		)
	}
	if created.UpdateMods == nil || !*created.UpdateMods || created.WaitForModRelease == nil ||
		*created.WaitForModRelease || created.Apply != nil {
		t.Errorf(
			"options = %v/%v/%v, want update_mods only",
			created.UpdateMods,
			created.WaitForModRelease,
			created.Apply,
		)
	}

	rec = patchSchedule(t, rt, admin, created.ID, `{"wait_for_mod_release":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d, want 200 (%s)", rec.Code, rec.Body)
	}
	var edited scheduleView
	decodeInto(t, rec, &edited)
	if edited.UpdateMods == nil || !*edited.UpdateMods || edited.WaitForModRelease == nil ||
		!*edited.WaitForModRelease {
		t.Errorf("options after the edit = %v/%v, want both on", edited.UpdateMods, edited.WaitForModRelease)
	}
	audit := auditRecordsFor(t, db, "schedules.update")
	if len(audit) != 1 || !strings.Contains(deref(audit[0].Detail), `"wait_for_mod_release"`) {
		t.Errorf("schedules.update entries = %+v, want one naming wait_for_mod_release", audit)
	}

	for _, body := range []string{
		gameUpdateScheduleBody(`,"apply":true`),
		updateTestScheduleBody(`,"update_mods":true`),
		`{"kind":"restart","instance_id":"` + seededInstanceID + `","cron":"0 3 * * *","wait_for_mod_release":true}`,
	} {
		if rec := postSchedule(t, rt, admin, body); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("POST %s = %d, want 422 (%s)", body, rec.Code, rec.Body)
		}
	}
	if rec := postSchedule(
		t,
		rt,
		admin,
		updateTestScheduleBody(`,"wait_for_mod_release":true`),
	); rec.Code != http.StatusCreated {
		t.Errorf("an update_test schedule waiting for a mod release = %d, want 201 (%s)", rec.Code, rec.Body)
	}
}

// TestRunningAGameUpdateScheduleByHand asserts Run now of a game_update schedule is taken from a
// running server without waiting for players, and refused with the reason when there is
// nothing to update.
func TestRunningAGameUpdateScheduleByHand(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "running")
	seed(t, db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
	observePublicBuild(t, db, "100")
	id := seededInstanceID
	scheduleID := seedScheduleRow(t, db, "game_update", &id, time.Now().UTC().Add(time.Hour))
	seed(t, db, `UPDATE scheduled_jobs SET wait_for_empty = TRUE, max_deferral_seconds = 600 WHERE id = ?`, scheduleID)

	rec := runSchedule(t, rt, admin, scheduleID)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "the game is current") {
		t.Errorf("Run now with the game current = %d, want 409 saying so (%s)", rec.Code, rec.Body)
	}

	observePublicBuild(t, db, "200")
	rec = runSchedule(t, rt, admin, scheduleID)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("Run now with a newer build = %d, want 202 (%s)", rec.Code, rec.Body)
	}
	var job jobView
	decodeInto(t, rec, &job)
	if job.Kind != "update_test" {
		t.Errorf("job kind = %q, want update_test", job.Kind)
	}
	row, err := db.JobByID(t.Context(), job.JobID)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := control.ParseChainPayload(row.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 2 {
		t.Errorf("steps = %+v, want the test and the update with no wait for players", steps)
	}
}
