package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/cache"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// cacheFixture is a data root holding builds, zips and setup blobs, some used and some not.
type cacheFixture struct {
	builds, zips, blobs string
	usedBlob, zipBlob   string
	keptBlob            string
}

// writeCacheFile creates path with content, making its directory first.
func writeCacheFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// digestOf is the setup blob name of content.
func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// seedCaches fills w's data root. inst-a runs build 100 with Used-Mod installed; a saved setup
// names build 200, Setup-Mod and one config blob. Orphan-Mod is unused and also linked as an
// orphan blob, Gone-Mod is unused, and an orphan blob links Used-Mod's zip.
func seedCaches(t *testing.T, w *world) cacheFixture {
	t.Helper()
	root := w.cfg.Data.Root
	f := cacheFixture{
		builds: instance.CacheDir(root),
		zips:   cache.RootFor(root, source.Thunderstore),
		blobs:  setupblob.Dir(root),
	}
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `UPDATE instances SET game_build_id = '100' WHERE id = 'inst-a'`)
	seed(t, w.db, `INSERT INTO instance_mods (
		instance_id, full_name, source, version, installed_as, file_manifest, installed_at
	) VALUES ('inst-a', 'Used-Mod', 'thunderstore', '1.0.0', 'explicit', '[]', ?)`, store.Now())
	if err := w.db.CreateBackup(t.Context(), &store.Backup{
		ID: "b1", InstanceID: "inst-a", Path: "/tmp/b1", SHA256: "hash",
		WorldName: "World", Trigger: store.TriggerManual, Consistent: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.keptBlob = digestOf("config")
	if err := w.db.SaveSetup(t.Context(), &store.SavedSetup{
		ID: "s1", InstanceID: "inst-a", Name: "s1", GameBuildID: "200", WorldName: "World",
		SnapshotJSON: `{"mods":[{"full_name":"Setup-Mod","source":"thunderstore","version":"1.0.0"}]}`,
		BackupID:     "b1",
	}, []store.SetupArtifactRef{{
		FullName: "Setup-Mod", Source: "thunderstore", Version: "1.0.0", Kind: "files", SHA256: f.keptBlob,
	}}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"100", "200"} {
		putBuild(t, filepath.Join(f.builds, id), id)
	}
	for _, name := range []string{"Used-Mod-1.0.0", "Setup-Mod-1.0.0", "Orphan-Mod-1.0.0", "Gone-Mod-1.0.0"} {
		writeCacheFile(t, filepath.Join(f.zips, name+".zip"), "zip "+name)
	}
	writeCacheFile(t, filepath.Join(f.blobs, f.keptBlob), "config")
	f.zipBlob, f.usedBlob = digestOf("orphan"), digestOf("used")
	for blob, zip := range map[string]string{f.zipBlob: "Orphan-Mod-1.0.0", f.usedBlob: "Used-Mod-1.0.0"} {
		if err := os.Link(filepath.Join(f.zips, zip+".zip"), filepath.Join(f.blobs, blob)); err != nil {
			t.Fatal(err)
		}
	}
	// Zips and builds are judged by their mtime, which is set back past the grace period. Setup
	// files are judged by their ctime, which cannot be, so the clock moves to just past the
	// grace period of everything written so far, and no further: a ctime the prune itself moves
	// stays inside it.
	old := time.Now().Add(-2 * CacheGrace)
	for _, path := range []string{
		filepath.Join(f.builds, "100"), filepath.Join(f.builds, "200"),
		filepath.Join(f.zips, "Used-Mod-1.0.0.zip"), filepath.Join(f.zips, "Setup-Mod-1.0.0.zip"),
		filepath.Join(f.zips, "Orphan-Mod-1.0.0.zip"), filepath.Join(f.zips, "Gone-Mod-1.0.0.zip"),
	} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	seeded := time.Now()
	w.c.CachePruner.Now = func() time.Time { return seeded.Add(CacheGrace + time.Nanosecond) }
	time.Sleep(20 * time.Millisecond)
	return f
}

func TestCacheInventoryCountsSharedBytesOnceAndOnlyWhenAllNamesGo(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)

	entries, err := w.c.CachePruner.Inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]CacheEntry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	for name, want := range map[string]struct {
		inUse       bool
		reclaimable bool
	}{
		"100": {true, false}, "200": {false, true},
		"Used-Mod-1.0.0": {true, false}, "Setup-Mod-1.0.0": {true, false}, "Gone-Mod-1.0.0": {false, true},
		f.keptBlob: {true, false},
		// Used-Mod's zip keeps the bytes, so its orphan blob frees nothing.
		f.usedBlob: {false, false},
	} {
		e, ok := byName[name]
		if !ok {
			t.Errorf("%s missing from the inventory", name)
			continue
		}
		if e.InUse() != want.inUse || (e.ReclaimableBytes > 0) != want.reclaimable {
			t.Errorf("%s: in use %v reclaimable %d, want in use %v reclaimable %v",
				name, e.InUse(), e.ReclaimableBytes, want.inUse, want.reclaimable)
		}
	}
	// Orphan-Mod's zip and blob are one inode: its size counts once between them.
	orphanZip, orphanBlob := byName["Orphan-Mod-1.0.0"], byName[f.zipBlob]
	if got := orphanZip.ReclaimableBytes + orphanBlob.ReclaimableBytes; got != orphanZip.SizeBytes {
		t.Errorf("orphan zip and blob reclaim %d bytes together, want %d once", got, orphanZip.SizeBytes)
	}
	if byName["Setup-Mod-1.0.0"].Setups != 1 || len(byName["100"].Servers) != 1 {
		t.Errorf("users not reported: setup mod %+v, build 100 %+v", byName["Setup-Mod-1.0.0"], byName["100"])
	}
}

