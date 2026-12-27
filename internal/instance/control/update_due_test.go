package control

import (
	"context"
	"database/sql"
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
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// skipBuild makes the seeded server skip a game build.
func skipBuild(t *testing.T, w *world, build string) {
	t.Helper()
	if err := w.db.SkipGameBuild(t.Context(), seededInstanceID, build, &store.AuditEntry{
		InstanceID: seededInstanceID, Action: store.AuditInstancesGameSkip,
	}); err != nil {
		t.Fatal(err)
	}
}

// skipMod makes the seeded server skip version 2.0.0 of a mod.
func skipMod(t *testing.T, w *world, name string) {
	t.Helper()
	if err := w.db.SkipModVersion(t.Context(), seededInstanceID, name, "2.0.0", &store.AuditEntry{
		InstanceID: seededInstanceID, Action: store.AuditInstancesModsSkip,
	}); err != nil {
		t.Fatal(err)
	}
}

// fresh reads the seeded server.
func fresh(t *testing.T, w *world) *store.Instance {
	t.Helper()
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

// TestASkippedBuildIsNotDue asserts which skip keeps a game update from running unattended: one of the exact
// build the branch has now, or of any newer build on a branch whose newest build is not known.
func TestASkippedBuildIsNotDue(t *testing.T) {
	t.Parallel()
	const password = "public-test"
	for name, tt := range map[string]struct {
		branch, installed, head, skip string
		// reason is what NoGameUpdate says, "" for an update that is due.
		reason  string
		skipped bool
		// tested is whether an update test still tries the game.
		tested bool
	}{
		"nothing skipped":           {"public", "100", "200", "", "", false, true},
		"the head":                  {"public", "100", "200", "200", "game build 200 is skipped", true, false},
		"a build before the head":   {"public", "100", "200", "150", "", false, true},
		"a build of another branch": {"public", "100", "200", "300", "", false, true},
		"the head, already run":     {"public", "200", "200", "200", "the game is current", false, false},
		"an older head after a change of branch": {
			"public", "300", "200", "200", "game build 200 is skipped", true, false,
		},
		"no check yet": {"public", "100", "", "", "not known yet", false, true},
		"a password branch, nothing skipped": {
			password, "100", "200", "", "not known yet", false, true,
		},
		"a password branch, a newer skipped": {
			password, "100", "200", "150", "skips a game build", true, false,
		},
		"a password branch, moved past the skip": {
			password, "160", "200", "150", "not known yet", false, true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateStopped))
			seed(t, w.db, `UPDATE instances SET game_build_id = ?, game_branch = ? WHERE id = ?`,
				tt.installed, tt.branch, seededInstanceID)
			if tt.head != "" {
				observeBuild(t, w, tt.head, time.Now().UTC())
			}
			if tt.skip != "" {
				skipBuild(t, w, tt.skip)
			}
			inst := fresh(t, w)

			status, err := ObserveGame(t.Context(), w.db, inst)
			if err != nil {
				t.Fatal(err)
			}
			reason := NoGameUpdate(&status)
			if (reason == "") != (tt.reason == "") || !strings.Contains(reason, tt.reason) {
				t.Errorf("NoGameUpdate = %q, want %q", reason, tt.reason)
			}
			if status.Skipped != tt.skipped {
				t.Errorf("Skipped = %v, want %v", status.Skipped, tt.skipped)
			}

			sub := &UpdateTestSubmission{Instance: inst, Game: true, Mods: true}
			err = w.c.UpdateTester.Narrow(t.Context(), sub)
			var nothing *NothingToTestError
			if tt.tested && (err != nil || !sub.Game || sub.Mods) {
				t.Errorf("Narrow = %v, game %v, mods %v; want the game alone", err, sub.Game, sub.Mods)
			}
			if !tt.tested && !errors.As(err, &nothing) {
				t.Errorf("Narrow = %v, want a NothingToTestError", err)
			}
			if tt.skipped && nothing != nil && (!strings.Contains(nothing.Reason, tt.reason) ||
				!strings.Contains(nothing.Reason, "no mod updates are pending")) {
				t.Errorf("nothing to test because %q, want the skip and the mods named", nothing.Reason)
			}
		})
	}
}

