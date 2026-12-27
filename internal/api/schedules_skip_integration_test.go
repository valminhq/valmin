//go:build integration

package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// listFixtureMods lists the given versions of plugin mods in the catalogue, the last one of each as its latest.
func listFixtureMods(t *testing.T, db *store.DB, mods ...[2]string) {
	t.Helper()
	pkgs := make([]modPackageFixture, 0, len(mods))
	for _, m := range mods {
		name, version := m[0], m[1]
		pkgs = append(pkgs, modPackageFixture{
			fullName: "Fixture-" + name, version: version, deps: []string{},
			files: map[string]string{"manifest.json": "{}", "plugins/" + name + ".dll": name + " " + version},
		})
	}
	corpusIndexFromFixtures(t, db, pkgs)
}

// awaitVersions waits until the server runs build and mods, as an update applied after its test does.
func (s *versionedServer) awaitVersions(t *testing.T, build string, mods map[string]string) {
	t.Helper()
	var got string
	var have map[string]string
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		var err error
		if got, err = instance.InstalledBuildID(s.dataDir); err != nil {
			continue // The update is swapping the server folder.
		}
		if have = modVersions(t, s.db); got == build && maps.Equal(have, mods) {
			return
		}
	}
	t.Fatalf("the server runs build %s with %v, want %s with %v", got, have, build, mods)
}

// runUpdate makes the schedule due, and waits for its run to end with the server on build and mods. An update test
// applies what it found in a job of its own.
func (s *versionedServer) runUpdate(t *testing.T, kind, schedule, build string, mods map[string]string) {
	t.Helper()
	succeeded := func(id string) {
		t.Helper()
		if job := waitForJobTerminal(t, s.rt, s.admin, id); job.Status != "succeeded" {
			t.Fatalf("%s run, %s job = %s: %s (%s)", kind, job.Kind, job.Status, deref(job.Error), deref(job.Message))
		}
	}
	succeeded(tickSchedule(t, s.rt, s.db, schedule).ID)
	s.awaitVersions(t, build, mods)
	if kind == "update_test" {
		succeeded(lastJobOfKind(t, s.db, "update_apply"))
	}
}

// removeCopyContainer removes the container of an update test's copy, when a failed run left one.
func (s *versionedServer) removeCopyContainer(t *testing.T) {
	t.Helper()
	testCopy, err := s.db.InstanceTestCopy(context.WithoutCancel(t.Context()), seededInstanceID)
	if err != nil {
		t.Errorf("find a test copy left behind: %v", err)
	}
	if err != nil || testCopy == nil || testCopy.ContainerID == nil {
		return
	}
	err = s.rt.instances.Runtime.ForceRemove(context.WithoutCancel(t.Context()), *testCopy.ContainerID)
	if err != nil && !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("remove the test copy's container: %v", err)
	}
}

// TestASchedulePassesOverWhatWasUndone runs both schedules that install updates on a server whose mod update was
// undone and whose newest build is skipped, which changes nothing, and then each of them once a newer build and
// one newer mod are out, which installs those and leaves the undone mod alone. While only the mod is newer, an update
// test installs it and leaves the game.
func TestASchedulePassesOverWhatWasUndone(t *testing.T) {
	const skippedBuild = "21981580"
	for kind := range updateSchedules {
		t.Run(kind, func(t *testing.T) {
			s := newVersionedServer(t)
			t.Cleanup(func() { s.removeCopyContainer(t) })
			seed(t, s.db, `UPDATE instances SET modded = TRUE WHERE id = ?`, seededInstanceID)
			listFixtureMods(t, s.db, [2]string{"Bad", "1.0.0"}, [2]string{"Good", "1.0.0"})
			installOK(t, s.rt, s.admin, "Fixture-Bad", "1.0.0")
			installOK(t, s.rt, s.admin, "Fixture-Good", "1.0.0")
			undone := modVersions(t, s.db)

			listFixtureMods(t, s.db, [2]string{"Bad", "1.1.0"}, [2]string{"Good", "1.1.0"})
			s.run(t, http.MethodPost, s.url("/mods/updates"), applyUpdatesRequest{Targets: []manager.UpdateTarget{
				{FullName: "Fixture-Bad", Source: "thunderstore", Version: "1.1.0"},
				{FullName: "Fixture-Good", Source: "thunderstore", Version: "1.1.0"},
			}})
			s.run(
				t,
				http.MethodPost,
				s.url("/setups/"+automaticSetup(t, s.db, "Before updating")+"/rollback"),
				map[string]any{},
			)
			if got := modVersions(t, s.db); !maps.Equal(got, undone) {
				t.Fatalf("mods after the undo = %v, want %v", got, undone)
			}
			s.send(t, http.MethodPatch, s.url(""), map[string]any{"game_branch": "public"}, http.StatusOK)
			observePublicBuild(t, s.db, skippedBuild)
			skipOfferedBuild(t, s.rt, s.admin, skippedBuild)

			var schedule string
			for each := range updateSchedules {
				id := seedUpdateSchedule(t, s.db, each)
				if each == kind {
					schedule = id
				}
				if row := tickSchedule(t, s.rt, s.db, id); row.Status != "cancelled" {
					t.Errorf("%s with everything skipped = %s, want a recorded skip", each, row.Status)
				}
			}
			s.awaitVersions(t, firstBuild, undone)

			want := maps.Clone(undone)
			if kind == "update_test" {
				// A newer mod alone moves, on the game the server has.
				listFixtureMods(t, s.db, [2]string{"Good", "1.2.0"})
				want["Fixture-Good"] = "1.2.0"
				s.runUpdate(t, kind, schedule, firstBuild, want)
			}
			observePublicBuild(t, s.db, thirdBuild)
			listFixtureMods(t, s.db, [2]string{"Good", "1.3.0"})
			want["Fixture-Good"] = "1.3.0"
			s.runUpdate(t, kind, schedule, thirdBuild, want)
			if skips, err := s.db.UpdateSkips(t.Context(), seededInstanceID); err != nil ||
				!skips.Mod("Fixture-Bad", "1.1.0") || skips.Mod("Fixture-Good", "1.1.0") {
				t.Errorf("skips = %+v, %v; want only Fixture-Bad 1.1.0 left", skips, err)
			}
		})
	}
}
