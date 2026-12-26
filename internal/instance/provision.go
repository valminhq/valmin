package instance

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/valminhq/valmin/internal/mods/fsutil"
	"github.com/valminhq/valmin/internal/runtime"
)

// AppID is the dedicated server's Steam AppID, distinct from the game client's 892970.
const AppID = "896660"

// WantCloneUID is the uid every panel-owned file carries, including a freshly cloned server/.
// It is verified, never repaired by a chown that would mask a wrong-user clone (A3, A4).
const WantCloneUID = 10000

// CacheDir is the build cache root for one filesystem root — either side of the host/panel
// path split, since the caller picks which one it needs.
func CacheDir(dataRoot string) string {
	return filepath.Join(dataRoot, "cache", "steam", AppID)
}

// ImportStagingRoot is where a streamed upload lands before it is validated: under
// data.root, on the same filesystem as worlds/, so the install is a rename rather than a
// second copy of a multi-hundred-megabyte world.
func ImportStagingRoot(dataRoot string) string {
	return filepath.Join(dataRoot, "staging")
}

// NewImportStaging creates a fresh staging directory for one upload under ImportStagingRoot,
// creating the root first if it is missing. pattern is os.MkdirTemp's.
func NewImportStaging(dataRoot, pattern string) (string, error) {
	root := ImportStagingRoot(dataRoot)
	if err := os.MkdirAll(root, instanceDirMode); err != nil {
		return "", fmt.Errorf("create staging root: %w", err)
	}
	dir, err := os.MkdirTemp(root, pattern)
	if err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	return dir, nil
}

// InstancesDir is the parent of every instance's data directory under one filesystem root.
func InstancesDir(root string) string { return filepath.Join(root, "instances") }

// DataDir is one instance's data directory under a filesystem root. The panel passes data.root
// for its own reads and host_data_root for container bind mounts.
func DataDir(root, instanceID string) string { return filepath.Join(InstancesDir(root), instanceID) }

// BackupsDir is where archives live. It is deliberately not mounted into any container, so
// a compromised game server cannot reach the backups of the world it is running.
func BackupsDir(dataRoot string) string { return filepath.Join(dataRoot, "backups") }

// instanceDirMode is setgid so files written inside inherit the panel's group, plus
// group-write so an admin in that group can manage a world without sudo. Deliberately wider
// than gosec's generic default.
const instanceDirMode = 0o2775

// EnsureInstanceDirs creates worlds/ and logs/ ahead of container creation. server/ is left to
// Clone, which publishes it by rename so an interrupted provision leaves no empty directory.
func EnsureInstanceDirs(dataDir string) error {
	for _, sub := range []string{"worlds", "logs"} {
		dir := filepath.Join(dataDir, sub)
		if err := os.MkdirAll(dir, instanceDirMode); err != nil {
			return fmt.Errorf("create %s: %w", sub, err)
		}
	}
	return nil
}

// BuildCacheInput is one SteamCMD run. HostCacheDir and CacheDir name the same directory as
// the host and the panel see it: the throwaway container's bind needs the former, every local
// operation the latter.
type BuildCacheInput struct {
	Runtime      runtime.Runtime
	Image        string
	HostCacheDir string
	HostDataRoot string
	CacheDir     string
	BuildID      string
	// Branch is the Steam branch to install; empty is public. BranchPassword is set only for
	// a password branch, which Steam does not list to an anonymous login.
	Branch         string
	BranchPassword string
	// Report, when set, is called before each retry with a human message, so a retrying run
	// does not read as a hang.
	Report func(attempt, of int, err error)
	// Progress, when set, is called every downloadReportInterval while SteamCMD runs with how
	// much the download has put on disk, so a long download shows it is still moving.
	Progress func(message string)
	// Written, when set, is called as often with the bytes the download has put on disk so far.
	Written func(bytes int64)
}

func (in *BuildCacheInput) branch() string {
	if in.Branch == "" {
		return PublicBranch
	}
	return in.Branch
}

// label names the download in errors and logs: the build when it is known, else the branch.
func (in *BuildCacheInput) label() string {
	if in.BuildID != "" {
		return "build " + in.BuildID
	}
	return "branch " + in.branch()
}

// redact keeps the branch password out of SteamCMD output that travels into an error.
func (in *BuildCacheInput) redact(s string) string {
	if in.BranchPassword == "" {
		return s
	}
	return strings.ReplaceAll(s, in.BranchPassword, "***")
}

