package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/store"
)

// putFile writes body at the slash-separated path name under dir.
func putFile(t *testing.T, dir, name, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// jobLog runs fn inside a job of its own and returns the finished job's log.
func jobLog(t *testing.T, w *world, fn func(ctx context.Context, jh *jobs.Handle) error) string {
	t.Helper()
	job, err := w.c.Chainer.Engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindChain, LockKey: "test:" + store.NewID(), Payload: struct{}{},
	}, func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		if err := fn(ctx, jh); err != nil {
			return jobs.Outcome{Status: jobs.StatusFailed, Error: err.Error()}
		}
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusSucceeded {
		t.Fatalf("job = %s: %v", got.Status, deref(got.Error))
	}
	return deref(got.Log)
}

// TestAGameUpdateNamesTheFilesItKeepsAndResets asserts the update's log names the files it kept
// for the person who added them, the link and the file it removed and the mod file whose edit is lost, and
// says nothing of a mod file nobody touched.
func TestAGameUpdateNamesTheFilesItKeepsAndResets(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("shipped"))
	shipped := hex.EncodeToString(sum[:])
	seed(t, w.db, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, file_manifest, installed_at
	) VALUES (?, 'Ns-Mod', 'thunderstore', '1.0.0', 'explicit', ?, ?)`, seededInstanceID,
		`[{"path":"BepInEx/plugins/Ns-Mod/Mod.dll","sha256":"`+shipped+`"},
		  {"path":"BepInEx/plugins/Ns-Mod/words.json","sha256":"`+shipped+`"}]`, store.Now())
	live, staged := instance.ServerDir(inst.DataDir), instance.StagedServerDir(inst.DataDir)
	for _, dir := range []string{live, staged} {
		putFile(t, dir, "BepInEx/plugins/Ns-Mod/Mod.dll", "shipped")
		putFile(t, dir, "BepInEx/plugins/Ns-Mod/words.json", "shipped")
	}
	putFile(t, live, "BepInEx/plugins/Ns-Mod/words.json", "edited")
	putFile(t, live, "BepInEx/plugins/Loose.dll", "added")
	putBuild(t, live, oldBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), oldBuild), oldBuild)
	putFile(t, live, "start-mine.sh", "added")
	if err := os.Symlink(t.TempDir(), filepath.Join(live, "BepInEx", "plugins", "Linked")); err != nil {
		t.Fatal(err)
	}

	log := jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		return w.c.GameUpdater.carryAddedFiles(ctx, jh, inst)
	})
	for _, want := range []string{
		"kept 1 file(s) that belong to no installed mod: BepInEx/plugins/Loose.dll",
		"1 added link(s) or file(s) could not be kept: BepInEx/plugins/Linked",
		"1 file(s) added outside BepInEx are removed: start-mine.sh",
		"1 mod file(s) edited since they were installed are put back as shipped: BepInEx/plugins/Ns-Mod/words.json",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("log does not say %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "Mod.dll") {
		t.Errorf("log names a mod file nobody touched:\n%s", log)
	}
}

const oldBuild, newBuild = "21981590", "21981591"

// putBuild writes a game installation of build under dir.
func putBuild(t *testing.T, dir, build string) {
	t.Helper()
	putFile(t, dir, "steamapps/appmanifest_"+instance.AppID+".acf",
		"\"AppState\"\n{\n\t\"appid\" \""+instance.AppID+"\"\n\t\"buildid\" \""+build+"\"\n}\n")
	putFile(t, dir, "valheim_server.x86_64", build)
}

// seedUpdatable seeds a stopped server on oldBuild with newBuild in the cache, and returns its
// data directory. An update checks that its clone belongs to the panel's uid, so the test is
// skipped under any other.
func seedUpdatable(t *testing.T, w *world) string {
	t.Helper()
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("a successful game update requires uid 10000; run make test-integration-as-panel")
	}
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
	w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
	dataDir := instance.DataDir(w.cfg.Data.Root, seededInstanceID)
	putBuild(t, instance.ServerDir(dataDir), oldBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	return dataDir
}

// updateSeeded updates the seeded server to newBuild and requires the job succeeded.
func updateSeeded(t *testing.T, w *world) {
	t.Helper()
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: newBuild,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("update = %s: %v", got.Status, deref(got.Error))
	}
}

// TestAGameUpdateKeepsAddedFiles asserts a finished game update runs the new build with the
// loose plugin and the hand-copied mod loader still in place.
func TestAGameUpdateKeepsAddedFiles(t *testing.T) {
	w := newWorld(t)
	dataDir := seedUpdatable(t, w)
	server := instance.ServerDir(dataDir)
	added := []string{"BepInEx/plugins/Loose.dll", "doorstop_libs/libdoorstop_x64.so"}
	for _, name := range added {
		putFile(t, server, name, "added")
	}
	updateSeeded(t, w)

	if build, err := instance.InstalledBuildID(dataDir); err != nil || build != newBuild {
		t.Errorf("installed build = %q, %v; want %s", build, err, newBuild)
	}
	for _, name := range added {
		got, err := os.ReadFile(filepath.Join(server, filepath.FromSlash(name)))
		if err != nil || string(got) != "added" {
			t.Errorf("%s = %q, %v; want it kept", name, got, err)
		}
	}
}

// saveWaiting saves a setup of the seeded server on oldBuild that waits for a world backup.
func saveWaiting(t *testing.T, w *world) {
	t.Helper()
	if err := w.db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "waiting", InstanceID: seededInstanceID, Name: "waiting", SnapshotJSON: "{}",
		GameBuildID: oldBuild, WorldPending: true,
	}, nil); err != nil {
		t.Fatal(err)
	}
}

// onlySetup returns the seeded server's setup, requiring that it is the only one.
func onlySetup(t *testing.T, w *world) store.SavedSetup {
	t.Helper()
	setups, err := w.db.ListSetups(t.Context(), seededInstanceID)
	if err != nil || len(setups) != 1 {
		t.Fatalf("setups = %+v, %v; want only the waiting one", setups, err)
	}
	return setups[0]
}

// TestAGameUpdateLinksItsWorldBackupToWaitingSetups asserts a waiting setup gets the backup a
// game update takes, the world as the old game left it, and that the update saves no setup.
func TestAGameUpdateLinksItsWorldBackupToWaitingSetups(t *testing.T) {
	w := newWorld(t)
	seedUpdatable(t, w)
	seedWorldFiles(t, w)
	saveWaiting(t, w)
	updateSeeded(t, w)

	setup := onlySetup(t, w)
	linked, err := w.db.BackupByID(t.Context(), seededInstanceID, setup.BackupID)
	if err != nil || linked == nil || linked.Trigger != store.TriggerPreUpdate || setup.WorldPending {
		t.Errorf("setup = %+v, backup = %+v, %v; want it linked to the pre-update backup", setup, linked, err)
	}
}

// TestAGameUpdateWithoutAWorldEndsTheWait asserts a setup stops waiting once its server runs
// another game build, since a later backup holds a world that build has played.
func TestAGameUpdateWithoutAWorldEndsTheWait(t *testing.T) {
	w := newWorld(t)
	seedUpdatable(t, w)
	saveWaiting(t, w)
	updateSeeded(t, w)

	if setup := onlySetup(t, w); setup.WorldPending || setup.BackupID != "" {
		t.Errorf("setup = %+v; want it neither waiting nor linked", setup)
	}
}

// TestAFailedGameUpdateLinksItsWorldBackup asserts the backup taken before an update that fails
// is recorded and linked all the same.
func TestAFailedGameUpdateLinksItsWorldBackup(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	seedWorldFiles(t, w)
	saveWaiting(t, w)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: newBuild,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusFailed {
		t.Fatalf("update = %s; want it to fail without a mod engine", got.Status)
	}
	if setup := onlySetup(t, w); setup.WorldPending || setup.BackupID == "" {
		t.Errorf("setup = %+v; want it linked to the backup", setup)
	}
}

// TestAGameUpdateSavesTheSetupItIsAskedFor asserts an update given a setup name saves the setup of
// the old game linked to the world backup, on behalf of who asked, even when the update fails.
func TestAGameUpdateSavesTheSetupItIsAskedFor(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), oldBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	seedWorldFiles(t, w)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: newBuild, SetupName: "Before both",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusFailed {
		t.Fatalf("update = %s; want it to fail without a mod engine", got.Status)
	}
	setup := onlySetup(t, w)
	if setup.Name != "Before both" || !setup.Automatic || setup.GameBuildID != oldBuild || setup.BackupID == "" {
		t.Errorf("setup = %+v; want an automatic one of build %s linked to the backup", setup, oldBuild)
	}
	left, err := os.ReadDir(SetupStagingRoot(w.cfg.Data.Root))
	if err != nil || len(left) != 0 {
		t.Errorf("setup staging = %v, %v; want it empty", left, err)
	}
}

// TestAGameUpdateKeepsTheWorldOfTheGameItReplaces asserts the setup saved with a game update keeps its world
// backup while the server keeps the game it left, even when automatic setups keep none, and lets it go when
// the server keeps no older game.
func TestAGameUpdateKeepsTheWorldOfTheGameItReplaces(t *testing.T) {
	for builds, kept := range map[int]bool{1: true, 0: false} {
		w := newWorld(t)
		seedUpdatable(t, w)
		seedWorldFiles(t, w)
		seed(t, w.db, `UPDATE instances SET setup_worlds_kept = 0, game_builds_kept = ?`, builds)
		inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
			Instance: inst, Confirmed: true, BuildID: newBuild, SetupName: "Before both",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
			t.Fatalf("update = %s: %v", got.Status, deref(got.Error))
		}
		if setup := onlySetup(t, w); (setup.BackupID != "") != kept {
			t.Errorf("%d older games kept: the setup links backup %q, want one: %v", builds, setup.BackupID, kept)
		}
	}
}

// TestAGameUpdateRecordsItsBackupAtOnce asserts the world backup of an update is in the list and
// linked to a waiting setup while the update still runs, and that a second archive of the same
// world is gone from the disk by then.
func TestAGameUpdateRecordsItsBackupAtOnce(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seedWorldFiles(t, w)
	saveWaiting(t, w)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		for range 2 {
			if err := (&gameUpdateRun{g: w.c.GameUpdater, inst: inst}).takeArchive(ctx, jh); err != nil {
				return err
			}
		}
		backups, err := w.db.ListBackups(ctx, seededInstanceID, "", "", 10)
		if err != nil {
			return err
		}
		if len(backups) != 1 || backups[0].Trigger != store.TriggerPreUpdate {
			return fmt.Errorf("backups = %+v, want the one taken for the update", backups)
		}
		setups, err := w.db.ListSetups(ctx, seededInstanceID)
		if err != nil {
			return err
		}
		if len(setups) != 1 || setups[0].BackupID != backups[0].ID || setups[0].WorldPending {
			return fmt.Errorf("setups = %+v, want the waiting one linked to backup %s", setups, backups[0].ID)
		}
		job, err := w.db.JobByID(ctx, jh.ID())
		if err != nil {
			return err
		}
		if deref(job.SnapshotBackupID) != backups[0].ID {
			return fmt.Errorf("the job's snapshot = %q, want %s", deref(job.SnapshotBackupID), backups[0].ID)
		}
		files, err := os.ReadDir(filepath.Join(instance.BackupsDir(w.cfg.Data.Root), seededInstanceID))
		if err != nil {
			return err
		}
		if len(files) != 1 || files[0].Name() != filepath.Base(backups[0].Path) {
			return fmt.Errorf("archives = %v, want only %s", files, filepath.Base(backups[0].Path))
		}
		return nil
	})
}

// TestAnUpdateSavesNoSecondCopyOfAWaitingSetup asserts an update asked for a setup saves none when
// the newest one holds the same and has just been linked to the update's world backup.
func TestAnUpdateSavesNoSecondCopyOfAWaitingSetup(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
	seedWorldFiles(t, w)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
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
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: newBuild, SetupName: "Before both",
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitJob(t, w, job.ID)
	if setup := onlySetup(t, w); setup.ID != "by-hand" || setup.BackupID == "" {
		t.Errorf("setup = %+v; want the one saved by hand, linked to the backup", setup)
	}
}

// recordedBuild is the build the seeded server's row names, "" for none.
func recordedBuild(t *testing.T, w *world) string {
	t.Helper()
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	return deref(inst.GameBuildID)
}

// lockFolder puts a folder under dir that the panel cannot empty, as one made with sudo.
func lockFolder(t *testing.T, dir string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root can delete everything")
	}
	putFile(t, dir, "locked/file", "kept")
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(filepath.Dir(dir), func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && d.Name() == "locked" {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
	})
}

// TestStartupRecordsTheInstalledBuild asserts a panel that starts after an interrupted game update
// records the build that is in place, also when the old game cannot be deleted, and leaves alone a
// server that has no build recorded.
func TestStartupRecordsTheInstalledBuild(t *testing.T) {
	for _, tt := range []struct {
		name     string
		recorded any
		disk     func(t *testing.T, live string)
		want     string
	}{
		{"between the two renames", oldBuild, func(t *testing.T, live string) {
			putBuild(t, live+backup.SupersededSuffix, oldBuild)
			putBuild(t, live+backup.StagedSuffix, newBuild)
			if err := backup.MarkStaged(live); err != nil {
				t.Fatal(err)
			}
		}, newBuild},
		{"with an old game that cannot be deleted", oldBuild, func(t *testing.T, live string) {
			putBuild(t, live+backup.SupersededSuffix, oldBuild)
			lockFolder(t, live+backup.SupersededSuffix)
			putBuild(t, live, newBuild)
		}, newBuild},
		{"before the swap", oldBuild, func(t *testing.T, live string) {
			putBuild(t, live, oldBuild)
			putBuild(t, live+backup.StagedSuffix, newBuild)
		}, oldBuild},
		{"with no build recorded", nil, func(t *testing.T, live string) {
			putBuild(t, live, newBuild)
		}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateUpdating))
			seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, tt.recorded, seededInstanceID)
			saveWaiting(t, w)
			tt.disk(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)))
			seedStaleJob(t, w.db, jobs.KindGameUpdate.String(), updateSwapStarted, "{}")

			if err := w.c.Supervisor.Recover(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := recordedBuild(t, w); got != tt.want {
				t.Errorf("recorded build = %q, want %q", got, tt.want)
			}
			if waits, want := onlySetup(t, w).WorldPending, tt.want != newBuild; waits != want {
				t.Errorf("the setup of build %s waits = %t, want %t", oldBuild, waits, want)
			}
		})
	}
}

// TestAFailedGameUpdateRecordsTheInstalledBuild asserts a failed update leaves the row naming the
// build that is in place.
func TestAFailedGameUpdateRecordsTheInstalledBuild(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
	putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), newBuild)
	putBuild(t, filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild), newBuild)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{
		Instance: inst, Confirmed: true, BuildID: newBuild,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusFailed {
		t.Fatalf("update = %s; want it to fail", got.Status)
	}
	if got := recordedBuild(t, w); got != newBuild {
		t.Errorf("recorded build = %q, want %s", got, newBuild)
	}
}

// TestAGameUpdateThatCannotDeleteTheOldGameSucceeds asserts an update whose new game is in place
// succeeds and names the folder it could not delete, and that the next one is refused before it
// starts while that folder is there.
func TestAGameUpdateThatCannotDeleteTheOldGameSucceeds(t *testing.T) {
	w := newWorld(t)
	dataDir := seedUpdatable(t, w)
	lockFolder(t, instance.ServerDir(dataDir))
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	sub := &GameUpdateSubmission{Instance: inst, Confirmed: true, BuildID: newBuild}
	job, err := w.c.GameUpdater.Submit(t.Context(), sub)
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusSucceeded || !strings.Contains(deref(got.Message), "delete server.old") {
		t.Fatalf("update = %s %q: %v; want it to succeed and name server.old",
			got.Status, deref(got.Message), deref(got.Error))
	}
	if build := recordedBuild(t, w); build != newBuild {
		t.Errorf("recorded build = %q, want %s", build, newBuild)
	}
	var inTheWay *InTheWayError
	if _, err := w.c.GameUpdater.Submit(t.Context(), sub); !errors.As(err, &inTheWay) {
		t.Errorf("the next update = %v, want an InTheWayError", err)
	}
	if state := stateOf(t, w.db); state != string(instance.StateStopped) {
		t.Errorf("state = %s, want stopped", state)
	}
}

// TestAnArchiveThatCannotBeRecordedIsRemoved asserts an update whose world backup cannot be put in the list
// fails and leaves no archive behind.
func TestAnArchiveThatCannotBeRecordedIsRemoved(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seedWorldFiles(t, w)
	seed(t, w.db, `CREATE TRIGGER full BEFORE INSERT ON backups BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := w.c.GameUpdater.Submit(t.Context(), &GameUpdateSubmission{Instance: inst, Confirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	got := awaitJob(t, w, job.ID)
	if got.Status != jobs.StatusFailed || !strings.Contains(deref(got.Error), "disk full") {
		t.Fatalf("update = %s: %v; want it to fail on the record", got.Status, deref(got.Error))
	}
	dir := filepath.Join(instance.BackupsDir(w.cfg.Data.Root), seededInstanceID)
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("archives = %v, %v; want none", left, err)
	}
}

