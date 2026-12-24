package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

const (
	// highestWorldVersion bounds the versions believed. The game counts them up one at a time, so
	// anything above it is a damaged file.
	highestWorldVersion = 9999
	worldVersionBytes   = 4
)

// worldVersion collects the highest version the files of one world state, by whether they are in the
// folder the game loads worlds from. The game's rolling saves beside the world have names of their own
// and are not read.
type worldVersion struct {
	world         string
	loaded, aside int
}

// highest returns the version of the world the game loads, or of a copy elsewhere when that one states
// none, and 0 when none does.
func (v *worldVersion) highest() int {
	if v.loaded > 0 {
		return v.loaded
	}
	return v.aside
}

// versionAt returns the folder of the world rel belongs to and where rel states its version, and false
// for a file that states none: at the start of a 1.0 save's `.ok`, and after the length a `.fwl2` or
// `.fwl` begins with.
func (v *worldVersion) versionAt(rel string) (dir string, offset int, ok bool) {
	const afterLength = 4
	rel = cleanRel(rel)
	base, parent := path.Base(rel), path.Dir(rel)
	if base == v.world+".fwl" {
		return parent, afterLength, true
	}
	m := mainGeneration.FindStringSubmatch(base)
	if m == nil || path.Base(parent) != v.world {
		return "", 0, false
	}
	switch m[2] {
	case "ok":
		return path.Dir(parent), 0, true
	case "fwl2":
		return path.Dir(parent), afterLength, true
	}
	return "", 0, false
}

// peek takes the version the file rel states from r and returns a reader of the whole file. A file too
// short to state one is passed over.
func (v *worldVersion) peek(rel string, r io.Reader) (io.Reader, error) {
	dir, offset, ok := v.versionAt(rel)
	if !ok {
		return r, nil
	}
	head, err := readHead(r, offset+worldVersionBytes)
	if err != nil {
		return nil, err
	}
	if len(head) == offset+worldVersionBytes {
		v.take(dir, binary.LittleEndian.Uint32(head[offset:]))
	}
	return io.MultiReader(bytes.NewReader(head), r), nil
}

// take records version n, stated by a file of the world in dir, unless no game can have written it.
func (v *worldVersion) take(dir string, n uint32) {
	switch {
	case n > highestWorldVersion:
	case dir == worldsLocalDir:
		v.loaded = max(v.loaded, int(n))
	default:
		v.aside = max(v.aside, int(n))
	}
}

// ArchiveWorldVersion returns the highest version the files of world in an archive state, 0 when none
// does. A copy of the world in another folder counts only when the one the game loads states none. It
// reads the archive to its end or until ctx ends.
func ArchiveWorldVersion(ctx context.Context, archivePath, world string) (int, error) {
	// archivePath comes from a catalogue row, never from a request.
	f, err := os.Open(archivePath)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
	}
	defer func() { _ = gz.Close() }()

	version := worldVersion{world: world}
	tr := tar.NewReader(gz)
	for {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("read the world version: %w", err)
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return version.highest(), nil
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if _, err := version.peek(hdr.Name, tr); err != nil {
			return 0, fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
		}
	}
}

// SavedWorldVersion returns what ArchiveWorldVersion would for an archive of savedir, 0 when it does not
// exist.
func SavedWorldVersion(savedir, world string) (int, error) {
	root, err := os.OpenRoot(savedir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open the savedir: %w", err)
	}
	defer func() { _ = root.Close() }()
	version := worldVersion{world: world}
	err = fs.WalkDir(root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		// The game may remove a file, or a whole rolling save, while it is walked.
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		if _, _, ok := version.versionAt(rel); !ok {
			return nil
		}
		return version.peekFile(root, rel)
	})
	if err != nil {
		return 0, fmt.Errorf("read the world version under %s: %w", savedir, err)
	}
	return version.highest(), nil
}

// peekFile takes the version the file rel under root states. A file the game removed since the walk is
// passed over.
func (v *worldVersion) peekFile(root *os.Root, rel string) error {
	f, _, err := fsutil.OpenRegularIn(root, filepath.FromSlash(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", rel, err)
	}
	defer func() { _ = f.Close() }()
	if _, err := v.peek(rel, f); err != nil {
		return fmt.Errorf("read %s: %w", rel, err)
	}
	return nil
}
