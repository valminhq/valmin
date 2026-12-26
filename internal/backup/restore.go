package backup

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// Suffixes of the two directories the restore swap uses (12 §9.4). Recovery reads which of the
// three exist, so both names live here rather than at each call site.
const (
	StagedSuffix     = ".new"
	SupersededSuffix = ".old"
)

// stagedCompleteSuffix names the file written once the staged tree holds a complete world, and
// it is what lets recovery tell a staging that finished from one a crash cut in half
// (ADR-177). Directory existence cannot: an instance with no world yet has no live directory
// *before* extraction starts, so a partial staging and a finished one look identical.
//
// It is a sibling of the staged directory and never a file inside it. Extraction writes into
// that directory, `safeJoin` confines every entry to it, and an archive of a world that a
// crash left carrying such a file would otherwise stage itself pre-marked (B5). Every state
// without the marker resolves the safe way: the staged tree is discarded, never published.
const stagedCompleteSuffix = ".complete"

// stagedComplete is the marker's path for a given live directory.
func stagedComplete(live string) string { return live + StagedSuffix + stagedCompleteSuffix }

// ErrUnsafeEntry is an archive entry that resolves outside the destination, or that is neither
// a regular file nor a directory (B5).
var ErrUnsafeEntry = errors.New("archive entry is not safe to extract")

// Extract writes the entries of archivePath that sit under prefix into destDir, with the prefix
// stripped. destDir is created and must be disposable: a failure leaves it partly written, and
// the caller discards it.
//
// No entry is trusted. Its path is re-checked against destDir and its type must be a regular
// file or a directory, the same discipline a mod zip gets (B5, 03 §6.5); modes are this
// package's, never the archive's.
func Extract(archivePath, prefix, destDir string) error {
	// archivePath comes from a catalogue row, never from a request (D13).
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
	}
	defer func() { _ = gz.Close() }()

	if err := fsutil.MkdirAllExact(destDir); err != nil {
		return fmt.Errorf("create %s: %w", destDir, err)
	}
	root := filepath.Clean(destDir)

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrArchiveUnreadable, err)
		}
		if err := extractEntry(tr, hdr, root, prefix); err != nil {
			return err
		}
	}
}

// extractEntry writes one member, or skips it if it does not sit under prefix. A name that is
// unsafe is refused whether or not it is one this extraction wanted.
func extractEntry(tr *tar.Reader, hdr *tar.Header, root, prefix string) error {
	name, err := cleanEntry(hdr.Name)
	if err != nil {
		return err
	}
	rel, ok := underPrefix(name, prefix)
	if !ok {
		return nil
	}
	dest, err := safeJoin(root, rel)
	if err != nil {
		return err
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := fsutil.MkdirAllExact(dest); err != nil {
			return fmt.Errorf("create %s: %w", rel, err)
		}
		return nil
	case tar.TypeReg:
		return writeExtracted(tr, dest, hdr.Size, hdr.ModTime)
	default:
		return fmt.Errorf("%w: %q is neither a file nor a directory", ErrUnsafeEntry, hdr.Name)
	}
}

