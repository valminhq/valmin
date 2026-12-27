package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/mods/thunderstore"
	"github.com/valminhq/valmin/internal/store"
)

// testScheduleID is the schedule submitScheduledChain runs its chains under.
const testScheduleID = "sched-1"

// writeDoorstop installs the mod framework's loader under dataDir, which makes the server modded.
func writeDoorstop(t *testing.T, dataDir string) {
	t.Helper()
	doorstop := filepath.Join(dataDir, "server", "doorstop_libs", "libdoorstop_x64.so")
	if err := os.MkdirAll(filepath.Dir(doorstop), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doorstop, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// observeBuild records an update check that saw buildID on the public branch, gone live at live.
func observeBuild(t *testing.T, w *world, buildID string, live time.Time) {
	t.Helper()
	if err := w.db.KVSet(t.Context(), instance.PublicBuildKey, instance.PublicBuild{
		BuildID: buildID, ObservedAt: time.Now().UTC(),
		Branches: []instance.SteamBranch{{Name: instance.PublicBranch, BuildID: buildID, BuildUpdatedAt: live}},
	}); err != nil {
		t.Fatal(err)
	}
}

// installDatedMod installs A-Mod 1.0.0 on the seeded instance and catalogues 2.0.0 as its latest
// version, published at published.
func installDatedMod(t *testing.T, w *world, published time.Time) {
	t.Helper()
	const name = "A-Mod"
	seed(t, w.db, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, file_manifest, installed_at
	) VALUES (?, ?, 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, seededInstanceID, name, store.Now())
	if err := w.db.UpsertModPackages(t.Context(),
		[]store.ModPackage{{
			FullName: name, Source: source.Thunderstore, Namespace: "N", Name: name,
			LatestVersion: "2.0.0", CategoriesJSON: "[]",
		}},
		[]store.ModVersion{{
			FullName: name, Source: source.Thunderstore, Version: "2.0.0", DependenciesJSON: "[]",
			PublishedAt: published,
		}}); err != nil {
		t.Fatal(err)
	}
}

// seedTestCopy inserts an update-test copy of the seeded instance made at createdAt, by a
// schedule when scheduled, and returns its id.
func seedTestCopy(t *testing.T, w *world, scheduled bool, createdAt time.Time) string {
	t.Helper()
	const id = "copy-a"
	seed(t, w.db, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, test_of, test_scheduled, created_at, updated_at
	) VALUES (?, 'inst-a update test', 'stopped', ?, 2466, 'Server', 'World', 'x', 'cp-copy-a',
		?, ?, ?, ?)`,
		id, instance.DataDir(w.cfg.Data.HostRoot, id), seededInstanceID, scheduled,
		store.FormatTime(createdAt), store.FormatTime(createdAt))
	return id
}

// submitScheduledChain submits steps on the seeded instance as a run of schedule testScheduleID.
func submitScheduledChain(t *testing.T, w *world, steps ...ChainStep) (*store.Job, error) {
	t.Helper()
	seed(t, w.db, `INSERT OR IGNORE INTO scheduled_jobs (id, instance_id, kind, cron, payload, enabled)
		VALUES (?, ?, 'chain', '0 4 * * *', '{}', TRUE)`, testScheduleID, seededInstanceID)
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return w.c.Chainer.Submit(t.Context(), &ChainSubmission{
		Instance: inst, Steps: steps, ScheduleID: testScheduleID, Kind: jobs.KindChain,
		Payload: ChainPayload{Steps: steps},
	})
}

// runScheduledChain submits steps as a schedule's run, waits for it and requires it succeeded.
func runScheduledChain(t *testing.T, w *world, steps ...ChainStep) *store.Job {
	t.Helper()
	job, err := submitScheduledChain(t, w, steps...)
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
	}
	return got
}

// jobKinds lists the kind of every job in the database.
func jobKinds(t *testing.T, w *world) []string {
	t.Helper()
	rows, err := w.db.Reader.QueryContext(t.Context(), `SELECT kind FROM job_runs ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var kinds []string
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, kind)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return kinds
}

// TestScheduledTestedUpdateWithAnUnknownBuildSkipsEverything asserts a run that cannot learn the
// newest build tests nothing, and every step that requires a passed test is skipped without
// touching the server.
func TestScheduledTestedUpdateWithAnUnknownBuildSkipsEverything(t *testing.T) {
	w, sender := chainWorld(t, instance.StateRunning)
	runs := w.fake.Runs()

	got := runScheduledChain(t, w,
		ChainStep{Type: StepTestUpdate},
		ChainStep{Type: StepCommand, Command: "say x", OnlyIf: []string{ConditionUpdateTestPassed}},
		ChainStep{Type: StepGameUpdate, OnlyIf: []string{ConditionUpdateTestPassed}},
	)

	if msg := deref(got.Message); msg != "Done, 3 of 3 steps skipped" {
		t.Errorf("message = %q, want every step skipped", msg)
	}
	if !strings.Contains(deref(got.Log), "is not known yet") {
		t.Errorf("log %q does not say the newest build is unknown", deref(got.Log))
	}
	if len(sender.sent) != 0 {
		t.Errorf("sent %q though the test did not pass", sender.sent)
	}
	if state := instanceState(t, w); state != instance.StateRunning || w.fake.Runs() != runs {
		t.Errorf("instance state = %s, runs %d -> %d; want it left running", state, runs, w.fake.Runs())
	}
	if kinds := jobKinds(t, w); len(kinds) != 1 || kinds[0] != jobs.KindChain.String() {
		t.Errorf("jobs = %v, want only the chain", kinds)
	}
}

// TestScheduledUpdateTestFindsNothingToTry asserts the test step is skipped, with its reason,
// when the game is current or a leftover copy is in the way.
func TestScheduledUpdateTestFindsNothingToTry(t *testing.T) {
	now := time.Now().UTC()
	tests := []struct {
		name  string
		head  string
		setup func(t *testing.T, w *world)
		want  string
	}{
		{"game current", "100", nil, "the game is current"},
		{"game skipped", "200", nil, "game build 200 is skipped for this server"},
		{
			"a person's copy", "200",
			func(t *testing.T, w *world) { seedTestCopy(t, w, false, now) },
			"a person's update test copy exists",
		},
		{
			"a failed scheduled copy and nothing newer", "200",
			func(t *testing.T, w *world) {
				id := seedTestCopy(t, w, true, now)
				seed(t, w.db, `UPDATE instances SET test_failed = TRUE WHERE id = ?`, id)
			},
			"waiting for a newer game build or mod release",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			seed(t, w.db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
			observeBuild(t, w, tt.head, now.Add(-24*time.Hour))
			if tt.name == "game skipped" {
				skipBuild(t, w, tt.head)
			}
			if tt.setup != nil {
				tt.setup(t, w)
			}

			got := runScheduledChain(t, w, ChainStep{Type: StepTestUpdate})

			if msg := deref(got.Message); msg != "Done, 1 of 1 steps skipped" {
				t.Errorf("message = %q, want the test skipped", msg)
			}
			if !strings.Contains(deref(got.Log), "step 1 skipped: "+tt.want) {
				t.Errorf("log %q does not say %q", deref(got.Log), tt.want)
			}
			if copyRow, err := w.db.InstanceTestCopy(t.Context(), seededInstanceID); err != nil ||
				(tt.setup != nil) != (copyRow != nil) {
				t.Errorf("test copy = %+v, %v; want the leftover copy kept and no new one", copyRow, err)
			}
		})
	}
}

// TestASkipAfterAFailedTestLetsTheNextRunTryAgain asserts skipping an update made after a scheduled copy failed
// is something new to test, and one made before it is not.
func TestASkipAfterAFailedTestLetsTheNextRunTryAgain(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	installDatedMod(t, w, time.Now().Add(-48*time.Hour))
	skipMod(t, w, "A-Mod")
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		copied time.Time
		want   bool
	}{
		"skipped since":  {time.Now().Add(-time.Hour), true},
		"skipped before": {time.Now().Add(time.Hour), false},
	} {
		if got, err := w.c.Chainer.Tester.changedSince(t.Context(), inst, tt.copied); err != nil || got != tt.want {
			t.Errorf("%s: changed = %v, %v; want %v", name, got, err, tt.want)
		}
	}
}

