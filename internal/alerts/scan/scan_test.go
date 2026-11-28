package scan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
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
