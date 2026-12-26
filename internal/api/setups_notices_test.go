package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/setupblob"
	"github.com/valminhq/valmin/internal/store"
)

// observeBuilds records an update check that found build on the Steam branch named branch.
func observeBuilds(t *testing.T, db *store.DB, branch, build string) {
	t.Helper()
	if err := db.KVSet(t.Context(), instance.PublicBuildKey, instance.PublicBuild{
		BuildID: laterBuild, ObservedAt: time.Now().UTC(),
		Branches: []instance.SteamBranch{{Name: "public", BuildID: laterBuild}, {Name: branch, BuildID: build}},
	}); err != nil {
		t.Fatal(err)
	}
}

// TestThePreviewSaysWhatBringingBackTheGameMeans asserts the preview of a rollback with the game names each
// consequence it has and only then, and never keeps the rollback from running for one.
func TestThePreviewSaysWhatBringingBackTheGameMeans(t *testing.T) {
	t.Parallel()
	uncache := func(t *testing.T, w *gameRollback) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), laterBuild)); err != nil {
			t.Fatal(err)
		}
	}
	add := func(rel string) func(*testing.T, *gameRollback) {
		return func(t *testing.T, w *gameRollback) { t.Helper(); writeServerFile(t, w.dataDir, rel, "mine") }
	}
	network := func(t *testing.T, w *gameRollback) {
		t.Helper()
		seed(t, w.db, `UPDATE game_builds SET network_version = 41 WHERE build_id = ?`, savedBuild)
	}
	for name, tt := range map[string]struct {
		part control.NoticePart
		// text starts the notice, and names, in the notice that must show, says which.
		text, names string
		// before is how the server differs when the notice must not show, and after when it must.
		before, after func(*testing.T, *gameRollback)
	}{
		"no copy of the game it leaves": {control.PartGame, "Valmin has no copy of", "Valheim 1.0.32.", nil, uncache},
		"the build updates skip": {
			control.PartGame, "Updates will skip", "Valheim 1.0.32 until a newer one is out.",
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				seed(t, w.db, `UPDATE game_builds SET game_version = '1.0.20' WHERE build_id = ?`, laterBuild)
			},
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				seed(t, w.db, `UPDATE game_builds SET game_version = '1.0.32' WHERE build_id = ?`, laterBuild)
			},
		},
		"the branch": {
			control.PartGame, "follow the Steam branch", "default_old.",
			func(t *testing.T, w *gameRollback) { t.Helper(); observeBuilds(t, w.db, "public", savedBuild) },
			func(t *testing.T, w *gameRollback) { t.Helper(); observeBuilds(t, w.db, "public", laterBuild) },
		},
		"players, nothing known": {
			control.PartGame, "Players may need", "Valmin does not know whether Steam still offers it.", nil, network,
		},
		"players, not offered": {
			control.PartGame, "Steam did not offer it", "when Valmin last looked", network,
			func(t *testing.T, w *gameRollback) { t.Helper(); observeBuilds(t, w.db, "default_old", "80") },
		},
		"players, on a branch": {
			control.PartGame, "Steam offers it on", "the branch old.",
			network, func(t *testing.T, w *gameRollback) { t.Helper(); observeBuilds(t, w.db, "old", savedBuild) },
		},
		"added files": {
			control.PartGame, "removed and not saved:", "notes/mine.txt.",
			add("BepInEx/plugins/Mine.dll"), add("notes/mine.txt"),
		},
		"added files it cannot list": {control.PartGame, "Valmin cannot list them", "", nil, uncache},
		"added files and undoing it": {
			control.PartUndo, "You can undo this, except for", "files you added",
			add("BepInEx/plugins/Mine.dll"), add("notes/mine.txt"),
		},
		"an untested world": {
			control.PartWorld, "It is not tested", "built or stored on Valheim 1.0.32 survive on Valheim 1.0.21",
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				seed(t, w.db, `UPDATE instances SET world_game_build = ? WHERE id = 'inst-a'`, savedBuild)
			},
			func(t *testing.T, w *gameRollback) {
				t.Helper()
				seed(t, w.db, `UPDATE instances SET world_game_build = ? WHERE id = 'inst-a'`, laterBuild)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "stopped")
			if tt.before != nil {
				tt.before(t, w)
			}
			if p := w.preview(t); !p.Ready || strings.Contains(notices(&p, tt.part, control.LevelNote), tt.text) {
				t.Errorf(
					"before: ready %t with %q, want nothing of %q",
					p.Ready,
					notices(&p, tt.part, control.LevelNote),
					tt.text,
				)
			}
			tt.after(t, w)
			p := w.preview(t)
			got := notices(&p, tt.part, control.LevelNote)
			if !p.Ready || !strings.Contains(got, tt.text) || !strings.Contains(got, tt.names) {
				t.Errorf("ready %t (%v) with %q, want %q %q", p.Ready, p.Problems, got, tt.text, tt.names)
			}
			without := setupTestPreview(t, w.rt, w.admin, w.saved.ID)
			if got := notices(&without, control.PartGame, control.LevelNote) +
				notices(&without, control.PartWorld, control.LevelNote); got != "" {
				t.Errorf("without the game it says %q, want nothing", got)
			}
		})
	}
}

