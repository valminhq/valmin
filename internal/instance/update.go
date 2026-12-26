package instance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/store"
)

// serverDirName is the disposable game tree a update replaces wholesale (02 §3, 08 §4.1).
const serverDirName = "server"

// ConfigDir is where BepInEx writes plugin settings, slash-separated and relative to ServerDir.
const ConfigDir = "BepInEx/config"

// ServerDir is the instance's game installation.
func ServerDir(dataDir string) string { return filepath.Join(dataDir, serverDirName) }

// OpenConfigDir opens the config directory through the server directory, so every path below
// it, the directory itself included, resolves inside the server tree. The game server can
// write that tree, and a symlink it plants cannot lead the panel out of it. A missing
// directory is an error wrapping fs.ErrNotExist. The caller closes the root.
func OpenConfigDir(dataDir string) (*os.Root, error) {
	server, err := os.OpenRoot(ServerDir(dataDir))
	if err != nil {
		return nil, fmt.Errorf("open server directory: %w", err)
	}
	defer func() { _ = server.Close() }()
	dir, err := server.OpenRoot(filepath.FromSlash(ConfigDir))
	if err != nil {
		return nil, fmt.Errorf("open config directory: %w", err)
	}
	return dir, nil
}

// ParkedModsDir is where a disabled mod's files wait, one directory per package, at the paths
// they had under server/ (Q37). It is beside server/ rather than in it: the game container
// never mounts it, so BepInEx cannot load from it, and a game update's replacement of server/
// leaves it alone.
func ParkedModsDir(dataDir string) string { return filepath.Join(dataDir, "mods-disabled") }

// StagedServerDir is the replacement tree an update builds beside the live one. Its suffix is
// the one a restore stages a world under, because the swap that publishes it is the same.
func StagedServerDir(dataDir string) string { return ServerDir(dataDir) + backup.StagedSuffix }

// UpdateStaging holds what an update gathers before it publishes anything: the build it is
// installing, and the files that have to survive the new clone. Outside server/, because
// server/ is what gets replaced (ADR-138).
func UpdateStaging(dataDir string) string { return filepath.Join(dataDir, ".game-update") }

// UpdateReplayDir is where the caller gathers package files and user configs, in the order it
// wants them applied.
func UpdateReplayDir(dataDir string) string { return filepath.Join(UpdateStaging(dataDir), "files") }

// buildIDFile records which build the staged tree is, so recovery can say what it is looking
// at rather than infer it.
const buildIDFile = "build-id"

// HasDoorstop reports whether the instance is modded, by the same filesystem test the
// container entrypoint uses (ADR-107). The installed-mods table answers a different question:
// a framework placed by hand is still one an update will replace.
func HasDoorstop(dataDir string) (bool, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return false, fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()

	info, err := root.Stat("server/doorstop_libs/libdoorstop_x64.so")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check Doorstop: %w", err)
	}
	return info.Mode().IsRegular(), nil
}

// StageUpdate clones the cached build into server.new, beside the live tree and on the same
// filesystem so publishing it is a rename. It leaves server/ untouched.
//
// StagedServerDir is what the caller then verifies the ownership of, the same seam
// provisioning uses: the clone happens here, A4's uid assertion belongs to the job. report receives the
// percentage copied, as CloneWithProgress has it.
func StageUpdate(ctx context.Context, dataDir, cacheRoot, buildID string, report func(pct int)) error {
	if _, err := validSteamBuild(buildID); err != nil {
		return err
	}
	if _, err := cachedBuildID(filepath.Join(cacheRoot, buildID), buildID); err != nil {
		return err
	}

	// Not a bare RemoveAll: a previous attempt's completion marker is a sibling of this tree,
	// and one left behind would let a clone this crashes inside be published (ADR-177).
	if err := backup.DiscardStaged(ServerDir(dataDir)); err != nil {
		return fmt.Errorf("clear the staged server: %w", err)
	}
	if err := CloneBuild(ctx, cacheRoot, buildID, StagedServerDir(dataDir), report); err != nil {
		return err
	}

	if err := fsutil.MkdirAllExact(UpdateStaging(dataDir)); err != nil {
		return fmt.Errorf("create update staging: %w", err)
	}
	marker := filepath.Join(UpdateStaging(dataDir), buildIDFile)
	if err := fsutil.WriteFileAtomic(marker, []byte(buildID)); err != nil {
		return fmt.Errorf("record the staged build: %w", err)
	}
	return nil
}

