package instance

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// reflinkProbe is the content of the file SharesBlocks copies. It is large enough that no filesystem keeps it inside
// the file's own metadata, where there are no blocks to share.
var reflinkProbe = bytes.Repeat([]byte("valmin\n"), 1<<10)

// SharesBlocks reports whether a copy of a file from the folder from to the folder to shares its blocks and so takes no
// space. It copies one small file to find out, and any failure counts as no. The files never have a name, so nobody
// sees them and nothing is left of them. A folder that does not exist yet is answered for by the nearest one above it
// that does.
func SharesBlocks(from, to string) bool {
	src, err := openUnnamed(from)
	if err != nil {
		return false
	}
	defer func() { _ = src.Close() }()
	if _, err := src.Write(reflinkProbe); err != nil {
		return false
	}
	dst, err := openUnnamed(to)
	if err != nil {
		return false
	}
	defer func() { _ = dst.Close() }()
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) == nil
}

// openUnnamed opens a new file without a name on the disk of dir, or of the nearest folder above it that exists. It is
// gone once closed.
func openUnnamed(dir string) (*os.File, error) {
	for {
		f, err := os.OpenFile(dir, unix.O_TMPFILE|os.O_RDWR, 0o600)
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			return f, err //nolint:wrapcheck // The caller only asks whether it worked.
		}
		dir = parent
	}
}
