package instance

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"
	"time"
)

// TestWorldPathRejectsAnythingOutsideWorlds is B5, and it runs before any filesystem call —
// WorldPath is a pure function, so a rejected name never reaches the disk to be checked.
func TestWorldPathRejectsAnythingOutsideWorlds(t *testing.T) {
	const dataDir = "/srv/valmin/instances/abc"

	rejected := []string{
		"..",
		"../server/valheim_server.x86_64",
		"../../../etc/passwd",
		"sub/../../escape",       // clean() resolves this to an escape; a ".." scan alone catches it, a naive prefix check does not
		"a/b/../../../../etc/pw", // several levels, only the last of which escapes
		"",                       // the worlds directory itself is not a file
		".",
		"/",
	}
	for _, name := range rejected {
		if got, err := WorldPath(dataDir, name); !errors.Is(err, ErrOutsideWorlds) {
			t.Errorf("WorldPath(%q) = %q, %v; want ErrOutsideWorlds", name, got, err)
		}
	}

	accepted := map[string]string{
		"adminlist.txt":            "/srv/valmin/instances/abc/worlds/adminlist.txt",
		"worlds_local/Dedi.db":     "/srv/valmin/instances/abc/worlds/worlds_local/Dedi.db",
		"sub/../adminlist.txt":     "/srv/valmin/instances/abc/worlds/adminlist.txt",
		"/etc/passwd":              "/srv/valmin/instances/abc/worlds/etc/passwd", // an absolute name is rooted, not honoured
		"worlds_local/../bans.txt": "/srv/valmin/instances/abc/worlds/bans.txt",
	}
	for name, want := range accepted {
		got, err := WorldPath(dataDir, name)
		if err != nil || got != want {
			t.Errorf("WorldPath(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
}

// TestWriteWorldFileIsAtomic covers the guarantee 06 §4 asks for: the temp file lands in the
// same directory as its target (a rename is only atomic within one filesystem, and worlds/
// is a bind mount), and nothing partial is ever visible under the real name.
func TestWriteWorldFileIsAtomic(t *testing.T) {
	dataDir := t.TempDir()

	if err := WriteWorldFile(dataDir, "adminlist.txt", []byte("first\n")); err != nil {
		t.Fatal(err)
	}
	got, err := ReadWorldFile(dataDir, "adminlist.txt")
	if err != nil || string(got) != "first\n" {
		t.Fatalf("read back = %q, %v; want \"first\\n\"", got, err)
	}

	if err := WriteWorldFile(dataDir, "adminlist.txt", []byte("second\n")); err != nil {
		t.Fatal(err)
	}
	got, _ = ReadWorldFile(dataDir, "adminlist.txt")
	if string(got) != "second\n" {
		t.Errorf("overwrite = %q, want \"second\\n\"", got)
	}

	// No staging file survives a successful write; one that did would eventually be
	// mistaken for content by anything walking worlds/.
	entries, err := os.ReadDir(WorldsDir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".valmin-") {
			t.Errorf("staging file %s left behind after a successful write", e.Name())
		}
	}
}

// TestWriteWorldFileLeavesTheOriginalIntactWhenItCannotPublish is the interrupted-write
// case. The rename is made to fail by making the target a directory, which is the only
// in-process way to reach the failure a crash between fsync and rename produces: the
// original bytes are what a reader still sees, and the partial write never appears under
// the real name.
func TestWriteWorldFileLeavesTheOriginalIntactWhenItCannotPublish(t *testing.T) {
	dataDir := t.TempDir()
	if err := WriteWorldFile(dataDir, "worlds_local/keep.txt", []byte("original\n")); err != nil {
		t.Fatal(err)
	}
	// A directory where the file should go: os.Rename onto it fails, after the write and
	// the fsync have already happened.
	blocked := filepath.Join(WorldsDir(dataDir), "blocked.txt")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := WriteWorldFile(dataDir, "blocked.txt", []byte("replacement\n")); err == nil {
		t.Fatal("a write that cannot be published reported success")
	}
	if got, _ := ReadWorldFile(dataDir, "worlds_local/keep.txt"); string(got) != "original\n" {
		t.Errorf("an unrelated file changed: %q", got)
	}
	entries, err := os.ReadDir(WorldsDir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".valmin-") {
			t.Errorf("staging file %s left behind after a failed write", e.Name())
		}
	}
}

// A failed streamed write must leave the published world unchanged and remove its staging file.
func TestWriteWorldFileFromReaderLeavesTheOriginalIntactOnReadFailure(t *testing.T) {
	dataDir := t.TempDir()
	const name = "worlds_local/keep.db"
	if err := WriteWorldFile(dataDir, name, []byte("original\n")); err != nil {
		t.Fatal(err)
	}

	src := io.MultiReader(strings.NewReader("replacement\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if err := WriteWorldFileFromReader(dataDir, name, src); err == nil {
		t.Fatal("a streamed write with a read failure reported success")
	}
	got, err := ReadWorldFile(dataDir, name)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original\n" {
		t.Errorf("published world = %q, want original bytes", got)
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Join(WorldsDir(dataDir), name)))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".valmin-") {
			t.Errorf("staging file %s left behind after a failed streamed write", entry.Name())
		}
	}
}

