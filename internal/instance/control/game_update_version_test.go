package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/errcode"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// recordVersions records the game versions of oldBuild and newBuild.
func recordVersions(t *testing.T, w *world, before, after string) {
	t.Helper()
	for id, version := range map[string]string{oldBuild: before, newBuild: after} {
		if err := w.db.SaveGameBuild(t.Context(), &store.GameBuild{
			BuildID: id, GameVersion: version, Downloaded: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// blockDir puts a file where dir belongs, so that nothing can be written there.
func blockDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Dir(dir), filepath.Base(dir), "")
}

// updateTo updates the seeded server to newBuild, as sub asks, and returns the finished job.
func updateTo(t *testing.T, w *world, sub *GameUpdateSubmission) *store.Job {
	t.Helper()
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	sub.Instance, sub.Confirmed, sub.BuildID = inst, true, newBuild
	job, err := w.c.GameUpdater.Submit(t.Context(), sub)
	if err != nil {
		t.Fatal(err)
	}
	return awaitJob(t, w, job.ID)
}

// TestAGameUpdateSavesAVersion asserts an update saves the server as the old game left it, linked to the
// world backup and full unless the server saves light ones, also when mod changes save none, and that its
// result names that version.
func TestAGameUpdateSavesAVersion(t *testing.T) {
	for _, tt := range []struct {
		mode, asked, name string
		light             bool
	}{
		{"full", "", "Before updating to game 1.0.32", false},
		{"off", "", "Before updating to game 1.0.32", false},
		{"light", "", "Before updating to game 1.0.32", true},
		{"off", "Before updating the game and 2 mods", "Before updating the game and 2 mods", false},
	} {
		t.Run(tt.mode+" "+tt.asked, func(t *testing.T) {
			w := newWorld(t)
			seedUpdatable(t, w)
			seedWorldFiles(t, w)
			recordVersions(t, w, "1.0.21", "1.0.32")
			// Nothing clears what an update cut short leaves in the staging of the setup jobs.
			blockDir(t, SetupStagingRoot(w.cfg.Data.Root))
			seed(t, w.db, `UPDATE instances SET setup_before_update = ?`, tt.mode)
			seed(t, w.db, `INSERT INTO users (id, username, password_hash, role, created_at)
				VALUES ('odin', 'Odin', 'x', 'admin', ?)`, store.Now())

			got := updateTo(t, w, &GameUpdateSubmission{SetupName: tt.asked, RequestedBy: "odin"})
			if got.Status != jobs.StatusSucceeded {
				t.Fatalf("update = %s: %v", got.Status, deref(got.Error))
			}
			setup := onlySetup(t, w)
			if setup.Name != tt.name || !setup.Automatic || setup.GameBuildID != oldBuild ||
				setup.CreatedByName != "Odin" || setup.BackupID == "" || setup.BackupID != deref(got.SnapshotBackupID) {
				t.Errorf(
					"setup = %+v; want an automatic %q of build %s linked to the update's backup",
					setup,
					tt.name,
					oldBuild,
				)
			}
			snap, err := DecodeSetupSnapshot(&setup)
			if err != nil || snap.Light != tt.light {
				t.Errorf("light = %v, %v; want %v", snap.Light, err, tt.light)
			}
			want := "Game updated from 1.0.21 to 1.0.32. Saved first: “" + tt.name + "”. " +
				"Valmin had no copy of the game it replaced, so that game is gone."
			if msg := deref(got.Message); msg != want {
				t.Errorf("message = %q, want %q", msg, want)
			}
			if _, err := os.Stat(
				instance.UpdateStaging(instance.DataDir(w.cfg.Data.Root, seededInstanceID)),
			); !os.IsNotExist(
				err,
			) {
				t.Errorf("the update's staging is left: %v", err)
			}
		})
	}
}

// TestAGameUpdateWithoutItsVersionStillRuns asserts an update whose version cannot be captured or recorded
// succeeds, says why there is none, and leaves the game it replaced kept.
func TestAGameUpdateWithoutItsVersionStillRuns(t *testing.T) {
	for name, obstruct := range map[string]func(t *testing.T, w *world) string{
		"not captured": func(t *testing.T, w *world) string {
			t.Helper()
			server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
			putFile(t, server, "BepInEx/config/A.cfg", "x = 1")
			blockDir(t, setupblob.Dir(w.cfg.Data.Root))
			return "not a directory"
		},
		"not recorded": func(t *testing.T, w *world) string {
			t.Helper()
			seed(t, w.db, `CREATE TRIGGER full BEFORE INSERT ON saved_setups
				BEGIN SELECT RAISE(ABORT, 'no room for it'); END`)
			return "no room for it"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			seedUpdatable(t, w)
			seedWorldFiles(t, w)
			putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild), oldBuild)
			why := obstruct(t, w)

			got := updateTo(t, w, &GameUpdateSubmission{})
			msg := deref(got.Message)
			if got.Status != jobs.StatusSucceeded || !strings.Contains(msg, "No version was saved: ") ||
				!strings.Contains(msg, why) || !strings.HasSuffix(msg, ". The world backup was taken.") {
				t.Errorf(
					"update = %s %q (%s), want it to succeed and say why: %s",
					got.Status,
					msg,
					deref(got.Error),
					why,
				)
			}
			held, err := w.db.HeldGameBuilds(t.Context())
			if err != nil || len(held[oldBuild]) != 1 {
				t.Errorf("kept games = %v, %v; want %s kept all the same", held, err, oldBuild)
			}
		})
	}
}

