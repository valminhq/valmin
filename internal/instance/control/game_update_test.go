package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	backup, err := w.db.BackupByID(t.Context(), seededInstanceID, setup.BackupID)
	if err != nil || backup == nil || backup.Trigger != store.TriggerPreUpdate || setup.WorldPending {
		t.Errorf("setup = %+v, backup = %+v, %v; want it linked to the pre-update backup", setup, backup, err)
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