// primedEntrypoint runs an anonymous login session before the install, in the same container:
// SteamCMD installs a `-beta` branch only on a HOME an earlier session has initialised. The
// arguments reach steamcmd as argv through "$@", never as shell text.
var primedEntrypoint = []string{
	"/bin/sh", "-c", `steamcmd +login anonymous +quit && exec steamcmd "$@"`, "steamcmd",
}

func (in *BuildCacheInput) steamCMDEntrypoint() []string {
	if in.branch() == PublicBranch {
		return nil
	}
	return primedEntrypoint
}

// steamCMDArgs is the install command line. The branch flags sit between the app id and
// `validate`, where app_update reads them.
func (in *BuildCacheInput) steamCMDArgs() []string {
	args := []string{"+force_install_dir", "/out", "+login", "anonymous", "+app_update", AppID}
	if b := in.branch(); b != PublicBranch {
		args = append(args, "-beta", b)
		if in.BranchPassword != "" {
			args = append(args, "-betapassword", in.BranchPassword)
		}
	}
	return append(args, "validate", "+quit")
}

// steamCMDAttempts bounds SteamCMD's measured transient failure (Q31). It retries the step,
// not the job: the download touches no world and no container, and SteamCMD resumes it. A run
// that exhausts the attempts still fails loudly.
const (
	steamCMDAttempts = 3
)

// BuildCache downloads game builds into the cache directories it is given, one writer per
// directory at a time, so every download into one data root's cache waits for the one before.
// Build one per process with NewBuildCache.
type BuildCache struct {
	// retryDelay is the pause between SteamCMD attempts.
	retryDelay time.Duration

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewBuildCache returns a BuildCache with no download in progress.
func NewBuildCache() *BuildCache {
	return &BuildCache{retryDelay: 10 * time.Second, locks: make(map[string]*sync.Mutex)}
}

// lock blocks until cacheDir has no other writer and returns its release.
func (b *BuildCache) lock(cacheDir string) func() {
	mu := b.dirLock(cacheDir)
	mu.Lock()
	return mu.Unlock
}

// dirLock is cacheDir's writer lock, created on first use.
func (b *BuildCache) dirLock(cacheDir string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	mu := b.locks[cacheDir]
	if mu == nil {
		mu = &sync.Mutex{}
		b.locks[cacheDir] = mu
	}
	return mu
}

// Ensure caches in.BuildID, publishing it only under the installed manifest's build ID. The
// public branch can advance between lookup and download; the returned ID names the actual bytes.
func (b *BuildCache) Ensure(ctx context.Context, in *BuildCacheInput) (string, error) {
	if _, err := validSteamBuild(in.BuildID); err != nil {
		return "", err
	}
	defer b.lock(in.CacheDir)()
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("wait for build cache: %w", err)
	}
	final := filepath.Join(in.CacheDir, in.BuildID)
	if _, err := os.Lstat(final); err == nil {
		id, err := cachedBuildID(final, in.BuildID)
		if err == nil {
			touchBuild(final)
		}
		return id, err
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("stat build cache: %w", err)
	}
	return b.download(ctx, in, partialBuild(in.BuildID))
}

// download runs SteamCMD into partName under the cache and publishes the result under
// the build id its own manifest reports. A tree from a branch other than the requested one is
// refused, since SteamCMD can report success after installing a different branch.
func (b *BuildCache) download(ctx context.Context, in *BuildCacheInput, partName string) (string, error) {
	partLocal := filepath.Join(in.CacheDir, partName)
	if err := os.MkdirAll(partLocal, instanceDirMode); err != nil {
		return "", fmt.Errorf("create build staging: %w", err)
	}
	partHost := filepath.Join(in.HostCacheDir, partName)
	if err := clearSurvivingDownload(ctx, in, partHost); err != nil {
		return "", err
	}
	stopWatch := in.watchDownload(partLocal, downloadReportInterval)
	err := b.runSteamCMD(ctx, in, partHost)
	stopWatch()
	if err != nil {
		return "", err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(partLocal)
		}
	}()
	actual, err := ServerBuildID(partLocal)
	if err != nil {
		return "", fmt.Errorf("read downloaded build: %w", err)
	}
	branch, err := ServerBranch(partLocal)
	if err != nil {
		return "", fmt.Errorf("read downloaded branch: %w", err)
	}
	if branch != in.branch() {
		return "", fmt.Errorf("steam installed branch %s (build %s) when %s was asked for",
			branch, actual, in.branch())
	}
	if _, err := os.Stat(filepath.Join(partLocal, binaryMarker)); err != nil {
		return "", fmt.Errorf("verify downloaded binary: %w", err)
	}
	if err := publishBuild(in.CacheDir, partLocal, actual); err != nil {
		return "", err
	}
	published = true
	return actual, nil
}