// TestAFolderInTheWayStopsOnlyWhatItBlocks asserts a schedule that updates the game runs past server.old
// while there is nothing to install, or its test did not pass, and is refused before the stop and before a
// copy is made while there is.
func TestAFolderInTheWayStopsOnlyWhatItBlocks(t *testing.T) {
	stop := []ChainStep{{Type: StepStop}, {Type: StepGameUpdate}, {Type: StepStart}}
	for _, tt := range []struct {
		name    string
		newest  string
		test    *runTest
		blocked bool
	}{
		{"nothing newer", oldBuild, nil, false},
		{"newest unknown", "", nil, false},
		{"a newer build", newBuild, nil, true},
		{"a newer build whose test did not pass", newBuild, &runTest{reason: "a mod failed"}, false},
		{"a tested build", newBuild, &runTest{passed: true}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateRunning))
			seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
			live := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
			putBuild(t, live, oldBuild)
			putFile(t, live+backup.SupersededSuffix, "mine.txt", "kept")
			if tt.newest != "" {
				observeBuild(t, w, tt.newest, time.Now())
			}
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			run := &chainRun{after: stop[1:], test: tt.test}
			var inTheWay *InTheWayError
			if err := w.c.Chainer.stopLeadsSomewhere(t.Context(), inst, run); errors.As(err, &inTheWay) != tt.blocked {
				t.Errorf("the stop = %v, want blocked %t", err, tt.blocked)
			}
			jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				in := &ChainSubmission{Instance: inst, Steps: stop, ScheduleID: "nightly"}
				err := w.c.Chainer.runChainStep(ctx, jh, in, run, &stop[1])
				if errors.As(err, &inTheWay) != tt.blocked {
					return fmt.Errorf("the update = %w, want blocked %t", err, tt.blocked)
				}
				if !tt.blocked && !errors.Is(err, errStepSkipped) {
					return fmt.Errorf("the update = %w, want it skipped", err)
				}
				return nil
			})
			if kinds := jobKinds(t, w); slices.Contains(kinds, jobs.KindClone.String()) {
				t.Errorf("jobs = %v, want no copy made", kinds)
			}
		})
	}
}

