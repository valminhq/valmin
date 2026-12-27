package instance

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

func TestEnsureInstanceDirsCreatesWorldsAndLogsButNotServer(t *testing.T) {
	dataDir := t.TempDir()
	if err := EnsureInstanceDirs(dataDir); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"worlds", "logs"} {
		fi, err := os.Stat(filepath.Join(dataDir, sub))
		if err != nil {
			t.Fatalf("%s: %v", sub, err)
		}
		if !fi.IsDir() {
			t.Errorf("%s is not a directory", sub)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "server")); !os.IsNotExist(err) {
		t.Error("server/ must not exist until Clone publishes it — a half-provisioned " +
			"instance must not look like a real one")
	}
}

func TestBuildCacheEnsureSkipsWhenAlreadyPresent(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cache, "21981590"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	writeSteamManifest(t, filepath.Join(cache, "21981590"))
	fake.CreateErr = errFailIfCalled

	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd/steamcmd:latest",
		HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
	})
	if err != nil {
		t.Fatalf("want no error (already cached, steamcmd never invoked), got %v", err)
	}
}

var errFailIfCalled = &fakeErr{"steamcmd must not run when the build is already cached"}

type fakeErr struct{ msg string }

func (e *fakeErr) Error() string { return e.msg }

func TestBuildCacheEnsureRunsSteamCMDAndPublishes(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c); c.Exit(0) }

	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd/steamcmd:latest",
		HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cache, "21981590")); err != nil {
		t.Errorf("build cache was not published: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "21981590.part")); !os.IsNotExist(err) {
		t.Error(".part directory must not survive a successful publish")
	}
}

// TestBuildCacheEnsureFailsOnNonZeroExitLeavesPartInPlace is Q22's resume guarantee: a
// failed run must leave the .part directory exactly where a retry (SteamCMD's own resume)
// can find it, never delete-and-restart.
func TestBuildCacheEnsureFailsOnNonZeroExitLeavesPartInPlace(t *testing.T) {
	builds := NewBuildCache()
	builds.retryDelay = time.Millisecond
	cache := t.TempDir()
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.OnStart = func(c *runtime.FakeContainer) { c.Exit(1) }

	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd/steamcmd:latest",
		HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
	})
	if err == nil {
		t.Fatal("want an error for a non-zero steamcmd exit")
	}
	if _, err := os.Stat(filepath.Join(cache, "21981590.part")); err != nil {
		t.Errorf(".part directory must survive a failed run for the next resume: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "21981590")); !os.IsNotExist(err) {
		t.Error("a failed run must never publish under the final name")
	}
}

func TestBuildCacheEnsureRemovesInvalidCompletedDownload(t *testing.T) {
	builds := NewBuildCache()
	for _, tc := range []struct {
		name          string
		breakDownload func(*testing.T, string)
	}{
		{
			name: "unreadable manifest",
			breakDownload: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, "steamapps", "appmanifest_896660.acf"), []byte("invalid"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing binary",
			breakDownload: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, binaryMarker)); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			fake := runtime.NewFake()
			fake.OnStart = func(c *runtime.FakeContainer) {
				writeSteamInstall(t, c)
				tc.breakDownload(t, c.Spec.Binds[0].HostPath)
				c.Exit(0)
			}

			_, err := builds.Ensure(t.Context(), &BuildCacheInput{
				Runtime: fake, Image: "steamcmd/steamcmd:latest",
				HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
			})
			if err == nil {
				t.Fatal("invalid completed download reported success")
			}
			if _, err := os.Stat(filepath.Join(cache, "21981590.part")); !os.IsNotExist(err) {
				t.Errorf("invalid completed download left its staging directory: %v", err)
			}
		})
	}
}

