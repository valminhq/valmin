package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// lastRollbackOf is what the list of versions says of the last rollback of inst-a.
func lastRollbackOf(t *testing.T, rt *Server, u *store.User) *lastRollbackView {
	t.Helper()
	rec := as(rt, u, httptest.NewRequest(http.MethodGet, setupsURL, http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s, want 200", rec.Code, rec.Body)
	}
	var list setupListView
	decodeInto(t, rec, &list)
	return list.LastRollback
}

// newDriftedServer is a newGameRollback whose server also has another mod version, another config, another name and
// a world played on since.
func newDriftedServer(t *testing.T) *gameRollback {
	t.Helper()
	w := newGameRollback(t, "stopped")
	seed(t, w.db, `DELETE FROM instance_mods`)
	setupTestMod(t, w.db, w.dataDir, "Ns-One", source.Thunderstore, "2.0.0", "two", false, true, false, "unknown")
	writeServerFile(t, w.dataDir, "BepInEx/config/late.cfg", "a = 1\n")
	seed(t, w.db, `UPDATE instances SET server_name = 'Later' WHERE id = 'inst-a'`)
	return w
}

// parts is everything of inst-a that a rollback can change: its files, its worlds, its mods, its name and its game.
func (w *gameRollback) parts(t *testing.T) string {
	t.Helper()
	lines := append(diskTree(t, filepath.Join(w.dataDir, "server")),
		diskTree(t, filepath.Join(worldsDirOfID(t, w.db, "inst-a"), "worlds_local"))...)
	return strings.Join(append(lines, w.text(t, `SELECT server_name || ' ' || game_build_id || ' ' ||
		(SELECT GROUP_CONCAT(full_name || version) FROM instance_mods) FROM instances WHERE id = 'inst-a'`)), "\n")
}

// request is the body of the rollback that u offers.
func (u *rollbackUndoView) request() map[string]any {
	body := map[string]any{"mods": u.Mods, "configs": u.Configs, "mods_only": !u.Settings, "game": u.Game}
	if u.WorldBackupID != nil {
		body["world_backup_id"] = *u.WorldBackupID
	}
	return body
}

// TestAnyMixOfPartsCanBeUndone asserts that after a rollback of any parts the server offers to undo those that
// changed, and that doing so brings back exactly the server from before.
func TestAnyMixOfPartsCanBeUndone(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		body  map[string]any
		world bool
		want  store.RollbackParts
	}{
		"mods, configs and settings": {
			body: map[string]any{}, want: store.RollbackParts{Mods: true, Configs: true, Settings: true},
		},
		"mods":    {body: map[string]any{"configs": false, "mods_only": true}, want: store.RollbackParts{Mods: true}},
		"configs": {body: map[string]any{"mods": false, "mods_only": true}, want: store.RollbackParts{Configs: true}},
		"settings": {
			body: map[string]any{"mods": false, "configs": false}, want: store.RollbackParts{Settings: true},
		},
		"the game": {
			body: map[string]any{"mods": false, "configs": false, "mods_only": true, "game": true},
			want: store.RollbackParts{Game: true},
		},
		"the world": {
			body:  map[string]any{"mods": false, "configs": false, "mods_only": true},
			world: true, want: store.RollbackParts{World: true},
		},
		"everything": {
			body: map[string]any{"game": true}, world: true,
			want: store.RollbackParts{Mods: true, Configs: true, Settings: true, Game: true, World: true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newDriftedServer(t)
			if got := lastRollbackOf(t, w.rt, w.admin); got != nil {
				t.Fatalf("before any rollback it says %+v, want nothing", got)
			}
			if tt.world {
				tt.body["world_backup_id"] = takeBackup(t, w.rt, w.admin)
				saved := filepath.Join(worldsDirOfID(t, w.db, "inst-a"), "worlds_local", "World.fwl")
				if err := os.WriteFile(saved, fwlBytes(37, "World "), 0o664); err != nil {
					t.Fatal(err)
				}
			}
			before := w.parts(t)
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, tt.body)
			if job.Status != jobs.StatusSucceeded {
				t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
			}
			if w.parts(t) == before {
				t.Fatal("the rollback changed nothing")
			}

			last := lastRollbackOf(t, w.rt, w.admin)
			if last == nil || last.Undo == nil || len(last.Lost) > 0 || last.StartFailed {
				t.Fatalf("last rollback = %+v, want one that can be undone", last)
			}
			if last.Name != w.saved.Name || deref(last.SetupID) != w.saved.ID {
				t.Errorf("it names %q (%s), want the version gone back to", last.Name, deref(last.SetupID))
			}
			if (last.Undo.WorldBackupID != nil) != tt.world || last.Undo.RollbackParts != tt.want {
				t.Errorf("undo = %+v, want %+v with a world %t", last.Undo, tt.want, tt.world)
			}
			if game := tt.body["game"] == true; (last.Game == nil) != game {
				t.Errorf("game still to go back to = %+v, with the game back %t", last.Game, game)
			}

			job = rollbackJob(t, w.rt, w.admin, last.Undo.SetupID, last.Undo.request())
			if job.Status != jobs.StatusSucceeded {
				t.Fatalf("undo = %s %q", job.Status, deref(job.Error))
			}
			if after := w.parts(t); after != before {
				t.Errorf("after the undo the server is\n%s\nwant\n%s", after, before)
			}
			if again := lastRollbackOf(
				t,
				w.rt,
				w.admin,
			); again == nil || again.Undo == nil ||
				deref(again.SetupID) != last.Undo.SetupID {
				t.Errorf("after the undo it says %+v, want the undo, which can be undone itself", again)
			}
		})
	}
}