// publishBuild moves a verified download, once its files are on the disk, into the cache under the build id
// its own manifest reports, which is not necessarily the one that was asked for: the public branch can advance
// between the lookup and the download. An entry already there is proof another caller published
// the same bytes, so this one is discarded rather than overwriting an entry something may
// already be cloning.
func publishBuild(cacheDir, partLocal, actual string) error {
	final := filepath.Join(cacheDir, actual)
	_, err := os.Lstat(final)
	switch {
	case err == nil:
		if _, err := cachedBuildID(final, actual); err != nil {
			return err
		}
		if err := os.RemoveAll(partLocal); err != nil {
			return fmt.Errorf("discard duplicate build staging: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("stat downloaded build: %w", err)
	default:
		if err := fsutil.SyncFS(partLocal); err != nil {
			return fmt.Errorf("publish build %s: %w", actual, err)
		}
		if err := os.Rename(partLocal, final); err != nil {
			return fmt.Errorf("publish build %s: %w", actual, err)
		}
		if err := fsutil.SyncDir(cacheDir); err != nil {
			return fmt.Errorf("publish build %s: %w", actual, err)
		}
	}
	touchBuild(final)
	return nil
}

// touchBuild marks a cached build as just handed out, so a prune's grace period covers the
// clone that follows. A failure only costs that protection.
func touchBuild(dir string) {
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
}

// BuildEntry is one directory in a build cache: a published build, or the staging a download
// or a removal left behind. SizeBytes is summed over the tree; Changed is the directory's own.
type BuildEntry struct {
	Name    string
	BuildID string
	Partial bool
	fsutil.Usage
}

// trashSuffix names a build being removed. Renaming it first means a crash mid-removal leaves
// a tree no lookup ever treats as a build.
const trashSuffix = ".trash"

// Entries lists the builds and leftover staging directories in cacheDir in name order, with
// their sizes. Anything else in the directory is not the cache's and is never listed.
func (b *BuildCache) Entries(cacheDir string) ([]BuildEntry, error) {
	dirents, err := os.ReadDir(cacheDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list build cache: %w", err)
	}
	var entries []BuildEntry
	for _, d := range dirents {
		name := d.Name()
		if !d.IsDir() {
			continue
		}
		e := BuildEntry{Name: name}
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, trashSuffix) {
			e.Partial = true
		} else if id, err := validSteamBuild(name); err == nil {
			e.BuildID = id
		} else {
			continue
		}
		info, err := d.Info()
		if err != nil {
			continue
		}
		e.Usage = fsutil.StatUsage(info)
		if e.SizeBytes, err = AllocatedSize(filepath.Join(cacheDir, name)); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// ErrBuildCacheBusy is a prune that found a download holding the build cache.
var ErrBuildCacheBusy = errors.New("a game build download is in progress")

// Prune removes the entries remove selects and returns them. It holds cacheDir's lock, so no
// download starts, publishes or hands out a cached build until it ends, and returns
// ErrBuildCacheBusy without waiting when a download holds the lock.
func (b *BuildCache) Prune(ctx context.Context, cacheDir string, remove func(BuildEntry) bool) ([]BuildEntry, error) {
	mu := b.dirLock(cacheDir)
	if !mu.TryLock() {
		return nil, ErrBuildCacheBusy
	}
	defer mu.Unlock()
	entries, err := b.Entries(cacheDir)
	if err != nil {
		return nil, err
	}
	var removed []BuildEntry
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return removed, fmt.Errorf("prune build cache: %w", err)
		}
		if !remove(e) {
			continue
		}
		if err := removeBuildDir(cacheDir, e.Name); err != nil {
			return removed, err
		}
		removed = append(removed, e)
	}
	return removed, nil
}

// removeBuildDir moves name aside under the trash suffix, then deletes the tree.
func removeBuildDir(cacheDir, name string) error {
	dir := filepath.Join(cacheDir, name)
	if !strings.HasSuffix(name, trashSuffix) {
		trash := dir + trashSuffix
		if err := os.RemoveAll(trash); err != nil {
			return fmt.Errorf("clear %s: %w", trash, err)
		}
		if err := os.Rename(dir, trash); err != nil {
			return fmt.Errorf("set aside cached build %s: %w", name, err)
		}
		if err := fsutil.SyncDir(cacheDir); err != nil {
			return err
		}
		dir = trash
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove cached build %s: %w", name, err)
	}
	return nil
}

func cachedBuildID(dir, want string) (string, error) {
	id, err := ServerBuildID(dir)
	if err != nil {
		return "", err
	}
	if id != want {
		return "", fmt.Errorf("cached build manifest does not match directory")
	}
	if _, err := os.Stat(filepath.Join(dir, binaryMarker)); err != nil {
		return "", fmt.Errorf("verify cached binary: %w", err)
	}
	return id, nil
}

// clearSurvivingDownload removes a SteamCMD helper that outlived the panel that started it.
// The BuildCache serialises this process's own writers and is memory, so it cannot exclude a
// container still writing into partHost — and a second helper against the same directory is how
// two downloads interleave into one tree.
func clearSurvivingDownload(ctx context.Context, in *BuildCacheInput, partHost string) error {
	n, err := runtime.RemoveThrowaways(ctx, in.Runtime, partHost)
	if err != nil {
		return fmt.Errorf("clear an earlier download of %s: %w", in.label(), err)
	}
	if n > 0 {
		slog.WarnContext(ctx, "removed a SteamCMD helper that outlived its panel",
			slog.String("download", in.label()), slog.Int("count", n))
	}
	return nil
}

// Branch puts the current build of in.Branch in the cache and returns its id. A
// listed branch is resolved before checking the immutable cache, so a cached build costs no
// download. A password branch is not listed to an anonymous login, so it is downloaded and
// named by the build that arrived.
func (b *BuildCache) Branch(ctx context.Context, in *BuildCacheInput) (string, error) {
	branch := in.branch()
	if err := ValidBranchName(branch); err != nil {
		return "", err
	}
	if in.BranchPassword != "" {
		if err := ValidBranchPassword(in.BranchPassword); err != nil {
			return "", err
		}
		defer b.lock(in.CacheDir)()
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("wait for build cache: %w", err)
		}
		return b.download(ctx, in, partialBranch(branch))
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	observed, err := QueryBuilds(queryCtx, in.Runtime, in.Image, in.HostDataRoot)
	if err != nil {
		return "", err
	}
	id, ok := observed.BranchBuilds()[branch]
	if !ok {
		return "", fmt.Errorf("steam no longer lists branch %s", branch)
	}
	request := *in
	request.BuildID = id
	return b.Ensure(ctx, &request)
}

// runSteamCMD runs the install, retrying a failed attempt up to steamCMDAttempts times. Only
// a run failure is retried; a done context ends it immediately.
func (b *BuildCache) runSteamCMD(ctx context.Context, in *BuildCacheInput, partHost string) error {
	var last error
	for attempt := 1; attempt <= steamCMDAttempts; attempt++ {
		// The output is captured into the error: an exit code alone is unactionable.
		var out strings.Builder
		code, err := runtime.RunThrowaway(ctx, in.Runtime, &runtime.ThrowawaySpec{
			Purpose: "steamcmd",
			Root:    in.HostDataRoot,
			// The directory this container writes. A helper that outlived its panel is still
			// writing here, and it is removed by this key before another is started (28).
			Key:   partHost,
			Image: in.Image,
			// Without this the container takes the image's own root, which drops every
			// capability here and cannot write the panel-owned output directory. It must be
			// 10000 specifically: this tree is cloned into server/, which A4 requires to be
			// 10000-owned with no repairing chown.
			User: containerUser,
			// SteamCMD writes `.steam` and its depot caches under $HOME, which uid 10000 does
			// not own in this image. Pointed at container-local scratch rather than the bind,
			// so that state does not end up cloned into every instance's server/.
			Env:        []string{"HOME=/tmp"},
			Entrypoint: in.steamCMDEntrypoint(),
			Cmd:        in.steamCMDArgs(),
			Binds:      []runtime.Bind{{HostPath: partHost, ContainerPath: "/out"}},
			Stdout:     &out,
			Stderr:     &out,
		})
		switch {
		case err != nil:
			last = fmt.Errorf("run steamcmd for %s: %w", in.label(), err)
		case code != 0:
			last = fmt.Errorf("steamcmd for %s exited %d: %s",
				in.label(), code, in.redact(lastLines(out.String(), steamCMDErrorLines)))
		default:
			return nil
		}

		if ctx.Err() != nil {
			return last
		}
		if attempt == steamCMDAttempts {
			break
		}
		slog.WarnContext(ctx, "steamcmd failed, retrying",
			slog.String("download", in.label()),
			slog.Int("attempt", attempt), slog.Int("of", steamCMDAttempts),
			slog.Any("error", last))
		if in.Report != nil {
			in.Report(attempt, steamCMDAttempts, last)
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(b.retryDelay):
		}
	}
	return fmt.Errorf("after %d attempts: %w", steamCMDAttempts, last)
}

// downloadReportInterval is how often a running download reports its size.
const downloadReportInterval = 15 * time.Second

// watchDownload reports, every interval until the returned stop is called, how much SteamCMD
// has put on disk under partLocal and for how long it has run. Stop returns once the watcher
// has exited. Without a Progress callback it does nothing.
func (in *BuildCacheInput) watchDownload(partLocal string, interval time.Duration) (stop func()) {
	if in.Progress == nil {
		return func() {}
	}
	started := time.Now()
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				used, err := AllocatedSize(partLocal)
				if err != nil {
					continue
				}
				if in.Written != nil {
					in.Written(used)
				}
				in.Progress(fmt.Sprintf("downloading %s: %d MB on disk after %s",
					in.label(), used>>20, time.Since(started).Round(time.Second)))
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// AllocatedSize is the space the regular files under root occupy, counted in allocated blocks
// rather than apparent size, so a preallocated file counts only what has been written.
func AllocatedSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("walk %s: %w", root, err)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		// A file SteamCMD moved away mid-walk has no info and is skipped.
		if info, infoErr := d.Info(); infoErr == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("measure disk usage of %s: %w", root, err)
	}
	return total, nil
}