func TestCloneWithProgressCopiesFilesAndReachesComplete(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, binaryMarker), make([]byte, 4096), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "steam_appid.txt"), []byte("896660"), 0o644); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "server")
	var reports []int
	err := CloneWithProgress(t.Context(), src, dst, time.Millisecond, func(pct int) {
		reports = append(reports, pct)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, binaryMarker)); err != nil {
		t.Errorf("clone did not publish the binary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "steam_appid.txt")); err != nil {
		t.Errorf("clone did not carry the second file: %v", err)
	}
	if len(reports) == 0 || reports[len(reports)-1] != 100 {
		t.Errorf("reports = %v, want the last one to be 100", reports)
	}
	if _, err := os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
		t.Error("staging directory must not survive a successful clone")
	}
}

// TestCloneWithoutAReportStillClones asserts that a nil report only drops the progress.
func TestCloneWithoutAReportStillClones(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, binaryMarker), make([]byte, 4096), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "server")

	if err := CloneWithProgress(t.Context(), src, dst, time.Millisecond, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, binaryMarker)); err != nil {
		t.Errorf("clone did not publish the binary: %v", err)
	}
}

// TestAGameFolderThatCannotBeFlushedIsNotPublished asserts a copied or downloaded game gets its final name,
// which says that it is complete, only once its files are on the disk.
func TestAGameFolderThatCannotBeFlushedIsNotPublished(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the flush cannot be made to fail")
	}
	for name, publish := range map[string]func(dir, final string) error{
		"copy":     func(dir, final string) error { return finishClone(nil, dir, final, func(int) {}) },
		"download": func(dir, final string) error { return publishBuild(filepath.Dir(final), dir, filepath.Base(final)) },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir, final := filepath.Join(root, "100.part"), filepath.Join(root, "100")
			// Without the right to read it, the folder can be renamed but not opened.
			if err := os.Mkdir(dir, 0o300); err != nil {
				t.Fatal(err)
			}
			if err := publish(dir, final); err == nil {
				t.Error("published a game that could not be flushed")
			}
			if _, err := os.Stat(final); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the game is there under its final name: %v", err)
			}
		})
	}
}

func TestCloneWithProgressSkipsAnAlreadyCompleteClone(t *testing.T) {
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, binaryMarker), []byte("already here"), 0o755); err != nil {
		t.Fatal(err)
	}

	calls := 0
	// A source that does not exist would fail a real copy — proving this path never tries.
	err := CloneWithProgress(t.Context(), "/no/such/source", dst, time.Millisecond, func(pct int) {
		calls++
		if pct != 100 {
			t.Errorf("report(%d), want 100 for an already-complete clone", pct)
		}
	})
	if err != nil {
		t.Fatalf("want no error for an already-cloned destination, got %v", err)
	}
	if calls != 1 {
		t.Errorf("report called %d times, want exactly 1", calls)
	}
}

func TestVerifyClonedOwnershipAcceptsTheCurrentUID(t *testing.T) {
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, binaryMarker), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyClonedOwnership(dst, os.Getuid()); err != nil {
		t.Errorf("want no error for the file's real owner, got %v", err)
	}
}

func TestVerifyClonedOwnershipRejectsAnyOtherUID(t *testing.T) {
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, binaryMarker), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyClonedOwnership(dst, os.Getuid()+1); err == nil {
		t.Error("want an error when the owning uid does not match — A4 forbids a silent chown instead")
	}
}

