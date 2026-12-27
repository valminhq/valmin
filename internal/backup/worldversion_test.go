package backup

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// stating returns a world file that states version after skip bytes, with more behind it.
func stating(skip int, version uint32) string {
	return string(binary.LittleEndian.AppendUint32(make([]byte, skip), version)) + "the rest"
}

// savedirOf writes files under a new directory.
func savedirOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestWorldVersionIsTheHighestTheWorldStates asserts an archive and a save directory give the same
// answer, whichever format the world is in and whatever lies beside it.
func TestWorldVersionIsTheHighestTheWorldStates(t *testing.T) {
	t.Parallel()
	const dir = "worlds_local/Builders/"
	for name, tt := range map[string]struct {
		files map[string]string
		want  int
	}{
		"a 1.0 save":          {map[string]string{dir + "_main.406.ok": stating(0, 42)}, 42},
		"a 1.0 header alone":  {map[string]string{dir + "_main.406.fwl2": stating(4, 41)}, 41},
		"a world before 1.0":  {map[string]string{"worlds_local/Builders.fwl": stating(4, 37)}, 37},
		"in the older folder": {map[string]string{"worlds/Builders.fwl": stating(4, 29)}, 29},
		"a newer copy put aside": {map[string]string{
			"worlds_local/Builders.fwl":              stating(4, 37),
			"worlds_local/old/Builders/_main.406.ok": stating(0, 42), "worlds/Builders.fwl": stating(4, 41),
		}, 37},
		"an empty save folder": {map[string]string{"worlds_local/adminlist.txt": "// admins"}, 0},
		"several saves": {map[string]string{
			dir + "_main.9.ok": stating(0, 43), dir + "_main.406.ok": stating(0, 42), dir + "_main.407.fwl2": "",
		}, 43},
		"both formats": {map[string]string{
			dir + "_main.406.ok": stating(0, 42), "worlds_local/Builders.fwl": stating(4, 37),
		}, 42},
		"other worlds and rolling saves": {map[string]string{
			dir + "_main.406.ok": stating(0, 41),
			"worlds_local/Builders_backup_auto-20261016-132557/_main.500.ok": stating(0, 42),
			"worlds_local/Builders_backup_auto-20261016132557.fwl":           stating(4, 42),
			"worlds_local/Other/_main.1.ok":                                  stating(0, 42),
		}, 41},
		"files that state none": {map[string]string{
			dir + "_main.406.db2": stating(0, 42), dir + "_main.406.ok": "\x2a\x00\x00", dir + "note.ok": stating(0, 42),
			"worlds_local/Builders.db": stating(4, 42), "worlds_local/Builders.fwl": "",
		}, 0},
		"a damaged file": {map[string]string{
			dir + "_main.406.ok": stating(0, 0xffffffff), dir + "_main.406.fwl2": stating(4, 42),
		}, 42},
	} {
		got, err := ArchiveWorldVersion(t.Context(), archiveOf(t, tt.files), "Builders")
		if err != nil || got != tt.want {
			t.Errorf("%s: ArchiveWorldVersion = %d, %v, want %d", name, got, err, tt.want)
		}
		got, err = SavedWorldVersion(savedirOf(t, tt.files), "Builders")
		if err != nil || got != tt.want {
			t.Errorf("%s: SavedWorldVersion = %d, %v, want %d", name, got, err, tt.want)
		}
	}
}