// cleanEntry normalises an entry name and refuses one that is absolute or that climbs out of
// the archive's own root. It runs before the prefix filter, so a hostile name is refused rather
// than quietly skipped as belonging to some other subtree.
//
// Normalisation runs first: a name stored with backslashes would otherwise read as one
// harmless filename.
func cleanEntry(name string) (string, error) {
	clean := strings.TrimPrefix(path.Clean(strings.ReplaceAll(name, `\`, "/")), "./")
	if clean == "" || clean == "." || strings.HasPrefix(clean, "/") ||
		clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: %q is not a path inside the archive", ErrUnsafeEntry, name)
	}
	return clean, nil
}

// underPrefix reports a cleaned entry name relative to prefix, and whether it sits under it at
// all. The prefix directory's own entry is not under itself: destDir already exists.
func underPrefix(name, prefix string) (string, bool) {
	if prefix == "" {
		return name, true
	}
	rel, ok := strings.CutPrefix(name, prefix+"/")
	return rel, ok && rel != ""
}

// safeJoin resolves rel under root and refuses anything that lands outside it. filepath.Join
// cleans as it joins, so the prefix comparison runs after a "../" has already been resolved
// away; scanning for ".." literally misses "a/../../b".
func safeJoin(root, rel string) (string, error) {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("%w: %q escapes the destination", ErrUnsafeEntry, rel)
	}
	dest := filepath.Clean(filepath.Join(root, local))
	if dest != root && !strings.HasPrefix(dest, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q escapes the destination", ErrUnsafeEntry, rel)
	}
	return dest, nil
}

// writeExtracted writes one entry, copying exactly the size its header declared: fewer bytes is
// a truncated stream, and the bound is what stops a hostile archive from writing more than it
// admitted to. The file is dated modified, since the game picks between two copies of a world by
// date; an entry without a date leaves it dated now.
func writeExtracted(src io.Reader, dest string, size int64, modified time.Time) error {
	if err := fsutil.MkdirAllExact(filepath.Dir(dest)); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
	}
	// dest is root-checked against the staging directory by safeJoin.
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fsutil.FileMode)
	if err != nil {
		return fmt.Errorf("create %s: %w", dest, err)
	}
	defer func() { _ = f.Close() }()

	if n, err := io.CopyN(f, src, size); err != nil || n != size {
		return fmt.Errorf("%w: %s is %d of %d bytes: %w", ErrArchiveUnreadable, dest, n, size, err)
	}
	if err := f.Chmod(fsutil.FileMode); err != nil {
		return fmt.Errorf("set mode on %s: %w", dest, err)
	}
	// A tar header without a date reads as the Unix epoch.
	if modified.Unix() > 0 {
		if err := os.Chtimes(dest, modified, modified); err != nil {
			return fmt.Errorf("date %s: %w", dest, err)
		}
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("flush %s: %w", dest, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dest, err)
	}
	return nil
}

// MarkStaged flushes the tree staged beside live and records that it holds a complete world. Call it
// only once the staging is verified: it is the claim recovery acts on.
func MarkStaged(live string) error {
	if err := fsutil.SyncFS(live + StagedSuffix); err != nil {
		return fmt.Errorf("mark the staged world complete: %w", err)
	}
	if err := os.WriteFile(stagedComplete(live), nil, fsutil.FileMode); err != nil {
		return fmt.Errorf("mark the staged world complete: %w", err)
	}
	return fsutil.SyncDir(filepath.Dir(live))
}

// DiscardStaged removes the staged tree and its marker, and is also how a stager clears
// whatever a previous attempt left. The claim goes first, so a crash inside the removal cannot
// leave a half-removed staging that still says it is complete.
func DiscardStaged(live string) error {
	if err := os.Remove(stagedComplete(live)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("withdraw the staged world's completion marker: %w", err)
	}
	if err := os.RemoveAll(live + StagedSuffix); err != nil {
		return fmt.Errorf("remove the staged world: %w", err)
	}
	return nil
}

// StagedIsComplete reports whether the tree staged beside live says it holds a complete world.
func StagedIsComplete(live string) bool {
	_, err := os.Stat(stagedComplete(live))
	return err == nil
}

// ErrSupersededLeft reports a swap that published its tree and could not delete the one it replaced, which
// is still beside it under SupersededSuffix.
var ErrSupersededLeft = errors.New("the replaced files could not be deleted")

// Swap publishes the staged world: live is set aside as `.old`, `.new` becomes live, and `.old`
// is removed (12 §9.4). Two renames rather than a copy, so at no point is there a partly
// written world under the name the server loads.
//
// When `.new` cannot become live, the tree set aside is put back.
//
// A missing live directory is not an error: a restore into an instance that never had a world
// has nothing to set aside.
func Swap(live string) error { return SwapKeeping(live, nil) }

// SwapKeeping is Swap that also moves the superseded tree's top-level entries for which keep
// reports true into the published one, before the superseded tree is removed. An entry the
// published tree already holds is left as published. A nil keep carries nothing.
func SwapKeeping(live string, keep func(name string) bool) error {
	setAside := false
	if _, err := os.Stat(live); err == nil {
		if err := os.Rename(live, live+SupersededSuffix); err != nil {
			return fmt.Errorf("set the current world aside: %w", err)
		}
		setAside = true
	}
	if err := os.Rename(live+StagedSuffix, live); err != nil {
		err = fmt.Errorf("publish the restored world: %w", err)
		if setAside {
			err = errors.Join(err, putBack(live))
		}
		return err
	}
	if err := fsutil.SyncDir(filepath.Dir(live)); err != nil {
		return err
	}
	// After the renames, never before: between them the staged tree is the only world there
	// is, and a tree that has stopped claiming to be complete is one recovery discards.
	if err := os.Remove(stagedComplete(live)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear the completion marker: %w", err)
	}
	if err := carryOver(live+SupersededSuffix, live, keep); err != nil {
		return err
	}
	if err := os.RemoveAll(live + SupersededSuffix); err != nil {
		return fmt.Errorf("%w: %w", ErrSupersededLeft, err)
	}
	return nil
}

// carryOver renames each top-level entry of old that keep selects into live, unless live
// already has an entry of that name. Renames make it cheap and safe to repeat after a crash.
func carryOver(old, live string, keep func(name string) bool) error {
	if keep == nil {
		return nil
	}
	entries, err := os.ReadDir(old)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the superseded world: %w", err)
	}
	for _, e := range entries {
		if !keep(e.Name()) {
			continue
		}
		dest := filepath.Join(live, e.Name())
		if _, err := os.Lstat(dest); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(old, e.Name()), dest); err != nil {
			return fmt.Errorf("carry %s into the restored world: %w", e.Name(), err)
		}
	}
	return nil
}

// FinishSwap completes a swap with SwapKeeping that has been decided on, from any state it was cut in. It is
// safe to repeat, and like Swap returns ErrSupersededLeft when only the replaced tree is left. It changes nothing
// when the staged tree is not marked complete.
func FinishSwap(live string, keep func(name string) bool) error {
	if exists(live + StagedSuffix) {
		if !StagedIsComplete(live) {
			return fmt.Errorf("%s is not complete", filepath.Base(live)+StagedSuffix)
		}
		return SwapKeeping(live, keep)
	}
	if !exists(live) {
		return fmt.Errorf("neither %s nor its replacement is there", filepath.Base(live))
	}
	if err := carryOver(live+SupersededSuffix, live, keep); err != nil {
		return err
	}
	if err := os.RemoveAll(live + SupersededSuffix); err != nil {
		return fmt.Errorf("%w: %w", ErrSupersededLeft, err)
	}
	return DiscardStaged(live)
}

// RecoverSwap resolves whatever state an interrupted restore left the three directories in,
// and reports what it did (12 §9.4). Every case leaves exactly one world under live, or none
// where the instance never had one.
//
// It completes the swap where the staged tree says it is complete, and discards it everywhere
// else. Directory existence alone cannot identify the history — a restore into an instance
// with no world has no live directory before extraction even starts — so the completion
// marker is what separates a staging that finished from one a crash cut in half (ADR-177).
// Unmarked resolves to discard in every shape, which is the direction that cannot publish a
// truncated world.
func RecoverSwap(live string) (string, error) { return RecoverSwapKeeping(live, nil) }

// RecoverSwapKeeping is RecoverSwap for a swap started with SwapKeeping: wherever recovery
// removes the superseded tree after a publish, it first carries the entries keep selects.
func RecoverSwapKeeping(live string, keep func(name string) bool) (string, error) {
	old, staged := live+SupersededSuffix, live+StagedSuffix
	if !exists(old) && !exists(staged) {
		// DiscardStaged rather than a bare return: there is no tree, but a marker can outlive
		// one when a crash lands between the second rename and the cleanup, and a stale claim
		// is the one thing that must never greet the next staging.
		if err := DiscardStaged(live); err != nil {
			return "", err
		}
		return "no restore swap was in progress", nil
	}
	switch {
	case exists(live) && exists(old):
		// The second rename landed; only the cleanup was lost.
		if err := carryOver(old, live, keep); err != nil {
			return "", err
		}
		if err := os.RemoveAll(old); err != nil {
			return "", fmt.Errorf("remove the superseded world: %w", err)
		}
		return "completed a restore that had already swapped", nil

	case exists(live):
		// Nothing was renamed. The world on disk is the one that was always there, so the
		// staged tree is discarded whether or not it finished: publishing it is a decision
		// nobody is here to take, and the operator can restore again.
		if err := DiscardStaged(live); err != nil {
			return "", err
		}
		return "discarded a restore that had not started swapping", nil

	case exists(staged) && StagedIsComplete(live):
		return publishStaged(live, keep)

	case exists(staged):
		return discardUnfinishedStaging(live)

	default:
		// The first rename landed and the staged world is gone. Put back what was displaced.
		if err := putBack(live); err != nil {
			return "", err
		}
		return "reversed a restore that lost its staged world", nil
	}
}

// publishStaged finishes a swap interrupted between its two renames: the staged world is
// complete and says so, and the live name is empty.
func publishStaged(live string, keep func(name string) bool) (string, error) {
	if err := os.Rename(live+StagedSuffix, live); err != nil {
		return "", fmt.Errorf("publish the restored world: %w", err)
	}
	if err := fsutil.SyncDir(filepath.Dir(live)); err != nil {
		return "", err
	}
	if err := os.Remove(stagedComplete(live)); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("clear the completion marker: %w", err)
	}
	if err := carryOver(live+SupersededSuffix, live, keep); err != nil {
		return "", err
	}
	if err := os.RemoveAll(live + SupersededSuffix); err != nil {
		return "", fmt.Errorf("remove the superseded world: %w", err)
	}
	return "completed a restore interrupted between its two renames", nil
}

// discardUnfinishedStaging drops a staging a crash cut in half, on an instance whose world was
// already set aside or that never had one, and puts back whatever was displaced.
func discardUnfinishedStaging(live string) (string, error) {
	if err := DiscardStaged(live); err != nil {
		return "", err
	}
	old := live + SupersededSuffix
	if !exists(old) {
		return "discarded a staging that never finished", nil
	}
	if err := putBack(live); err != nil {
		return "", err
	}
	return "discarded a staging that never finished and put the previous world back", nil
}

// putBack renames the superseded tree to live again.
func putBack(live string) error {
	if err := os.Rename(live+SupersededSuffix, live); err != nil {
		return fmt.Errorf("put the previous world back: %w", err)
	}
	return fsutil.SyncDir(filepath.Dir(live))
}

func exists(dir string) bool {
	_, err := os.Stat(dir)
	return err == nil
}