// TestSharesBlocksSaysWhatACopyDoes asserts the answer is that of a real copy which has to share its blocks, on the
// disk of the temporary files and on that of the repository, and for folders that do not exist yet. Where a disk
// shares no blocks the case is skipped at its end, for only a yes proves that a copy is tried.
func TestSharesBlocksSaysWhatACopyDoes(t *testing.T) {
	t.Parallel()
	for disk, root := range map[string]string{"temporary files": t.TempDir(), "repository": besideTheCode(t)} {
		t.Run(disk, func(t *testing.T) {
			from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
			for _, dir := range []string{from, to} {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			src := filepath.Join(root, "file")
			if err := os.WriteFile(src, bytes.Repeat([]byte("valmin"), 4096), 0o644); err != nil {
				t.Fatal(err)
			}
			copied := exec.CommandContext(t.Context(), "cp", "--reflink=always", src, filepath.Join(root, "copy"))
			want := copied.Run() == nil
			for name, dirs := range map[string][2]string{
				"two folders":                 {from, to},
				"folders that are made later": {filepath.Join(from, "a", "b"), filepath.Join(to, "c")},
			} {
				if got := SharesBlocks(dirs[0], dirs[1]); got != want {
					t.Errorf("%s share blocks: %t, want %t as cp says", name, got, want)
				}
			}
			if SharesBlocks(from, "/proc/self") || SharesBlocks("/proc/self", to) {
				t.Error("a folder that takes no files shares blocks")
			}
			if !want {
				t.Skip("this disk shares no blocks, so a yes was not checked")
			}
		})
	}
}

// besideTheCode makes a folder in the repository's root, which can be on another disk than the temporary files.
func besideTheCode(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(repoRoot(t), ".reflink-")
	if err != nil {
		t.Skipf("the repository cannot be written to: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestProbeFSTypeUnknownPathIsUnknown(t *testing.T) {
	if got := ProbeFSType("/no/such/path/at/all"); got != "unknown" {
		t.Errorf("got %q, want unknown", got)
	}
}

func TestCloneProgressBudgetGivesReflinkFilesystemsASmallSlice(t *testing.T) {
	for _, fsType := range []string{"btrfs", "xfs"} {
		start, end := CloneProgressBudget(fsType)
		if end-start > 10 {
			t.Errorf("%s: budget %d-%d, want a small reflink-fast slice", fsType, start, end)
		}
	}
}

func TestCloneProgressBudgetGivesEverythingElseTheMajorityOfTheBar(t *testing.T) {
	for _, fsType := range []string{"ext4", "unknown", "nfs"} {
		start, end := CloneProgressBudget(fsType)
		if end-start < 50 {
			t.Errorf("%s: budget %d-%d, want the majority slice (full-copy assumption)", fsType, start, end)
		}
	}
}

// TestSteamCMDIsRetriedWithinTheStep is Q31, bounded.
//
// Measured: the identical command on an identical empty directory failed
// five times in a row with `Missing configuration` and then succeeded, with nothing changed
// between runs. Without this, that transient fault parks the instance in `error` with
// partial artefacts and the user's only recovery is to notice and re-run.
//
// It retries the step, not the job. `12 §9.4` keeps `provision` off the automatic
// retry list because a re-entered job could redo work that touched a world or a container;
// the build cache touches neither — it is a download into a shared directory that SteamCMD
// itself resumes (Q22).
func TestSteamCMDIsRetriedWithinTheStep(t *testing.T) {
	builds := NewBuildCache()
	builds.retryDelay = time.Millisecond
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.ExitCodes = []int{1, 1, 0} // fails twice, then succeeds

	root := t.TempDir()
	var reported int
	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd", BuildID: "21981590",
		HostCacheDir: root, CacheDir: root,
		Report: func(int, int, error) { reported++ },
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if fake.Runs() != 3 {
		t.Errorf("steamcmd ran %d times, want 3", fake.Runs())
	}
	if reported != 2 {
		t.Errorf("the job was told about %d retries, want 2 — a silent retry reads as a hang", reported)
	}
	if _, err := os.Stat(filepath.Join(root, "21981590")); err != nil {
		t.Errorf("the cache entry was not published after a successful retry: %v", err)
	}
}

// TestSteamCMDGivesUpLoudly: three attempts is not a guarantee — five consecutive failures
// were measured — so exhausting them must still fail the job rather than publish a partial
// cache entry under its final name.
func TestSteamCMDGivesUpLoudly(t *testing.T) {
	builds := NewBuildCache()
	builds.retryDelay = time.Millisecond
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.ExitCodes = []int{1, 1, 1, 1}

	root := t.TempDir()
	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd", BuildID: "21981590",
		HostCacheDir: root, CacheDir: root,
	})
	if err == nil {
		t.Fatal("Ensure succeeded after every attempt failed")
	}
	if !strings.Contains(err.Error(), "attempts") {
		t.Errorf("error does not say it retried: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "21981590")); statErr == nil {
		t.Error("a partial cache entry was published under its final name")
	}
}

// TestACancelledProvisionStopsRetrying: a job the operator cancelled must not sit through
// three attempts and two backoffs first (`12 §8`).
func TestACancelledProvisionStopsRetrying(t *testing.T) {
	builds := NewBuildCache()
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.ExitCodes = []int{1, 1, 1}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	root := t.TempDir()
	started := time.Now()
	if _, err := builds.Ensure(ctx, &BuildCacheInput{
		Runtime: fake, Image: "steamcmd", BuildID: "21981590",
		HostCacheDir: root, CacheDir: root,
	}); err == nil {
		t.Fatal("a cancelled run reported success")
	}
	if elapsed := time.Since(started); elapsed > NewBuildCache().retryDelay {
		t.Errorf("a cancelled run waited %v before giving up", elapsed)
	}
	// One attempt at most — and zero is also correct, because a cancelled context fails at
	// container creation before anything starts. What must not happen is three.
	if runs := fake.Runs(); runs > 1 {
		t.Errorf("steamcmd ran %d times after cancellation, want at most 1", runs)
	}
}

// TestBuildCacheRunsSteamCMDAsTheOwningUID asserts the throwaway container runs SteamCMD as
// uid 10000, not the image's own root. Every container this runtime creates drops all
// capabilities (08 §5), so a root without CAP_DAC_OVERRIDE is a plain uid 0: against a
// cache directory the panel owns as `10000:10000 0775` it gets `r-x`, and SteamCMD's first
// write fails with EACCES. uid 10000 also needs a writable `$HOME`, which SteamCMD writes
// under too.
//
// The stub needs neither, and the provisioning integration test only runs at uid 10000
// (A4), so this is the only test exercising this path.
func TestBuildCacheRunsSteamCMDAsTheOwningUID(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	var user string
	var env []string
	fake.OnStart = func(c *runtime.FakeContainer) {
		user, env = c.Spec.User, c.Spec.Env
		writeSteamInstall(t, c)
		c.Exit(0)
	}

	if _, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd/steamcmd:latest",
		HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
	}); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(env, "HOME=/tmp") {
		t.Errorf("steamcmd ran with env %v, want HOME set — the real image writes its own "+
			"state under $HOME, and the image's home does not belong to uid %s (08 §3.2)",
			env, containerUser)
	}
	if user != containerUser {
		t.Errorf("steamcmd ran as %q, want %q — the download writes a directory the panel "+
			"owns as that uid, and cap-drop ALL leaves container-root unable to (08 §2, §5)",
			user, containerUser)
	}
}