func TestCachePruneRemovesOnlyWhatNothingUses(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)

	job, err := w.c.CachePruner.Submit(t.Context(), &jobs.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("prune job = %s %v, want succeeded", got.Status, got.Error)
	}
	for path, kept := range map[string]bool{
		filepath.Join(f.builds, "100"):                true,
		filepath.Join(f.builds, "200"):                false,
		filepath.Join(f.zips, "Used-Mod-1.0.0.zip"):   true,
		filepath.Join(f.zips, "Setup-Mod-1.0.0.zip"):  true,
		filepath.Join(f.zips, "Orphan-Mod-1.0.0.zip"): false,
		filepath.Join(f.zips, "Gone-Mod-1.0.0.zip"):   false,
		filepath.Join(f.blobs, f.keptBlob):            true,
		filepath.Join(f.blobs, f.zipBlob):             false,
		filepath.Join(f.blobs, f.usedBlob):            false,
		filepath.Join(f.builds, "200.trash"):          false,
	} {
		_, err := os.Stat(path)
		if exists := err == nil; exists != kept {
			t.Errorf("%s exists = %v after prune, want %v", path, exists, kept)
		}
	}
}

func TestCachePruneSparesWhatChangedWithinTheGracePeriod(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)
	w.c.CachePruner.Now = time.Now
	now := time.Now()
	for _, path := range []string{filepath.Join(f.builds, "200"), filepath.Join(f.zips, "Gone-Mod-1.0.0.zip")} {
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
	}

	job, err := w.c.CachePruner.Submit(t.Context(), &jobs.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("prune job = %s %v, want succeeded", got.Status, got.Error)
	}
	for _, path := range []string{
		filepath.Join(f.builds, "200"), filepath.Join(f.zips, "Gone-Mod-1.0.0.zip"), filepath.Join(f.blobs, f.zipBlob),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was pruned inside its grace period: %v", path, err)
		}
	}
}