// TestAFolderInTheWayRefusesAnUpdateBeforeTheStop asserts a scheduled stop before an update and the
// apply of a tested update both leave a running server alone while server.old exists, which is kept.
func TestAFolderInTheWayRefusesAnUpdateBeforeTheStop(t *testing.T) {
	for _, tt := range []struct {
		name string
		run  func(ctx context.Context, w *world, jh *jobs.Handle, inst *store.Instance) error
	}{
		{"a schedule", func(ctx context.Context, w *world, jh *jobs.Handle, inst *store.Instance) error {
			steps := []ChainStep{{Type: StepStop}, {Type: StepGameUpdate}, {Type: StepStart}}
			return w.c.Chainer.runChainStep(ctx, jh, &ChainSubmission{
				Instance: inst, Steps: steps, ScheduleID: "nightly",
			}, &chainRun{after: steps[1:]}, &steps[0])
		}},
		{"an apply", func(ctx context.Context, w *world, jh *jobs.Handle, inst *store.Instance) error {
			_, err := w.c.UpdateTester.applyCopy(ctx, jh, inst, &UpdateApplyPayload{BuildID: newBuild}, "",
				func(int, string) {})
			return err
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateRunning))
			seed(t, w.db, `UPDATE instances SET game_build_id = ? WHERE id = ?`, oldBuild, seededInstanceID)
			observeBuild(t, w, newBuild, time.Now())
			live := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
			putBuild(t, live, oldBuild)
			putFile(t, live+backup.SupersededSuffix, "mine.txt", "kept")
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				var inTheWay *InTheWayError
				if err := tt.run(ctx, w, jh, inst); !errors.As(err, &inTheWay) {
					return fmt.Errorf("got %w, want an InTheWayError", err)
				}
				return nil
			})
			if state := stateOf(t, w.db); state != string(instance.StateRunning) {
				t.Errorf("state = %s, want the server still running", state)
			}
			if !exists(filepath.Join(live+backup.SupersededSuffix, "mine.txt")) {
				t.Error("server.old was deleted")
			}
		})
	}
}

// TestAGameUpdateRecordsTheSwapDurably asserts the checkpoint before the swap is committed with the full
// flush, so a power cut after the swap cannot undo what was recorded before it.
func TestAGameUpdateRecordsTheSwapDurably(t *testing.T) {
	w := newWorld(t)
	seedUpdatable(t, w)
	seed(t, w.db, `CREATE TABLE flushes (checkpoint TEXT, synchronous INTEGER)`)
	seed(t, w.db, `CREATE TRIGGER note_flush AFTER UPDATE OF checkpoint ON job_runs BEGIN
		INSERT INTO flushes SELECT NEW.checkpoint, synchronous FROM pragma_synchronous; END`)
	updateSeeded(t, w)

	const normal, full = 1, 2
	for checkpoint, want := range map[string]int{updateModsReplayed: normal, updateSwapStarted: full} {
		var got int
		if err := w.db.Reader.QueryRowContext(t.Context(),
			`SELECT synchronous FROM flushes WHERE checkpoint = ?`, checkpoint).Scan(&got); err != nil || got != want {
			t.Errorf("synchronous at %s = %d, %v; want %d", checkpoint, got, err, want)
		}
	}
}