// steamCMDErrorLines is how much of a failed run's output travels with the error.
const steamCMDErrorLines = 5

// lastLines returns the final n non-empty lines of s, joined, for an error message.
func lastLines(s string, n int) string {
	var kept []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return strings.Join(kept, "; ")
}

// binaryMarker is the file whose presence means server/ holds a complete clone. It is what a
// repeated clone skips on, and what ownership is verified against (A4).
const binaryMarker = "valheim_server.x86_64"

// CloneWithProgress copies the cached build into an instance's server/ via a temp directory
// renamed on completion, so a half-copied server/ is never visible under its real name. report
// receives the percentage of srcDir's bytes copied so far, polled at pollInterval; a nil report
// walks neither tree. A dstDir that already holds a complete clone is left untouched.
func CloneWithProgress(
	ctx context.Context,
	srcDir, dstDir string,
	pollInterval time.Duration,
	report func(pct int),
) error {
	progress := report != nil
	if !progress {
		report = func(int) {}
	}
	if _, err := os.Stat(filepath.Join(dstDir, binaryMarker)); err == nil {
		report(100)
		return nil
	}
	var total int64
	if progress {
		var err error
		if total, err = DirSize(srcDir); err != nil {
			return fmt.Errorf("measure %s: %w", srcDir, err)
		}
	}

	tmp := CloneStaging(dstDir)
	if err := resetCloneStaging(tmp); err != nil {
		return err
	}

	cmd := cloneCommand(ctx, srcDir, tmp)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start clone %s: %w", srcDir, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var tick <-chan time.Time
	if progress {
		ticker := time.NewTicker(max(pollInterval, time.Millisecond))
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case waitErr := <-done:
			return finishClone(waitErr, tmp, dstDir, report)
		case <-tick:
			reportCloneProgress(tmp, total, report)
		}
	}
}