// TestAFailedGameUpdateSavesNoVersion asserts an update that fails before it changes the server leaves its
// world backup and no version.
func TestAFailedGameUpdateSavesNoVersion(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = ?`, oldBuild)
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), oldBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	seedWorldFiles(t, w)
	if got := updateTo(t, w, &GameUpdateSubmission{}); got.Status != jobs.StatusFailed {
		t.Fatalf("update = %s; want it to fail without a mod engine", got.Status)
	}
	setups, err := w.db.ListSetups(t.Context(), seededInstanceID)
	if err != nil || len(setups) != 0 {
		t.Errorf("setups = %+v, %v; want none", setups, err)
	}
	backups, err := w.db.ListBackups(t.Context(), seededInstanceID, "", "", 10)
	if err != nil || len(backups) != 1 {
		t.Errorf("backups = %+v, %v; want the one taken first", backups, err)
	}
}

// swapBlocker makes dir read-only once an update has staged its new server there, so that its swap fails.
type swapBlocker struct {
	runtime.Runtime
	dir string
}

// Inspect answers as the wrapped runtime does.
func (b *swapBlocker) Inspect(ctx context.Context, id string) (runtime.Container, error) {
	if _, err := os.Stat(instance.StagedServerDir(b.dir)); err == nil {
		if err := os.Chmod(b.dir, 0o500); err != nil {
			return runtime.Container{}, err
		}
	}
	return b.Runtime.Inspect(ctx, id)
}

// lateStart shows the server at live running once an update has finished the new one beside it.
type lateStart struct {
	runtime.Runtime
	live string
}

// Inspect answers as the wrapped runtime does until then.
func (r *lateStart) Inspect(ctx context.Context, id string) (runtime.Container, error) {
	c, err := r.Runtime.Inspect(ctx, id)
	c.Running = c.Running || backup.StagedIsComplete(r.live)
	return c, err
}

// TestAServerStartedWhileTheNewOneIsFlushedKeepsItsFiles asserts an update looks whether the server is stopped
// after it has flushed the new one, which can take a while, and not only before.
func TestAServerStartedWhileTheNewOneIsFlushedKeepsItsFiles(t *testing.T) {
	w := newWorld(t)
	dataDir := seedUpdatable(t, w)
	containerID, err := w.fake.Create(t.Context(), &runtime.ContainerSpec{Name: "seeded", User: "10000:10000"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET container_id = ?`, containerID)
	w.c.GameUpdater.Runtime = &lateStart{Runtime: w.fake, live: instance.ServerDir(dataDir)}

	if got := updateTo(t, w, &GameUpdateSubmission{}); got.Status != jobs.StatusFailed {
		t.Fatalf("update = %s; want it refused while the server runs", got.Status)
	}
	if got, err := instance.InstalledBuildID(dataDir); err != nil || got != oldBuild {
		t.Errorf("installed build = %s, %v; want the old %s", got, err, oldBuild)
	}
}

