package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tarEntry is one member of a hand-built archive, so a test can write a name and a type the
// panel's own Archive would never produce.
type tarEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
}

// buildArchive writes entries as a gzipped tar and returns its path.
func buildArchive(t *testing.T, entries []tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typeflag := e.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		hdr := &tar.Header{
			Name: e.name, Mode: 0o664, Typeflag: typeflag,
			Size: int64(len(e.body)), Linkname: e.linkname,
		}
		if typeflag == tar.TypeDir {
			hdr.Mode, hdr.Size = 0o775, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestExtractKeepsFileDates asserts a restored file has the date it was archived with: the game picks
// between two copies of a world by date.
func TestExtractKeepsFileDates(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	rel := filepath.Join("worlds_local", "Midgard", "_main.7.db2")
	saved := time.Date(2026, 12, 17, 20, 15, 42, 0, time.UTC)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(src, rel)), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, rel), []byte("world"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(src, rel), saved, saved); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.gz")
	if _, err := Archive(src, archive); err != nil {
		t.Fatalf("Archive: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "staged")
	if err := Extract(archive, "worlds_local", dest); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	fi, err := os.Stat(filepath.Join(dest, "Midgard", "_main.7.db2"))
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(saved) {
		t.Errorf("restored file is dated %s, want %s", fi.ModTime().UTC(), saved)
	}
}

// TestExtractDatesAnUndatedEntryNow asserts an entry that carries no date is not dated 1970, which
// would make it the oldest copy of its world.
func TestExtractDatesAnUndatedEntryNow(t *testing.T) {
	t.Parallel()
	archive := buildArchive(t, []tarEntry{{name: "worlds_local/World.db", body: "world"}})
	dest := filepath.Join(t.TempDir(), "staged")
	started := time.Now().Add(-time.Minute)
	if err := Extract(archive, "worlds_local", dest); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	fi, err := os.Stat(filepath.Join(dest, "World.db"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.ModTime().Before(started) {
		t.Errorf("an undated entry is dated %s, want the time it was extracted", fi.ModTime().UTC())
	}
}

// Asserts Extract takes the prefixed subtree and only that subtree, with the prefix stripped.
func TestExtractTakesOnlyThePrefixedSubtree(t *testing.T) {
	archive := buildArchive(t, []tarEntry{
		{name: "worlds_local/", typeflag: tar.TypeDir},
		{name: "worlds_local/World.db", body: "save"},
		{name: "worlds_local/nested/extra.txt", body: "deeper"},
		{name: "adminlist.txt", body: "not part of the world"},
	})
	dest := filepath.Join(t.TempDir(), "worlds_local.new")

	if err := Extract(archive, "worlds_local", dest); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got := readFile(t, filepath.Join(dest, "World.db")); got != "save" {
		t.Errorf("World.db = %q, want %q", got, "save")
	}
	if got := readFile(t, filepath.Join(dest, "nested", "extra.txt")); got != "deeper" {
		t.Errorf("nested/extra.txt = %q, want %q", got, "deeper")
	}
	if _, err := os.Stat(filepath.Join(dest, "adminlist.txt")); !os.IsNotExist(err) {
		t.Error("an entry outside the prefix was extracted")
	}
}

// Asserts an entry that would resolve outside the destination is refused, whichever way it
// spells the escape (B5).
func TestExtractRefusesAnEntryThatEscapesTheDestination(t *testing.T) {
	for _, name := range []string{
		"worlds_local/../../escaped.db",
		"worlds_local/a/../../../escaped.db",
	} {
		t.Run(name, func(t *testing.T) {
			archive := buildArchive(t, []tarEntry{{name: name, body: "hostile"}})
			dest := filepath.Join(t.TempDir(), "staged")

			err := Extract(archive, "worlds_local", dest)
			if !errors.Is(err, ErrUnsafeEntry) {
				t.Fatalf("Extract = %v, want ErrUnsafeEntry", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "escaped.db")); !os.IsNotExist(err) {
				t.Error("the entry landed outside the destination anyway")
			}
		})
	}
}

// Asserts a symlink entry is refused rather than followed: a link inside the staged world
// would be renamed into worlds/ and read by the server (B5).
func TestExtractRefusesASymlinkEntry(t *testing.T) {
	archive := buildArchive(t, []tarEntry{
		{name: "worlds_local/World.db", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"},
	})

	err := Extract(archive, "worlds_local", filepath.Join(t.TempDir(), "staged"))
	if !errors.Is(err, ErrUnsafeEntry) {
		t.Fatalf("Extract = %v, want ErrUnsafeEntry", err)
	}
}

// Asserts a truncated archive is refused rather than extracted as far as it reads.
func TestExtractRefusesATruncatedArchive(t *testing.T) {
	archive := buildArchive(t, []tarEntry{
		{name: "worlds_local/World.db", body: strings.Repeat("save data ", 500)},
	})
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, data[:len(data)/2], 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Extract(archive, "worlds_local", filepath.Join(t.TempDir(), "staged")); err == nil {
		t.Fatal("Extract accepted a truncated archive")
	}
}

// worldsWith builds a worlds directory holding the named directories, each with a marker file
// naming it, so a swap can be told apart from a copy.
func worldsWith(t *testing.T, names ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range names {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "marker"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// marker reports which directory ended up under the live name, by the marker the fixture
// wrote into it.
func marker(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "worlds_local", "marker"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Asserts Swap publishes the staged world and leaves neither of the other two behind.
func TestSwapPublishesTheStagedWorld(t *testing.T) {
	root := worldsWith(t, "worlds_local", "worlds_local.new")

	if err := Swap(filepath.Join(root, "worlds_local")); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if got := marker(t, root); got != "worlds_local.new" {
		t.Errorf("worlds_local holds %q, want the staged world", got)
	}
	for _, leftover := range []string{"worlds_local.new", "worlds_local.old"} {
		if _, err := os.Stat(filepath.Join(root, leftover)); !os.IsNotExist(err) {
			t.Errorf("%s survived the swap", leftover)
		}
	}
}

// Asserts a restore into an instance that has no world yet still publishes: there is nothing
// to set aside, which is not a failure.
func TestSwapPublishesWhenThereIsNoWorldToDisplace(t *testing.T) {
	root := worldsWith(t, "worlds_local.new")

	if err := Swap(filepath.Join(root, "worlds_local")); err != nil {
		t.Fatalf("Swap: %v", err)
	}
	if got := marker(t, root); got != "worlds_local.new" {
		t.Errorf("worlds_local holds %q, want the staged world", got)
	}
}

// TestSwapPutsTheWorldBackWhenItCannotPublish asserts a swap with nothing to publish leaves the live tree
// where it was.
func TestSwapPutsTheWorldBackWhenItCannotPublish(t *testing.T) {
	root := worldsWith(t, "worlds_local")

	if err := Swap(filepath.Join(root, "worlds_local")); err == nil || errors.Is(err, ErrSupersededLeft) {
		t.Fatalf("Swap = %v, want a failure to publish", err)
	}
	if got := marker(t, root); got != "worlds_local" {
		t.Errorf("worlds_local holds %q, want the tree that was there", got)
	}
}

// keptFixture lays out a superseded and a staged worlds_local for the keeping swaps: the
// superseded tree, under old, holds auto-saves and an ordinary world, and the staged tree holds
// its own copy of one of those auto-saves.
func keptFixture(t *testing.T, old string) string {
	t.Helper()
	root := worldsWith(t, old, "worlds_local.new")
	write := func(rel, content string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o775); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(old+"/W_backup_auto-20260913-204651/_main.1.db2", "live auto")
	write(old+"/W_backup_auto-20260903073824.db", "live pre-1.0 auto")
	write(old+"/W_backup_auto-20260914-000000/_main.2.db2", "live copy")
	write(old+"/Other/_main.3.db2", "live world")
	write("worlds_local.new/W_backup_auto-20260914-000000/_main.2.db2", "staged copy")
	return root
}

// assertKept checks the live tree carries the live auto-saves, keeps the staged copy on a name
// clash, and has not taken the ordinary world from the superseded tree.
func assertKept(t *testing.T, root string) {
	t.Helper()
	live := filepath.Join(root, "worlds_local")
	for rel, want := range map[string]string{
		"W_backup_auto-20260913-204651/_main.1.db2": "live auto",
		"W_backup_auto-20260903073824.db":           "live pre-1.0 auto",
		"W_backup_auto-20260914-000000/_main.2.db2": "staged copy",
		"marker": "worlds_local.new",
	} {
		if got := readFile(t, filepath.Join(live, rel)); got != want {
			t.Errorf("%s holds %q, want %q", rel, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(live, "Other")); !os.IsNotExist(err) {
		t.Error("an ordinary world was carried over from the superseded tree")
	}
	if _, err := os.Stat(live + SupersededSuffix); !os.IsNotExist(err) {
		t.Error("the superseded tree survived")
	}
}

// Asserts SwapKeeping publishes the staged world and carries the kept entries across.
func TestSwapKeepingCarriesTheGamesOwnBackups(t *testing.T) {
	root := keptFixture(t, "worlds_local")

	if err := SwapKeeping(filepath.Join(root, "worlds_local"), IsAutoSave); err != nil {
		t.Fatalf("SwapKeeping: %v", err)
	}
	assertKept(t, root)
}

// Asserts recovery carries the kept entries in both states where it removes the superseded
// tree.
func TestRecoverSwapKeepingCarriesTheGamesOwnBackups(t *testing.T) {
	tests := []struct {
		name string
		// published means the second rename landed and only the cleanup was lost.
		published bool
	}{
		{"after the second rename", true},
		{"between the renames", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := keptFixture(t, "worlds_local.old")
			live := filepath.Join(root, "worlds_local")
			if tt.published {
				if err := os.Rename(live+StagedSuffix, live); err != nil {
					t.Fatal(err)
				}
			} else if err := MarkStaged(live); err != nil {
				t.Fatal(err)
			}

			if _, err := RecoverSwapKeeping(live, IsAutoSave); err != nil {
				t.Fatalf("RecoverSwapKeeping: %v", err)
			}
			assertKept(t, root)
		})
	}
}

// Asserts every state the two renames can be interrupted in resolves to exactly one world
// under the live name, and to the right one (12 §9.4).
func TestRecoverSwapResolvesEveryInterruptedState(t *testing.T) {
	// staged says the fixture's `.new` tree finished staging, which is what its stager records
	// and what recovery acts on. A row without it is a staging a crash cut in half.
	tests := []struct {
		name    string
		present []string
		staged  bool
		want    string
	}{
		{"before either rename", []string{"worlds_local", "worlds_local.new"}, true, "worlds_local"},
		{"between the renames", []string{"worlds_local.old", "worlds_local.new"}, true, "worlds_local.new"},
		{"after the second rename", []string{"worlds_local", "worlds_local.old"}, false, "worlds_local"},
		{"staged world lost", []string{"worlds_local.old"}, false, "worlds_local.old"},
		{"nothing was in progress", []string{"worlds_local"}, false, "worlds_local"},
		// The staging never finished, so the world that was set aside comes back rather than
		// a half-written tree being published over it.
		{"staging cut in half", []string{"worlds_local.old", "worlds_local.new"}, false, "worlds_local.old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := worldsWith(t, tt.present...)
			if tt.staged {
				if err := MarkStaged(filepath.Join(root, "worlds_local")); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := RecoverSwap(filepath.Join(root, "worlds_local")); err != nil {
				t.Fatalf("RecoverSwap: %v", err)
			}
			if got := marker(t, root); got != tt.want {
				t.Errorf("worlds_local holds %q, want %q", got, tt.want)
			}
			for _, leftover := range []string{"worlds_local.new", "worlds_local.old"} {
				if _, err := os.Stat(filepath.Join(root, leftover)); !os.IsNotExist(err) {
					t.Errorf("%s survived recovery", leftover)
				}
			}
		})
	}
}

// Asserts recovery over a worlds directory with no restore in flight touches nothing and
// reports no error, since the sweep runs for every interrupted restore regardless of how far
// it got.
func TestRecoverSwapIsANoOpWhenNothingIsThere(t *testing.T) {
	root := t.TempDir()

	action, err := RecoverSwap(filepath.Join(root, "worlds_local"))
	if err != nil {
		t.Fatalf("RecoverSwap: %v", err)
	}
	if action == "" {
		t.Error("RecoverSwap reported nothing about what it did")
	}
}

// A restore or clone into an instance that has no world yet has no live directory before
// extraction starts, so a crash in the middle of one leaves a staged tree that is present,
// incomplete, and — by directory existence alone — indistinguishable from a finished one.
// Publishing it hands the server a truncated world and reports a recovery.
func TestRecoverSwapRefusesAStagingItCannotShowIsComplete(t *testing.T) {
	root := worldsWith(t, "worlds_local.new")
	live := filepath.Join(root, "worlds_local")

	action, err := RecoverSwap(live)
	if err != nil {
		t.Fatalf("RecoverSwap: %v", err)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Errorf("a staging nothing marked complete was published as the world (%q)", action)
	}
	if _, err := os.Stat(live + StagedSuffix); !os.IsNotExist(err) {
		t.Error("the unfinished staging survived recovery")
	}
}

// TestAStagingThatCannotBeFlushedIsNotMarkedComplete asserts a staged tree says it is complete, which lets
// recovery publish it, only once its files are on the disk.
func TestAStagingThatCannotBeFlushedIsNotMarkedComplete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the flush cannot be made to fail")
	}
	live := filepath.Join(worldsWith(t, "worlds_local.new"), "worlds_local")
	if err := os.Chmod(live+StagedSuffix, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(live+StagedSuffix, 0o775) })

	if err := MarkStaged(live); err == nil {
		t.Error("MarkStaged of a tree that could not be flushed = nil, want an error")
	}
	if StagedIsComplete(live) {
		t.Error("the staging says it is complete")
	}
}

// The same directory shape, with the marker its stager writes once the tree holds a complete
// world, is the one state in which publishing is right: the first rename landed, so the
// operator's choice is already the only world there is.
func TestRecoverSwapCompletesAStagingThatSaysItIsComplete(t *testing.T) {
	root := worldsWith(t, "worlds_local.old", "worlds_local.new")
	live := filepath.Join(root, "worlds_local")
	if err := MarkStaged(live); err != nil {
		t.Fatal(err)
	}

	if _, err := RecoverSwap(live); err != nil {
		t.Fatalf("RecoverSwap: %v", err)
	}
	if got := marker(t, root); got != "worlds_local.new" {
		t.Errorf("worlds_local holds %q, want the staged world", got)
	}
	if _, err := os.Stat(stagedComplete(live)); !os.IsNotExist(err) {
		t.Error("the completion marker outlived the staging it described")
	}
}

// A staging cannot vouch for itself. The marker is a sibling of the staged directory and never
// a file inside it, because extraction writes inside it: an archive of a world that a crash
// left carrying such a file would otherwise arrive pre-marked (B5).
func TestAFileInsideTheStagingIsNotAClaim(t *testing.T) {
	root := worldsWith(t, "worlds_local.new")
	live := filepath.Join(root, "worlds_local")
	for _, name := range []string{".complete", ".valmin-staged", "worlds_local.new.complete"} {
		if err := os.WriteFile(filepath.Join(live+StagedSuffix, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := RecoverSwap(live); err != nil {
		t.Fatalf("RecoverSwap: %v", err)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Error("a staging that marked itself was published as the world")
	}
}

// DiscardStaged removes the marker before the tree, so a crash inside the removal cannot leave
// a half-removed staging that still claims to be complete.
func TestDiscardStagedDropsTheClaimBeforeTheTree(t *testing.T) {
	root := worldsWith(t, "worlds_local.new")
	live := filepath.Join(root, "worlds_local")
	if err := MarkStaged(live); err != nil {
		t.Fatal(err)
	}
	if err := DiscardStaged(live); err != nil {
		t.Fatalf("DiscardStaged: %v", err)
	}
	if _, err := os.Stat(live + StagedSuffix); !os.IsNotExist(err) {
		t.Error("the staged tree survived")
	}
}

// TestFinishSwapNeedsACompleteStaging asserts a decided swap is finished only with a staged world marked complete,
// and otherwise fails without touching either world.
func TestFinishSwapNeedsACompleteStaging(t *testing.T) {
	for _, complete := range []bool{true, false} {
		live := filepath.Join(t.TempDir(), "worlds_local")
		for dir, content := range map[string]string{live: "old", live + StagedSuffix: "new"} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "World.db"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want := "old"
		if complete {
			want = "new"
			if err := MarkStaged(live); err != nil {
				t.Fatal(err)
			}
		}
		if err := FinishSwap(live, nil); (err == nil) != complete {
			t.Errorf("FinishSwap with complete %v = %v", complete, err)
		}
		if got, err := os.ReadFile(filepath.Join(live, "World.db")); err != nil || string(got) != want {
			t.Errorf("world with complete %v = %q, %v, want %q", complete, got, err, want)
		}
		if _, err := os.Stat(live + StagedSuffix); (err == nil) == complete {
			t.Errorf("staged world with complete %v: %v", complete, err)
		}
	}
}
