package control

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

// TestARestoreNobodyRunsEndsItsRollback asserts a rollback whose restore broke off without being recorded as ended
// stops waiting for it, and says neither that nothing was changed nor that the version is restored.
func TestARestoreNobodyRunsEndsItsRollback(t *testing.T) {
	t.Parallel()
	db := storetest.Open(t)
	engine := jobs.New(db, "test:a", jobs.Config{
		LeaseTTL: time.Minute, ProgressInterval: time.Millisecond, LogCap: 1 << 10, RetentionDays: 30,
	})
	dead := &store.Job{
		ID: store.NewID(), Kind: jobs.KindSetupRestore.String(), LockKey: jobs.InstanceLockKey("inst-a"), Payload: "{}",
	}
	if err := db.ClaimJob(t.Context(), dead, "test:a", time.Now().Add(-time.Second), nil); err != nil {
		t.Fatal(err)
	}
	r := &SetupRollback{Engine: engine, Chainer: &Chainer{DB: db, Engine: engine}}
	ended := make(chan jobs.Outcome, 1)
	if _, err := engine.Submit(
		t.Context(),
		&jobs.Spec{Kind: jobs.KindSetupRollback, LockKey: jobs.ChainLockKey("inst-a")},
		func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
			_, err := r.awaitRestore(ctx, jh, dead)
			ended <- r.restoreFailure(ctx, "inst-a", err)
			return jobs.Outcome{Status: jobs.StatusSucceeded}
		},
	); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-ended:
		if out.Status != jobs.StatusFailed ||
			!strings.HasPrefix(out.Error, "It is not known whether the version was recorded.") {
			t.Errorf("outcome = %s %q, want it to say what is not known", out.Status, out.Error)
		}
	case <-time.After(5 * time.Second):
		t.Error("the rollback waits on")
	}
}
