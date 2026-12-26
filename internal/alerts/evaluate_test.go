package alerts

import (
	"maps"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

var now = time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)

func base() Snapshot { return Snapshot{Now: now} }

// has returns the one condition of kind k for instance id. More than one is a failure: the
// unique index rejects a duplicate and an operator would be told twice.
func has(t *testing.T, got []Condition, k Kind, id string) (Condition, bool) {
	t.Helper()
	var found []Condition
	for _, c := range got {
		if c.Kind == k && c.InstanceID == id {
			found = append(found, c)
		}
	}
	if len(found) > 1 {
		t.Fatalf("%s for %q produced %d conditions, want at most 1", k, id, len(found))
	}
	if len(found) == 0 {
		return Condition{}, false
	}
	return found[0], true
}

// TestLowDiskIsHostLevelAndRespectsTheFloor asserts the condition carries no instance and
// fires only strictly below the floor.
func TestLowDiskIsHostLevelAndRespectsTheFloor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		free, alarm uint64
		want        bool
	}{
		{"below the floor", 100, 200, true},
		{"exactly at the floor", 200, 200, false},
		{"above the floor", 300, 200, false},
		{"no floor configured", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.FreeBytes, s.AlarmBytes = tc.free, tc.alarm
			if _, ok := has(t, Evaluate(&s, nil), KindLowDisk, ""); ok != tc.want {
				t.Errorf("low disk = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestInstanceRowConditions asserts the three conditions read straight off an instance row.
func TestInstanceRowConditions(t *testing.T) {
	t.Parallel()
	s := base()
	s.Instances = []store.Instance{
		{ID: "a", RestartRequired: true, State: "running"},
		{ID: "b", State: "error"},
		{ID: "c", State: "stopped"},
	}
	got := Evaluate(&s, nil)

	if _, ok := has(t, got, KindRestartRequired, "a"); !ok {
		t.Error("a wants a restart-required condition")
	}
	if _, ok := has(t, got, KindInstanceError, "b"); !ok {
		t.Error("b is in error and wants a condition")
	}
	for _, k := range []Kind{KindRestartRequired, KindInstanceError} {
		if _, ok := has(t, got, k, "c"); ok {
			t.Errorf("a healthy instance produced %s", k)
		}
	}
}

// TestUpdateAvailableComparesKnownBuildsOnly asserts a legacy cache alias never reports an
// update that does not exist.
func TestUpdateAvailableComparesKnownBuildsOnly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name              string
		branch            string
		installed, public string
		want              bool
	}{
		{"behind the branch", "public", "100", "200", true},
		{"up to date", "public", "200", "200", false},
		{"installed is a cache alias", "public", "steamapps-cache", "200", false},
		{"nothing observed yet", "public", "100", "", false},
		{"never provisioned", "public", "", "200", false},
		{"on an older branch at its head", "default_old", "150", "200", false},
		{"behind an older branch", "default_old", "100", "200", true},
		{"newer than the older branch it was moved to", "default_old", "200", "200", false},
		{"newer than the public branch it was moved back to", "public", "300", "200", false},
		{"build ids of different lengths", "public", "99", "200", true},
		{"password branch is never observed", "public-test", "100", "200", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.Instances = []store.Instance{{ID: "a", GameBranch: tc.branch}}
			s.InstalledBuilds = map[string]string{"a": tc.installed}
			s.BranchBuilds = map[string]string{"public": tc.public, "default_old": "150"}
			if _, ok := has(t, Evaluate(&s, nil), KindUpdateAvailable, "a"); ok != tc.want {
				t.Errorf("update available = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestFailedJobsTrustTheSupersededInput asserts the evaluator reports the failures it is
// handed, including global ones, and carries the failing kind, code and recorded reason.
func TestFailedJobsTrustTheSupersededInput(t *testing.T) {
	t.Parallel()
	s := base()
	s.LatestTerminalJobs = []store.Job{
		{
			Kind: "backup", Status: jobs.StatusFailed, InstanceID: new("a"), ErrorCode: new("disk_full"),
			Error: new("no space left on device"),
		},
		{Kind: "start", Status: jobs.StatusSucceeded, InstanceID: new("a")},
		{Kind: "prune", Status: jobs.StatusFailed},
	}
	got := Evaluate(&s, nil)

	c, ok := has(t, got, KindJobFailed, "a")
	if !ok {
		t.Fatal("a failed backup wants a condition")
	}
	if c.Detail["Job"] != "backup" || c.Detail["Error"] != "disk_full" ||
		c.Detail["Reason"] != "no space left on device" {
		t.Errorf("detail = %v, want the failing kind, its error code and its reason", c.Detail)
	}
	// A global job carries no instance and still has to be reported: nothing else shows it,
	// because it has no instance page to appear on.
	if _, ok := has(t, got, KindJobFailed, ""); !ok {
		t.Error("a failed global job wants a condition")
	}
}

// TestUncleanStopNeedsAnExplicitFalse asserts a missing clean flag is not read as unclean:
// most kinds have no such concept (12 §3.4).
func TestUncleanStopNeedsAnExplicitFalse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		clean *bool
		want  bool
	}{
		{"stopped without finishing the save", new(false), true},
		{"stopped cleanly", new(true), false},
		{"kind carries no clean flag", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.CleanSignals = []store.Job{{Kind: "stop", InstanceID: new("a"), Clean: tc.clean}}
			if _, ok := has(t, Evaluate(&s, nil), KindUncleanStop, "a"); ok != tc.want {
				t.Errorf("unclean stop = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestStaleBackupIsScheduleAware asserts the condition fires only for an instance with a
// ticking schedule, and only once the schedule has fired the tolerated number of times since
// the last backup, whatever its interval.
func TestStaleBackupIsScheduleAware(t *testing.T) {
	t.Parallel()
	hourly := func(lastRun *time.Time, missed int) BackupSchedule {
		return BackupSchedule{InstanceID: "a", Interval: time.Hour, LastRunAt: lastRun, Missed: missed}
	}
	ran := now.Add(-3 * time.Hour)
	backedUp := new(now.Add(-150 * time.Minute))

	for _, tc := range []struct {
		name       string
		schedules  []BackupSchedule
		lastBackup *time.Time
		want       bool
	}{
		{"no schedule at all", nil, new(now.Add(-72 * time.Hour)), false},
		{"schedule has never ticked", []BackupSchedule{hourly(nil, 0)}, nil, false},
		{"one run missed", []BackupSchedule{hourly(&ran, 1)}, backedUp, false},
		{"two runs missed", []BackupSchedule{hourly(&ran, 2)}, backedUp, true},
		{"a long gap with no run due", []BackupSchedule{hourly(&ran, 0)}, new(now.Add(-72 * time.Hour)), false},
		{"schedule ticking but no backup ever", []BackupSchedule{hourly(&ran, 0)}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.BackupSchedules = tc.schedules
			if tc.lastBackup != nil {
				s.LastBackups = map[string]time.Time{"a": *tc.lastBackup}
			}
			if _, ok := has(t, Evaluate(&s, nil), KindStaleBackup, "a"); ok != tc.want {
				t.Errorf("stale backup = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestCrashLoopCountsOnlyInsideTheWindow asserts old incidents age out of the count.
func TestCrashLoopCountsOnlyInsideTheWindow(t *testing.T) {
	t.Parallel()
	recent := []time.Time{now.Add(-5 * time.Minute), now.Add(-10 * time.Minute), now.Add(-15 * time.Minute)}

	for _, tc := range []struct {
		name      string
		incidents []time.Time
		want      bool
	}{
		{"three inside the window", recent, true},
		{"two inside the window", recent[:2], false},
		{"three but all older than the window", []time.Time{
			now.Add(-2 * time.Hour), now.Add(-3 * time.Hour), now.Add(-4 * time.Hour),
		}, false},
		{"never crashed", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.Instances = []store.Instance{{ID: "a"}}
			incidents := make([]store.Incident, 0, len(tc.incidents))
			for _, at := range tc.incidents {
				incidents = append(incidents, store.Incident{At: at})
			}
			s.Incidents = map[string][]store.Incident{"a": incidents}
			if _, ok := has(t, Evaluate(&s, nil), KindCrashLoop, "a"); ok != tc.want {
				t.Errorf("crash loop = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestJobStuckNeedsAStartTime asserts a job that has not started is never reported as
// overrunning.
func TestJobStuckNeedsAStartTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		started *time.Time
		want    bool
	}{
		{"running well past the threshold", new(now.Add(-3 * time.Hour)), true},
		{"running inside the threshold", new(now.Add(-10 * time.Minute)), false},
		{"not started yet", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.RunningJobs = []store.Job{{Kind: "backup", InstanceID: new("a"), StartedAt: tc.started}}
			if _, ok := has(t, Evaluate(&s, nil), KindJobStuck, "a"); ok != tc.want {
				t.Errorf("job stuck = %v, want %v", ok, tc.want)
			}
		})
	}
}

// TestResolverTunesOneInstanceWithoutTheOthers asserts a per-instance threshold applies to
// that instance alone.
func TestResolverTunesOneInstanceWithoutTheOthers(t *testing.T) {
	t.Parallel()
	s := base()
	s.RunningJobs = []store.Job{
		{Kind: "backup", InstanceID: new("noisy"), StartedAt: new(now.Add(-30 * time.Minute))},
		{Kind: "backup", InstanceID: new("quiet"), StartedAt: new(now.Add(-30 * time.Minute))},
	}
	got := Evaluate(&s, func(_ Kind, id string) Params {
		if id == "noisy" {
			return Params{StuckAfter: 10 * time.Minute}
		}
		return Params{}
	})

	if _, ok := has(t, got, KindJobStuck, "noisy"); !ok {
		t.Error("the tightened instance wants a stuck-job condition")
	}
	if _, ok := has(t, got, KindJobStuck, "quiet"); ok {
		t.Error("the default instance is inside the default threshold and wants none")
	}
}

// TestDefaultsAreAppliedToUnsetFieldsOnly asserts setting one threshold does not zero the rest.
func TestDefaultsAreAppliedToUnsetFieldsOnly(t *testing.T) {
	t.Parallel()
	p := Params{CrashCount: 9}.Defaults()
	if p.CrashCount != 9 {
		t.Errorf("CrashCount = %d, want the configured 9", p.CrashCount)
	}
	if p.StuckAfter != time.Hour || p.CrashWindow != 30*time.Minute || p.StaleFactor != 2 {
		t.Errorf("unset fields = %+v, want the documented defaults", p)
	}
}

// TestParseKindRejectsWhatNothingEvaluates guards the closed registry.
func TestParseKindRejectsWhatNothingEvaluates(t *testing.T) {
	t.Parallel()
	if _, ok := ParseKind("low_disk"); !ok {
		t.Error("low_disk is a real kind")
	}
	if _, ok := ParseKind("world_on_fire"); ok {
		t.Error("an unknown kind resolved")
	}
	if len(Kinds()) != len(all) {
		t.Error("Kinds() must report every registered kind")
	}
}

// TestAFailedDeliveryRaisesNoJobAlert asserts that a failed webhook delivery, a test send
// included, opens no job_failed condition.
func TestAFailedDeliveryRaisesNoJobAlert(t *testing.T) {
	t.Parallel()
	s := base()
	s.LatestTerminalJobs = []store.Job{{Kind: jobs.KindWebhookDeliver.String(), Status: jobs.StatusFailed}}
	if _, ok := has(t, Evaluate(&s, nil), KindJobFailed, ""); ok {
		t.Error("a failed webhook delivery opened job_failed")
	}
}

// TestBackupAttentionCarriesWhatWasFound asserts a flagged newest archive opens the condition
// with its findings, and that a server whose newest archive passed has none.
func TestBackupAttentionCarriesWhatWasFound(t *testing.T) {
	t.Parallel()
	s := base()
	s.FlaggedBackups = map[string]store.Backup{"i1": {
		ID: "b1", InstanceID: "i1", CreatedAt: now.Add(-time.Hour),
		WorldAttention: []backup.Attention{
			{Code: backup.AttentionWorldShrunk, Message: "the world shrank"},
			{Code: backup.AttentionChunkMissing, Message: "a chunk is missing"},
		},
	}}
	got := Evaluate(&s, nil)

	c, ok := has(t, got, KindBackupAttention, "i1")
	if !ok {
		t.Fatal("a flagged newest archive raised no condition")
	}
	if c.Detail[DetailReason] != "the world shrank; a chunk is missing" {
		t.Errorf("Reason = %q, want both findings", c.Detail[DetailReason])
	}
	if c.Detail[DetailBackup] != now.Add(-time.Hour).Format(time.RFC3339) {
		t.Errorf("Backup = %q, want the archive's time", c.Detail[DetailBackup])
	}
	if _, ok := has(t, got, KindBackupAttention, "i2"); ok {
		t.Error("a server with no flagged archive raised the condition")
	}
}

// TestSaveOverdueNamesTheLastSaveOrTheStart asserts a server whose saves are overdue opens the
// condition with its last save, and with only its start when it has made none.
func TestSaveOverdueNamesTheLastSaveOrTheStart(t *testing.T) {
	t.Parallel()
	started, saved := now.Add(-3*time.Hour), now.Add(-70*time.Minute)
	s := base()
	s.OverdueSaves = map[string]OverdueSaves{"saved": {Last: saved, Started: started}, "never": {Started: started}}
	got := Evaluate(&s, nil)

	for id, want := range map[string]map[string]string{
		"saved": {DetailLast: saved.Format(time.RFC3339), DetailStarted: started.Format(time.RFC3339)},
		"never": {DetailStarted: started.Format(time.RFC3339)},
	} {
		if c, ok := has(t, got, KindSaveOverdue, id); !ok || !maps.Equal(c.Detail, want) {
			t.Errorf("condition of %s = %+v, %v, want detail %v", id, c, ok, want)
		}
	}
}

// TestErrorCauseIsTheIncidentNoJobFinishedAfter asserts a parked server names the observer's
// reason only when no later job is the cause.
func TestErrorCauseIsTheIncidentNoJobFinishedAfter(t *testing.T) {
	t.Parallel()
	crashed := now.Add(-10 * time.Minute)
	id := "a"
	for _, tc := range []struct {
		name     string
		finished time.Time
		want     string
	}{
		{"no job since the incident", crashed.Add(-time.Minute), "oom"},
		{"a job failed after the incident", crashed.Add(time.Minute), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := base()
			s.Instances = []store.Instance{{ID: id, State: stateError, MemLimitMB: 4096}}
			s.Incidents = map[string][]store.Incident{id: {{At: crashed, Reason: "oom"}}}
			s.LatestTerminalJobs = []store.Job{{
				Kind: jobs.KindStart.String(), Status: jobs.StatusFailed, InstanceID: &id, FinishedAt: &tc.finished,
			}}
			c, ok := has(t, Evaluate(&s, nil), KindInstanceError, id)
			if !ok {
				t.Fatal("instance_error not raised")
			}
			if got := c.Detail[DetailReason]; got != tc.want {
				t.Errorf("cause = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestModConditionsNameTheMods asserts failed loads and pending updates open with the mods
// they concern, and only for servers that have any.
func TestModConditionsNameTheMods(t *testing.T) {
	t.Parallel()
	s := base()
	s.FailedMods = map[string]FailedMods{
		"a": {Names: []string{"Jotunn", "Epic Loot (skipped)"}, Reason: "Error loading [Jotunn]"},
		"b": {},
	}
	s.ModUpdates = map[string][]string{"a": {"Jotunn 2.1.0 → 2.2.0"}, "b": nil}
	got := Evaluate(&s, nil)

	failed, ok := has(t, got, KindModsFailed, "a")
	if !ok || failed.Detail[DetailMods] != "Jotunn, Epic Loot (skipped)" ||
		failed.Detail[DetailReason] != "Error loading [Jotunn]" {
		t.Errorf("mods_failed = %+v, %v", failed, ok)
	}
	updates, ok := has(t, got, KindModUpdates, "a")
	if !ok || updates.Detail[DetailCount] != "1" || updates.Detail[DetailMods] != "Jotunn 2.1.0 → 2.2.0" {
		t.Errorf("mod_updates = %+v, %v", updates, ok)
	}
	for _, k := range []Kind{KindModsFailed, KindModUpdates} {
		if _, ok := has(t, got, k, "b"); ok {
			t.Errorf("%s raised for a server with nothing to report", k)
		}
	}
}

// TestAWorldNotLoadedIsReportedInEveryState asserts the condition follows the record alone, running or not, and
// names when the new world was started. A copy made to test an update is thrown away, so its world is no loss.
func TestAWorldNotLoadedIsReportedInEveryState(t *testing.T) {
	t.Parallel()
	at, tested := now.Add(-time.Hour), "a"
	s := base()
	s.Instances = []store.Instance{
		{ID: "a", State: "running", WorldNotLoadedAt: &at},
		{ID: "b", State: "stopped", WorldNotLoadedAt: &at},
		{ID: "c", State: "running"},
		{ID: "copy", State: "running", WorldNotLoadedAt: &at, TestOf: &tested},
	}
	got := Evaluate(&s, nil)
	for _, id := range []string{"a", "b"} {
		c, ok := has(t, got, KindWorldNotLoaded, id)
		if !ok || c.Detail[DetailSince] != "2026-09-19T11:00:00Z" {
			t.Errorf("%s: %+v, %v, want it reported since 11:00", id, c, ok)
		}
	}
	for _, id := range []string{"c", "copy"} {
		if _, ok := has(t, got, KindWorldNotLoaded, id); ok {
			t.Errorf("reported for %s", id)
		}
	}
}