// TestBuildCacheEnsureRunsOneDownloadForConcurrentCallers is ADR-018's stated promise —
// "two instances provisioning against the same build converge on one download" — asserted
// rather than assumed. It was the intent and not the behaviour: the job engine's lock key is
// per instance, so two provisions run concurrently, and before the mutex both would hand the
// same `.part` directory to their own SteamCMD.
//
// The assertion is the *count of SteamCMD runs*, not the published directory. Both
// callers succeeding proves nothing — they would both "succeed" while corrupting each
// other's depot state, which surfaces later as `Missing configuration` or a `0x602` app
// state and is indistinguishable from Q31's real transient failure. Counting the runs is
// what distinguishes converging on one download from colliding on one directory.
func TestBuildCacheEnsureRunsOneDownloadForConcurrentCallers(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()

	var mu sync.Mutex
	runs := 0
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
	fake.OnStart = func(c *runtime.FakeContainer) {
		mu.Lock()
		runs++
		mu.Unlock()
		// Long enough that a second caller would overlap if nothing serialised them.
		time.Sleep(50 * time.Millisecond)
		writeSteamInstall(t, c)
		c.Exit(0)
	}

	const callers = 4
	var wg sync.WaitGroup
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = builds.Ensure(t.Context(), &BuildCacheInput{
				Runtime: fake, Image: "steamcmd/steamcmd:latest",
				HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
			})
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("caller %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if runs != 1 {
		t.Errorf("steamcmd ran %d times for %d concurrent callers, want exactly 1", runs, callers)
	}
}