// TestAnUpdateTestTriesOnlyWhatIsPending asserts a test of the game and the mods leaves the skipped game out
// and still tries the mods.
func TestAnUpdateTestTriesOnlyWhatIsPending(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = '100' WHERE id = ?`, seededInstanceID)
	observeBuild(t, w, "200", time.Now().UTC())
	skipBuild(t, w, "200")
	installDatedMod(t, w, time.Now().UTC())
	w.c.UpdateTester.Installer = &manager.Installer{
		DB: w.db, Clients: map[source.Source]*thunderstore.Client{source.Thunderstore: nil},
	}
	w.c.UpdateTester.AvailableMemoryMB = func() (int, error) { return 1 << 20, nil }

	sub := &UpdateTestSubmission{Instance: fresh(t, w), Game: true, Mods: true}
	job, err := w.c.UpdateTester.Submit(t.Context(), sub)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(job.Payload, `"game":false,"mods":true`) || sub.Game || !sub.Mods {
		t.Errorf("payload %s, submission game %v, mods %v; want the mods alone", job.Payload, sub.Game, sub.Mods)
	}

	skipMod(t, w, "A-Mod")
	var nothing *NothingToTestError
	if err := w.c.UpdateTester.Narrow(t.Context(), &UpdateTestSubmission{
		Instance: fresh(t, w), Game: true, Mods: true,
	}); !errors.As(err, &nothing) {
		t.Errorf("Narrow with the game and the mod skipped = %v, want a NothingToTestError", err)
	}
}

// TestAGameUpdateLeavesASkippedBuildAlone asserts an update that finds a skipped build once it is downloaded
// changes nothing and leaves the server stopped, and that a person's update and a rebuild install it.
func TestAGameUpdateLeavesASkippedBuildAlone(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ allowed, rebuild, refused bool }{
		"nobody allowed it": {refused: true},
		"a person's update": {allowed: true},
		"a rebuild":         {rebuild: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateStopped))
			w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
			dataDir := instance.DataDir(w.cfg.Data.Root, seededInstanceID)
			putBuild(t, instance.ServerDir(dataDir), oldBuild)
			putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
			if tt.rebuild {
				if err := instance.MarkRestorePending(dataDir); err != nil {
					t.Fatal(err)
				}
			}
			skipBuild(t, w, newBuild)

			job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
				Instance: fresh(t, w), Confirmed: true, BuildID: newBuild, AllowSkipped: tt.allowed,
			})
			if err != nil {
				t.Fatal(err)
			}
			final := awaitJob(t, w, job.ID)
			if !tt.refused {
				// Placing the build may fail outside the panel's own uid; what counts is that it was tried.
				failure := deref(final.Error)
				if failure != "" && !strings.Contains(failure, "verify the staged clone") {
					t.Errorf("update = %s %q, want the build placed", final.Status, failure)
				}
				return
			}
			if final.Status != jobs.StatusFailed || deref(final.ErrorCode) != "invalid_state" ||
				deref(final.Error) != "game build "+newBuild+" is skipped for this server" {
				t.Errorf("update = %s %q %q, want it refused for the skip",
					final.Status, deref(final.ErrorCode), deref(final.Error))
			}
			if got := instanceState(t, w); got != instance.StateStopped {
				t.Errorf("state = %s, want stopped", got)
			}
			if got, err := instance.InstalledBuildID(dataDir); err != nil || got != oldBuild {
				t.Errorf("installed build = %q, %v, want %s kept", got, err, oldBuild)
			}
			skips, err := w.db.UpdateSkips(t.Context(), seededInstanceID)
			if err != nil || !skips.Build(newBuild) {
				t.Errorf("the refused update ended the skip: %+v, %v", skips, err)
			}
		})
	}
}

// TestAStepOfAScheduleMayNotInstallASkippedBuild asserts a game update step installs a build that its branch
// moved to and the server skips only when no schedule started the chain.
func TestAStepOfAScheduleMayNotInstallASkippedBuild(t *testing.T) {
	t.Parallel()
	steam, err := os.ReadFile("../testdata/steam/app-info.vdf")
	if err != nil {
		t.Fatal(err)
	}
	const head = "21981590" // what the reply names for the public branch
	for name, tt := range map[string]struct {
		scheduleID string
		want       string
	}{
		"a person's chain": {"", "verify the staged clone"},
		"a schedule's":     {testScheduleID, "game build " + head + " is skipped for this server"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, _ := chainWorld(t, instance.StateStopped)
			w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
			w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout(string(steam)); c.Exit(0) }
			putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), "100")
			putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), head), head)
			seed(t, w.db, `INSERT INTO scheduled_jobs (id, instance_id, kind, cron, payload, enabled)
				VALUES (?, ?, 'chain', '0 4 * * *', '{}', TRUE)`, testScheduleID, seededInstanceID)
			skipBuild(t, w, head)

			job, err := w.c.Chainer.submitGameUpdate(t.Context(), fresh(t, w),
				&ChainStep{Type: StepGameUpdate, Confirmed: true}, StepOrigin{ScheduleID: tt.scheduleID})
			if err != nil {
				t.Fatal(err)
			}
			final := awaitJob(t, w, job.ID)
			// As the panel's own uid the build is placed; otherwise placing it is what fails.
			if tt.scheduleID == "" && final.Status == jobs.StatusSucceeded {
				return
			}
			if !strings.Contains(deref(final.Error), tt.want) {
				t.Errorf("update = %s %q, want %q", final.Status, deref(final.Error), tt.want)
			}
		})
	}
}

// TestAnApplyLeavesOutWhatWasSkippedSinceTheTest asserts a passed test is not applied unattended when its
// game build was skipped after the copy was made, whether a schedule or the test itself applies it.
func TestAnApplyLeavesOutWhatWasSkippedSinceTheTest(t *testing.T) {
	t.Parallel()
	want := "game build " + newBuild + " is skipped for this server"
	setUp := func(t *testing.T) (w *world, copyID string) {
		t.Helper()
		w, _ = chainWorld(t, instance.StateRunning)
		copyID = seedTestCopy(t, w, true, time.Now().UTC())
		if err := w.db.MarkTestPassed(t.Context(), copyID, ""); err != nil {
			t.Fatal(err)
		}
		putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), oldBuild)
		putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, copyID)), newBuild)
		skipBuild(t, w, newBuild)
		return w, copyID
	}

	t.Run("by a schedule's chain", func(t *testing.T) {
		t.Parallel()
		w, copyID := setUp(t)
		test := &runTest{passed: true, copyID: copyID, modsAtClone: map[string]string{}}
		in := &ChainSubmission{Instance: fresh(t, w), ScheduleID: "x"}
		err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
			return w.c.Chainer.applyTested(ctx, jh, in, &chainRun{test: test})
		})
		if !errors.Is(err, errStepSkipped) || test.notApplied != want || test.applied {
			t.Errorf("applyTested = %v, notApplied %q, applied %v; want it skipped: %s",
				err, test.notApplied, test.applied, want)
		}
		if got := instanceState(t, w); got != instance.StateRunning {
			t.Errorf("state = %s, want the server left running", got)
		}
	})

	for name, tt := range map[string]struct {
		changes *TestChanges
		want    string
	}{
		"by the test itself": {&TestChanges{SourceBuildID: oldBuild, CopyBuildID: newBuild}, want},
		"by the test itself, a mod": {&TestChanges{
			SourceBuildID: oldBuild, CopyBuildID: oldBuild,
			Mods: []manager.UpdateTarget{{FullName: "A-Mod", FromVersion: "1.0.0", Version: "2.0.0"}},
		}, "A-Mod 2.0.0 is skipped for this server"},
		"by a test that cannot be compared": {nil, "what the copy runs could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, _ := setUp(t)
			seed(t, w.db, `UPDATE instances SET state = 'stopped' WHERE id = ?`, seededInstanceID)
			installDatedMod(t, w, time.Now().UTC())
			skipMod(t, w, "A-Mod")
			res := &UpdateTestResult{Verdict: &TestVerdict{NoMods: true}, Changes: tt.changes}
			w.c.UpdateTester.applyTested(t.Context(), seededInstanceID, StepOrigin{}, res)
			if res.Applying || res.NotApplied != tt.want {
				t.Errorf("applying %v, not applied because %q; want %q", res.Applying, res.NotApplied, tt.want)
			}
			if kinds := jobKinds(t, w); len(kinds) != 0 {
				t.Errorf("jobs = %v, want no apply queued", kinds)
			}
		})
	}
}

// TestAPersonAppliesATestedBuildTheServerSkips asserts an apply that was asked for installs the build of its
// copy, whatever the server skips.
func TestAPersonAppliesATestedBuildTheServerSkips(t *testing.T) {
	t.Parallel()
	w, _ := chainWorld(t, instance.StateStopped)
	w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), oldBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	skipBuild(t, w, newBuild)
	inst, payload := fresh(t, w), &UpdateApplyPayload{BuildID: newBuild}
	err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		for _, step := range w.c.UpdateTester.applySteps(inst, payload, &ChainSubmission{}, false, &appliedUpdate{}) {
			if err := step.run(ctx, jh); err != nil {
				return err
			}
		}
		return nil
	})
	// As the panel's own uid the build is placed; otherwise placing it is what fails.
	if err != nil && !strings.Contains(err.Error(), "verify the staged clone") {
		t.Errorf("apply = %v, want the build placed", err)
	}
}

// TestACloneSkipsWhatItsSourceDoes asserts the published clone carries the skips of its source, so an update
// test on a copy sees them.
func TestACloneSkipsWhatItsSourceDoes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	skipBuild(t, w, "200")
	installDatedMod(t, w, time.Now().UTC())
	skipMod(t, w, "A-Mod")
	copyID := seedTestCopy(t, w, true, time.Now().UTC())
	seed(t, w.db, `UPDATE instances SET state = 'provisioning' WHERE id = ?`, copyID)
	mods, err := w.db.InstanceMods(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	mods[0].InstanceID = copyID

	run := &CloneRun{Source: fresh(t, w), Destination: &store.Instance{ID: copyID}}
	if err := w.db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		return finishClone(run, mods, nil, "container", "100")(ctx, tx)
	}); err != nil {
		t.Fatal(err)
	}
	if skips, err := w.db.UpdateSkips(t.Context(), copyID); err != nil || !skips.Build("200") ||
		!skips.Mod("A-Mod", "2.0.0") {
		t.Errorf("the clone skips %+v, %v; want build 200 and A-Mod 2.0.0", skips, err)
	}
}