// TestAHeldBackUpdateIsNoModRelease asserts the release of a mod whose update needs a skipped version is not one
// to wait for or to test again.
func TestAHeldBackUpdateIsNoModRelease(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	w.c.UpdateTester.Installer = &manager.Installer{
		DB: w.db, Clients: map[source.Source]*thunderstore.Client{source.Thunderstore: nil},
	}
	released := time.Now().UTC().Truncate(time.Second)
	installDatedMod(t, w, released)
	seed(t, w.db, `UPDATE mod_versions SET dependencies = '["B-Lib-2.0.0"]' WHERE full_name = 'A-Mod'`)
	seed(t, w.db, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, file_manifest, installed_at
	) VALUES (?, 'B-Lib', 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, seededInstanceID, store.Now())
	if err := w.db.UpsertModPackages(t.Context(), []store.ModPackage{{
		FullName: "B-Lib", Source: source.Thunderstore, Namespace: "B", Name: "Lib",
		LatestVersion: "2.0.0", CategoriesJSON: "[]",
	}}, []store.ModVersion{{
		FullName: "B-Lib", Source: source.Thunderstore, Version: "2.0.0", DependenciesJSON: "[]",
	}}); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := w.c.UpdateTester.latestModRelease(t.Context(), seededInstanceID); err != nil || !ok ||
		!at.Equal(released) {
		t.Fatalf("newest release = %v, %v, %v; want %v", at, ok, err, released)
	}
	skipMod(t, w, "B-Lib")
	if at, ok, err := w.c.UpdateTester.latestModRelease(t.Context(), seededInstanceID); err != nil || ok {
		t.Errorf("newest release with its need skipped = %v, %v, %v; want none", at, ok, err)
	}
}

