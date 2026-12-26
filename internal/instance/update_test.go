package instance

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/backup"
)

// buildManifestID is the build the checked-in appmanifest fixture declares.
const buildManifestID = "21981590"

// updateWorld is an instance directory with a cached build to update to, a live server tree
// carrying a mod and an edited config, and a world that must come through untouched.
type updateWorld struct {
	dataDir   string
	cacheRoot string
}

func newUpdateWorld(t *testing.T) updateWorld {
	t.Helper()
	root := t.TempDir()
	w := updateWorld{dataDir: filepath.Join(root, "instance"), cacheRoot: filepath.Join(root, "cache")}

	// The cached build: a manifest, the binary marker, and one shipped default config.
	cache := filepath.Join(w.cacheRoot, buildManifestID)
	writeSteamManifest(t, cache)
	writeAt(t, filepath.Join(cache, "valheim_server_Data", "shipped.dat"), "new build")
	writeAt(t, filepath.Join(cache, "BepInEx", "config", "shipped.cfg"), "shipped default")

	// The live server: an older build, a mod framework, and a config the operator edited.
	server := ServerDir(w.dataDir)
	writeSteamManifest(t, server)
	writeAt(t, filepath.Join(server, "valheim_server_Data", "shipped.dat"), "old build")
	writeAt(t, filepath.Join(server, "doorstop_libs", "libdoorstop_x64.so"), "doorstop")
	writeAt(t, filepath.Join(server, "BepInEx", "config", "shipped.cfg"), "the operator's edit")
	writeAt(t, filepath.Join(server, "BepInEx", "config", "shipped.cfg.orig"), "shipped default")
	writeAt(t, filepath.Join(server, "BepInEx", "config", "shipped.cfg.bak"), "a previous edit")
	writeAt(t, filepath.Join(server, "Mod_BotToken.cfg"), "BotToken = secret")
	writeAt(t, filepath.Join(server, "Mod_BotToken.cfg.bak"), "BotToken = ")

	writeAt(t, filepath.Join(WorldsDir(w.dataDir), WorldsLocalDir, "World.db"), "a world")
	return w
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o664); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// stageEverything runs the phases the job runs, minus the mod replay the api layer owns.
func (w updateWorld) stageEverything(t *testing.T) {
	t.Helper()
	if err := StageUpdate(t.Context(), w.dataDir, w.cacheRoot, buildManifestID, nil); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	if err := SaveUpdateConfigs(w.dataDir); err != nil {
		t.Fatalf("SaveUpdateConfigs: %v", err)
	}
	if err := ApplyStagedFiles(w.dataDir); err != nil {
		t.Fatalf("ApplyStagedFiles: %v", err)
	}
}

// Asserts staging touches neither the live server nor the world: everything lands beside them,
// so a failure at any point before the swap costs nothing.
func TestStagingLeavesTheLiveServerAndWorldAlone(t *testing.T) {
	w := newUpdateWorld(t)
	w.stageEverything(t)

	live := filepath.Join(ServerDir(w.dataDir), "valheim_server_Data", "shipped.dat")
	if got := read(t, live); got != "old build" {
		t.Errorf("the live server holds %q, want it untouched until the swap", got)
	}
	world := filepath.Join(WorldsDir(w.dataDir), WorldsLocalDir, "World.db")
	if got := read(t, world); got != "a world" {
		t.Errorf("worlds/ holds %q; an update must not reach it at all (02 §3)", got)
	}
	staged := filepath.Join(StagedServerDir(w.dataDir), "valheim_server_Data", "shipped.dat")
	if got := read(t, staged); got != "new build" {
		t.Errorf("the staged server holds %q, want the new build", got)
	}
}