// TestTheVersionIsOnTheDiskBeforeTheSwap asserts the version is saved with a commit a power cut cannot undo,
// after the update can no longer be cancelled and before it touches the server's files.
func TestTheVersionIsOnTheDiskBeforeTheSwap(t *testing.T) {
	w := newWorld(t)
	dataDir := seedUpdatable(t, w)
	seedWorldFiles(t, w)
	containerID, err := w.fake.Create(t.Context(), &runtime.ContainerSpec{Name: "seeded", User: "10000:10000"})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, w.db, `UPDATE instances SET container_id = ?`, containerID)
	seed(t, w.db, `CREATE TABLE saved (synchronous INTEGER, checkpoint TEXT, progress INTEGER)`)
	seed(t, w.db, `CREATE TRIGGER saving AFTER INSERT ON saved_setups BEGIN
		INSERT INTO saved SELECT s.synchronous, j.checkpoint, j.progress FROM pragma_synchronous s, job_runs j
		WHERE j.kind = 'game_update'; END`)
	w.c.GameUpdater.Runtime = &swapBlocker{Runtime: w.fake, dir: dataDir}
	t.Cleanup(func() { _ = os.Chmod(dataDir, 0o700) })

	got := updateTo(t, w, &GameUpdateSubmission{})
	if got.Status != jobs.StatusFailed || !strings.Contains(deref(got.Error), "permission denied") {
		t.Fatalf("update = %s: %s; want the swap to fail", got.Status, deref(got.Error))
	}
	if setup := onlySetup(t, w); setup.BackupID == "" || setup.BackupID != deref(got.SnapshotBackupID) {
		t.Errorf("setup = %+v; want it linked to the update's backup", setup)
	}
	const full, swapping = 2, 90
	var synchronous, progress int
	var checkpoint string
	if err := w.db.Reader.QueryRowContext(t.Context(), `SELECT synchronous, checkpoint, progress FROM saved`).
		Scan(&synchronous, &checkpoint, &progress); err != nil {
		t.Fatal(err)
	}
	if synchronous != full || checkpoint != updateSwapStarted || progress >= swapping {
		t.Errorf("saved with synchronous %d at %q, %d%%; want %d at %q, before %d%%",
			synchronous, checkpoint, progress, full, updateSwapStarted, swapping)
	}
}

// TestAPanelKilledDuringTheSwapKeepsOneVersion stops an update between saving the version and finishing, at each
// rename of the swap, and asserts recovery leaves the one version with the one backup, and the build that is in
// place on the server's row, the old one kept once it was left.
func TestAPanelKilledDuringTheSwapKeepsOneVersion(t *testing.T) {
	rename := func(t *testing.T, from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		renames int
		want    string
	}{
		"before the first rename": {0, oldBuild},
		"between the renames":     {1, newBuild},
		"after the second rename": {2, newBuild},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			dataDir := seedUpdatable(t, w)
			seedWorldFiles(t, w)
			putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild), oldBuild)
			containerID, err := w.fake.Create(t.Context(), &runtime.ContainerSpec{Name: "seeded", User: "10000:10000"})
			if err != nil {
				t.Fatal(err)
			}
			seed(t, w.db, `UPDATE instances SET container_id = ?`, containerID)
			w.c.GameUpdater.Runtime = &swapBlocker{Runtime: w.fake, dir: dataDir}
			t.Cleanup(func() { _ = os.Chmod(dataDir, 0o700) })
			if got := updateTo(t, w, &GameUpdateSubmission{}); got.Status != jobs.StatusFailed {
				t.Fatalf("update = %s; want the swap to fail", got.Status)
			}
			if err := os.Chmod(dataDir, 0o700); err != nil {
				t.Fatal(err)
			}
			live := instance.ServerDir(dataDir)
			if tt.renames > 0 {
				if err := backup.MarkStaged(live); err != nil {
					t.Fatal(err)
				}
				rename(t, live, live+backup.SupersededSuffix)
			}
			if tt.renames > 1 {
				rename(t, instance.StagedServerDir(dataDir), live)
			}
			seed(t, w.db, `UPDATE instances SET state = ?`, string(instance.StateUpdating))
			seedStaleJob(t, w.db, jobs.KindGameUpdate.String(), updateSwapStarted, "{}")
			if err := w.c.Supervisor.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}

			if got := recordedBuild(t, w); got != tt.want {
				t.Errorf("recorded build = %s, want %s", got, tt.want)
			}
			if got, err := instance.InstalledBuildID(dataDir); err != nil || got != tt.want {
				t.Errorf("installed build = %s, %v; want %s", got, err, tt.want)
			}
			for _, left := range []string{
				live + backup.SupersededSuffix, instance.StagedServerDir(dataDir), instance.UpdateStaging(dataDir),
			} {
				if exists(left) {
					t.Errorf("%s is left", filepath.Base(left))
				}
			}
			backups, err := w.db.ListBackups(t.Context(), seededInstanceID, "", "", 10)
			if err != nil || len(backups) != 1 {
				t.Fatalf("backups = %+v, %v; want one", backups, err)
			}
			if setup := onlySetup(t, w); setup.GameBuildID != oldBuild || setup.BackupID != backups[0].ID {
				t.Errorf("setup = %+v; want it on %s with backup %s", setup, oldBuild, backups[0].ID)
			}
			held, err := w.db.HeldGameBuilds(t.Context())
			if left := len(held[oldBuild]) == 1; err != nil || left != (tt.want == newBuild) {
				t.Errorf("kept games = %v, %v; want %s once the server left it", held, err, oldBuild)
			}
		})
	}
}

