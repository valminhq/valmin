package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// RollbackDir is where a restore of a saved version unpacks it and keeps the files it replaces. It is outside
// server/ and worlds/, so neither the game nor a world backup sees it.
func RollbackDir(dataDir string) string { return filepath.Join(dataDir, ".rollback") }

// NextDir holds the folders of a version with another game that replace the server's own whole, at the paths they
// have in dataDir: ServerDir and ParkedModsDir work on it too.
func NextDir(dataDir string) string { return filepath.Join(RollbackDir(dataDir), "new") }

// replacedDir is where SwapNext keeps the folders it replaced.
func replacedDir(dataDir string) string { return filepath.Join(RollbackDir(dataDir), "old") }

// swappedDirs are the folders of a server that SwapNext replaces.
func swappedDirs(dataDir string) []string {
	return []string{ServerDir(dataDir), ParkedModsDir(dataDir)}
}

// ErrNotSwappable refuses a server whose folders SwapNext cannot rename.
var ErrNotSwappable = errors.New("is a link or on another disk than the rest of the server, so it cannot be replaced")

// CanSwapNext returns ErrNotSwappable, with the folder's name, when a folder SwapNext would replace is a link or on
// another disk than dataDir.
func CanSwapNext(dataDir string) error {
	root, err := os.Stat(dataDir)
	if err != nil {
		return fmt.Errorf("inspect the server's data folder: %w", err)
	}
	for _, dir := range swappedDirs(dataDir) {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %s: %w", filepath.Base(dir), err)
		}
		if !info.IsDir() || deviceOf(info) != deviceOf(root) {
			return fmt.Errorf("%s %w", filepath.Base(dir), ErrNotSwappable)
		}
	}
	return nil
}

// deviceOf is the number of the disk info's file is on.
func deviceOf(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev) //nolint:unconvert // Dev is not a uint64 on every platform.
	}
	return 0
}

// SwapNext puts the folders in NextDir in place of the server's own, which it keeps under RollbackDir, and flushes
// that to the disk. It goes on where one that was cut short stopped, and does nothing once all are in place.
func SwapNext(dataDir string) error {
	if err := fsutil.MkdirAllExact(replacedDir(dataDir)); err != nil {
		return fmt.Errorf("create the folder for the replaced files: %w", err)
	}
	for _, live := range swappedDirs(dataDir) {
		name := filepath.Base(live)
		next, old := filepath.Join(NextDir(dataDir), name), filepath.Join(replacedDir(dataDir), name)
		if err := swapIn(next, live, old); err != nil {
			return fmt.Errorf("replace %s: %w", name, err)
		}
	}
	if err := fsutil.SyncFS(dataDir); err != nil {
		return fmt.Errorf("flush the replaced folders: %w", err)
	}
	return nil
}

// swapIn moves live to old, unless that was done, and next to live. Without next it was all done.
func swapIn(next, live, old string) error {
	if there, err := exists(next); err != nil || !there {
		return err
	}
	moved, err := exists(old)
	if err != nil {
		return err
	}
	if moved {
		// Only an empty folder that something made in the meantime can be here, and only that is removed.
		err = os.Remove(live)
	} else {
		err = os.Rename(live, old)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("move the current one aside: %w", err)
	}
	if err := os.Rename(next, live); err != nil {
		return fmt.Errorf("move the new one in place: %w", err)
	}
	return nil
}

// exists reports whether there is anything at path.
func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look for %s: %w", filepath.Base(path), err)
	}
	return true, nil
}