// TestTheNoticesStayTrueWhenLittleIsKnown asserts a preview with the game still answers, and says only what is known,
// when the installed game, the branches of Steam or the files in the server's folder cannot be read.
func TestTheNoticesStayTrueWhenLittleIsKnown(t *testing.T) {
	t.Parallel()
	const loader = "other than config files and those of a mod loader, are removed and not saved"
	for name, tt := range map[string]struct {
		change      func(*testing.T, *gameRollback)
		want, never string
	}{
		"the installed game": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.RemoveAll(serverPath(w.dataDir, "steamapps")); err != nil {
				t.Fatal(err)
			}
			seed(t, w.db, `UPDATE instances SET game_build_id = NULL, world_game_build = ? WHERE id = 'inst-a'`, savedBuild)
		}, "Valmin does not know which game this server runs now", "game build ."},
		"the installed game, recorded under an old name": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.RemoveAll(serverPath(w.dataDir, "steamapps")); err != nil {
				t.Fatal(err)
			}
			seed(t, w.db, `UPDATE instances SET game_build_id = 'public', world_game_build = ? WHERE id = 'inst-a'`, savedBuild)
		}, "Valmin does not know which game this server runs now", "game build public"},
		"the branches": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			seed(t, w.db, `UPDATE game_builds SET network_version = 41 WHERE build_id = ?`, savedBuild)
			if err := w.db.KVSet(t.Context(), instance.PublicBuildKey, instance.PublicBuild{
				BuildID: laterBuild, ObservedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
		}, "Valmin does not know whether Steam still offers it.", "Steam did not offer it"},
		"the installed build's files": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.RemoveAll(filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), laterBuild)); err != nil {
				t.Fatal(err)
			}
		}, loader, "could not look"},
		"a folder": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if os.Geteuid() == 0 {
				t.Skip("root reads a folder without permissions")
			}
			writeServerFile(t, w.dataDir, "notes/mine.txt", "mine")
			dir := serverPath(w.dataDir, "notes")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}, "Valmin could not look for files you added. Those outside the mods folder, " + loader, "Valmin cannot list them"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "stopped")
			tt.change(t, w)
			p := w.preview(t)
			got := notices(&p, control.PartGame, control.LevelNote)
			if !p.Ready || !strings.Contains(got, tt.want) || strings.Contains(got, tt.never) {
				t.Errorf("ready %t (%v) with %q, want %q and not %q", p.Ready, p.Problems, got, tt.want, tt.never)
			}
		})
	}
}