// TestBuildCacheEnsureDoesNotSerialiseSeparateCaches is the other side of the test above.
// The guarantee is one writer per cache entry — two callers writing the same directory
// corrupt each other's depot state. Callers writing *different* directories share nothing,
// and a lock held process-wide makes them queue anyway: one download's full duration is
// added to the wait of every unrelated one behind it. A process holds more than one data
// root in exactly one place — a test binary, where every test has its own — which is what
// made a 25-second failure path accumulate into a 90-second timeout (Q44).
func TestBuildCacheEnsureDoesNotSerialiseSeparateCaches(t *testing.T) {
	builds := NewBuildCache()
	entered := make(chan struct{}, 2)
	proceed := make(chan struct{})

	download := func(cache string) <-chan error {
		done := make(chan error, 1)
		go func() {
			fake := runtime.NewFake()
			fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c) }
			fake.OnStart = func(c *runtime.FakeContainer) {
				entered <- struct{}{}
				<-proceed
				writeSteamInstall(t, c)
				c.Exit(0)
			}
			_, err := builds.Ensure(t.Context(), &BuildCacheInput{
				Runtime: fake, Image: "steamcmd/steamcmd:latest",
				HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
			})
			done <- err
		}()
		return done
	}

	first, second := download(t.TempDir()), download(t.TempDir())
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(proceed)
			t.Fatal("only one download started: two cache directories serialised on one lock")
		}
	}
	close(proceed)

	if err := <-first; err != nil {
		t.Errorf("first cache: %v", err)
	}
	if err := <-second; err != nil {
		t.Errorf("second cache: %v", err)
	}
}

func writeSteamManifest(t *testing.T, root string) {
	t.Helper()
	data, err := os.ReadFile("testdata/steam/appmanifest.acf")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "steamapps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "appmanifest_896660.acf"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, binaryMarker), []byte("game"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeSteamInstall(t *testing.T, c *runtime.FakeContainer) {
	t.Helper()
	writeSteamManifest(t, c.Spec.Binds[0].HostPath)
}

func TestBuildCacheUsesDownloadedBuildAndRetainsOldBuild(t *testing.T) {
	builds := NewBuildCache()
	root := t.TempDir()
	writeSteamManifest(t, filepath.Join(root, "21981590"))
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c); c.Exit(0) }
	id, err := builds.Ensure(
		t.Context(),
		&BuildCacheInput{Runtime: fake, Image: "steamcmd", CacheDir: root, HostCacheDir: root, BuildID: "21981589"},
	)
	if err != nil || id != "21981590" {
		t.Fatalf("build=%q: %v", id, err)
	}
	if _, err := os.Stat(filepath.Join(root, "21981589")); !os.IsNotExist(err) {
		t.Fatal("download published under stale lookup ID")
	}
	data, err := os.ReadFile(filepath.Join(root, "21981590", binaryMarker))
	if err != nil || string(data) != "game" {
		t.Fatalf("old build overwritten: %q %v", data, err)
	}
}