// CloneBuild copies the complete build buildID from cacheRoot to dst, whose parent exists. A build that leaves the
// cache meanwhile is an error, since the copy may lack files.
func CloneBuild(ctx context.Context, cacheRoot, buildID, dst string, report func(pct int)) error {
	if _, err := validSteamBuild(buildID); err != nil {
		return err
	}
	cache := filepath.Join(cacheRoot, buildID)
	if _, err := cachedBuildID(cache, buildID); err != nil {
		return err
	}
	if err := CloneWithProgress(ctx, cache, dst, time.Second, report); err != nil {
		return err
	}
	if _, err := cachedBuildID(cache, buildID); err != nil {
		return fmt.Errorf("build %s was deleted while it was copied: %w", buildID, err)
	}
	return nil
}

// SaveUpdateConfigs copies the user's whole config tree into the replay directory, `.bak` and
// `.orig` included: those are edits and saved copies a package manifest cannot reconstruct
// (ADR-125, ADR-138). The `.cfg` files at the root of the game installation, and their copies,
// go with it. A link to a file in the tree is saved as that file, and any other is left out. An
// instance with no config directory has nothing else to save.
func SaveUpdateConfigs(dataDir string) error { return saveUserFiles(dataDir, ConfigDir) }

// SaveRestoredFiles is SaveUpdateConfigs for a server unpacked from an installation export.
// Its server/ holds only what the export kept, so the whole BepInEx tree is the user's: the
// configs, and the files mods wrote that no package places.
func SaveRestoredFiles(dataDir string) error { return saveUserFiles(dataDir, "BepInEx") }

// saveUserFiles copies the root `.cfg` files and the server-relative tree dir into the replay
// directory.
func saveUserFiles(dataDir, dir string) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := saveRootConfigs(root, UpdateReplayDir(dataDir)); err != nil {
		return err
	}

	tree, err := openUserTree(dataDir, dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()

	saved := filepath.Join(UpdateReplayDir(dataDir), filepath.FromSlash(dir))
	if err := installer.CopyLinkedTree(tree, saved); err != nil {
		return fmt.Errorf("save the user's files under %s: %w", dir, err)
	}
	return nil
}

// openUserTree opens the server-relative directory dir, which may be a link to another folder of the instance. A
// missing one is an error wrapping fs.ErrNotExist. The caller closes the root.
func openUserTree(dataDir, dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()
	tree, err := root.OpenRoot(filepath.Join(serverDirName, filepath.FromSlash(dir)))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	return tree, nil
}

// restorePendingFile marks an instance unpacked from an installation export whose game
// installation has not been rebuilt yet. It sits beside server/, which the rebuild replaces.
const restorePendingFile = ".restore-pending"

// MarkRestorePending records that the instance's server/ holds only what an export kept.
func MarkRestorePending(dataDir string) error {
	if err := fsutil.WriteFileAtomic(filepath.Join(dataDir, restorePendingFile), nil); err != nil {
		return fmt.Errorf("mark restore pending: %w", err)
	}
	return nil
}

// RestorePending reports whether the instance still waits for its game installation to be
// rebuilt after a restore.
func RestorePending(dataDir string) bool {
	_, err := os.Lstat(filepath.Join(dataDir, restorePendingFile))
	return err == nil
}