// leaveBuild has inst-a go from build 200, which s1 was saved on, to build 100.
func leaveBuild(t *testing.T, w *world) {
	t.Helper()
	seed(t, w.db, `UPDATE instances SET game_build_id = '200' WHERE id = 'inst-a'`)
	if err := w.db.InTx(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		return store.TxSetInstanceBuildID(ctx, tx, "inst-a", "100")
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCacheKeepsTheBuildsAServerRanBefore asserts a build a server ran before is listed with that server and
// the version saved on it, is said to be held and survives a prune while the server keeps older builds or the
// version is kept, and goes, still naming the version, once neither holds.
func TestCacheKeepsTheBuildsAServerRanBefore(t *testing.T) {
	for _, tt := range []struct {
		name    string
		builds  int
		version bool
		kept    bool
	}{
		{name: "as an older build", builds: 1, kept: true},
		{name: "for a kept version", version: true, kept: true},
		{name: "for nothing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			f := seedCaches(t, w)
			leaveBuild(t, w)
			seed(t, w.db, `UPDATE instances SET game_builds_kept = ?`, tt.builds)
			seed(t, w.db, `UPDATE saved_setups SET kept = ?`, tt.version)
			entries, err := w.c.CachePruner.Inventory(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(entries, func(e CacheEntry) bool { return e.Name == "200" })
			if i < 0 {
				t.Fatal("build 200 missing from the inventory")
			}
			server := CacheServer{ID: "inst-a", Name: "inst-a"}
			build := &entries[i]
			if build.InUse() != tt.kept || build.Prunable == tt.kept || len(build.Servers) != 0 ||
				slices.Contains(build.HeldFor, server) != tt.kept {
				t.Errorf("build = %+v, want it in use and held for inst-a: %v", build, tt.kept)
			}
			want := []CacheVersion{{ID: "s1", Name: "s1", Server: server, Kept: tt.version}}
			if !slices.Equal(build.Versions, want) {
				t.Errorf("versions = %v, want %v", build.Versions, want)
			}
			before := GameFilesUnheld
			if tt.kept {
				before = GameFilesHeld
			}
			assertGameFiles(
				t,
				w,
				map[string]GameFiles{"200": before, "100": GameFilesHeld, "300": GameFilesMissing, "": ""},
			)
			pruneCache(t, w)
			if got := exists(filepath.Join(f.builds, "200")); got != tt.kept {
				t.Errorf("build 200 exists = %v after the prune, want %v", got, tt.kept)
			}
			after := GameFilesMissing
			if tt.kept {
				after = GameFilesHeld
			}
			assertGameFiles(t, w, map[string]GameFiles{"200": after})
		})
	}
}

// assertGameFiles asserts what is said of the copy of each game build in want.
func assertGameFiles(t *testing.T, w *world, want map[string]GameFiles) {
	t.Helper()
	files, err := w.c.CachePruner.GameFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for build, state := range want {
		if got := files(build); got != state {
			t.Errorf("game files of build %q = %q, want %q", build, got, state)
		}
	}
}

// TestDeletingAnOlderGame asserts a game build no server runs is deleted alone, also when its server and a kept
// version need it, and that one a server runs, one just used, one that is not there and any beside them stay.
func TestDeletingAnOlderGame(t *testing.T) {
	for _, tt := range []struct {
		name     string
		builds   []string
		prepare  func(t *testing.T, w *world, f *cacheFixture)
		want     string
		survives bool
	}{
		{name: "held", builds: []string{"200"}, want: "Deleted game 1.0.21 (build 200), freed "},
		{
			name: "run by a server", builds: []string{"200", "100"}, survives: true,
			want: "nothing was deleted: inst-a runs game build 100",
		},
		{
			name: "missing", builds: []string{"200", "300"}, survives: true,
			want: "nothing was deleted: game build 300 is not on this host",
		},
		{
			name: "just used", builds: []string{"200"}, survives: true,
			prepare: func(t *testing.T, _ *world, f *cacheFixture) {
				t.Helper()
				now := time.Now().Add(CacheGrace)
				if err := os.Chtimes(filepath.Join(f.builds, "200"), now, now); err != nil {
					t.Fatal(err)
				}
			},
			want: "nothing was deleted: game 1.0.21 (build 200) was used in the last hour",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			f := seedCaches(t, w)
			leaveBuild(t, w)
			seed(t, w.db, `UPDATE saved_setups SET kept = 1`)
			if err := w.db.SaveGameBuild(
				t.Context(),
				&store.GameBuild{BuildID: "200", GameVersion: "1.0.21"},
			); err != nil {
				t.Fatal(err)
			}
			if tt.prepare != nil {
				tt.prepare(t, w, &f)
			}
			job, err := w.c.CachePruner.SubmitDelete(t.Context(), &jobs.Spec{}, tt.builds)
			if err != nil {
				t.Fatal(err)
			}
			got := awaitJob(t, w, job.ID)
			said, status := deref(got.Message), jobs.StatusSucceeded
			if tt.survives {
				said, status = deref(got.Error), jobs.StatusFailed
			}
			if got.Status != status || !strings.HasPrefix(said, tt.want) {
				t.Errorf("job = %s %q, want %s %q", got.Status, said, status, tt.want)
			}
			if exists(filepath.Join(f.builds, "200")) != tt.survives {
				t.Errorf("build 200 left = %v, want %v", !tt.survives, tt.survives)
			}
			for _, path := range []string{
				filepath.Join(f.builds, "100"), filepath.Join(f.zips, "Gone-Mod-1.0.0.zip"), filepath.Join(f.blobs, f.zipBlob),
			} {
				if !exists(path) {
					t.Errorf("%s went with the game build", path)
				}
			}
		})
	}
}

// TestAGameGivenToAServerMeanwhileIsNotDeleted asserts a build handed out after the check stays, and that none
// goes while a download holds the cache.
func TestAGameGivenToAServerMeanwhileIsNotDeleted(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)
	p := w.c.CachePruner
	remove := func(cutoff time.Time) (err error) {
		jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
			_, err = p.removeBuilds(ctx, jh, []string{"200"}, cutoff)
			return nil
		})
		return err
	}
	if err := remove(time.Now().Add(-3 * CacheGrace)); !errors.Is(err, errNothingDeleted) {
		t.Errorf("removal of a build used after the cutoff = %v, want errNothingDeleted", err)
	}
	if _, err := p.Builds.Prune(t.Context(), f.builds, func(instance.BuildEntry) bool {
		if err := remove(
			time.Now(),
		); !errors.Is(err, errNothingDeleted) ||
			!errors.Is(err, instance.ErrBuildCacheBusy) {
			t.Errorf("removal while the cache is held = %v, want errNothingDeleted and ErrBuildCacheBusy", err)
		}
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(f.builds, "200")) {
		t.Error("build 200 was deleted")
	}
}

