package scan

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

// TestFiresBetweenFollowsTheSchedulesOwnDays asserts that a weekday backup schedule owes no run
// over the weekend after a Friday backup, and owes runs on the days it fires.
func TestFiresBetweenFollowsTheSchedulesOwnDays(t *testing.T) {
	kyiv, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		t.Fatal(err)
	}
	friday := time.Date(2026, 10, 16, 3, 2, 0, 0, kyiv)
	cases := []struct {
		name string
		now  time.Time
		want int
	}{
		{"Sunday", time.Date(2026, 10, 18, 12, 0, 0, 0, kyiv), 0},
		{"Monday after its run", time.Date(2026, 10, 19, 3, 30, 0, 0, kyiv), 1},
		{"Tuesday after its run", time.Date(2026, 10, 20, 3, 30, 0, 0, kyiv), 2},
	}
	for _, tc := range cases {
		if got := firesBetween("0 3 * * 1-5", "Europe/Kyiv", friday, tc.now); got != tc.want {
			t.Errorf("%s: %d runs since Friday's backup, want %d", tc.name, got, tc.want)
		}
	}
}

// TestBackupCadencesLeaveOutAServerWithNoWorld asserts a backup schedule of a stopped server that
// has never been backed up and has no world on disk owes no archive, while one with a world, or
// with backups whose world has gone, still does.
func TestBackupCadencesLeaveOutAServerWithNoWorld(t *testing.T) {
	t.Parallel()
	stopped := string(instance.StateStopped)
	fresh := store.Instance{ID: "fresh", DataDir: t.TempDir(), WorldName: "World", State: stopped}
	played := store.Instance{ID: "played", DataDir: t.TempDir(), WorldName: "World", State: stopped}
	lost := store.Instance{ID: "lost", DataDir: t.TempDir(), WorldName: "World", State: stopped}
	world := filepath.Join(instance.WorldsDir(played.DataDir), instance.WorldsLocalDir, "World.db")
	if err := os.MkdirAll(filepath.Dir(world), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(world, []byte("save"), 0o600); err != nil {
		t.Fatal(err)
	}
	instances := []store.Instance{fresh, played, lost}
	schedules := make([]store.Schedule, 0, len(instances))
	for _, inst := range instances {
		schedules = append(schedules, store.Schedule{
			ID: "sc-" + inst.ID, InstanceID: &inst.ID, Kind: jobs.KindBackup.String(),
			Cron: "0 4 * * *", Timezone: "UTC", Enabled: true,
		})
	}
	lastBackups := map[string]time.Time{"lost": time.Now().Add(-48 * time.Hour)}

	got := backupCadences(t.Context(), schedules, instances, nil, lastBackups,
		worldless(t.Context(), instances, lastBackups), time.Now())

	watched := make([]string, 0, len(got))
	for _, sc := range got {
		watched = append(watched, sc.InstanceID)
	}
	if !slices.Equal(watched, []string{"played", "lost"}) {
		t.Errorf("watched = %v, want played and lost", watched)
	}
}

// TestSubmitSoonWaitsForTheScanThatIsRunning asserts a scan asked for while another runs is made after it, since
// the running one may have looked already, and that a cancelled wait ends.
func TestSubmitSoonWaitsForTheScanThatIsRunning(t *testing.T) {
	t.Parallel()
	db := storetest.Open(t)
	engine := jobs.New(db, "test:"+store.NewID(), jobs.Config{LeaseTTL: time.Minute, ProgressInterval: time.Second})
	s := &Scanner{
		DB: db, Engine: engine, DataRoot: t.TempDir(), AlarmFloor: func([]store.Instance) uint64 { return 0 },
	}
	release, running := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		engine.Shutdown(ctx)
	})
	if _, err := engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindAlertScan, LockKey: jobs.GlobalLockKey(jobs.KindAlertScan), Payload: struct{}{},
	}, func(context.Context, *jobs.Handle) jobs.Outcome {
		close(running)
		<-release
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	}); err != nil {
		t.Fatal(err)
	}
	<-running

	// waiting starts a call and returns what closes once it is over, after checking that it waits.
	waiting := func(ctx context.Context) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.SubmitSoon(ctx)
		}()
		select {
		case <-done:
			t.Error("SubmitSoon returned while the other scan was running")
		case <-time.After(busyRetry / 5):
		}
		return done
	}
	over := func(done <-chan struct{}, what string) {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("SubmitSoon did not end after %s", what)
		}
	}

	cancelled, cancel := context.WithCancel(t.Context())
	done := waiting(cancelled)
	cancel()
	over(done, "its wait was cancelled")
	if n := scans(t, db); n != 1 {
		t.Fatalf("%d scans after a cancelled wait, want the running one only", n)
	}
	done = waiting(t.Context())
	close(release)
	over(done, "the other scan had ended")
	if n := scans(t, db); n != 2 {
		t.Errorf("%d scans, want one after the one that was running", n)
	}
}

// scans counts the alert scans that were ever queued.
func scans(t *testing.T, db *store.DB) (n int) {
	t.Helper()
	if err := db.Reader.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM job_runs WHERE kind = 'alert_scan'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