// ClearRestorePending removes the mark once the rebuilt server is in place.
func ClearRestorePending(dataDir string) error {
	err := os.Remove(filepath.Join(dataDir, restorePendingFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear restore pending: %w", err)
	}
	return nil
}

// PartialDownloads are the folders in cacheDir where an interrupted download of build, or of a branch whose build
// is not known, is resumed from.
func PartialDownloads(cacheDir, build, branch string) []string {
	parts := []string{partialBranch(branch)}
	if build != "" {
		parts = append(parts, partialBuild(build))
	}
	for i := range parts {
		parts[i] = filepath.Join(cacheDir, parts[i])
	}
	return parts
}

// partialBuild names the folder the download of build works in until it is complete.
func partialBuild(build string) string { return build + ".part" }

// partialBranch is partialBuild for the build of a branch that Steam does not list.
func partialBranch(branch string) string {
	return "branch-" + cmp.Or(branch, PublicBranch) + ".part"
}

// BuildCached reports whether cacheDir holds a complete copy of build id.
func BuildCached(cacheDir, id string) bool {
	if _, err := validSteamBuild(id); err != nil {
		return false
	}
	_, err := cachedBuildID(filepath.Join(cacheDir, id), id)
	return err == nil
}

// saveRootConfigs copies the regular files directly in server/ whose names contain `.cfg` into
// dest.
func saveRootConfigs(instanceRoot *os.Root, dest string) error {
	server, err := instanceRoot.OpenRoot(serverDirName)
	if err != nil {
		return fmt.Errorf("open server directory: %w", err)
	}
	defer func() { _ = server.Close() }()
	entries, err := fs.ReadDir(server.FS(), ".")
	if err != nil {
		return fmt.Errorf("list server directory: %w", err)
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.Contains(e.Name(), ".cfg") {
			continue
		}
		raw, _, err := fsutil.ReadRegularIn(server, e.Name())
		if err != nil {
			return fmt.Errorf("save %s: %w", e.Name(), err)
		}
		if err := fsutil.MkdirAllExact(dest); err != nil {
			return fmt.Errorf("create %s: %w", dest, err)
		}
		if err := fsutil.WriteFileAtomic(filepath.Join(dest, e.Name()), raw); err != nil {
			return fmt.Errorf("save %s: %w", e.Name(), err)
		}
	}
	return nil
}

// doorstopDir holds the mod framework's loader, slash-separated and relative to ServerDir. The
// game never ships it, so an unmanaged one was copied in by hand.
const doorstopDir = "doorstop_libs"

// Carried is what CarryOver did, as sorted slash-separated paths relative to the server root.
type Carried struct {
	// Kept are the files copied into the staged server.
	Kept []string
	// Left are the entries left behind: links and special files, and files in a folder whose
	// place an updated file took.
	Left []string
}

// CarryOver copies into the server folder next the files the server folder live holds under BepInEx, and the mod
// loader's and `.cfg` files outside it, that next lacks: mods copied in by hand and data mods wrote. It runs once
// next has its own files, which always win. The loader's log and cache, which describe the old server's boot, are
// left behind, and so is every path that leaveOut, unless nil, names.
func CarryOver(live, next string, leaveOut func(rel string) bool) (Carried, error) {
	return carryOver(live, next, carries, leaveOut)
}

// CarryOverAll is CarryOver for a folder of which everything is carried. A folder live that does not exist holds
// nothing.
func CarryOverAll(live, next string, leaveOut func(rel string) bool) (Carried, error) {
	if _, err := os.Lstat(live); errors.Is(err, os.ErrNotExist) {
		return Carried{}, nil
	}
	return carryOver(live, next, func(string) bool { return true }, leaveOut)
}

// carryOver copies what of the entries of from that pick names, a folder's name ending in a slash, is missing in
// to.
func carryOver(from, to string, pick, leaveOut func(rel string) bool) (Carried, error) {
	live, err := os.OpenRoot(from)
	if err != nil {
		return Carried{}, fmt.Errorf("open the folder to keep files of: %w", err)
	}
	defer func() { _ = live.Close() }()
	staged, err := os.OpenRoot(to)
	if err != nil {
		return Carried{}, fmt.Errorf("open the new folder: %w", err)
	}
	defer func() { _ = staged.Close() }()

	entries, err := fs.ReadDir(live.FS(), ".")
	if err != nil {
		return Carried{}, fmt.Errorf("list server directory: %w", err)
	}
	var c Carried
	for _, e := range entries {
		root := e.Name()
		if e.IsDir() {
			root += "/"
		}
		if !pick(root) {
			continue
		}
		if err := c.addMissing(live, staged, e.Name(), leaveOut); err != nil {
			return Carried{}, err
		}
	}
	if err := installer.CopyFiles(live, c.Kept, to); err != nil {
		return Carried{}, fmt.Errorf("carry over added files: %w", err)
	}
	return c, nil
}

// addMissing adds to c what live holds at tree, a file or a folder, that staged lacks and leaveOut, unless nil,
// does not name. A link is left behind and never followed.
func (c *Carried) addMissing(live, staged *os.Root, tree string, leaveOut func(rel string) bool) error {
	info, err := live.Lstat(tree)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", tree, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		c.Left = append(c.Left, tree)
		return nil
	}
	err = fs.WalkDir(live.FS(), tree, func(rel string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case bootLeftover(rel):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case d.IsDir(), leaveOut != nil && leaveOut(rel):
			return nil
		}
		_, err = staged.Lstat(filepath.FromSlash(rel))
		switch {
		case err == nil:
		case errors.Is(err, syscall.ENOTDIR):
			c.Left = append(c.Left, rel)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("inspect staged %s: %w", rel, err)
		case d.Type().IsRegular():
			c.Kept = append(c.Kept, rel)
		default:
			c.Left = append(c.Left, rel)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("list %s: %w", tree, err)
	}
	return nil
}

// carries reports whether an update keeps what the server root holds at the slash-separated path
// rel, a folder's ending in a slash: the BepInEx tree, and the `.cfg` files and those of a mod loader beside it.
// An installed loader's files are put back by its manifest, so these matter for one copied in by hand.
func carries(rel string) bool {
	top, _, nested := strings.Cut(rel, "/")
	return top == "BepInEx" || top == doorstopDir || (!nested && (isLoaderFile(top) || strings.Contains(top, ".cfg")))
}

// isLoaderFile reports whether the file name at the server root belongs to the mod framework, as
// doorstop_config.ini, winhttp.dll and start_server_bepinex.sh do.
func isLoaderFile(name string) bool {
	name = strings.ToLower(name)
	return name == "winhttp.dll" || strings.Contains(name, "doorstop") || strings.Contains(name, "bepinex")
}

// bootLeftover reports whether rel is the mod loader's log or cache, which each boot rewrites.
func bootLeftover(rel string) bool {
	return rel == "BepInEx/cache" || strings.HasPrefix(rel, "BepInEx/LogOutput.log")
}

// ApplyStagedFiles overlays the replay directory onto the staged server, so what the caller
// gathered last wins over the build's shipped defaults.
func ApplyStagedFiles(dataDir string) error {
	files, err := os.OpenRoot(UpdateReplayDir(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		// A vanilla instance with no configs of its own: the clone is already what it needs.
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the staged files: %w", err)
	}
	defer func() { _ = files.Close() }()
	if err := installer.CopyTree(files, StagedServerDir(dataDir)); err != nil {
		return fmt.Errorf("overlay the staged files: %w", err)
	}
	return nil
}

// FinishStagedUpdate flushes the staged server to the disk and records that it is complete, once the clone,
// the mods and the configs are all in it. Recovery discards a staged server that does not say so.
func FinishStagedUpdate(dataDir string) error {
	if err := backup.MarkStaged(ServerDir(dataDir)); err != nil {
		return fmt.Errorf("finish the new server: %w", err)
	}
	return nil
}

// SwapUpdate publishes the staged server through the same two renames a restore publishes a
// world with: server/ aside, staged into place, aside removed. One implementation, so the
// panel has one answer to being killed between the renames (12 §9.4).
//
// FinishStagedUpdate comes first.
func SwapUpdate(dataDir string) error {
	if err := backup.Swap(ServerDir(dataDir)); err != nil {
		return fmt.Errorf("replace the server: %w", err)
	}
	return nil
}

// RecoverUpdate resolves whatever an interrupted update left on disk and reports what it did.
// Every outcome leaves exactly one server/ tree.
//
// It does not re-clone. The staged tree is complete before the first rename — the clone, the
// manifest replay and the configs all land ahead of the `swap_started` checkpoint — so a
// staged tree that says so while server/ does not exist is one that was proven ready, and
// finishing the rename is both faster and more certain than fetching a build the public branch
// may since have moved past. One that does not say so is discarded: a tree can also be missing
// its live neighbour because a crash landed mid-clone (ADR-177).
func RecoverUpdate(dataDir string) (string, error) {
	action, err := backup.RecoverSwap(ServerDir(dataDir))
	if err != nil {
		return "", fmt.Errorf("resolve an interrupted update: %w", err)
	}
	if err := os.RemoveAll(UpdateStaging(dataDir)); err != nil {
		return "", fmt.Errorf("clear the update staging: %w", err)
	}
	return action, nil
}

// StagedBuildID reads which build an interrupted update was installing, for the log line that
// tells an operator what they are looking at. A missing or unreadable marker is "".
func StagedBuildID(dataDir string) string {
	raw, err := os.ReadFile(filepath.Join(UpdateStaging(dataDir), buildIDFile))
	if err != nil {
		return ""
	}
	id, err := validSteamBuild(strings.TrimSpace(string(raw)))
	if err != nil {
		return ""
	}
	return id
}

// InstalledBuilds reads what each instance actually runs. The manifest under server/ is the
// truth and the column only a cache of it, which a recovered game update can leave behind.
func InstalledBuilds(instances []store.Instance) map[string]string {
	out := make(map[string]string, len(instances))
	for i := range instances {
		inst := &instances[i]
		installed, err := InstalledBuildID(inst.DataDir)
		if err != nil && inst.GameBuildID != nil {
			installed = *inst.GameBuildID
		}
		out[inst.ID] = installed
	}
	return out
}
