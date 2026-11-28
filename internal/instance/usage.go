package instance

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Usage is one instance's on-disk footprint. A single total answers "am I out of space"; the
// split answers "what can I safely delete": `server/` is a re-download, `backups/` is
// prunable, `worlds/` is gone for good (`02 §5`).
type Usage struct {
	Server  uint64
	Worlds  uint64
	Logs    uint64
	Backups uint64
	Total   uint64
}

// DiskUsage measures an instance's footprint in allocated blocks, matching what `du` reports,
// which is what an operator checks it against. `server/` is reflink-cloned, so on btrfs or xfs
// this over-reports what freeing the instance would give back; ext4, where the clone is a real
// copy, is exact.
//
// backupsDir is passed separately, since backups do not live under the instance directory
// (`08 §5`); walking only dataDir would omit the one category that grows without bound.
func DiskUsage(dataDir, backupsDir string) (Usage, error) {
	// Each inode once, the way `du` counts. Nothing in the layout creates hard links
	// today, but a number that silently double-counts is one an operator could act on by
	// deleting a world to reclaim space that was never occupied.
	seen := map[uint64]bool{}

	var u Usage
	for _, part := range []struct {
		dir string
		to  *uint64
	}{
		{filepath.Join(dataDir, "server"), &u.Server},
		{filepath.Join(dataDir, "worlds"), &u.Worlds},
		{filepath.Join(dataDir, "logs"), &u.Logs},
		{backupsDir, &u.Backups},
	} {
		n, err := treeBytes(part.dir, seen)
		if err != nil {
			return Usage{}, err
		}
		*part.to = n
		u.Total += n
	}
	return u, nil
}

// TreeBytes measures the allocated size of everything under root, counting each inode once.
// A root that does not exist is zero.
func TreeBytes(root string) (uint64, error) {
	return treeBytes(root, map[uint64]bool{})
}

// treeBytes sums the allocated size of one tree. A directory that does not exist is zero,
// not an error: `server/` is published by rename at the end of a provision (`08 §3`) and
// `backups/<id>` does not exist until the first archive, so both are legitimately absent.
func treeBytes(root string, seen map[uint64]bool) (uint64, error) {
	var total uint64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A file that vanished mid-walk is normal here — a log rotates, a job finishes.
			// It is not a reason to fail the whole reading.
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		n, err := entryBytes(path, d, seen)
		if err != nil {
			return err
		}
		total += n
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return 0, fmt.Errorf("measure %s: %w", root, err)
	}
	return total, nil
}

// entryBytes is one directory entry's contribution. Symlinks are counted as the link and never
// followed: following one inside the user-owned `worlds/` bind mount would pull the whole host
// filesystem into the sum.
func entryBytes(path string, d fs.DirEntry, seen map[uint64]bool) (uint64, error) {
	info, err := d.Info()
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("stat %s: %w", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, nil
	}
	if st.Nlink > 1 {
		if seen[uint64(st.Ino)] {
			return 0, nil
		}
		seen[uint64(st.Ino)] = true
	}
	// Blocks are always 512-byte units in stat(2), whatever the filesystem's block size.
	// The sign check is not ceremony: st_blocks is a signed field, and a total that wrapped
	// through uint64 would report an exabyte and send someone deleting worlds.
	if st.Blocks <= 0 {
		return 0, nil
	}
	return uint64(st.Blocks) * 512, nil
}

// FreeSpace is the bytes available to an unprivileged process on path's filesystem. It answers
// the question DiskUsage cannot: how much room is left, rather than how much is taken.
//
// It matters because of what the game does when it runs out. Below its own floor the server
// runs normally and silently stops persisting the world — no crash, no error, and the loss is
// found when someone reconnects (03 §3.4). A panel that only reports footprint reports the one
// number that does not change when that happens.
// A path that does not exist yet is answered from the nearest ancestor that does, which is the
// filesystem the directory will be created on: an instance that has never been provisioned still
// has a meaningful amount of room, and refusing to say so would make the endpoint fail for the
// instance most likely to be about to use it.
func FreeSpace(path string) (uint64, error) {
	var st unix.Statfs_t
	err := unix.Statfs(path, &st)
	for errors.Is(err, os.ErrNotExist) {
		parent := filepath.Dir(path)
		if parent == path {
			return 0, fmt.Errorf("statfs %s: %w", path, err)
		}
		path = parent
		err = unix.Statfs(path, &st)
	}
	if err != nil {
		return 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	if st.Bsize <= 0 {
		return 0, fmt.Errorf("statfs %s reported a block size of %d", path, st.Bsize)
	}
	return st.Bavail * uint64(st.Bsize), nil
}