// TestScheduledStartLeavesAStoppedServerStopped asserts a schedule's start after its own stop
// does not wake a server that was stopped before the run, while a person's chain, a running
// server and a start alone still start it.
func TestScheduledStartLeavesAStoppedServerStopped(t *testing.T) {
	stopStart := []ChainStep{{Type: StepStop}, {Type: StepStart}}
	// A modded server whose game build's release time is unknown fails this condition.
	gatedStop := []ChainStep{{Type: StepStop, OnlyIf: []string{ConditionModReleased}}, {Type: StepStart}}
	tests := []struct {
		name      string
		from      instance.State
		scheduled bool
		steps     []ChainStep
		want      instance.State
	}{
		{"scheduled, stopped before", instance.StateStopped, true, stopStart, instance.StateStopped},
		{"scheduled, stop skipped", instance.StateStopped, true, gatedStop, instance.StateStopped},
		{"scheduled, running before", instance.StateRunning, true, stopStart, instance.StateRunning},
		{"by a person, stopped before", instance.StateStopped, false, stopStart, instance.StateRunning},
		{"scheduled start alone", instance.StateStopped, true, []ChainStep{{Type: StepStart}}, instance.StateRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, tt.from)
			writeDoorstop(t, instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
			submit := submitChain
			if tt.scheduled {
				submit = submitScheduledChain
			}
			job, err := submit(t, w, tt.steps...)
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)

			if got.Status != jobs.StatusSucceeded {
				t.Fatalf("chain status = %s (%v), want succeeded", got.Status, deref(got.Error))
			}
			if state := instanceState(t, w); state != tt.want {
				t.Errorf("instance state = %s, want %s (log %q)", state, tt.want, deref(got.Log))
			}
			skipped := strings.Contains(deref(got.Log), "stays stopped")
			if skipped != (tt.want == instance.StateStopped) {
				t.Errorf("log %q: start skipped = %v, want %v", deref(got.Log), skipped, !skipped)
			}
		})
	}
}