// CloneStaging is the folder CloneWithProgress fills before it becomes dstDir.
func CloneStaging(dstDir string) string { return dstDir + ".tmp" }

func resetCloneStaging(tmp string) error {
	if err := os.RemoveAll(tmp); err != nil {
		return fmt.Errorf("clear stale clone staging dir: %w", err)
	}
	if err := os.MkdirAll(tmp, instanceDirMode); err != nil {
		return fmt.Errorf("create clone staging dir: %w", err)
	}
	return nil
}

// cloneCommand builds `cp -a --reflink=auto <src>/. <dst>` as an argv, not a shell command
// line, so no shell reinterprets the paths (D8).
func cloneCommand(ctx context.Context, srcDir, tmp string) *exec.Cmd {
	return exec.CommandContext(ctx, "cp", "-a", "--reflink=auto", srcDir+"/.", tmp) //nolint:gosec // see comment above
}

// finishClone publishes the copy in tmp as dstDir once its files are on the disk, or removes it when the copy,
// which ended with waitErr, or the flush failed.
func finishClone(waitErr error, tmp, dstDir string, report func(pct int)) error {
	if waitErr != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("clone to %s: %w", dstDir, waitErr)
	}
	if err := fsutil.SyncFS(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("clone to %s: %w", dstDir, err)
	}
	if err := os.RemoveAll(dstDir); err != nil {
		return fmt.Errorf("clear stale %s: %w", dstDir, err)
	}
	if err := os.Rename(tmp, dstDir); err != nil {
		return fmt.Errorf("publish clone to %s: %w", dstDir, err)
	}
	if err := fsutil.SyncDir(filepath.Dir(dstDir)); err != nil {
		return fmt.Errorf("publish clone to %s: %w", dstDir, err)
	}
	report(100)
	return nil
}