func TestSteamCMDArgsCarryTheBranch(t *testing.T) {
	for _, tc := range []struct {
		in         BuildCacheInput
		args       string
		entrypoint bool
	}{
		{BuildCacheInput{}, "+force_install_dir /out +login anonymous +app_update 896660 validate +quit", false},
		{BuildCacheInput{Branch: "public"}, "+force_install_dir /out +login anonymous +app_update 896660 validate +quit", false},
		{
			BuildCacheInput{Branch: "default_preml"},
			"+force_install_dir /out +login anonymous +app_update 896660 -beta default_preml validate +quit", true,
		},
		{
			BuildCacheInput{Branch: "public-test", BranchPassword: "secret"},
			"+force_install_dir /out +login anonymous +app_update 896660 -beta public-test -betapassword secret validate +quit",
			true,
		},
	} {
		if got := strings.Join(tc.in.steamCMDArgs(), " "); got != tc.args {
			t.Errorf("args = %q, want %q", got, tc.args)
		}
		if got := tc.in.steamCMDEntrypoint() != nil; got != tc.entrypoint {
			t.Errorf("branch %q: primed entrypoint = %v, want %v", tc.in.Branch, got, tc.entrypoint)
		}
	}
}

func TestDownloadRefusesAnotherBranch(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()
	fake := runtime.NewFake()
	fake.OnStart = func(c *runtime.FakeContainer) { writeSteamInstall(t, c); c.Exit(0) }
	_, err := builds.Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd", HostCacheDir: cache, CacheDir: cache,
		BuildID: "20222098", Branch: "default_preml",
	})
	if err == nil || !strings.Contains(err.Error(), "installed branch public") {
		t.Fatalf("want a branch mismatch, got %v", err)
	}
	if entries, _ := os.ReadDir(cache); len(entries) != 0 {
		t.Fatalf("mismatched download left behind: %v", entries)
	}
}

func TestPasswordBranchPublishesUnderDownloadedBuild(t *testing.T) {
	builds := NewBuildCache()
	cache := t.TempDir()
	fake := runtime.NewFake()
	var output strings.Builder
	fake.OnStart = func(c *runtime.FakeContainer) {
		dir := c.Spec.Binds[0].HostPath
		writeSteamManifest(t, dir)
		manifest := filepath.Join(dir, "steamapps", "appmanifest_896660.acf")
		data, err := os.ReadFile("testdata/steam/appmanifest-branch.acf")
		if err != nil {
			t.Fatal(err)
		}
		data = []byte(strings.ReplaceAll(string(data), "default_preml", "public-test"))
		if err := os.WriteFile(manifest, data, 0o600); err != nil {
			t.Fatal(err)
		}
		output.WriteString(strings.Join(c.Spec.Cmd, " "))
		c.Exit(0)
	}
	id, err := builds.Branch(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd", HostCacheDir: cache, CacheDir: cache,
		Branch: "public-test", BranchPassword: "secret",
	})
	if err != nil || id != "20222098" {
		t.Fatalf("build = %q, %v", id, err)
	}
	if !strings.Contains(output.String(), "-beta public-test -betapassword secret") {
		t.Fatalf("command = %q", output.String())
	}
	if _, err := os.Stat(filepath.Join(cache, "20222098", binaryMarker)); err != nil {
		t.Fatalf("not published under the downloaded build: %v", err)
	}
}