// TestAPreviewWithTheGameNeedsTheRightToUpdateIt asserts someone who may roll mods back but not update the game does
// not get the files somebody added to the server, which a preview with the game lists.
func TestAPreviewWithTheGameNeedsTheRightToUpdateIt(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	writeServerFile(t, w.dataDir, "notes/mine.txt", "mine")
	seed(t, w.db, `UPDATE instance_grants SET role = 'viewer', perms = '["mods.manage"]'
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)
	rec := previewRecorder(t, w.rt, w.member, w.saved.ID, "?game=true")
	if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "mine.txt") {
		t.Errorf("preview with the game = %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := previewRecorder(t, w.rt, w.member, w.saved.ID, ""); rec.Code != http.StatusOK {
		t.Errorf("preview without the game = %d %s, want 200", rec.Code, rec.Body)
	}
}

// TestARollbackNamesItsProblemsBeforeTheWorld asserts a world backup the game cannot read is what a rollback is
// refused for only when nothing else speaks against it, so no other problem is hidden.
func TestARollbackNamesItsProblemsBeforeTheWorld(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != jobs.StatusSucceeded {
		t.Fatalf("backup = %+v", job)
	}
	backup := newestBackupID(t, w.db)
	seed(t, w.db, `UPDATE backups SET world_version = 42, game_build = ? WHERE id = ?`, laterBuild, backup)
	seed(t, w.db, `UPDATE game_builds SET world_version = 41 WHERE build_id = ?`, savedBuild)
	body := map[string]any{"game": true, "world_backup_id": backup}
	if rec := rollback(t, w.rt, w.admin, w.saved.ID, "\"stale\"", body); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("rollback from a stale preview = %d %s, want 412", rec.Code, rec.Body)
	}
	if err := os.RemoveAll(setupblob.Dir(w.rt.instances.Cfg.Data.Root)); err != nil {
		t.Fatal(err)
	}
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "", body)
	if errCode(t, rec) != "invalid_state" ||
		!strings.Contains(rec.Body.String(), "Package files for Ns-One are unavailable.") {
		t.Errorf("rollback without its packages = %d %s, want invalid_state naming them", rec.Code, rec.Body)
	}
}

// TestARollbackThatCannotBeUndoneSaysSo asserts the preview and the finished job say that the server as it was could
// not be saved, naming the mod whose files are missing.
func TestARollbackThatCannotBeUndoneSaysSo(t *testing.T) {
	t.Parallel()
	rt, db, admin, _, dataDir := rollbackWorld(t, "stopped")
	saved := setupTestSave(t, rt, db, admin, "known good")
	writeServerFile(t, dataDir, "BepInEx/config/new.cfg", "a = 1\n")
	if p := setupTestPreview(t, rt, admin, saved.ID); notices(&p, control.PartUndo, control.LevelNote) != "" {
		t.Errorf("a whole server cannot be saved: %v", p.Notices)
	}
	job := rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	if msg := deref(job.Message); job.Status != jobs.StatusSucceeded || strings.Contains(msg, "undone") {
		t.Errorf("rollback = %s %q, want nothing said about undoing it", job.Status, msg)
	}

	if err := os.Remove(serverPath(dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	p := setupTestPreview(t, rt, admin, saved.ID)
	const want = "This cannot be undone: files of Ns-One are missing."
	if got := notices(&p, control.PartUndo, control.LevelNote); !p.Ready || got != want {
		t.Errorf("ready %t, notice %q, want %q", p.Ready, got, want)
	}
	job = rollbackJob(t, rt, admin, saved.ID, map[string]any{})
	if msg := deref(job.Message); job.Status != jobs.StatusSucceeded || !strings.Contains(msg, "it cannot be undone") {
		t.Errorf("rollback = %s %q, want it to say that it cannot be undone", job.Status, msg)
	}
	setupTestFile(t, serverPath(dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
}

// TestOnlyOneNoticeSaysHowFarARollbackCanBeUndone asserts missing mod files, after which nothing can be undone, are
// said in place of the files that an undo leaves out.
func TestOnlyOneNoticeSaysHowFarARollbackCanBeUndone(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	writeServerFile(t, w.dataDir, "notes/mine.txt", "x")
	if err := os.Remove(serverPath(w.dataDir, "BepInEx/plugins/Ns-One.dll")); err != nil {
		t.Fatal(err)
	}
	p := w.preview(t)
	const want = "This cannot be undone: files of Ns-One are missing."
	if got := notices(&p, control.PartUndo, control.LevelNote); got != want {
		t.Errorf("notice %q, want only %q", got, want)
	}
}

// TestThePreviewTakesTheRollbacksChoices asserts the preview answers for the same choices as the rollback: a world the
// chosen game cannot read, a start on one the installed game cannot, and a backup that is not the server's.
func TestThePreviewTakesTheRollbacksChoices(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != jobs.StatusSucceeded {
		t.Fatalf("backup = %+v", job)
	}
	backup := newestBackupID(t, w.db)
	seed(t, w.db, `UPDATE backups SET world_version = 42, game_build = ? WHERE id = ?`, laterBuild, backup)
	seed(t, w.db, `UPDATE game_builds SET world_version = 41 WHERE build_id = ?`, savedBuild)
	p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?game=true&world_backup_id="+backup)
	if got := notices(&p, control.PartWorld, control.LevelBlock); p.Ready || !strings.Contains(got, "reads up to 41") {
		t.Errorf("a backup the game cannot read: ready %t, %q", p.Ready, got)
	}
	if rec := rollback(
		t,
		w.rt,
		w.admin,
		w.saved.ID,
		"",
		map[string]any{"game": true, "world_backup_id": backup},
	); rec.Code !=
		http.StatusConflict ||
		errCode(t, rec) != "world_too_new" {
		t.Errorf("rollback = %d %s, want world_too_new", rec.Code, rec.Body)
	}

	seed(t, w.db, `UPDATE game_builds SET world_version = 36 WHERE build_id = ?`, laterBuild)
	if p := setupTestPreview(t, w.rt, w.admin, w.saved.ID); unconfirmed(&p) != "" {
		t.Errorf("without a start it asks about %q", unconfirmed(&p))
	}
	p = setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?start=true")
	if !p.Ready || !strings.Contains(unconfirmed(&p), "Valheim 1.0.32 cannot read this world") {
		t.Errorf("a start on a world the game cannot read: ready %t, %q", p.Ready, unconfirmed(&p))
	}
	if rec := rollback(
		t,
		w.rt,
		w.admin,
		w.saved.ID,
		"",
		map[string]any{"start": true},
	); errCode(
		t,
		rec,
	) != "world_too_new" {
		t.Errorf("rollback = %d %s, want world_too_new", rec.Code, rec.Body)
	}
	rec := previewRecorder(t, w.rt, w.admin, w.saved.ID, "?world_backup_id=missing")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a missing backup = %d %s, want 422", rec.Code, rec.Body)
	}
}
