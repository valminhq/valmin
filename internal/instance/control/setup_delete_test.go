package control

import (
	"testing"

	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// TestDeletingASetupChangedMeanwhile asserts a setup kept after its deletion was asked for stays and fails the
// job, that one already gone counts as deleted, and that neither leaves the server locked.
func TestDeletingASetupChangedMeanwhile(t *testing.T) {
	for _, tt := range []struct {
		name, meanwhile string
		status          string
		code            string
		left            int
	}{
		{"kept", `UPDATE saved_setups SET kept = TRUE`, jobs.StatusFailed, errcode.InvalidState.String(), 1},
		{"gone", `DELETE FROM saved_setups`, jobs.StatusSucceeded, "", 0},
		{"unchanged", `UPDATE saved_setups SET kept = FALSE`, jobs.StatusSucceeded, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateStopped))
			saveWaiting(t, w)
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			setup := onlySetup(t, w)
			seed(t, w.db, tt.meanwhile)

			job, err := w.c.SetupJobs.SubmitDelete(t.Context(), inst, &setup, "", &store.AuditEntry{
				InstanceID: seededInstanceID, Action: store.AuditInstancesSetupsDelete,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)
			if got.Status != tt.status || deref(got.ErrorCode) != tt.code {
				t.Errorf(
					"job = %s %q (%s), want %s %q",
					got.Status,
					deref(got.ErrorCode),
					deref(got.Error),
					tt.status,
					tt.code,
				)
			}
			setups, err := w.db.ListSetups(t.Context(), seededInstanceID)
			if err != nil || len(setups) != tt.left {
				t.Errorf("setups left = %d, %v; want %d", len(setups), err, tt.left)
			}
			var locks int
			if err := w.db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM job_locks`).
				Scan(&locks); err != nil {
				t.Fatal(err)
			}
			if locks != 0 {
				t.Errorf("%d locks left, want none", locks)
			}
		})
	}
}