// TestAShutdownDoesNotLoseTheVersion asserts the version is saved also when the panel is told to stop right
// before, since the swap that follows is not cut short either.
func TestAShutdownDoesNotLoseTheVersion(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		run := &gameUpdateRun{g: w.c.GameUpdater, inst: inst}
		run.captureVersion(ctx, jh)
		stopping, cancel := context.WithCancel(ctx)
		cancel()
		run.commitVersion(stopping, jh)
		return run.unsaved
	})
	onlySetup(t, w)
}

// TestOnlyAServerWithAGameLosesTheLastCopy asserts an update is said to replace the last copy of a game only
// on a real server that has one the panel does not hold.
func TestOnlyAServerWithAGameLosesTheLastCopy(t *testing.T) {
	other := "another"
	for name, tt := range map[string]struct {
		run    gameUpdateRun
		cached bool
		testOf *string
		want   bool
	}{
		"not cached":        {want: true},
		"cached":            {cached: true},
		"a test copy":       {testOf: &other},
		"a restored server": {run: gameUpdateRun{restoring: true}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateStopped))
			seed(t, w.db, `UPDATE instances SET game_build_id = ?`, oldBuild)
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			inst.TestOf = tt.testOf
			run := tt.run
			run.g, run.inst, run.buildID = w.c.GameUpdater, inst, newBuild
			run.cacheDir = instance.CacheDir(w.cfg.Data.Root)
			if tt.cached {
				putBuild(t, filepath.Join(run.cacheDir, oldBuild), oldBuild)
			}
			run.compareGames(t.Context())
			if run.change.from.BuildID != oldBuild || run.lastCopy != tt.want {
				t.Errorf(
					"from = %q, last copy = %v; want %q, %v",
					run.change.from.BuildID,
					run.lastCopy,
					oldBuild,
					tt.want,
				)
			}
		})
	}
}

// TestAGameUpdateNamesTheVersionThatAlreadyHoldsTheServer asserts an update saves no second version when the
// newest one holds the same and has just been linked to the update's world backup, and names that one.
func TestAGameUpdateNamesTheVersionThatAlreadyHoldsTheServer(t *testing.T) {
	w := newWorld(t)
	seedUpdatable(t, w)
	seedWorldFiles(t, w)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := (&SetupState{DB: w.db}).Capture(t.Context(), inst)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "by-hand", InstanceID: seededInstanceID, Name: "by hand", SnapshotJSON: string(raw),
		GameBuildID: oldBuild, WorldPending: true, ModsFingerprint: ModsFingerprint(snap.Mods),
	}, nil); err != nil {
		t.Fatal(err)
	}
	got := updateTo(t, w, &GameUpdateSubmission{})
	if msg := deref(got.Message); !strings.Contains(msg, "The server was already saved as “by hand”.") {
		t.Errorf("update = %s %q, want it to name the version saved by hand", got.Status, msg)
	}
	if setup := onlySetup(t, w); setup.ID != "by-hand" || setup.BackupID == "" {
		t.Errorf("setup = %+v; want the one saved by hand, linked to the backup", setup)
	}
}

// TestSomeGameUpdatesSaveNoVersion asserts neither a test copy nor a server being rebuilt from an export
// gets a version, and that an ordinary server does.
func TestSomeGameUpdatesSaveNoVersion(t *testing.T) {
	other := "another"
	for name, tt := range map[string]struct {
		testOf    *string
		restoring bool
		want      int
	}{
		"an ordinary server": {want: 1},
		"a test copy":        {testOf: &other},
		"a restored server":  {restoring: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateStopped))
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			inst.TestOf = tt.testOf
			jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				run := &gameUpdateRun{g: w.c.GameUpdater, inst: inst, restoring: tt.restoring}
				run.captureVersion(ctx, jh)
				run.commitVersion(ctx, jh)
				return run.unsaved
			})
			setups, err := w.db.ListSetups(t.Context(), seededInstanceID)
			if err != nil || len(setups) != tt.want {
				t.Errorf("setups = %+v, %v; want %d", setups, err, tt.want)
			}
		})
	}
}

