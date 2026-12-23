package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// failedStart makes inst-a a server whose container exited before it was ready, after a mod
// update by ada, a game update and a config save, and returns when that start began.
func failedStart(t *testing.T, rt *Server, db *store.DB) time.Time {
	t.Helper()
	fake := rt.instances.Runtime.(*runtime.Fake)
	containerID, err := fake.Create(t.Context(), &runtime.ContainerSpec{Name: "a", Image: "test", User: "10000:10000"})
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), containerID); err != nil {
		t.Fatal(err)
	}
	fake.Get(containerID).Stdout("Loading world\n")
	fake.Get(containerID).Exit(1)
	c, err := fake.Inspect(t.Context(), containerID)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET state = 'error', container_id = ?, data_dir = ? WHERE id = 'inst-a'`,
		containerID, t.TempDir())
	boot := c.StartedAt
	seedRun(t, db, "s1", jobs.KindStart, jobs.StatusSucceeded, "{}", boot.Add(-4*time.Hour))
	seedRun(t, db, "mods", jobs.KindModInstall, jobs.StatusSucceeded,
		`{"updates":[{"full_name":"Some-Mod","from_version":"1.0.0","version":"1.1.0"}]}`, boot.Add(-3*time.Hour))
	seedRun(t, db, "game", jobs.KindGameUpdate, jobs.StatusSucceeded, "{}", boot.Add(-2*time.Hour))
	seedRun(t, db, "s2", jobs.KindStart, jobs.StatusFailed, "{}", boot.Add(time.Minute))
	if err := db.RecordConfigRevisions(t.Context(), []store.ConfigRevision{{
		InstanceID: "inst-a", File: "mod.cfg", Source: store.ConfigEdit, UserID: "u-admin",
		Content: []byte("x"), CreatedAt: boot.Add(-time.Hour),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "before-mods", InstanceID: "inst-a", Name: "Before updating Some-Mod", SnapshotJSON: "{}",
		Automatic: true, CreatedAt: boot.Add(-3*time.Hour + time.Millisecond),
	}, nil); err != nil {
		t.Fatal(err)
	}
	return boot
}

// seedRun inserts a job ada ran on inst-a in the minute before it finished.
func seedRun(t *testing.T, db *store.DB, id string, kind jobs.Kind, status, payload string, finished time.Time) {
	t.Helper()
	began := store.FormatTime(finished.Add(-time.Minute))
	seed(t, db, `INSERT INTO job_runs (id, kind, status, lock_key, instance_id, instance_name, payload,
		requested_by, checkpoint, created_at, started_at, finished_at)
		VALUES (?, ?, ?, ?, 'inst-a', 'inst-a', ?, 'u-admin', 'applied', ?, ?, ?)`,
		id, kind.String(), status, "instance:"+id, payload, began, began, store.FormatTime(finished))
}

// readDiagnosis reads inst-a's diagnosis as u, with its finding codes.
func readDiagnosis(t *testing.T, rt *Server, u *store.User) (view diagnosisView, codes []string) {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/diagnosis", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnosis = %d %s, want 200", rec.Code, rec.Body)
	}
	decodeInto(t, rec, &view)
	for i := range view.Findings {
		codes = append(codes, view.Findings[i].Code)
	}
	return view, codes
}

// TestDiagnosisSaysWhatChangedBeforeAFailedStart asserts the diagnosis lists the mod update, the
// game update and the config save before the start with who made them, and the version to go back to.
func TestDiagnosisSaysWhatChangedBeforeAFailedStart(t *testing.T) {
	t.Parallel()
	rt, db, admin, member := world(t)
	failedStart(t, rt, db)

	view, codes := readDiagnosis(t, rt, admin)
	if !slices.Equal(codes, []string{"exited_early"}) || view.Changes == nil {
		t.Fatalf("findings = %q, changes = %+v; want an early exit with its changes", codes, view.Changes)
	}
	c := view.Changes
	if len(c.Jobs) != 2 || c.Jobs[0].JobID != "game" || c.Jobs[1].JobID != "mods" ||
		len(c.Jobs[1].Changes) != 1 || c.Jobs[1].Changes[0].ToVersion != "1.1.0" ||
		c.Jobs[1].RequestedByName == nil || *c.Jobs[1].RequestedByName != "ada" {
		t.Errorf("jobs = %+v, want the game update, then ada's update of Some-Mod to 1.1.0", c.Jobs)
	}
	if len(c.Configs) != 1 || c.Configs[0].File != "mod.cfg" || c.Configs[0].SavedBy != "ada" {
		t.Errorf("configs = %+v, want ada's save of mod.cfg", c.Configs)
	}
	if c.Undo == nil || c.Undo.SetupID != "before-mods" || c.Undo.Partial || c.StartedSince || c.ChangedAfter ||
		c.More != 0 {
		t.Errorf("changes = %+v, want the version before the update and no other flag", c)
	}

	view, _ = readDiagnosis(t, rt, member)
	if view.Changes == nil || len(view.Changes.Jobs) != 2 || view.Changes.Undo != nil {
		t.Errorf("a viewer's changes = %+v, want the list without a version to roll back to", view.Changes)
	}
}

// TestDiagnosisOutlivesTheCheck asserts a failed start stays explained once the server has been
// checked and is stopped, says when something changed after it, and is gone once a start works.
func TestDiagnosisOutlivesTheCheck(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	boot := failedStart(t, rt, db)
	rec := as(rt, admin, httptest.NewRequest(http.MethodPost, "/api/v1/instances/inst-a/acknowledge", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("acknowledge = %d %s, want 200", rec.Code, rec.Body)
	}

	view, codes := readDiagnosis(t, rt, admin)
	if !slices.Equal(codes, []string{"exited_early"}) || view.Changes == nil || view.Changes.Undo == nil {
		t.Fatalf("after the check: findings = %q, changes = %+v; want them kept", codes, view.Changes)
	}

	seedRun(t, db, "undo", jobs.KindSetupRestore, jobs.StatusSucceeded, "{}", boot.Add(2*time.Minute))
	if view, codes = readDiagnosis(t, rt, admin); len(codes) != 1 || !view.Changes.ChangedAfter {
		t.Errorf("after a rollback: findings = %q, changes = %+v; want changed_after", codes, view.Changes)
	}

	seedRun(t, db, "s3", jobs.KindStart, jobs.StatusSucceeded, "{}", boot.Add(4*time.Minute))
	if view, codes = readDiagnosis(t, rt, admin); len(codes) != 0 || view.Changes != nil {
		t.Errorf("after a start that worked: findings = %q, changes = %+v; want none", codes, view.Changes)
	}
}

// TestStartChangesAreBounded asserts a long list is cut to its newest entries and says how many
// are left out.
func TestStartChangesAreBounded(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	boot := failedStart(t, rt, db)
	for i := range maxStartChanges {
		seedRun(t, db, "toggle-"+string(rune('a'+i)), jobs.KindModToggle, jobs.StatusSucceeded, "{}",
			boot.Add(-time.Duration(i+1)*time.Minute))
	}

	view, _ := readDiagnosis(t, rt, admin)
	if len(view.Changes.Jobs) != maxStartChanges || view.Changes.More != 2 || view.Changes.Jobs[0].JobID != "toggle-a" {
		t.Errorf("jobs = %d, first %q, more = %d; want %d, toggle-a and 2",
			len(view.Changes.Jobs), view.Changes.Jobs[0].JobID, view.Changes.More, maxStartChanges)
	}
	if view.Changes.Undo == nil {
		t.Error("the version before a change left out of the list was lost")
	}
}

// TestARealInstallIsUndoneInFull asserts the version an install job saves counts as the state before
// that install, though the panel stamps it once the job has finished.
func TestARealInstallIsUndoneInFull(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	changes, err := rt.instances.startChanges(t.Context(), admin, "inst-a", instanceHistory(t, db), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if changes == nil || len(changes.Jobs) != 1 || changes.Undo == nil || changes.Undo.Partial {
		t.Errorf("changes = %+v, want the install with a version that undoes all of it", changes)
	}
}

// TestAnInstallWithNothingToDoIsNoChange asserts asking again for an installed version adds nothing
// to what changed.
func TestAnInstallWithNothingToDoIsNoChange(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, _ := installWorld(t, threeDeep()...)
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")
	installed := time.Now()
	installClosure(t, rt, admin, "OdinPlus-OdinArchitect", "1.7.0")

	history := instanceHistory(t, db)
	changes, err := rt.instances.startChanges(t.Context(), admin, "inst-a", history, installed)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || changes == nil || len(changes.Jobs) != 1 || changes.ChangedAfter {
		t.Errorf("after %d installs, changes = %+v; want the first alone", len(history), changes)
	}
}

// TestAStartDockerRefusedKeepsItsChanges asserts the changes before a start whose container never
// ran are listed as made before it, with the way back.
func TestAStartDockerRefusedKeepsItsChanges(t *testing.T) {
	t.Parallel()
	rt, db, admin, _ := world(t)
	boot := failedStart(t, rt, db)
	history := instanceHistory(t, db)

	changes, err := rt.instances.startChanges(
		t.Context(),
		admin,
		"inst-a",
		history,
		instance.BootTime(history, time.Time{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if changes == nil || len(changes.Jobs) != 2 || changes.ChangedAfter || changes.Undo == nil {
		t.Errorf("changes before the start at %v = %+v, want both jobs and the version", boot, changes)
	}
	if none, err := rt.instances.startChanges(
		t.Context(),
		admin,
		"inst-a",
		nil,
		time.Time{},
	); none != nil ||
		err != nil {
		t.Errorf("changes without a known start = %+v, %v; want none", none, err)
	}
}

// instanceHistory is inst-a's jobs as the diagnosis reads them.
func instanceHistory(t *testing.T, db *store.DB) []store.Job {
	t.Helper()
	history, err := db.ListJobsForInstance(t.Context(), "inst-a", "", "", startHistoryRows,
		&store.JobFilter{Kinds: instance.StartHistoryKinds()})
	if err != nil {
		t.Fatal(err)
	}
	return history
}