// TestReadWorldFileTreatsAMissingFileAsEmpty: the game creates none of 03 §4's lists until
// something writes one, so an absent list must read the same as an empty one.
func TestReadWorldFileTreatsAMissingFileAsEmpty(t *testing.T) {
	got, err := ReadWorldFile(t.TempDir(), "adminlist.txt")
	if err != nil || got != nil {
		t.Errorf("ReadWorldFile of a missing file = %q, %v; want nil, nil", got, err)
	}
}

// TestReadWorldFileRefusesASymlinkThatEscapesWorlds: a running game process can plant a
// symlink under worlds/ pointing anywhere on disk. Reading it back must not follow it to a
// panel-private file outside the instance.
func TestReadWorldFileRefusesASymlinkThatEscapesWorlds(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(WorldsDir(dataDir), instanceDirMode); err != nil {
		t.Fatal(err)
	}

	secret := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(secret, []byte("panel-private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(WorldsDir(dataDir), "adminlist.txt")); err != nil {
		t.Fatal(err)
	}

	got, err := ReadWorldFile(dataDir, "adminlist.txt")
	if got != nil {
		t.Errorf("ReadWorldFile followed an escaping symlink and returned %q", got)
	}
	if err == nil {
		t.Error("ReadWorldFile of an escaping symlink returned no error")
	}
}

// TestReadWorldFileDoesNotBlockOnANamedPipe: a game process can mkfifo a file under worlds/
// with no writer ever attached. Opening it for reading must return promptly and report it as
// not a plain file, rather than hang the caller forever.
func TestReadWorldFileDoesNotBlockOnANamedPipe(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(WorldsDir(dataDir), instanceDirMode); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(WorldsDir(dataDir), "adminlist.txt"), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var got []byte
	var err error
	go func() {
		got, err = ReadWorldFile(dataDir, "adminlist.txt")
		close(done)
	}()

	select {
	case <-done:
		if got != nil {
			t.Errorf("ReadWorldFile of a named pipe returned %q, want nil", got)
		}
		if err == nil {
			t.Error("ReadWorldFile of a named pipe returned no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadWorldFile blocked opening a named pipe with no writer")
	}
}

// TestOnlyTheAuditedHelperWritesFiles is B4 with teeth. 06 §4 requires every write under
// worlds/ to go through one helper; a grep cannot tell which path a given os.WriteFile
// targets, so this is deliberately blunter — no package may reach the filesystem's write
// side at all except the three that have a stated reason to. Adding a fourth means adding a
// line here, which is the review moment this test exists to force.
func TestOnlyTheAuditedHelperWritesFiles(t *testing.T) {
	// path -> why it is allowed to write without going through WriteWorldFile.
	allowed := map[string]string{
		"internal/backup/remotecopy/probe.go":  "writes connection probes to a unique temporary directory outside worlds/",
		"internal/backup/remotecopy/worker.go": "writes backup manifests to temporary files; reads existing archives without changing worlds/",
		"internal/backup/remote/rclone.go":     "checks the operator-owned configuration and temporary token-refresh write access outside worlds/",
		"internal/backup/remote/rcloneconf.go": "appends a remote to the private rclone configuration outside worlds/, atomically via temp+fsync+rename",
		"internal/instance/worlds.go":          "the audited helper itself",
		"internal/instance/reflink.go":         "copies one small file without a name from the game cache or a server's game to a server's folder, outside worlds/",
		"internal/config/verify.go":            "10 §1.2's host-root token and the data.root writability probe, both outside any instance",
		"internal/crypto/masterkey.go":         "10 §3.1's master key at ${data.root}/secret.key, which predates every instance",
		"internal/store/migrate.go":            "the pre-migration database copy in ${data.root}/backups/, outside every instance",
		"internal/backup/archive.go":           "writes archives *out of* worlds/ into ${data.root}/backups/; it only ever reads the worlds tree",
		"internal/backup/restore.go": "the one writer inside worlds/ that is not the helper: it stages a restore into " +
			"worlds_local.new/ and publishes the whole directory with one rename (12 §9.4), so per-file " +
			"temp-and-rename buys nothing, and WriteWorldFile's []byte argument would hold a multi-gigabyte " +
			"world in memory. Every entry path is root-checked against the staging directory first (B5)",
		"internal/api/worlds.go":                      "streams an upload into ${data.root}/staging/ (11 §8.3); the move *into* worlds/ still goes through WriteWorldFile",
		"internal/mods/extract/extract.go":            "writes archive entries into a caller-provided mod staging directory outside worlds/; zip-slip and mode safety are this package's whole job (03 §6.5)",
		"internal/mods/cache/cache.go":                "writes a downloaded zip into cache/thunderstore/ outside worlds/, atomically via .part+rename (03 §6.1)",
		"internal/mods/fsutil/fsutil.go":              "the shared atomic-write helper internal/mods/* uses for small files (temp+fsync+rename, 06 §4); it takes a caller-supplied path and never resolves one itself",
		"internal/mods/installer/apply.go":            "places mod files into server/ and backs up what it displaces, atomically via temp+fsync+rename; server/ is disposable (02 §3) and worlds/ is never a destination — every path is checked against the server root first (ADR-009, 12 §9.4)",
		"internal/instance/control/setup_restore.go":  "writes staged flat config files under data.root/staging/setups/, outside worlds/",
		"internal/instance/control/setup_recovery.go": "writes setup rollback journals under data.root/staging/setups/, outside worlds/",
		"internal/setupblob/blob.go":                  "writes retained package archives under data.root/setups/blobs/, outside worlds/",
		"internal/store/export.go":                    "the installation export's database copy, written to a temporary directory under data.root/exports/",
		"internal/export/export.go":                   "reads the database copy and the master key into an export; it opens files read-only",
		"internal/export/job.go":                      "writes the installation export under data.root/exports/, atomically via .part+rename",
		"internal/export/restore.go":                  "unpacks an export into an empty data root before any panel runs; every entry is written through an os.Root, and only files and directories are accepted",
		"internal/store/storetest/storetest.go":       "test support: copies a migrated database into a test's temporary directory, never under data.root",
		"internal/contracttest/contracttest.go":       "test support: writes the web contract fixtures under web/src/lib/api/contract, never under data.root",
	}
	writers := map[string]bool{"WriteFile": true, "Create": true, "CreateTemp": true, "OpenFile": true}

	root := repoRoot(t)
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if _, ok := allowed[rel]; ok {
			return nil
		}

		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || !writers[sel.Sel.Name] {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" {
				t.Errorf("%s calls os.%s directly; every write under worlds/ goes through "+
					"instance.WriteWorldFile (B4, 06 §4). If this one genuinely cannot, add it to "+
					"this test's allowlist with the reason.", rel, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// repoRoot walks up from the package directory to the module root, so the test does not
// depend on where `go test` was invoked from.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the package directory")
		}
		dir = parent
	}
}

// TestHasWorldFiles asserts only the panel's player lists leave a save directory without a
// world, and any other file, even the game's fallback saves alone, counts as one.
func TestHasWorldFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files []string
		want  bool
	}{
		{name: "no directory", want: false},
		{name: "player lists only", files: []string{"adminlist.txt", "bannedlist.txt"}, want: false},
		{name: "a world", files: []string{"worlds_local/World.db", "worlds_local/World.fwl"}, want: true},
		{name: "fallback saves only", files: []string{"worlds_local/World.db.old"}, want: true},
		{name: "a player list name below the root", files: []string{"worlds_local/adminlist.txt"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dataDir := t.TempDir()
			for _, rel := range tc.files {
				path := filepath.Join(WorldsDir(dataDir), filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := HasWorldFiles(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("HasWorldFiles(%v) = %v, want %v", tc.files, got, tc.want)
			}
		})
	}
}

// TestRemoveWorldStaysInsideTheWorldsDirectory asserts a name that is not a world's own never deletes
// the folder that holds the worlds, and that a planted link is not followed.
func TestRemoveWorldStaysInsideTheWorldsDirectory(t *testing.T) {
	t.Parallel()
	dataDir, outside := t.TempDir(), t.TempDir()
	local := filepath.Join(WorldsDir(dataDir), WorldsLocalDir)
	for _, path := range []string{filepath.Join(local, "Kept", "_main.1.db2"), filepath.Join(outside, "World", "file")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(WorldsDir(dataDir), "linked")); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"", ".", "..", "../Kept", "Kept/_main.1.db2"} {
		if err := RemoveWorld(dataDir, &World{Name: name, Dir: WorldsLocalDir}); !errors.Is(err, ErrOutsideWorlds) {
			t.Errorf("RemoveWorld(%q) = %v, want ErrOutsideWorlds", name, err)
		}
	}
	if err := RemoveWorld(dataDir, &World{Name: "World", Dir: "linked"}); err == nil {
		t.Error("RemoveWorld followed a link out of worlds/")
	}
	for _, path := range []string{filepath.Join(local, "Kept", "_main.1.db2"), filepath.Join(outside, "World", "file")} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was deleted: %v", path, err)
		}
	}
	if err := RemoveWorld(filepath.Join(dataDir, "never-started"), &World{Name: "World"}); err != nil {
		t.Errorf("removing a world from a server that never started = %v, want nil", err)
	}
}