// TestLinksAmongTheConfigsDoNotStopAnUpdate asserts a link to another config file becomes a copy of it on the new
// server, and that any other link is left out and found beforehand.
func TestLinksAmongTheConfigsDoNotStopAnUpdate(t *testing.T) {
	w := newUpdateWorld(t)
	configs := filepath.Join(ServerDir(w.dataDir), filepath.FromSlash(ConfigDir))
	writeAt(t, filepath.Join(configs, "sub", "real.cfg"), "a = 1")
	outside := filepath.Join(t.TempDir(), "outside.cfg")
	writeAt(t, outside, "secret")
	for name, target := range map[string]string{
		"linked.cfg": "sub/real.cfg", "Shared": t.TempDir(), "folder": "sub", "gone.cfg": "nothing.cfg",
		"escapes.cfg": outside,
	} {
		symlink(t, target, filepath.Join(configs, name))
	}
	lost := []string{
		"BepInEx/config/Shared",
		"BepInEx/config/escapes.cfg",
		"BepInEx/config/folder",
		"BepInEx/config/gone.cfg",
	}
	added, err := FindAddedFiles(w.dataDir, w.cacheRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added.ConfigLinks, lost) {
		t.Errorf("the update says it removes %v, want %v", added.ConfigLinks, lost)
	}

	w.stageEverything(t)
	staged := filepath.Join(StagedServerDir(w.dataDir), filepath.FromSlash(ConfigDir))
	info, err := os.Lstat(filepath.Join(staged, "linked.cfg"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("linked.cfg on the new server = %v, %v, want a file", info, err)
	}
	if got := read(t, filepath.Join(staged, "linked.cfg")); got != "a = 1" {
		t.Errorf("linked.cfg holds %q, want what the link led to", got)
	}
	carried, err := CarryOver(ServerDir(w.dataDir), StagedServerDir(w.dataDir), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range lost {
		if !slices.Contains(carried.Left, name) {
			t.Errorf("the log leaves out %s: %v", name, carried.Left)
		}
		_, err := os.Lstat(filepath.Join(StagedServerDir(w.dataDir), filepath.FromSlash(name)))
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s on the new server: %v, want nothing", name, err)
		}
	}
}

// TestAConfigFolderThatIsALinkIsSavedAndListed asserts a config folder that leads to another folder of the instance is
// saved, and that the lost links in it are found.
func TestAConfigFolderThatIsALinkIsSavedAndListed(t *testing.T) {
	w := newUpdateWorld(t)
	configs := filepath.Join(ServerDir(w.dataDir), filepath.FromSlash(ConfigDir))
	elsewhere := filepath.Join(w.dataDir, "elsewhere")
	if err := os.Rename(configs, elsewhere); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(elsewhere, "own.cfg"), "a = 1")
	symlink(t, "nothing.cfg", filepath.Join(elsewhere, "gone.cfg"))
	symlink(t, "../../elsewhere", configs)

	added, err := FindAddedFiles(w.dataDir, w.cacheRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"BepInEx/config/gone.cfg"}; !slices.Equal(added.ConfigLinks, want) {
		t.Errorf("the update says it removes %v, want %v", added.ConfigLinks, want)
	}
	w.stageEverything(t)
	saved := filepath.Join(StagedServerDir(w.dataDir), filepath.FromSlash(ConfigDir), "own.cfg")
	if got := read(t, saved); got != "a = 1" {
		t.Errorf("own.cfg on the new server holds %q", got)
	}
}