// TestOnlyAnOlderGameIsDeletable asserts the inventory gives a time to delete only to a build no server runs,
// an hour after its last use.
func TestOnlyAnOlderGameIsDeletable(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)
	leaveBuild(t, w)
	entries, err := w.c.CachePruner.Inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(f.builds, "200"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range entries {
		want := time.Time{}
		if entries[i].Name == "200" {
			want = info.ModTime().Add(CacheGrace)
		}
		if got := entries[i].DeletableAt; !got.Equal(want) {
			t.Errorf("%s deletable at %v, want %v", entries[i].Name, got, want)
		}
	}
}

// TestCachePruneReadsWhatServersKeepAgain asserts a server that starts keeping its older builds while the prune
// runs does not lose them.
func TestCachePruneReadsWhatServersKeepAgain(t *testing.T) {
	w := newWorld(t)
	f := seedCaches(t, w)
	leaveBuild(t, w)
	seed(t, w.db, `UPDATE instances SET game_builds_kept = 0`)
	// The prune asks for the time once it has read who uses what.
	now := w.c.CachePruner.Now
	w.c.CachePruner.Now = func() time.Time {
		if _, err := w.db.Writer.ExecContext(
			context.Background(),
			`UPDATE instances SET game_builds_kept = 1`,
		); err != nil {
			t.Error(err)
		}
		return now()
	}
	pruneCache(t, w)
	if !exists(filepath.Join(f.builds, "200")) {
		t.Error("build 200 was pruned although its server keeps it")
	}
}

// pruneCache runs a prune and requires it succeeded.
func pruneCache(t *testing.T, w *world) {
	t.Helper()
	job, err := w.c.CachePruner.Submit(t.Context(), &jobs.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if got := awaitJob(t, w, job.ID); got.Status != jobs.StatusSucceeded {
		t.Fatalf("prune job = %s %v, want succeeded", got.Status, deref(got.Error))
	}
}
