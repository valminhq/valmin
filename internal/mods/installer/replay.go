package installer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// Replay places only recorded destinations, matching archive content by its recorded hash.
func Replay(manifest []ManifestEntry, extracted, dest string) error {
	sources := make(map[string]string)
	err := filepath.WalkDir(extracted, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk replay archive: %w", err)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return ErrUnsupportedEntry
		}
		hash, err := sha256File(name)
		if err != nil {
			return err
		}
		sources[hash] = name
		return nil
	})
	if err != nil {
		return fmt.Errorf("index replay content: %w", err)
	}
	changes := make([]Change, 0, len(manifest))
	for _, entry := range manifest {
		if _, err := CheckDest(entry.Path); err != nil {
			return err
		}
		src, ok := sources[entry.SHA256]
		if !ok {
			return fmt.Errorf("no archived content matches %s", entry.Path)
		}
		changes = append(changes, Change{Placement: Placement{Source: src, Dest: entry.Path}, Action: ActionCreate})
	}
	return Apply(changes, dest)
}

// CopyTree copies regular files from a confined source tree; links and devices are refused.
func CopyTree(src *os.Root, dest string) error { return copyTree(src, dest, false) }

// CopyLinkedTree is CopyTree for a tree a person may have put links in. A link to a file inside src becomes a copy of
// that file, and any other is left out.
func CopyLinkedTree(src *os.Root, dest string) error { return copyTree(src, dest, true) }

// LinksToFile reports whether the link name leads to a regular file inside root.
func LinksToFile(root *os.Root, name string) bool {
	info, err := root.Stat(filepath.FromSlash(name))
	return err == nil && info.Mode().IsRegular()
}

// copyTree copies the files of src, and with links those that a link in it leads to.
func copyTree(src *os.Root, dest string, links bool) error {
	err := fs.WalkDir(src.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk saved files: %w", err)
		}
		if d.IsDir() {
			return nil
		}
		switch link := links && d.Type()&fs.ModeSymlink != 0; {
		case link && !LinksToFile(src, name):
			return nil
		case !link && !d.Type().IsRegular():
			return ErrUnsupportedEntry
		}
		f, err := src.Open(name)
		if err != nil {
			return fmt.Errorf("open saved file: %w", err)
		}
		defer func() { _ = f.Close() }()
		return publishFile(f, filepath.Join(dest, filepath.FromSlash(name)))
	})
	if err != nil {
		return fmt.Errorf("copy saved tree: %w", err)
	}
	return nil
}

// CopyFiles copies the named regular files, slash-separated and relative to src, to the same
// paths under dest. A name that turned into a link or a device is an error.
func CopyFiles(src *os.Root, names []string, dest string) error {
	for _, name := range names {
		if err := copyFile(src, filepath.FromSlash(name), dest); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src *os.Root, rel, dest string) error {
	f, _, err := fsutil.OpenRegularIn(src, rel)
	if err != nil {
		return fmt.Errorf("copy file: %w", err)
	}
	defer func() { _ = f.Close() }()
	return publishFile(f, filepath.Join(dest, rel))
}

// Modified lists the files of manifest whose bytes under serverRoot are not the ones the package
// shipped, as after an edit by hand. Missing files, configs and parked files are left out.
func Modified(manifest []ManifestEntry, serverRoot string) ([]string, error) {
	root, err := os.OpenRoot(serverRoot)
	if err != nil {
		return nil, fmt.Errorf("open server root: %w", err)
	}
	defer func() { _ = root.Close() }()
	var modified []string
	for _, e := range manifest {
		if e.Parked || UserConfig(e.Path) {
			continue
		}
		sum, err := hashIn(root, filepath.FromSlash(e.Path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		case sum != e.SHA256:
			modified = append(modified, e.Path)
		}
	}
	return modified, nil
}