// TestTheUndoUsesTheNewestVersionWhenNoNewOneIsSaved asserts a rollback of a server that its newest version already
// holds offers that version.
func TestTheUndoUsesTheNewestVersionWhenNoNewOneIsSaved(t *testing.T) {
	t.Parallel()
	w := newDriftedServer(t)
	held := setupTestSave(t, w.rt, w.db, w.admin, "just now")
	body := map[string]any{"mods": false, "mods_only": true}
	if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, body); job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM saved_setups WHERE automatic`); n != 0 {
		t.Fatalf("%d automatic versions, want none", n)
	}
	if last := lastRollbackOf(t, w.rt, w.admin); last == nil || last.Undo == nil || last.Undo.SetupID != held.ID {
		t.Errorf("last rollback = %+v, want an undo to %s", last, held.ID)
	}
}

// TestTheLastRollbackIsForgottenOnceSomethingChanged asserts what ends the offer to undo a rollback, and what it says
// when only a part of it can be brought back.
func TestTheLastRollbackIsForgottenOnceSomethingChanged(t *testing.T) {
	t.Parallel()
	gone := func(last *lastRollbackView) bool { return last == nil }
	lostWorld := func(last *lastRollbackView) bool {
		return slices.Equal(last.Lost, []control.NoticePart{control.PartWorld})
	}
	statement := func(query string) func(*testing.T, *gameRollback) {
		return func(t *testing.T, w *gameRollback) { t.Helper(); seed(t, w.db, query) }
	}
	later := func(kind jobs.Kind) func(*testing.T, *gameRollback) {
		return func(t *testing.T, w *gameRollback) {
			t.Helper()
			id := "inst-a"
			seedJob(t, w.db, store.NewID(), kind.String(), jobs.StatusSucceeded, &id)
			seed(t, w.db, `UPDATE job_runs SET finished_at = created_at WHERE kind = ?`, kind.String())
		}
	}
	for name, tt := range map[string]struct {
		then func(*testing.T, *gameRollback)
		want func(*lastRollbackView) bool
	}{
		"nothing": {
			func(*testing.T, *gameRollback) {},
			func(last *lastRollbackView) bool {
				return last != nil && last.Undo != nil && last.Undo.WorldBackupID != nil
			},
		},
		"a mod was switched off":      {later(jobs.KindModToggle), gone},
		"another world was restored":  {later(jobs.KindRestore), gone},
		"its job is no longer listed": {statement(`DELETE FROM job_runs WHERE kind = 'setup_restore'`), gone},
		"its files are not in place": {
			statement(`UPDATE instances SET unfinished_rollback = 'x' WHERE id = 'inst-a'`), gone,
		},
		"a config was saved": {
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				writeServerFile(t, w.dataDir, "BepInEx/config/"+seededConfigFile, "[A]\nb = 1\n")
				if rec := putRawConfig(t, w.rt, w.admin, "[A]\nb = 2\n"); rec.Code >= http.StatusBadRequest {
					t.Fatalf("save = %d %s", rec.Code, rec.Body)
				}
			}, gone,
		},
		"a config was deleted": {
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				writeServerFile(t, w.dataDir, "BepInEx/config/"+seededConfigFile, "[A]\nb = 1\n")
				rec := as(w.rt, w.admin,
					httptest.NewRequest(http.MethodDelete, configURL("/"+seededConfigFile), http.NoBody))
				if rec.Code != http.StatusNoContent {
					t.Fatalf("delete = %d %s, want 204", rec.Code, rec.Body)
				}
			}, gone,
		},
		"the game from before was pruned": {
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				cached := filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), laterBuild)
				if err := os.RemoveAll(cached); err != nil {
					t.Fatal(err)
				}
			},
			func(last *lastRollbackView) bool {
				return last != nil && last.Undo != nil && !last.Undo.Game && last.Undo.Mods &&
					slices.Equal(last.Lost, []control.NoticePart{control.PartGame})
			},
		},
		"the version from before was deleted": {
			statement(`DELETE FROM saved_setups WHERE automatic`),
			func(last *lastRollbackView) bool { return last != nil && last.Undo == nil && len(last.Lost) == 5 },
		},
		"the version gone back to was deleted": {
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				seed(t, w.db, `DELETE FROM saved_setups WHERE id = ?`, w.saved.ID)
			},
			func(last *lastRollbackView) bool {
				return last != nil && last.SetupID == nil && last.Name == "known good" && last.Undo != nil
			},
		},
		"another world was loaded": {
			statement(`UPDATE instances SET world_name = 'Other' WHERE id = 'inst-a'`),
			func(last *lastRollbackView) bool {
				return last != nil && last.Undo != nil && last.Undo.WorldBackupID == nil && !last.Undo.World && lostWorld(last) && last.Undo.Mods
			},
		},
		"the archive of the world is gone": {
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				if err := os.Remove(w.text(t, `SELECT path FROM backups ORDER BY created_at DESC, id DESC LIMIT 1`)); err != nil {
					t.Fatal(err)
				}
			},
			func(last *lastRollbackView) bool {
				return last != nil && last.Undo != nil && last.Undo.WorldBackupID == nil && !last.Undo.World && lostWorld(last)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newDriftedServer(t)
			body := map[string]any{"game": true, "world_backup_id": takeBackup(t, w.rt, w.admin)}
			if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, body); job.Status != jobs.StatusSucceeded {
				t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
			}
			tt.then(t, w)
			if last := lastRollbackOf(t, w.rt, w.admin); !tt.want(last) {
				t.Errorf("last rollback = %+v", last)
			}
		})
	}
}

// TestTheLastRollbackSaysWhenItIsFinal asserts a rollback of a server that could not be saved says that nothing
// undoes it, and one that changed nothing says nothing.
func TestTheLastRollbackSaysWhenItIsFinal(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	run := func() *lastRollbackView {
		t.Helper()
		if job := rollbackJob(t, rt, admin, saved.ID, map[string]any{}); job.Status != jobs.StatusSucceeded {
			t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
		}
		return lastRollbackOf(t, rt, admin)
	}
	// The name of the loaded world is no part of a rollback.
	seed(t, db, `UPDATE instances SET world_name = 'Other' WHERE id = 'inst-a'`)
	if last := run(); last != nil {
		t.Errorf("after a rollback that changed nothing it says %+v, want nothing", last)
	}
	writeServerFile(t, dataDir, "BepInEx/config/late.cfg", "a = 1\n")
	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	if last := run(); last == nil || last.Undo != nil || len(last.Lost) == 0 {
		t.Errorf("last rollback = %+v, want one that cannot be undone", last)
	}
}

// TestTheLastRollbackOffersTheRest asserts a rollback without the game whose start failed says so and names the game
// that is still to go back to, and that a kept, unreadable world counts as changed.
func TestTheLastRollbackOffersTheRest(t *testing.T) {
	t.Parallel()
	w := newDriftedServer(t)
	w.rt.instances.Runtime.(*runtime.Fake).OnStart = func(c *runtime.FakeContainer) { c.Exit(1) }
	if job := rollbackJob(
		t,
		w.rt,
		w.admin,
		w.saved.ID,
		map[string]any{"start": true},
	); job.Status != jobs.StatusFailed {
		t.Fatalf("rollback = %s, want a failed start", job.Status)
	}
	last := lastRollbackOf(t, w.rt, w.admin)
	if last == nil || !last.StartFailed || last.Game == nil || last.Game.Build != savedBuild ||
		deref(last.Game.GameVersion) != "1.0.21" {
		t.Errorf("last rollback = %+v, want a failed start and the game 1.0.21", last)
	}
	cached := filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), savedBuild)
	if err := os.RemoveAll(cached); err != nil {
		t.Fatal(err)
	}
	if last := lastRollbackOf(t, w.rt, w.admin); last == nil || last.Game != nil {
		t.Errorf("last rollback = %+v, want no game that the panel has no copy of", last)
	}

	w = newDriftedServer(t)
	seed(t, w.db, `UPDATE game_builds SET world_version = 36 WHERE build_id = ?`, savedBuild)
	body := map[string]any{"mods": false, "configs": false, "mods_only": true, "game": true, "allow_new_world": true}
	if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, body); job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	last = lastRollbackOf(t, w.rt, w.admin)
	if last == nil || last.Undo == nil || last.Undo.WorldBackupID == nil {
		t.Errorf("last rollback = %+v, want an undo with the world backed up before", last)
	}
}

// TestAWorldAloneThatIsLostIsFinal asserts a rollback of only the world cannot be undone without the backup taken
// before it.
func TestAWorldAloneThatIsLostIsFinal(t *testing.T) {
	t.Parallel()
	w := newDriftedServer(t)
	body := map[string]any{
		"mods": false, "configs": false, "mods_only": true, "world_backup_id": takeBackup(t, w.rt, w.admin),
	}
	if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, body); job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	seed(t, w.db, `UPDATE instances SET world_name = 'Other' WHERE id = 'inst-a'`)
	if last := lastRollbackOf(t, w.rt, w.admin); last == nil || last.Undo != nil || len(last.Lost) == 0 {
		t.Errorf("last rollback = %+v, want one that cannot be undone", last)
	}
}

// TestAnEditedModFileCountsAsAChangeOfTheMods asserts a file changed beside a plugin comes back with the undo, though
// the panel has no record of the change, and that a version that already holds it changes nothing.
func TestAnEditedModFileCountsAsAChangeOfTheMods(t *testing.T) {
	t.Parallel()
	const plugin, edited = "BepInEx/plugins/Ns-One.dll", "edited"
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	run := func(id string, body map[string]any) *lastRollbackView {
		t.Helper()
		if job := rollbackJob(t, rt, admin, id, body); job.Status != jobs.StatusSucceeded {
			t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
		}
		return lastRollbackOf(t, rt, admin)
	}
	writeServerFile(t, dataDir, plugin, edited)
	last := run(saved.ID, map[string]any{})
	setupTestFile(t, serverPath(dataDir, plugin), "one")
	if last == nil || last.Undo == nil || last.Undo.RollbackParts != (store.RollbackParts{Mods: true}) {
		t.Fatalf("last rollback = %+v, want an undo of the mods", last)
	}
	run(last.Undo.SetupID, last.Undo.request())
	setupTestFile(t, serverPath(dataDir, plugin), edited)

	same := setupTestSave(t, rt, db, admin, "with the edit")
	if last := run(same.ID, map[string]any{}); last != nil {
		t.Errorf("after a rollback that changed nothing it says %+v, want nothing", last)
	}
}

// TestTheListNamesTheVersionBeforeAGameUpdate asserts the list names it only while it leads back to the game from
// before the newest update: not after a rollback, whose own version holds the game just left.
func TestTheListNamesTheVersionBeforeAGameUpdate(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	before := func() string {
		t.Helper()
		rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodGet, setupsURL, http.NoBody))
		var list setupListView
		decodeInto(t, rec, &list)
		return deref(list.SetupBeforeUpdate)
	}
	if got := before(); got != "" {
		t.Errorf("without an update it names %q, want none", got)
	}
	seedRun(t, w.db, "update", jobs.KindGameUpdate, jobs.StatusSucceeded, "{}", time.Now().Add(-time.Minute))
	seedRun(t, w.db, "failed", jobs.KindSetupRestore, jobs.StatusFailed, "{}", time.Now())
	if got := before(); got != w.saved.ID {
		t.Errorf("after an update it names %q, want %s", got, w.saved.ID)
	}

	cached := filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), savedBuild)
	if err := os.Rename(cached, cached+"-away"); err != nil {
		t.Fatal(err)
	}
	if got := before(); got != "" {
		t.Errorf("without a copy of the game it names %q, want none", got)
	}
	if err := os.Rename(cached+"-away", cached); err != nil {
		t.Fatal(err)
	}

	if job := rollbackJob(
		t,
		w.rt,
		w.admin,
		w.saved.ID,
		map[string]any{"game": true},
	); job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	if err := w.db.ForgetLastRollback(t.Context(), "inst-a"); err != nil {
		t.Fatal(err)
	}
	if got := before(); got != "" {
		t.Errorf("after a rollback it names %q, want none", got)
	}
	seed(t, w.db, `UPDATE job_runs SET status = ? WHERE kind = 'setup_restore'`, jobs.StatusFailed)
	if got := before(); got != "" {
		t.Errorf("after a rollback whose files were put in place later it names %q, want none", got)
	}

	seedRun(t, w.db, "later", jobs.KindGameUpdate, jobs.StatusSucceeded, "{}", time.Now().Add(time.Hour))
	setupTestSave(t, w.rt, w.db, w.admin, "on the game that runs now")
	if got := before(); got != "" {
		t.Errorf("with a version saved since it names %q, want none", got)
	}
}