// TestWatchDownloadReportsWhatIsOnDisk asserts a running download reports the space its files
// occupy, and that nothing is reported once it is stopped.
func TestWatchDownloadReportsWhatIsOnDisk(t *testing.T) {
	part := t.TempDir()
	// Random bytes, since a filesystem that compresses zeros allocates no blocks for them.
	chunk := make([]byte, 3<<20)
	_, _ = rand.Read(chunk)
	if err := os.WriteFile(filepath.Join(part, "chunk"), chunk, 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var messages []string
	var written int64
	in := &BuildCacheInput{BuildID: "123", Progress: func(m string) {
		mu.Lock()
		defer mu.Unlock()
		messages = append(messages, m)
	}, Written: func(bytes int64) {
		mu.Lock()
		defer mu.Unlock()
		written = bytes
	}}
	stop := in.watchDownload(part, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	stop()
	mu.Lock()
	seen := len(messages)
	mu.Unlock()
	time.Sleep(10 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if seen == 0 || !strings.HasPrefix(messages[0], "downloading build 123: 3 MB on disk after ") {
		t.Fatalf("messages = %q, want a report of 3 MB for build 123", messages)
	}
	if len(messages) != seen {
		t.Errorf("%d reports arrived after stop", len(messages)-seen)
	}
	if written != int64(len(chunk)) {
		t.Errorf("reported %d bytes written, want %d", written, len(chunk))
	}
}

func TestBuildCachePruneRemovesSelectedBuildsAndLeftovers(t *testing.T) {
	cache := t.TempDir()
	for _, name := range []string{"100", "200", "300.part", "branch-beta.part", "400.trash", "notabuild"} {
		if err := os.MkdirAll(filepath.Join(cache, name, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, name, "sub", "file"), []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cache, "500"), []byte("a file, not a build"), 0o600); err != nil {
		t.Fatal(err)
	}
	builds := NewBuildCache()

	entries, err := builds.Entries(cache)
	if err != nil {
		t.Fatal(err)
	}
	listed := make([]string, 0, len(entries))
	for _, e := range entries {
		listed = append(listed, fmt.Sprintf("%s:%s:%v", e.Name, e.BuildID, e.Partial))
		if e.SizeBytes <= 0 {
			t.Errorf("%s size = %d, want its tree's size", e.Name, e.SizeBytes)
		}
	}
	wantListed := []string{
		"100:100:false",
		"200:200:false",
		"300.part::true",
		"400.trash::true",
		"branch-beta.part::true",
	}
	if !slices.Equal(listed, wantListed) {
		t.Errorf("Entries = %v, want %v", listed, wantListed)
	}

	removed, err := builds.Prune(t.Context(), cache, func(e BuildEntry) bool { return e.BuildID != "100" })
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 4 {
		t.Errorf("Prune removed %d entries, want 4", len(removed))
	}
	left, err := os.ReadDir(cache)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(left))
	for _, d := range left {
		names = append(names, d.Name())
	}
	if want := []string{"100", "500", "notabuild"}; !slices.Equal(names, want) {
		t.Errorf("left after Prune = %v, want %v", names, want)
	}
}

func TestBuildCacheEnsureRefreshesACachedBuildsTimes(t *testing.T) {
	cache := t.TempDir()
	build := filepath.Join(cache, "21981590")
	writeSteamManifest(t, build)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(build, old, old); err != nil {
		t.Fatal(err)
	}
	fake := runtime.NewFake()
	fake.CreateErr = errFailIfCalled
	if _, err := NewBuildCache().Ensure(t.Context(), &BuildCacheInput{
		Runtime: fake, Image: "steamcmd/steamcmd:latest",
		HostCacheDir: cache, CacheDir: cache, BuildID: "21981590",
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(build)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(info.ModTime()) > time.Minute {
		t.Errorf("cached build mtime = %s, want refreshed when handed out", info.ModTime())
	}
}

func TestBuildCachePruneSkipsWhileADownloadHoldsTheCache(t *testing.T) {
	cache := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cache, "100"), 0o755); err != nil {
		t.Fatal(err)
	}
	builds := NewBuildCache()
	release := builds.lock(cache)
	defer release()

	removed, err := builds.Prune(t.Context(), cache, func(BuildEntry) bool { return true })
	if !errors.Is(err, ErrBuildCacheBusy) || len(removed) != 0 {
		t.Fatalf("Prune during a download = %v, %v, want ErrBuildCacheBusy and nothing removed", removed, err)
	}
	if _, err := os.Stat(filepath.Join(cache, "100")); err != nil {
		t.Errorf("build removed during a download: %v", err)
	}
}