// TestGameChange asserts how a game update names the version it saves and what it reports, by game version
// where that tells the builds apart and by build number where it does not.
func TestGameChange(t *testing.T) {
	t.Parallel()
	build := func(id, version string) store.GameBuild { return store.GameBuild{BuildID: id, GameVersion: version} }
	for name, tt := range map[string]struct {
		change       gameChange
		setup, print string
	}{
		"newer": {
			gameChange{build("100", "1.0.21"), build("200", "1.0.32")},
			"Before updating to game 1.0.32", "Game updated from 1.0.21 to 1.0.32",
		},
		"older": {
			gameChange{build("200", "1.0.32"), build("100", "1.0.21")},
			"Before going back to game 1.0.21", "Game updated from 1.0.32 to 1.0.21",
		},
		"older build of one version": {
			gameChange{build("101", "1.0.21"), build("100", "1.0.21")},
			"Before going back to game 1.0.21", "Game updated from build 101 to build 100",
		},
		"newer version under a lower build number": {
			gameChange{build("200", "1.0.9"), build("199", "1.0.10")},
			"Before updating to game 1.0.10", "Game updated from 1.0.9 to 1.0.10",
		},
		"older version under a higher build number": {
			gameChange{build("199", "1.0.10"), build("200", "1.0.9")},
			"Before going back to game 1.0.9", "Game updated from 1.0.10 to 1.0.9",
		},
		"same build": {
			gameChange{build("200", "1.0.32"), build("200", "1.0.32")},
			"Before reinstalling game 1.0.32", "Game reinstalled: 1.0.32",
		},
		"same build, version unknown": {
			gameChange{build("200", ""), build("200", "")},
			"Before reinstalling the game", "Game reinstalled: build 200",
		},
		"another build of one version": {
			gameChange{build("100", "1.0.21"), build("101", "1.0.21")},
			"Before updating to game 1.0.21", "Game updated from build 100 to build 101",
		},
		"old version unknown": {
			gameChange{build("100", ""), build("200", "1.0.32")},
			"Before updating to game 1.0.32", "Game updated from build 100 to build 200",
		},
		"new version unknown": {
			gameChange{build("100", "1.0.21"), build("200", "")},
			"Before updating the game", "Game updated from build 100 to build 200",
		},
		"old build unknown": {
			gameChange{store.GameBuild{}, build("200", "1.0.32")},
			"Before updating to game 1.0.32", "Game updated to 1.0.32",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tt.change.setupName(); got != tt.setup {
				t.Errorf("setupName = %q, want %q", got, tt.setup)
			}
			if got := tt.change.String(); got != tt.print {
				t.Errorf("String = %q, want %q", got, tt.print)
			}
		})
	}
}

// TestGameUpdateReport asserts the result says what was and was not saved, and never calls a game gone whose
// folder is still on the disk.
func TestGameUpdateReport(t *testing.T) {
	t.Parallel()
	change := gameChange{store.GameBuild{BuildID: "1"}, store.GameBuild{BuildID: "2"}}
	for name, tt := range map[string]struct {
		run  gameUpdateRun
		left bool
		want string
	}{
		"nothing to save": {gameUpdateRun{}, false, ""},
		"no world": {
			gameUpdateRun{unsaved: errors.New("no room")}, false, " No version was saved: no room.",
		},
		"last copy": {
			gameUpdateRun{lastCopy: true},
			false,
			" Valmin had no copy of the game it replaced, so that game is gone.",
		},
		"last copy left on disk": {
			gameUpdateRun{lastCopy: true},
			true,
			" The game it replaced could not be deleted, and Valmin has no other copy of it. Move or delete " +
				setAsideGame + " before the next update.",
		},
		"another copy left on disk": {
			gameUpdateRun{},
			true,
			" The game it replaced could not be deleted, so delete " + setAsideGame + " before the next update.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tt.run.change = change
			if got, want := tt.run.report(tt.left), "Game updated from build 1 to build 2."+tt.want; got != want {
				t.Errorf("report = %q, want %q", got, want)
			}
		})
	}
}