// TestRemoveWorldPassesALinkThatLeadsOut asserts a link the server could not follow either does not
// keep the world beside it from being deleted, and that what it points to stays.
func TestRemoveWorldPassesALinkThatLeadsOut(t *testing.T) {
	t.Parallel()
	dataDir, outside := t.TempDir(), t.TempDir()
	local := filepath.Join(WorldsDir(dataDir), WorldsLocalDir)
	if err := os.MkdirAll(local, 0o750); err != nil {
		t.Fatal(err)
	}
	kept, pair := filepath.Join(outside, "_main.1.db2"), filepath.Join(local, "World.db")
	for _, path := range []string{kept, pair} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(local, "World")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWorld(dataDir, &World{Name: "World", Dir: WorldsLocalDir}); err != nil {
		t.Errorf("RemoveWorld = %v, want nil", err)
	}
	if _, err := os.Stat(pair); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleted pair is still there: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("a file outside worlds/ was deleted: %v", err)
	}
}

// TestRemoveWorldKeepsAFolderThatIsNoWorld asserts a pair that shares its name with the folder the
// server's worlds are in is deleted without them.
func TestRemoveWorldKeepsAFolderThatIsNoWorld(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	kept := filepath.Join(WorldsDir(dataDir), WorldsLocalDir, "World", "_main.1.db2")
	stray := filepath.Join(WorldsDir(dataDir), WorldsLocalDir+".db")
	if err := os.MkdirAll(filepath.Dir(kept), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept, stray} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveWorld(dataDir, &World{Name: WorldsLocalDir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the server's world was deleted: %v", err)
	}
	if _, err := os.Stat(stray); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleted pair is still there: %v", err)
	}
}