// TestSavedWorldVersionFollowsALinkedSaveDirectory asserts a save directory that is a link is read as
// the archive of it is, and that a link inside it is not followed.
func TestSavedWorldVersionFollowsALinkedSaveDirectory(t *testing.T) {
	t.Parallel()
	saves := savedirOf(t, map[string]string{"worlds_local/Builders/_main.1.ok": stating(0, 42)})
	link := filepath.Join(t.TempDir(), "worlds")
	if err := os.Symlink(saves, link); err != nil {
		t.Fatal(err)
	}
	if got, err := SavedWorldVersion(link, "Builders"); err != nil || got != 42 {
		t.Errorf("SavedWorldVersion of a linked directory = %d, %v, want 42", got, err)
	}
	inside := savedirOf(t, map[string]string{"worlds_local/aside.fwl": stating(4, 37)})
	if err := os.Symlink("aside.fwl", filepath.Join(inside, "worlds_local", "Builders.fwl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(saves, "worlds_local", "Builders"),
		filepath.Join(inside, "worlds_local", "Builders")); err != nil {
		t.Fatal(err)
	}
	if got, err := SavedWorldVersion(inside, "Builders"); err != nil || got != 0 {
		t.Errorf("SavedWorldVersion through a link inside = %d, %v, want 0", got, err)
	}
}

// TestWorldVersionNeedsAReadableArchive asserts a damaged or missing archive and an ended context are
// errors rather than a world without a version, and that a missing save directory holds no world.
func TestWorldVersionNeedsAReadableArchive(t *testing.T) {
	t.Parallel()
	whole := archiveOf(t, measuredWorld(t, 42))
	raw, err := os.ReadFile(whole)
	if err != nil {
		t.Fatal(err)
	}
	cut := filepath.Join(t.TempDir(), "cut.tar.gz")
	if err := os.WriteFile(cut, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{cut, filepath.Join(t.TempDir(), "gone.tar.gz")} {
		got, err := ArchiveWorldVersion(t.Context(), path, "Builders")
		if !errors.Is(err, ErrArchiveUnreadable) || got != 0 {
			t.Errorf("ArchiveWorldVersion(%s) = %d, %v, want ErrArchiveUnreadable", filepath.Base(path), got, err)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ArchiveWorldVersion(ended, whole, "Builders"); !errors.Is(err, context.Canceled) {
		t.Errorf("ArchiveWorldVersion with an ended context = %v, want context.Canceled", err)
	}
	if got, err := SavedWorldVersion(filepath.Join(t.TempDir(), "gone"), "Builders"); err != nil || got != 0 {
		t.Errorf("SavedWorldVersion without a directory = %d, %v, want 0", got, err)
	}
}

// TestVerifyStatesTheWorldVersion asserts the verified archive carries its world's version, and that
// reading it takes nothing away from the world check.
func TestVerifyStatesTheWorldVersion(t *testing.T) {
	t.Parallel()
	for _, version := range []int32{41, 42, 43} {
		got, err := Verify(archiveOf(t, measuredWorld(t, version)), "Builders")
		if err != nil || got.WorldVersion != int(version) || len(got.Attention) != 0 {
			t.Errorf("Verify(version %d) = %+v, %v", version, got, err)
		}
	}
}

// TestWorldCheckFlagsAWorldHeldTwice asserts a world in both formats is pointed out, whether or not its
// version can be checked, and half of an old pair is not.
func TestWorldCheckFlagsAWorldHeldTwice(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		version int32
		beside  map[string]string
		want    bool
	}{
		"a whole pair beside the folder":   {42, map[string]string{"Builders.db": "db", "Builders.fwl": "fwl"}, true},
		"beside a world of another format": {43, map[string]string{"Builders.db": "db", "Builders.fwl": "fwl"}, true},
		"a header without its data":        {42, map[string]string{"Builders.fwl": "fwl"}, false},
		"data without its header":          {42, map[string]string{"Builders.db": "db"}, false},
		"a pair put aside":                 {42, map[string]string{"Backup/Builders.db": "db", "Backup/Builders.fwl": "fwl"}, false},
		"another world's pair":             {42, map[string]string{"Other.db": "db", "Other.fwl": "fwl"}, false},
		"the copy the game renamed":        {42, map[string]string{"Builders_backup_1.db": "db", "Builders_backup_1.fwl": "fwl"}, false},
	} {
		world := measuredWorld(t, tt.version)
		for file, body := range tt.beside {
			world["worlds_local/"+file] = body
		}
		got, err := Verify(archiveOf(t, world), "Builders")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if flagged := len(got.Attention) == 1 && got.Attention[0].Code == AttentionTwoLayouts; flagged != tt.want {
			t.Errorf("%s: attention = %+v, want two_layouts %v", name, got.Attention, tt.want)
		}
	}
}