// TestScheduledUpdateOfAModdedServerIsTestedInstead asserts a schedule's game update of a modded
// server needs no confirmation, and is skipped when there is nothing it could test.
func TestScheduledUpdateOfAModdedServerIsTestedInstead(t *testing.T) {
	w, _ := chainWorld(t, instance.StateStopped)
	writeDoorstop(t, instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))

	got := runScheduledChain(t, w, ChainStep{Type: StepGameUpdate})

	if !strings.Contains(deref(got.Log), "step 1 skipped: the update was not applied") {
		t.Errorf("log %q does not say the update was not applied", deref(got.Log))
	}
	if kinds := jobKinds(t, w); len(kinds) != 1 || kinds[0] != jobs.KindChain.String() {
		t.Errorf("jobs = %v, want only the chain", kinds)
	}
}

// TestApplyTestedSkipsWhenItMayNot asserts the apply of a passed test is skipped, with the reason
// kept for the announcement, when the copy is gone, the server's mods changed or are queued, or a
// power cut is near.
func TestApplyTestedSkipsWhenItMayNot(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, w *world, test *runTest)
		want  string
	}{
		{"copy gone", func(t *testing.T, w *world, test *runTest) { test.copyID = "missing" }, "copy is gone"},
		{
			"mods changed",
			func(t *testing.T, w *world, test *runTest) { test.modsAtClone["A-Mod"] = "0.9.0@thunderstore" },
			"mods changed",
		},
		{
			"mods queued",
			func(t *testing.T, w *world, test *runTest) {
				if err := w.db.QueueModInstall(t.Context(), &store.QueuedModInstall{
					InstanceID: seededInstanceID, FullName: "B-Mod", Version: "1.0.0",
				}); err != nil {
					t.Fatal(err)
				}
			},
			"queued",
		},
		{
			"power cut near",
			func(t *testing.T, w *world, test *runTest) {
				if err := w.db.CreatePlannedShutdown(t.Context(), &store.PlannedShutdown{
					ID: store.NewID(), PowerOffAt: time.Now().UTC().Add(10 * time.Minute),
				}, nil); err != nil {
					t.Fatal(err)
				}
			},
			"power cut",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			installDatedMod(t, w, time.Now().UTC())
			test := &runTest{passed: true, copyID: seedTestCopy(t, w, true, time.Now().UTC())}
			atClone, err := enabledMods(t.Context(), w.db, seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			test.modsAtClone = atClone
			tt.setup(t, w, test)
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}

			err = inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				return w.c.Chainer.applyTested(
					ctx,
					jh,
					&ChainSubmission{Instance: inst, ScheduleID: "x"},
					&chainRun{test: test},
				)
			})

			if !errors.Is(err, errStepSkipped) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("applyTested = %v, want skipped: %s", err, tt.want)
			}
			if !strings.Contains(test.notApplied, tt.want) || test.applied {
				t.Errorf("notApplied = %q, applied = %v; want the reason kept and nothing applied",
					test.notApplied, test.applied)
			}
		})
	}
}

// TestAnnounceTest asserts a run announces its test once, only when a trial ran, saying whether
// the update is being applied and why not.
func TestAnnounceTest(t *testing.T) {
	t.Parallel()
	result := func() *UpdateTestResult { return &UpdateTestResult{} }
	tests := []struct {
		name           string
		test           *runTest
		wantCalls      int
		wantApplying   bool
		wantNotApplied string
	}{
		{"no test", nil, 0, false, ""},
		{"no trial", &runTest{reason: "the game is current"}, 0, false, ""},
		{"passed, not applied", &runTest{passed: true, result: result(), notApplied: "x"}, 1, false, "x"},
		{"passed, no update step", &runTest{passed: true, result: result()}, 1, false, "no update step applied it"},
		{"passed, applied", &runTest{passed: true, result: result(), applied: true}, 1, true, ""},
		{"not passed", &runTest{reason: "a mod failed", result: result()}, 1, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []*UpdateTestResult
			c := &Chainer{Tester: &UpdateTester{
				Notify: func(_ context.Context, res *UpdateTestResult) { got = append(got, res) },
			}}
			c.announceTest(t.Context(), &chainRun{test: tt.test})
			if len(got) != tt.wantCalls {
				t.Fatalf("announceTest(%s) notified %d times, want %d", tt.name, len(got), tt.wantCalls)
			}
			if tt.wantCalls == 0 {
				return
			}
			if got[0].Applying != tt.wantApplying || got[0].NotApplied != tt.wantNotApplied {
				t.Errorf("announceTest(%s) = Applying %v, NotApplied %q; want %v, %q",
					tt.name, got[0].Applying, got[0].NotApplied, tt.wantApplying, tt.wantNotApplied)
			}
		})
	}
}