// reportCloneProgress polls the staging directory's size against the source's known total. A
// failed poll is skipped and retried on the next tick: this is an estimate, not a signal.
func reportCloneProgress(tmp string, total int64, report func(pct int)) {
	if total <= 0 {
		return
	}
	if copied, err := DirSize(tmp); err == nil {
		report(int(min(int64(99), copied*100/total)))
	}
}

// DirSize is the size of the regular files under root, 0 when it does not exist.
func DirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("walk %s: %w", root, err)
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if errors.Is(err, os.ErrNotExist) {
				// A running game replaces its files while they are counted.
				return nil
			}
			if err != nil {
				return fmt.Errorf("stat %s: %w", d.Name(), err)
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("measure directory size of %s: %w", root, err)
	}
	return total, nil
}

// VerifyClonedOwnership fails loudly if the clone did not run as wantUID, normally
// WantCloneUID. Never repaired by a chown, which would mask a server/ the game cannot write
// (A4). wantUID is a parameter so a test can assert both branches.
func VerifyClonedOwnership(dstDir string, wantUID int) error {
	fi, err := os.Stat(filepath.Join(dstDir, binaryMarker))
	if err != nil {
		return fmt.Errorf("verify clone ownership: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("verify clone ownership: no uid information for %s", dstDir)
	}
	if int(st.Uid) != wantUID {
		return fmt.Errorf(
			"clone of %s is owned by uid %d, want %d — the clone ran as the wrong user",
			dstDir, st.Uid, wantUID,
		)
	}
	return nil
}

// VerifyProcessUID refuses filesystem work when the daemon is not running as the identity that
// must own panel-managed files. Clone checks this before creating any destination directory;
// preserving a correctly owned source tree with cp -a would otherwise hide a wrong daemon uid
// until the restored world became unwritable.
func VerifyProcessUID(wantUID int) error {
	if got := os.Geteuid(); got != wantUID {
		return fmt.Errorf("panel runs as uid %d, want %d; refusing to clone as the wrong user",
			got, wantUID)
	}
	return nil
}

// Reflink-capable filesystem magic numbers (statfs(2)), spelled out rather than taken from
// golang.org/x/sys/unix, which does not name all of them consistently across versions.
const (
	fsMagicBtrfs = 0x9123683e
	fsMagicXFS   = 0x58465342
)

// DataFSTypeKey is the kv row holding the data root's filesystem type, as ProbeFSType reports it.
const DataFSTypeKey = "data_fs_type"

// ProbeFSType names the filesystem under path. btrfs and XFS make `cp --reflink=auto` a
// near-instant CoW clone; on ext4 it degrades silently to a full copy. An unidentified
// filesystem is reported as ext4, so the slow path is the assumption.
func ProbeFSType(path string) string {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "unknown"
	}
	switch int64(st.Type) { // Type's width differs by architecture
	case fsMagicBtrfs:
		return "btrfs"
	case fsMagicXFS:
		return "xfs"
	default:
		return "ext4"
	}
}

// reflinkCapable is ProbeFSType's answers that make the clone phase fast enough to budget
// a small slice of the overall progress bar.
var reflinkCapable = map[string]bool{"btrfs": true, "xfs": true}

// SharesBlocks reports whether a copy of a file on path's filesystem shares its blocks and so takes no space.
func SharesBlocks(path string) bool { return reflinkCapable[ProbeFSType(path)] }

// CloneProgressBudget is the [start, end) percentage the clone phase occupies, sized from the
// probed filesystem type: a near-instant reflink clone gets a small slice, a presumed full copy
// most of the bar so its incremental reports have room to move.
func CloneProgressBudget(fsType string) (start, end int) {
	if reflinkCapable[fsType] {
		return 55, 60
	}
	return 20, 85
}
