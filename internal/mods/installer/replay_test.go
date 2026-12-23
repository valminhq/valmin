package installer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestReplayPlacesAKeptConfig: a kept entry carries the shipped hash, so a replay finds its
// bytes in the archive like any written file.
func TestReplayPlacesAKeptConfig(t *testing.T) {
	extracted := server(t, map[string]string{"config/thing.cfg": "shipped", "Thing.dll": "dll"})
	manifest := []ManifestEntry{
		{Path: "BepInEx/config/thing.cfg", SHA256: hashOf("shipped"), Kept: true},
		{Path: "BepInEx/plugins/Ns-Thing/Thing.dll", SHA256: hashOf("dll")},
	}
	dest := t.TempDir()
	if err := Replay(manifest, extracted, dest); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dest, "BepInEx", "config", "thing.cfg"))
	if err != nil || string(body) != "shipped" {
		t.Errorf("thing.cfg = %q, %v; want the shipped bytes", body, err)
	}
}

// TestModifiedNamesFilesEditedByHand asserts only a file whose bytes differ from the shipped ones
// is named: not an untouched or missing one, nor a config, which updates keep.
func TestModifiedNamesFilesEditedByHand(t *testing.T) {
	root := server(t, map[string]string{
		"BepInEx/plugins/Ns-Thing/Thing.dll":  "dll",
		"BepInEx/plugins/Ns-Thing/words.json": "edited",
		"BepInEx/config/thing.cfg":            "edited",
	})
	manifest := []ManifestEntry{
		{Path: "BepInEx/plugins/Ns-Thing/Thing.dll", SHA256: hashOf("dll")},
		{Path: "BepInEx/plugins/Ns-Thing/words.json", SHA256: hashOf("shipped")},
		{Path: "BepInEx/plugins/Ns-Thing/gone.txt", SHA256: hashOf("gone")},
		{Path: "BepInEx/config/thing.cfg", SHA256: hashOf("shipped")},
	}
	got, err := Modified(manifest, root)
	if want := []string{"BepInEx/plugins/Ns-Thing/words.json"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Modified = %v, %v; want %v", got, err, want)
	}
}