// TestSkippedUpdateKeepsItsReason asserts an update step whose condition does not hold is skipped
// and leaves the reason for the run's announcement.
func TestSkippedUpdateKeepsItsReason(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	run := &chainRun{test: &runTest{passed: true, result: &UpdateTestResult{}}}

	err = inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		return w.c.Chainer.runChainStep(ctx, jh, &ChainSubmission{Instance: inst, ScheduleID: "x"}, run,
			&ChainStep{Type: StepGameUpdate, OnlyIf: []string{ConditionUpdateTestPassed, ConditionEmpty}})
	})

	const want = "the server's player count is not known yet"
	if !errors.Is(err, errStepSkipped) || !strings.Contains(err.Error(), want) {
		t.Errorf("runChainStep = %v, want skipped: %s", err, want)
	}
	if run.test.notApplied != want {
		t.Errorf("notApplied = %q, want %q", run.test.notApplied, want)
	}
}

// TestChainCannotBeCancelledWhileApplying asserts a chain refuses cancellation only while it
// applies a tested update.
func TestChainCannotBeCancelledWhileApplying(t *testing.T) {
	for checkpoint, want := range map[string]bool{"": true, applyStarted: false} {
		if got, _ := ChainCancelPolicy(checkpoint); got != want {
			t.Errorf("ChainCancelPolicy(%q) cancellable = %v, want %v", checkpoint, got, want)
		}
	}
}

// TestScheduledRunReplacesACopyWhoseTestDidNotFail asserts a copy an earlier scheduled run left
// without a verdict, as a cancelled or interrupted test does, is deleted and the update tested
// again rather than waited on, and that a trial which then fails is announced.
func TestScheduledRunReplacesACopyWhoseTestDidNotFail(t *testing.T) {
	if os.Geteuid() == instance.WantCloneUID {
		t.Skip("the test needs the clone to fail, and it succeeds as the panel's user")
	}
	now := time.Now().UTC()
	w, _ := chainWorld(t, instance.StateStopped)
	seed(t, w.db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
	observeBuild(t, w, "200", now.Add(-24*time.Hour))
	old := seedTestCopy(t, w, true, now)
	announced := make(chan *UpdateTestResult, 2)
	w.c.UpdateTester.Notify = func(_ context.Context, res *UpdateTestResult) { announced <- res }

	job, err := submitScheduledChain(t, w, ChainStep{Type: StepTestUpdate})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)

	if !strings.Contains(deref(got.Log), "replacing the update test copy") {
		t.Errorf("log %q does not say the copy was replaced", deref(got.Log))
	}
	if row, err := w.db.InstanceByID(t.Context(), old); err != nil || row != nil {
		t.Errorf("old copy = %+v, %v; want it deleted", row, err)
	}
	// Not running as the panel's user, the clone fails.
	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("chain status = %s (%v), want succeeded with the failed test logged", got.Status, deref(got.Error))
	}
	select {
	case res := <-announced:
		if !strings.Contains(res.Error, "copy the server") {
			t.Errorf("announced error = %q, want the failed clone", res.Error)
		}
	default:
		t.Error("the failed trial was not announced")
	}
	if len(announced) != 0 {
		t.Error("the failed trial was announced more than once")
	}
	if row, err := w.db.InstanceTestCopy(t.Context(), seededInstanceID); err != nil || row != nil {
		t.Errorf("test copy = %+v, %v; want the failed trial's copy deleted", row, err)
	}
}