// Asserts the operator's config edits win over the build's shipped defaults, and that the
// saved copies a manifest cannot reconstruct come through byte for byte (ADR-125, ADR-138).
func TestTheUsersConfigsSurviveTheNewBuild(t *testing.T) {
	w := newUpdateWorld(t)
	w.stageEverything(t)
	if err := SwapUpdate(w.dataDir); err != nil {
		t.Fatalf("SwapUpdate: %v", err)
	}

	config := filepath.Join(ServerDir(w.dataDir), "BepInEx", "config")
	for name, want := range map[string]string{
		"shipped.cfg":      "the operator's edit",
		"shipped.cfg.orig": "shipped default",
		"shipped.cfg.bak":  "a previous edit",
	} {
		if got := read(t, filepath.Join(config, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"Mod_BotToken.cfg":     "BotToken = secret",
		"Mod_BotToken.cfg.bak": "BotToken = ",
	} {
		if got := read(t, filepath.Join(ServerDir(w.dataDir), name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// Asserts the swap actually installs the new build and leaves neither staging directory
// behind: a stray server.new is a second copy of the game on the operator's disk.
func TestSwapInstallsTheNewBuild(t *testing.T) {
	w := newUpdateWorld(t)
	w.stageEverything(t)
	if err := SwapUpdate(w.dataDir); err != nil {
		t.Fatalf("SwapUpdate: %v", err)
	}

	got := read(t, filepath.Join(ServerDir(w.dataDir), "valheim_server_Data", "shipped.dat"))
	if got != "new build" {
		t.Errorf("server/ holds %q after the swap, want the new build", got)
	}
	for _, suffix := range []string{backup.StagedSuffix, backup.SupersededSuffix} {
		if _, err := os.Stat(ServerDir(w.dataDir) + suffix); !os.IsNotExist(err) {
			t.Errorf("server%s survived the swap", suffix)
		}
	}
}

// Asserts every point an update can be killed at resolves to exactly one server/ tree, and to
// the right one: before the renames the old build stays, between them the staged build lands.
func TestRecoverUpdateResolvesEveryInterruptedSwap(t *testing.T) {
	tests := []struct {
		name string
		// kill runs at the point the panel died, leaving the directories as they were.
		kill func(t *testing.T, w updateWorld)
		want string
	}{
		{"during the replay, before any rename", func(t *testing.T, w updateWorld) {
			w.stageEverything(t)
		}, "old build"},
		{"between the two renames", func(t *testing.T, w updateWorld) {
			w.stageEverything(t)
			live := ServerDir(w.dataDir)
			// The marker SwapUpdate writes before it renames anything: the kill is inside the
			// swap, and a staging that never claimed to be complete is one recovery discards.
			if err := backup.MarkStaged(live); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(live, live+backup.SupersededSuffix); err != nil {
				t.Fatal(err)
			}
		}, "new build"},
		// The same directories, with nothing claiming the staged tree finished. It cannot be
		// told from a clone a crash cut in half, so the build that was there comes back
		// (ADR-177).
		{"a staged tree that never said it was complete", func(t *testing.T, w updateWorld) {
			w.stageEverything(t)
			live := ServerDir(w.dataDir)
			if err := os.Rename(live, live+backup.SupersededSuffix); err != nil {
				t.Fatal(err)
			}
		}, "old build"},
		{"after the second rename, before the cleanup", func(t *testing.T, w updateWorld) {
			w.stageEverything(t)
			if err := SwapUpdate(w.dataDir); err != nil {
				t.Fatal(err)
			}
			writeAt(t, filepath.Join(UpdateStaging(w.dataDir), "build-id"), buildManifestID)
		}, "new build"},
		{"before anything was staged at all", func(t *testing.T, w updateWorld) {}, "old build"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newUpdateWorld(t)
			tt.kill(t, w)

			if _, err := RecoverUpdate(w.dataDir); err != nil {
				t.Fatalf("RecoverUpdate: %v", err)
			}

			got := read(t, filepath.Join(ServerDir(w.dataDir), "valheim_server_Data", "shipped.dat"))
			if got != tt.want {
				t.Errorf("server/ holds %q after recovery, want %q", got, tt.want)
			}
			for _, leftover := range []string{
				StagedServerDir(w.dataDir),
				ServerDir(w.dataDir) + backup.SupersededSuffix,
				UpdateStaging(w.dataDir),
			} {
				if _, err := os.Stat(leftover); !os.IsNotExist(err) {
					t.Errorf("%s survived recovery", filepath.Base(leftover))
				}
			}
			world := filepath.Join(WorldsDir(w.dataDir), WorldsLocalDir, "World.db")
			if got := read(t, world); got != "a world" {
				t.Errorf("recovery changed worlds/: %q", got)
			}
		})
	}
}

// Asserts the staged build is recorded and readable, so an operator looking at a parked
// instance can be told which build the interrupted run was installing.
func TestStagedBuildIDNamesWhatWasBeingInstalled(t *testing.T) {
	w := newUpdateWorld(t)
	if got := StagedBuildID(w.dataDir); got != "" {
		t.Errorf("StagedBuildID with no update in flight = %q, want empty", got)
	}
	if err := StageUpdate(t.Context(), w.dataDir, w.cacheRoot, buildManifestID, nil); err != nil {
		t.Fatal(err)
	}
	if got := StagedBuildID(w.dataDir); got != buildManifestID {
		t.Errorf("StagedBuildID = %q, want %q", got, buildManifestID)
	}
}

// Asserts staging refuses a build the cache cannot vouch for, before it clones anything: the
// directory name is not evidence, the manifest inside it is.
func TestStageUpdateRefusesABuildTheCacheCannotVouchFor(t *testing.T) {
	w := newUpdateWorld(t)

	for _, buildID := range []string{"", "latest", "../escape", "99999999"} {
		if err := StageUpdate(t.Context(), w.dataDir, w.cacheRoot, buildID, nil); err == nil {
			t.Errorf("StageUpdate(%q) succeeded, want a refusal", buildID)
		}
	}
	if _, err := os.Stat(StagedServerDir(w.dataDir)); !os.IsNotExist(err) {
		t.Error("a refused build still staged a clone")
	}
}

// Asserts the modded test is the entrypoint's: Doorstop's library on disk, nothing else.
func TestHasDoorstopFollowsTheEntrypointsTest(t *testing.T) {
	w := newUpdateWorld(t)
	modded, err := HasDoorstop(w.dataDir)
	if err != nil || !modded {
		t.Fatalf("HasDoorstop = %v, %v; want true", modded, err)
	}

	if err := os.Remove(filepath.Join(ServerDir(w.dataDir), "doorstop_libs", "libdoorstop_x64.so")); err != nil {
		t.Fatal(err)
	}
	modded, err = HasDoorstop(w.dataDir)
	if err != nil || modded {
		t.Errorf("HasDoorstop after removing the library = %v, %v; want false", modded, err)
	}
}

// TestOpenConfigDirStaysInsideTheServer asserts the config directory opens when it is a real
// directory, reads as missing when absent, and is refused when the game server replaced it, or
// its parent, with a symlink out of the server tree.
func TestOpenConfigDirStaysInsideTheServer(t *testing.T) {
	outside := t.TempDir()
	tests := []struct {
		name    string
		setup   func(t *testing.T, server string)
		wantErr func(error) bool
	}{
		{"directory", func(t *testing.T, server string) {
			mkdir(t, filepath.Join(server, "BepInEx", "config"))
		}, func(err error) bool { return err == nil }},
		{"missing", func(t *testing.T, server string) {
			mkdir(t, server)
		}, func(err error) bool { return errors.Is(err, fs.ErrNotExist) }},
		{"config symlinked out", func(t *testing.T, server string) {
			mkdir(t, filepath.Join(server, "BepInEx"))
			symlink(t, outside, filepath.Join(server, "BepInEx", "config"))
		}, func(err error) bool { return err != nil && !errors.Is(err, fs.ErrNotExist) }},
		{"BepInEx symlinked out", func(t *testing.T, server string) {
			mkdir(t, filepath.Join(outside, "config"))
			mkdir(t, server)
			symlink(t, outside, filepath.Join(server, "BepInEx"))
		}, func(err error) bool { return err != nil && !errors.Is(err, fs.ErrNotExist) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataDir := t.TempDir()
			tt.setup(t, ServerDir(dataDir))
			dir, err := OpenConfigDir(dataDir)
			if err == nil {
				_ = dir.Close()
			}
			if !tt.wantErr(err) {
				t.Errorf("OpenConfigDir error = %v", err)
			}
		})
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// Asserts a game update keeps the files a person or a mod added under BepInEx and a mod loader
// copied in by hand, without letting any of them replace a file the new server already has.
func TestAddedFilesSurviveTheNewBuild(t *testing.T) {
	w := newUpdateWorld(t)
	server := ServerDir(w.dataDir)
	added := map[string]string{
		"BepInEx/plugins/Loose.dll":           "loose plugin",
		"BepInEx/patchers/Patch/Patch.dll":    "patcher",
		"BepInEx/plugins/Mod/data/state.json": "runtime data",
		"BepInEx/vplus-data/map.dat":          "shared map",
		"doorstop_libs/libdoorstop_x64.so":    "doorstop",
		"doorstop_config.ini":                 "loader settings",
	}
	for name, body := range added {
		writeAt(t, filepath.Join(server, filepath.FromSlash(name)), body)
	}
	writeAt(t, filepath.Join(server, "BepInEx", "plugins", "Mod", "Mod.dll"), "edited by hand")
	writeAt(t, filepath.Join(server, "BepInEx", "LogOutput.log"), "the old boot")
	writeAt(t, filepath.Join(server, "BepInEx", "LogOutput.log.1"), "an older boot")
	writeAt(t, filepath.Join(server, "BepInEx", "cache", "chainloader_typeloader.dat"), "cache")
	writeAt(t, filepath.Join(server, "start-mine.sh"), "outside the mod folders")
	writeAt(t, filepath.Join(server, "BepInEx_backup", "core", "a.dll"), "a copy of the loader")
	symlink(t, t.TempDir(), filepath.Join(server, "BepInEx", "plugins", "Linked"))

	w.stageEverything(t)
	writeAt(t, filepath.Join(StagedServerDir(w.dataDir), "BepInEx", "plugins", "Mod", "Mod.dll"), "shipped")
	carried, err := CarryOver(ServerDir(w.dataDir), StagedServerDir(w.dataDir), nil)
	if err != nil {
		t.Fatalf("CarryOver: %v", err)
	}
	if err := SwapUpdate(w.dataDir); err != nil {
		t.Fatalf("SwapUpdate: %v", err)
	}

	if want := slices.Sorted(maps.Keys(added)); !slices.Equal(carried.Kept, want) {
		t.Errorf("Kept = %v, want %v", carried.Kept, want)
	}
	if want := []string{"BepInEx/plugins/Linked"}; !slices.Equal(carried.Left, want) {
		t.Errorf("Left = %v, want %v", carried.Left, want)
	}
	for name, want := range added {
		if got := read(t, filepath.Join(server, filepath.FromSlash(name))); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := read(t, filepath.Join(server, "BepInEx", "plugins", "Mod", "Mod.dll")); got != "shipped" {
		t.Errorf("Mod.dll = %q, want the file the update placed", got)
	}
	for _, name := range []string{
		"BepInEx/LogOutput.log", "BepInEx/LogOutput.log.1", "BepInEx/cache", "BepInEx/plugins/Linked",
		"start-mine.sh", "BepInEx_backup",
	} {
		if _, err := os.Lstat(filepath.Join(server, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s reached the updated server: %v", name, err)
		}
	}
}

// Asserts what cannot be carried over is named rather than failing the update: a mod loader folder
// that is a link, and a file whose folder is a file on the updated server.
func TestCarryOverNamesWhatItLeavesBehind(t *testing.T) {
	w := newUpdateWorld(t)
	server := ServerDir(w.dataDir)
	if err := os.RemoveAll(filepath.Join(server, "doorstop_libs")); err != nil {
		t.Fatal(err)
	}
	symlink(t, t.TempDir(), filepath.Join(server, "doorstop_libs"))
	writeAt(t, filepath.Join(server, "BepInEx", "plugins", "Foo", "x.dll"), "added")
	w.stageEverything(t)
	writeAt(t, filepath.Join(StagedServerDir(w.dataDir), "BepInEx", "plugins", "Foo"), "shipped")

	carried, err := CarryOver(ServerDir(w.dataDir), StagedServerDir(w.dataDir), nil)
	if err != nil {
		t.Fatalf("CarryOver: %v", err)
	}
	want := []string{"BepInEx/plugins/Foo/x.dll", "doorstop_libs"}
	if len(carried.Kept) != 0 || !slices.Equal(carried.Left, want) {
		t.Errorf("CarryOver = %+v, want only Left %v", carried, want)
	}
}

// Asserts a server without mods has nothing to carry over.
func TestCarryOverOfAServerWithoutModsKeepsNothing(t *testing.T) {
	w := newUpdateWorld(t)
	for _, dir := range []string{"BepInEx", "doorstop_libs"} {
		if err := os.RemoveAll(filepath.Join(ServerDir(w.dataDir), dir)); err != nil {
			t.Fatal(err)
		}
	}
	w.stageEverything(t)
	carried, err := CarryOver(ServerDir(w.dataDir), StagedServerDir(w.dataDir), nil)
	if err != nil || len(carried.Kept) != 0 || len(carried.Left) != 0 {
		t.Errorf("CarryOver = %+v, %v; want nothing", carried, err)
	}
}

// Asserts a server restored from an export, whose server/ holds only its configs and the files
// mods wrote, gets the whole build back with those files laid over it.
func TestARestoredServerKeepsItsFilesOverTheNewBuild(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "instance")
	cacheRoot := filepath.Join(root, "cache")
	cache := filepath.Join(cacheRoot, buildManifestID)
	writeSteamManifest(t, cache)
	writeAt(t, filepath.Join(cache, "valheim_server_Data", "shipped.dat"), "build")
	writeAt(t, filepath.Join(cache, "BepInEx", "config", "shipped.cfg"), "shipped default")

	server := ServerDir(dataDir)
	writeAt(t, filepath.Join(server, "BepInEx", "config", "shipped.cfg"), "the operator's edit")
	writeAt(t, filepath.Join(server, "BepInEx", "plugins", "Mod", "players.json"), "runtime data")
	writeAt(t, filepath.Join(server, "Mod_BotToken.cfg"), "BotToken = secret")
	if err := MarkRestorePending(dataDir); err != nil {
		t.Fatal(err)
	}
	if !RestorePending(dataDir) || !BuildCached(cacheRoot, buildManifestID) {
		t.Fatal("want a pending restore and a cached build")
	}

	if err := StageUpdate(t.Context(), dataDir, cacheRoot, buildManifestID, nil); err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	if err := SaveRestoredFiles(dataDir); err != nil {
		t.Fatalf("SaveRestoredFiles: %v", err)
	}
	if err := ApplyStagedFiles(dataDir); err != nil {
		t.Fatalf("ApplyStagedFiles: %v", err)
	}
	if err := SwapUpdate(dataDir); err != nil {
		t.Fatalf("SwapUpdate: %v", err)
	}
	if err := ClearRestorePending(dataDir); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"valheim_server_Data/shipped.dat":  "build",
		"BepInEx/config/shipped.cfg":       "the operator's edit",
		"BepInEx/plugins/Mod/players.json": "runtime data",
		"Mod_BotToken.cfg":                 "BotToken = secret",
	} {
		if got := read(t, filepath.Join(server, filepath.FromSlash(name))); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if RestorePending(dataDir) {
		t.Error("the restore mark outlived the rebuild")
	}
}

func TestBuildCachedRefusesAnInvalidOrMissingBuild(t *testing.T) {
	cacheRoot := t.TempDir()
	for _, id := range []string{"", "../etc", "123"} {
		if BuildCached(cacheRoot, id) {
			t.Errorf("BuildCached(%q) = true, want false", id)
		}
	}
}

// TestABuildDeletedWhileItIsCopiedIsAnError asserts a copy of a game whose build leaves the cache meanwhile is not
// taken for a complete one.
func TestABuildDeletedWhileItIsCopiedIsAnError(t *testing.T) {
	w := newUpdateWorld(t)
	cached := filepath.Join(w.cacheRoot, buildManifestID)
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip("no cp on this host")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" + cp + " \"$@\" && mv " + cached + " " + cached + ".trash\n"
	if err := os.WriteFile(filepath.Join(dir, "cp"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = CloneBuild(t.Context(), w.cacheRoot, buildManifestID, filepath.Join(t.TempDir(), "server"), nil)
	if err == nil || !strings.Contains(err.Error(), "deleted while it was copied") {
		t.Errorf("CloneBuild = %v, want it to notice", err)
	}
}

// TestOnlyFoldersOfTheServersDiskAreSwapped asserts a server folder that is a link is found out before a rollback
// changes anything, and plain or missing folders pass.
func TestOnlyFoldersOfTheServersDiskAreSwapped(t *testing.T) {
	dataDir := t.TempDir()
	if err := CanSwapNext(dataDir); err != nil {
		t.Errorf("without folders = %v", err)
	}
	if err := os.Mkdir(ServerDir(dataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CanSwapNext(dataDir); err != nil {
		t.Errorf("with a folder = %v", err)
	}
	if err := os.Symlink(t.TempDir(), ParkedModsDir(dataDir)); err != nil {
		t.Fatal(err)
	}
	if err := CanSwapNext(dataDir); err == nil || !strings.Contains(err.Error(), "mods-disabled") {
		t.Errorf("with a link = %v, want it refused", err)
	}
}

// TestASwapKeepsWhatItDoesNotKnow asserts a swap that finds files where it had moved the server's folder away stops
// and deletes none of them.
func TestASwapKeepsWhatItDoesNotKnow(t *testing.T) {
	dataDir := t.TempDir()
	for _, dir := range []string{
		ServerDir(dataDir), ServerDir(NextDir(dataDir)), filepath.Join(replacedDir(dataDir), "server"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(ServerDir(dataDir), "mine.txt")
	if err := os.WriteFile(file, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SwapNext(dataDir); err == nil {
		t.Error("SwapNext over a folder with files succeeded, want an error")
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file is gone: %v", err)
	}
}
