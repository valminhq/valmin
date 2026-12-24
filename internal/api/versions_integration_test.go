//go:build integration

package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/store"
)

// The builds the SteamCMD stub installs, in the order these tests run them. The last two are numbered against
// that order.
const (
	firstBuild  = "20460518"
	secondBuild = "21981591"
	thirdBuild  = "21981590"
)

// versionedServer is a stopped modded server that installs the stub's builds and prunes the cache.
type versionedServer struct {
	rt      *Server
	db      *store.DB
	admin   *store.User
	dataDir string
}

// newVersionedServer seeds one on firstBuild with a world and the mod Fixture-Replay.
func newVersionedServer(t *testing.T) *versionedServer {
	t.Helper()
	if os.Getuid() != instance.WantCloneUID {
		t.Skip("downloading a build requires uid 10000; run make test-integration-as-panel")
	}
	rt, db, docker, admin := lifecycleRouter(t)
	seedRealInstance(t, rt, db, docker, seededInstanceID)
	s := &versionedServer{
		rt: rt, db: db, admin: admin, dataDir: instance.DataDir(rt.instances.Cfg.Data.Root, seededInstanceID),
	}
	files := map[string]string{
		"doorstop_libs/libdoorstop_x64.so":    "synthetic loader",
		"BepInEx/plugins/Fixture/Fixture.dll": "synthetic plugin",
	}
	manifest := make([]installer.ManifestEntry, 0, len(files))
	for path, body := range files {
		sum := sha256.Sum256([]byte(body))
		manifest = append(manifest, installer.ManifestEntry{Path: path, SHA256: hex.EncodeToString(sum[:])})
		writeServerFile(t, s.dataDir, path, body)
	}
	corpusIndexFromFixtures(t, db, []modPackageFixture{{
		fullName: "Fixture-Replay", version: "1.0.0", deps: []string{}, files: files,
	}})
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WriteInstanceMods(t.Context(), seededInstanceID, []store.InstanceMod{{
		Source: source.Thunderstore, InstanceID: seededInstanceID, FullName: "Fixture-Replay", Version: "1.0.0",
		InstalledAs: store.InstalledExplicit, Side: store.SideUnknown, Enabled: true, FileManifest: string(encoded),
	}}); err != nil {
		t.Fatal(err)
	}
	writeServerFile(t, s.dataDir, "BepInEx/config/Fixture.cfg", "Setting = mine\n")
	observeBranches(t, db)
	s.update(t, "default_old", firstBuild)
	seedWorldOnDisk(t, db)
	s.playOn(t, "first")
	return s
}

// send requires status want of one request to the server's path.
func (s *versionedServer) send(t *testing.T, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := as(s.rt, s.admin, httptest.NewRequest(method, path, jsonBody(t, body)))
	if rec.Code != want {
		t.Fatalf("%s %s = %d (%s), want %d", method, path, rec.Code, rec.Body, want)
	}
	return rec
}

// run requires that the job a request starts succeeds, and returns its result line.
func (s *versionedServer) run(t *testing.T, method, path string, body any) string {
	t.Helper()
	var accepted jobView
	decodeInto(t, s.send(t, method, path, body, http.StatusAccepted), &accepted)
	final := waitForJobTerminal(t, s.rt, s.admin, accepted.JobID)
	if final.Status != "succeeded" {
		t.Fatalf("%s %s = %s: %s", method, path, final.Status, deref(final.Error))
	}
	return deref(final.Message)
}

// url is the server's address with path after it.
func (s *versionedServer) url(path string) string {
	return "/api/v1/instances/" + seededInstanceID + path
}

// update puts the server on branch, which has to install build, and returns the result line.
func (s *versionedServer) update(t *testing.T, branch, build string) string {
	t.Helper()
	change := map[string]any{"game_branch": branch}
	if branch == "public-test" {
		change["game_branch_password"] = "letmein"
	}
	s.send(t, http.MethodPatch, s.url(""), change, http.StatusOK)
	line := s.run(t, http.MethodPost, updatePath(seededInstanceID), map[string]bool{"confirm_modded": true})
	if got, err := instance.InstalledBuildID(s.dataDir); err != nil || got != build {
		t.Fatalf("installed build = %q, %v; want %s", got, err, build)
	}
	return line
}

// playOn changes the server's world, as playing on it does.
func (s *versionedServer) playOn(t *testing.T, play string) {
	t.Helper()
	path := filepath.Join(worldsDirOf(t, s.db), "worlds_local", "World.db")
	if err := os.WriteFile(path, append(dbBytes(), play...), 0o664); err != nil {
		t.Fatal(err)
	}
}

// prune prunes the cache as it is two hours from now, past the grace period of everything in it.
func (s *versionedServer) prune(t *testing.T) {
	t.Helper()
	pruner := s.rt.instances.ctl.CachePruner
	pruner.Now = func() time.Time { return time.Now().Add(2 * control.CacheGrace) }
	s.run(t, http.MethodPost, "/api/v1/admin/cache/prune", nil)
}

// versions lists the server's saved versions, newest first.
func (s *versionedServer) versions(t *testing.T) []setupDetailView {
	t.Helper()
	var list setupListView
	decodeInto(t, s.send(t, http.MethodGet, s.url("/setups"), nil, http.StatusOK), &list)
	return list.Items
}

