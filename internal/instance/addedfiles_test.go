package instance

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/valminhq/valmin/internal/store"
)

// TestGroupAddedNamesWhatFilesLookLike asserts added files are grouped by the mod, folder or
// loader their names point to, and that a library with only a similar name stays its own mod.
func TestGroupAddedNamesWhatFilesLookLike(t *testing.T) {
	t.Parallel()
	manifests := map[string][]string{
		"RandyKnapp-EpicLoot":   {"BepInEx/plugins/RandyKnapp-EpicLoot/EpicLoot.dll"},
		"ValheimModding-Jotunn": {"BepInEx/plugins/ValheimModding-Jotunn/Jotunn.dll"},
		"Ns-WorldMapTools":      {"BepInEx/plugins/Ns-WorldMapTools/WorldMapTools.dll"},
		"Ns-WorldMapExtra":      {"BepInEx/plugins/Ns-WorldMapExtra/WorldMapExtra.dll"},
		"Ns-TexturePack":        {"BepInEx/plugins/Ns-TexturePack/a.png"},
	}
	tests := []struct {
		name  string
		files []string
		want  []AddedGroup
	}{
		{"nothing", nil, []AddedGroup{}},
		{"a hand-copied loader", []string{"BepInEx/core/BepInEx.dll", "doorstop_libs/libdoorstop_x64.so"}, []AddedGroup{
			{AddedLoader, "", []string{"BepInEx/core/BepInEx.dll", "doorstop_libs/libdoorstop_x64.so"}},
		}},
		{
			"a mod in its own folder",
			[]string{"BepInEx/plugins/Arena/Arena.dll", "BepInEx/plugins/Arena/data/x.json"},
			[]AddedGroup{
				{AddedMod, "Arena", []string{"BepInEx/plugins/Arena/Arena.dll", "BepInEx/plugins/Arena/data/x.json"}},
			},
		},
		{
			"a loose library with the files named after it",
			[]string{"BepInEx/plugins/Nordic.English.json", "BepInEx/plugins/Nordic.dll", "BepInEx/plugins/Nordic.pdb"},
			[]AddedGroup{{AddedMod, "Nordic", []string{
				"BepInEx/plugins/Nordic.English.json", "BepInEx/plugins/Nordic.dll", "BepInEx/plugins/Nordic.pdb",
			}}},
		},
		{
			"a patcher",
			[]string{"BepInEx/patchers/Patch.dll"},
			[]AddedGroup{{AddedMod, "Patch", []string{"BepInEx/patchers/Patch.dll"}}},
		},
		{
			"data in an installed mod's folder",
			[]string{"BepInEx/plugins/RandyKnapp-EpicLoot/state.json"},
			[]AddedGroup{
				{AddedModFiles, "RandyKnapp-EpicLoot", []string{"BepInEx/plugins/RandyKnapp-EpicLoot/state.json"}},
			},
		},
		{
			"data in a folder of a mod without a library",
			[]string{"BepInEx/plugins/Ns-TexturePack/b.png"},
			[]AddedGroup{{AddedModFiles, "Ns-TexturePack", []string{"BepInEx/plugins/Ns-TexturePack/b.png"}}},
		},
		{
			"data in a folder with a similar name",
			[]string{"BepInEx/epicloot-data/bounties.json"},
			[]AddedGroup{{AddedModFiles, "RandyKnapp-EpicLoot", []string{"BepInEx/epicloot-data/bounties.json"}}},
		},
		{
			"a similar name two mods share",
			[]string{"BepInEx/WorldMap/map.dat"},
			[]AddedGroup{{AddedOther, "WorldMap", []string{"BepInEx/WorldMap/map.dat"}}},
		},
		{
			"a name too short to be similar",
			[]string{"BepInEx/Loot/x.json"},
			[]AddedGroup{{AddedOther, "Loot", []string{"BepInEx/Loot/x.json"}}},
		},
		{
			"a library with only a similar name",
			[]string{"BepInEx/plugins/JotunnExtras/JotunnExtras.dll"},
			[]AddedGroup{{AddedMod, "JotunnExtras", []string{"BepInEx/plugins/JotunnExtras/JotunnExtras.dll"}}},
		},
		{"files at the server root", []string{"backup/a.txt", "backup/b.txt", "start.sh"}, []AddedGroup{
			{AddedOther, "backup", []string{"backup/a.txt", "backup/b.txt"}},
			{AddedOther, "start.sh", []string{"start.sh"}},
		}},
		{"a root folder named like the loader", []string{"BepInEx_backup/core/a.dll"}, []AddedGroup{
			{AddedOther, "BepInEx_backup", []string{"BepInEx_backup/core/a.dll"}},
		}},
		{"a file whose name is only an extension", []string{"BepInEx/plugins/.gitkeep"}, []AddedGroup{
			{AddedOther, ".gitkeep", []string{"BepInEx/plugins/.gitkeep"}},
		}},
		{
			"the order",
			[]string{
				"BepInEx/notes/a",
				"BepInEx/plugins/Zed.dll",
				"BepInEx/plugins/ValheimModding-Jotunn/x",
				"BepInEx/core/a.dll",
			},
			[]AddedGroup{
				{AddedLoader, "", []string{"BepInEx/core/a.dll"}},
				{AddedMod, "Zed", []string{"BepInEx/plugins/Zed.dll"}},
				{AddedModFiles, "ValheimModding-Jotunn", []string{"BepInEx/plugins/ValheimModding-Jotunn/x"}},
				{AddedOther, "notes", []string{"BepInEx/notes/a"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := groupAdded(tt.files, manifests); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("groupAdded(%v) =\n%+v, want\n%+v", tt.files, got, tt.want)
			}
		})
	}
}

// TestFindAddedFilesTellsAddedFilesFromTheGames asserts only files that neither the game build, an
// installed mod nor the panel's own rules account for are reported, and that without the build in
// the cache the files outside BepInEx are said to be unknown rather than guessed.
func TestFindAddedFilesTellsAddedFilesFromTheGames(t *testing.T) {
	root := t.TempDir()
	dataDir, cacheRoot := filepath.Join(root, "instance"), filepath.Join(root, "cache")
	server := ServerDir(dataDir)
	for _, dir := range []string{server, filepath.Join(cacheRoot, buildManifestID)} {
		writeSteamManifest(t, dir)
		writeAt(t, filepath.Join(dir, "valheim_server_Data", "shipped.dat"), "game")
	}
	for _, name := range []string{
		"steamapps/downloading.tmp", "Mod_BotToken.cfg", "start-mine.sh",
		"BepInEx/config/mod.cfg", "BepInEx/LogOutput.log", "BepInEx/cache/x.dat",
		"BepInEx/plugins/Ns-Mod/Mod.dll", "BepInEx/plugins/Loose.dll",
	} {
		writeAt(t, filepath.Join(server, filepath.FromSlash(name)), "x")
	}
	symlink(t, root, filepath.Join(server, "BepInEx", "plugins", "Linked"))
	mods := []store.InstanceMod{{
		FullName:     "Ns-Mod",
		FileManifest: `[{"path":"BepInEx/plugins/Ns-Mod/Mod.dll","sha256":"x"}]`,
	}}

	got, err := FindAddedFiles(dataDir, cacheRoot, mods)
	if err != nil {
		t.Fatal(err)
	}
	link := AddedGroup{AddedOther, "Linked", []string{"BepInEx/plugins/Linked"}}
	want := AddedFiles{
		Kept:         []AddedGroup{{AddedMod, "Loose", []string{"BepInEx/plugins/Loose.dll"}}},
		Removed:      []AddedGroup{link, {AddedOther, "start-mine.sh", []string{"start-mine.sh"}}},
		RemovedKnown: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FindAddedFiles =\n%+v, want\n%+v", got, want)
	}

	got, err = FindAddedFiles(dataDir, filepath.Join(root, "empty"), mods)
	if err != nil {
		t.Fatal(err)
	}
	want.Removed, want.RemovedKnown = []AddedGroup{link}, false
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FindAddedFiles without the cached build =\n%+v, want\n%+v", got, want)
	}
}