// TestHasWorldData asserts only a data file the game would open for the world counts, in either format, and
// not a header alone, another world or a copy kept in a folder.
func TestHasWorldData(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files []string
		want  bool
	}{
		{name: "no directory", want: false},
		{name: "a chosen seed", files: []string{"worlds_local/World.fwl"}, want: false},
		{name: "a pair", files: []string{"worlds_local/World.db", "worlds_local/World.fwl"}, want: true},
		{name: "a folder", files: []string{"worlds_local/World/_main.406.db2", "worlds_local/World/_main.406.ok"}, want: true},
		{name: "a folder without its data", files: []string{"worlds_local/World/_main.406.fwl2"}, want: false},
		{name: "another world", files: []string{"worlds_local/World2.db", "worlds_local/World2/_main.1.db2"}, want: false},
		{name: "a copy the game made", files: []string{"worlds_local/World_backup_20261226-200108.db"}, want: false},
		{name: "a copy moved away", files: []string{"worlds_local/kept/World.db", "kept/World/_main.1.db2"}, want: false},
		{name: "the save before", files: []string{"worlds_local/World.db.old"}, want: false},
		{name: "a file of that name", files: []string{"worlds_local/World"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dataDir := t.TempDir()
			for _, rel := range tc.files {
				path := filepath.Join(WorldsDir(dataDir), filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := HasWorldData(dataDir, "World")
			if err != nil || got != tc.want {
				t.Errorf("HasWorldData(%v) = %v, %v, want %v", tc.files, got, err, tc.want)
			}
		})
	}
	if _, err := HasWorldData(t.TempDir(), "../World"); err == nil {
		t.Error("a name that leads out of the folder was accepted")
	}
}