// on returns the server's only version saved on build.
func (s *versionedServer) on(t *testing.T, build string) setupDetailView {
	t.Helper()
	var found []setupDetailView
	for _, v := range s.versions(t) {
		if v.GameBuildID == build {
			found = append(found, v)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d versions on build %s, want 1", len(found), build)
	}
	return found[0]
}

// cached reports whether the panel has a complete copy of build.
func (s *versionedServer) cached(build string) bool {
	return instance.BuildCached(instance.CacheDir(s.rt.instances.Cfg.Data.Root), build)
}

// assertComplete asserts everything version needs is on this host: its game, every file of its mods and
// config, and the backup of the world as play left it, with the bytes recorded for it.
func (s *versionedServer) assertComplete(t *testing.T, version *setupDetailView, play string) {
	t.Helper()
	if !s.cached(version.GameBuildID) || deref(version.GameFiles) != "held" {
		t.Errorf("game of %q: cached %v, files %q; want it held", version.Name,
			s.cached(version.GameBuildID), deref(version.GameFiles))
	}
	var preview setupPreviewView
	decodeInto(t, s.send(t, http.MethodGet, s.url("/setups/"+version.ID+"/preview"), nil, http.StatusOK), &preview)
	if !preview.Ready || len(preview.Setup.Mods) != 1 || len(preview.Setup.Configs) != 1 {
		t.Errorf("preview of %q: ready %v, problems %v, %d mods, %d configs; want one of each, ready", version.Name,
			preview.Ready, preview.Problems, len(preview.Setup.Mods), len(preview.Setup.Configs))
	}
	if version.WorldBackup == nil {
		t.Fatalf("%q links no world backup", version.Name)
	}
	row, err := s.db.BackupByID(t.Context(), seededInstanceID, version.WorldBackup.ID)
	if err != nil || row == nil {
		t.Fatalf("the backup of %q = %v, %v", version.Name, row, err)
	}
	archive, err := os.ReadFile(row.Path)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != row.SHA256 {
		t.Errorf("the backup of %q does not have the bytes recorded for it", version.Name)
	}
	s.playOn(t, "something else")
	s.run(t, http.MethodPost, s.url("/backups/"+row.ID+"/restore"), nil)
	world, err := os.ReadFile(filepath.Join(worldsDirOf(t, s.db), "worlds_local", "World.db"))
	if err != nil || !strings.HasSuffix(string(world), play) {
		t.Errorf("the restored world ends in %q, %v; want %q", world[max(0, len(world)-20):], err, play)
	}
}

// TestAGameUpdateAndAPruneLoseNothingTheServerKeeps updates a server through three builds, the last with a
// lower number than the one before, with every other count at its lowest. After a reinstall, more versions, more
// backups and a prune, the build it ran last is there with its version, mods and world, and the first is gone. With
// no older build kept, both are.
func TestAGameUpdateAndAPruneLoseNothingTheServerKeeps(t *testing.T) {
	for name, kept := range map[string]int{"one older game kept": 1, "none kept": 0} {
		t.Run(name, func(t *testing.T) {
			s := newVersionedServer(t)
			s.send(t, http.MethodPatch, s.url(""), map[string]any{
				"game_builds_kept": kept, "setup_versions_kept": 1, "setup_worlds_kept": 0, "backup_keep_cold": 1,
			}, http.StatusOK)
			s.update(t, "public-test", secondBuild)
			s.playOn(t, "second")
			line := s.update(t, "public", thirdBuild)
			if !strings.Contains(line, "Saved first: “Before ") {
				t.Errorf("result = %q, want it to name the version saved first", line)
			}
			s.playOn(t, "third")
			s.run(t, http.MethodDelete, s.url("/mods/Fixture-Replay"), nil)
			s.update(t, "public", thirdBuild)
			for _, play := range []string{"fourth", "fifth"} {
				s.playOn(t, play)
				s.run(t, http.MethodPost, s.url("/backups"), nil)
			}
			s.prune(t)

			if s.cached(firstBuild) || !s.cached(thirdBuild) {
				t.Errorf("cached: first build %v, running build %v; want only the running one",
					s.cached(firstBuild), s.cached(thirdBuild))
			}
			if kept == 0 {
				if s.cached(secondBuild) {
					t.Error("the older build is still there although the server keeps none")
				}
				return
			}
			version := s.on(t, secondBuild)
			s.assertComplete(t, &version, "second")
		})
	}
}

// TestAVersionSavedByHandOutlivesTheNextUpdate saves a version by hand on a server with the settings it is
// created with, updates the game and prunes. The version got the world backup of the update, which saved no
// second one, and everything in it is still there.
func TestAVersionSavedByHandOutlivesTheNextUpdate(t *testing.T) {
	s := newVersionedServer(t)
	s.run(t, http.MethodPost, s.url("/setups"),
		map[string]any{"name": "Working setup", "link_next_world_backup": true})
	line := s.update(t, "public", thirdBuild)
	if !strings.Contains(line, "The server was already saved as “Working setup”") {
		t.Errorf("result = %q, want it to name the version saved by hand", line)
	}
	s.prune(t)
	version := s.on(t, firstBuild)
	s.assertComplete(t, &version, "first")
}