// TestAParentJobReportsItsGameUpdate asserts a chain, and an apply of a tested update by a person or by a
// schedule, end with the result line of the game update they ran.
func TestAParentJobReportsItsGameUpdate(t *testing.T) {
	const updated = "Game updated from 1.0.21 to 1.0.32. Saved first: “Before updating to game 1.0.32”."
	applyJob := func(t *testing.T, w *world, run jobs.Runner) (*store.Job, error) {
		t.Helper()
		id := seededInstanceID
		return w.c.Chainer.Engine.Submit(t.Context(), &jobs.Spec{
			Kind: jobs.KindUpdateApply, LockKey: jobs.ChainLockKey(id), InstanceID: &id, Payload: struct{}{},
		}, run)
	}
	ids := regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	chain := func(t *testing.T, w *world) (*store.Job, error) {
		t.Helper()
		return submitChain(t, w, ChainStep{
			Type: StepJob, Label: "update the game",
			Job: func(ctx context.Context, inst *store.Instance) (*store.Job, error) {
				return w.c.GameUpdater.Submit(ctx, &GameUpdateSubmission{
					Instance: inst, Confirmed: true, BuildID: newBuild,
				})
			},
		})
	}
	for name, tt := range map[string]struct {
		submit func(t *testing.T, w *world) (*store.Job, error)
		want   string
	}{
		"a chain": {chain, updated},
		"a chain whose version is not saved": {
			func(t *testing.T, w *world) (*store.Job, error) {
				t.Helper()
				seed(t, w.db, `CREATE TRIGGER full BEFORE INSERT ON saved_setups
					BEGIN SELECT RAISE(ABORT, 'no room for it'); END`)
				return chain(t, w)
			},
			"Game updated from 1.0.21 to 1.0.32. " +
				"No version was saved: insert saved setup ID: constraint failed: no room for it (1811).",
		},
		"a person's apply": {
			func(t *testing.T, w *world) (*store.Job, error) {
				t.Helper()
				return applyJob(t, w, w.c.UpdateTester.runApply(seededInstanceID, &UpdateApplyPayload{
					BuildID: newBuild, CopyID: seedTestCopy(t, w, false, time.Now()),
				}, ""))
			},
			updated + " The server is stopped.",
		},
		"a schedule's apply": {
			func(t *testing.T, w *world) (*store.Job, error) {
				t.Helper()
				run := &chainRun{test: &runTest{passed: true, copyID: seedTestCopy(t, w, true, time.Now())}}
				putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.HostRoot, run.test.copyID)), newBuild)
				inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
				if err != nil {
					t.Fatal(err)
				}
				return applyJob(t, w, func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
					if err := w.c.Chainer.applyTested(ctx, jh, &ChainSubmission{Instance: inst}, run); err != nil {
						return jobs.Failed(errcode.Internal, err)
					}
					jh.Progress(ctx, 100, chainMessage(0, 1, run.gameUpdate))
					return jobs.Outcome{Status: jobs.StatusSucceeded}
				})
			},
			updated,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			seedUpdatable(t, w)
			putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild), oldBuild)
			recordVersions(t, w, "1.0.21", "1.0.32")
			job, err := tt.submit(t, w)
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)
			if msg := ids.ReplaceAllString(
				deref(got.Message),
				"ID",
			); got.Status != jobs.StatusSucceeded ||
				msg != tt.want {
				t.Errorf("job = %s %q (%s), want %q", got.Status, msg, deref(got.Error), tt.want)
			}
			if log := ids.ReplaceAllString(
				deref(got.Log),
				"ID",
			); strings.Count(
				log,
				strings.TrimSuffix(tt.want, " The server is stopped."),
			) != 1 {
				t.Errorf("log = %s\nwant it to name the game update once, for when a later step fails", log)
			}
		})
	}
}

// TestChainMessage asserts a chain's result line counts the skipped steps and ends with its game update's.
func TestChainMessage(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		skipped int
		update  string
		want    string
	}{
		{0, "", "All steps done"},
		{1, "", "Done, 1 of 3 steps skipped"},
		{0, "Game updated.", "Game updated."},
		{2, "Game updated.", "Done, 2 of 3 steps skipped. Game updated."},
	} {
		if got := chainMessage(tt.skipped, 3, tt.update); got != tt.want {
			t.Errorf("chainMessage(%d, 3, %q) = %q, want %q", tt.skipped, tt.update, got, tt.want)
		}
	}
}
