// Package fsutil holds the filesystem primitives every internal/mods package shares: the
// directory mode 08 §2.1 requires, and the exact-mode Mkdir that makes it stick regardless of
// the process umask.
package fsutil

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// DirMode and FileMode are 08 §2.1: instance directories are 2775 with setgid so files created
// inside inherit the panel's group, which with umask 002 lands a file at 0664.
//
// DirMode is built from fs.ModeSetgid rather than the literal 0o2775. Go translates a FileMode
// through Perm() plus its named special-bit flags, whose bit positions differ from Unix's, so a
// raw 0o2775 silently loses the setgid bit and the directory comes out plain 0775.
const (
	DirMode              = fs.ModeSetgid | 0o775
	FileMode fs.FileMode = 0o664
)

// SyncDir flushes a directory's entries to disk, so a rename into it survives a power loss.
func SyncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory %s: %w", path, err)
	}
	defer func() { _ = dir.Close() }()
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("sync directory %s: %w", path, err)
	}
	return nil
}

// SyncFS flushes everything written so far to the filesystem that holds the directory dir, for a tree of files
// too many to flush one by one.
func SyncFS(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open directory %s: %w", dir, err)
	}
	defer func() { _ = f.Close() }()
	if err := unix.Syncfs(int(f.Fd())); err != nil {
		return fmt.Errorf("flush the filesystem of %s: %w", dir, err)
	}
	return nil
}

// discardSuffix names a directory Discard has taken out of use but not yet removed.
const discardSuffix = ".trash"

// Discarded is the name under which Discard removes dir.
func Discarded(dir string) string { return dir + discardSuffix }

// Discard removes the directory dir, renaming it first: a removal cut short never leaves part of it under its
// own name, and calling Discard again removes the rest. An absent directory is not an error.
func Discard(dir string) error {
	trash := Discarded(dir)
	if err := os.RemoveAll(trash); err != nil {
		return fmt.Errorf("remove the rest of %s: %w", dir, err)
	}
	if err := os.Rename(dir, trash); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("take %s out of use: %w", dir, err)
	}
	if err := SyncDir(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := os.RemoveAll(trash); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	return nil
}

// RemoveDiscarded deletes what Discard calls that were cut short left in the folders directly inside root.
func RemoveDiscarded(root string) error {
	left, err := fs.Glob(os.DirFS(root), "*/*"+discardSuffix)
	if err != nil {
		return fmt.Errorf("list the leftovers in %s: %w", root, err)
	}
	var errs []error
	for _, name := range left {
		errs = append(errs, os.RemoveAll(filepath.Join(root, name)))
	}
	return errors.Join(errs...)
}

// ErrNotRegular is returned by OpenRegularIn for a name that is not a regular file.
var ErrNotRegular = errors.New("not a regular file")

// OpenRegularIn opens name inside root for reading, refusing anything but a regular file. The
// game server can plant a named pipe under a name the panel reads later, and opening one for
// reading blocks until a writer connects: O_NONBLOCK keeps the open from hanging, and the mode
// check refuses the pipe before any read. The caller closes the file.
func OpenRegularIn(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", name, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, fmt.Errorf("stat %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%s: %w", name, ErrNotRegular)
	}
	return f, info, nil
}

// ReadRegularIn is OpenRegularIn followed by reading the whole file.
func ReadRegularIn(root *os.Root, name string) ([]byte, fs.FileInfo, error) {
	f, info, err := OpenRegularIn(root, name)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", name, err)
	}
	return raw, info, nil
}

// MkdirAllExact is os.MkdirAll with every directory it creates chmod'd to DirMode afterward, so
// the bits are exact regardless of the process umask, which filters the mkdir syscall at every
// level.
func MkdirAllExact(path string) error {
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", path)
		}
		return nil
	}
	if err := MkdirAllExact(filepath.Dir(path)); err != nil {
		return err
	}
	if err := os.Mkdir(path, DirMode); err != nil && !os.IsExist(err) {
		return fmt.Errorf("mkdir %s: %w", path, err)
	}
	if err := os.Chmod(path, DirMode); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	return nil
}

// WriteFileAtomic publishes data at path: a temp file in path's own directory, fsynced, chmod'd
// to FileMode, then renamed, as 06 §4 requires of every write the panel makes.
//
// It takes the whole payload in memory, so it is for small files; anything the size of a game
// asset streams through internal/mods/installer's copyFile instead.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".valmin-*")
	if err != nil {
		return fmt.Errorf("create temp beside %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}()

	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Chmod(name, FileMode); err != nil {
		return fmt.Errorf("chmod %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	return nil
}

// WriteFileAtomicIn is WriteFileAtomic for a name inside root, which a symlink cannot lead
// out of. The rename replaces a symlink at name rather than following it.
func WriteFileAtomicIn(root *os.Root, name string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(name), ".valmin-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, FileMode)
	if err != nil {
		return fmt.Errorf("create temp beside %s: %w", name, err)
	}
	defer func() {
		_ = f.Close()
		_ = root.Remove(tmp)
	}()

	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := root.Chmod(tmp, FileMode); err != nil {
		return fmt.Errorf("chmod %s: %w", tmp, err)
	}
	if err := root.Rename(tmp, name); err != nil {
		return fmt.Errorf("publish %s: %w", name, err)
	}
	return nil
}

// Within reports whether path lies strictly inside root.
func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
