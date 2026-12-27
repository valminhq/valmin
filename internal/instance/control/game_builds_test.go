package control

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/valminhq/valmin/internal/gameversion"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// putCode gives the game installation under dir the code of a fixture build: one-zero reads worlds up
// to 42, pre-one-zero up to 37.
func putCode(t *testing.T, dir, fixture string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "gameversion", "testdata", fixture+".dll"))
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, dir, "valheim_server_Data/Managed/assembly_valheim.dll", string(raw))
}

// recordedWorlds maps each recorded build to the highest world version it reads.
func recordedWorlds(t *testing.T, w *world) map[string]int {
	t.Helper()
	builds, err := w.db.GameBuilds(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	worlds := make(map[string]int, len(builds))
	for id := range builds {
		worlds[id] = builds[id].WorldVersion
	}
	return worlds
}

// TestGameBuildsOnDiskAreRecorded asserts the pass at panel start records downloaded builds and those
// only a server has, leaves a build that states nothing unknown, reads no download twice, and lets a
// download replace what a server's files claimed.
func TestGameBuildsOnDiskAreRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	cached := func(id string) string { return filepath.Join(instance.CacheDir(w.cfg.Data.Root), id) }
	putBuild(t, server, oldBuild)
	putCode(t, server, "pre-one-zero")
	putBuild(t, cached(newBuild), newBuild)
	putCode(t, cached(newBuild), "one-zero")
	putBuild(t, cached("300"), "300")

	w.c.GameBuilds.Run(t.Context())
	got := recordedWorlds(t, w)
	if len(got) != 2 || got[oldBuild] != 37 || got[newBuild] != 42 {
		t.Errorf("recorded worlds = %v, want %s: 37 and %s: 42", got, oldBuild, newBuild)
	}

	seed(t, w.db, `UPDATE game_builds SET world_version = 5 WHERE build_id = ?`, newBuild)
	w.c.GameBuilds.Run(t.Context())
	if got := recordedWorlds(t, w); got[newBuild] != 5 {
		t.Errorf("a second pass replaced the reading of build %s", newBuild)
	}

	seed(t, w.db, `DELETE FROM game_builds`)
	putBuild(t, server, newBuild)
	w.c.GameBuilds.Run(t.Context())
	if got := recordedWorlds(t, w); len(got) != 1 || got[newBuild] != 42 {
		t.Errorf("recorded worlds = %v, want the download's %s: 42", got, newBuild)
	}

	seed(t, w.db, `UPDATE game_builds SET world_version = 37, downloaded = 0`)
	w.c.GameBuilds.Run(t.Context())
	if got, err := w.db.GameBuild(t.Context(), newBuild); err != nil || got.WorldVersion != 42 || !got.Downloaded {
		t.Errorf("GameBuild = %+v, %v, want the download to replace a server's claim", got, err)
	}
}

// TestAServersBuildIsNotTrusted asserts what a server's own files state is recorded as such.
func TestAServersBuildIsNotTrusted(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	putBuild(t, server, oldBuild)
	putCode(t, server, "pre-one-zero")

	w.c.GameBuilds.Run(t.Context())
	got, err := w.db.GameBuild(t.Context(), oldBuild)
	if err != nil || got.WorldVersion != 37 || got.Downloaded {
		t.Errorf("GameBuild = %+v, %v, want world 37 and not downloaded", got, err)
	}
}

// TestAFetchedGameBuildIsRecorded asserts a game update records the build it fetched and the installed
// one it is about to delete, whatever comes of the update.
func TestAFetchedGameBuildIsRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	w.c.GameUpdater.Installer = &manager.Installer{DB: w.db}
	server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
	putBuild(t, server, oldBuild)
	putCode(t, server, "pre-one-zero")
	cached := filepath.Join(instance.CacheDir(w.cfg.Data.Root), newBuild)
	putBuild(t, cached, newBuild)
	putCode(t, cached, "one-zero")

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
	if final := awaitJob(t, w, job.ID); final.Status == jobs.StatusCancelled {
		t.Fatalf("update = %+v", final)
	}
	want := store.GameBuild{
		BuildID: newBuild, GameVersion: "1.0.32", WorldVersion: 42, NetworkVersion: 42, ItemVersion: 110,
		Downloaded: true,
	}
	if got, err := w.db.GameBuild(t.Context(), newBuild); err != nil || got != want {
		t.Errorf("GameBuild = %+v, %v, want %+v", got, err, want)
	}
	if got, err := w.db.GameBuild(t.Context(), oldBuild); err != nil || got.WorldVersion != 37 || got.Downloaded {
		t.Errorf("GameBuild of the replaced build = %+v, %v, want world 37 from the server", got, err)
	}
}

// TestABuildReplacedWhileReadIsNotRecorded asserts a game update during the reading never puts one
// build's versions under another's id.
func TestABuildReplacedWhileReadIsNotRecorded(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	putBuild(t, instance.ServerDir(dataDir), oldBuild)
	putCode(t, instance.ServerDir(dataDir), "one-zero")
	if got, err := readInstalled(dataDir, oldBuild, gameversion.Read); err != nil || got.World != 42 {
		t.Fatalf("readInstalled = %+v, %v, want world 42", got, err)
	}
	got, err := readInstalled(dataDir, oldBuild, func(dir string) (gameversion.Facts, error) {
		putBuild(t, dir, newBuild)
		return gameversion.Read(dir)
	})
	if err == nil || got != (gameversion.Facts{}) {
		t.Errorf("readInstalled across an update = %+v, %v, want an error", got, err)
	}
}

// TestADownloadedGameBuildIsRecorded asserts installing a server records the build it downloaded
// whatever comes of the rest.
func TestADownloadedGameBuildIsRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateError))
	w.fake.OnStart = func(c *runtime.FakeContainer) {
		putBuild(t, c.Spec.Binds[0].HostPath, newBuild)
		putCode(t, c.Spec.Binds[0].HostPath, "one-zero")
		c.Exit(0)
	}
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	inst.GameBranch = "public"
	// A branch with a password is downloaded without asking Steam for its build id first.
	run := provisionRunFor(inst, provisionPasswords{World: seededWorldPassword, Branch: "secret"})
	job, err := w.c.Provisioner.Submit(t.Context(), run, instance.StateError)
	if err != nil {
		t.Fatal(err)
	}
	final := awaitJob(t, w, job.ID)
	if got, err := w.db.GameBuild(t.Context(), newBuild); err != nil || got.WorldVersion != 42 || !got.Downloaded {
		t.Errorf("GameBuild = %+v, %v, want world 42 from the download; job error = %s", got, err, deref(final.Error))
	}
}
