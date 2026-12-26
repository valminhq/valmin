package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/store"
)

// gameRollback is inst-a updated from savedBuild to laterBuild since the version saved was made, with a panel that
// has both builds.
type gameRollback struct {
	rt            *Server
	db            *store.DB
	admin, member *store.User
	dataDir       string
	saved         store.SavedSetup
}

// newGameRollback seeds a gameRollback whose server is in state.
func newGameRollback(t *testing.T, state string) *gameRollback {
	t.Helper()
	w := &gameRollback{}
	w.rt, w.db, w.admin, w.member, w.dataDir = rollbackWorld(t, state)
	seedWorldOnDisk(t, w.db)
	keepBuild(t, w.rt, w.db, savedBuild, "default_old", "1.0.21")
	keepBuild(t, w.rt, w.db, laterBuild, "public", "1.0.32")
	runBuild(t, w.db, w.dataDir, savedBuild, "default_old")
	w.saved = setupTestSave(t, w.rt, w.db, w.admin, "known good")
	runBuild(t, w.db, w.dataDir, laterBuild, "public")
	return w
}

// text reads one text value of inst-a or its rows from the database.
func (w *gameRollback) text(t *testing.T, query string) string {
	t.Helper()
	var got string
	if err := w.db.Reader.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// preview is the preview of a rollback to the version saved with its game.
func (w *gameRollback) preview(t *testing.T) setupPreviewView {
	t.Helper()
	return setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?game=true")
}

// notices is the text of each notice of p about part at level, one to a line.
func notices(p *setupPreviewView, part control.NoticePart, level control.NoticeLevel) string {
	var texts []string
	for _, n := range p.Notices {
		if n.Part == part && n.Level == level {
			texts = append(texts, n.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// unconfirmed is what p asks a person to agree to about the world.
func unconfirmed(p *setupPreviewView) string {
	return notices(p, control.PartWorld, control.LevelConfirm)
}

const (
	skippedGames = `SELECT COALESCE(GROUP_CONCAT(version), '') FROM update_skips
		WHERE instance_id = 'inst-a' AND full_name = ''`
	recordedGame = `SELECT game_build_id || ' ' || game_branch FROM instances WHERE id = 'inst-a'`
)

// TestARollbackBringsBackTheGameAndCanBeUndone asserts a rollback with the game puts the saved build on a running
// server, records it with its branch, skips the newer build and starts the server, that the version it saved
// before brings the newer build back in the same way, and that going forward skips nothing.
func TestARollbackBringsBackTheGameAndCanBeUndone(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "running")
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true, "start": true})
	if job.Status != "succeeded" || deref(job.Message) != "version and game restored; the server is running" {
		t.Fatalf("rollback = %s %q %q", job.Status, deref(job.Message), deref(job.Error))
	}
	setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+savedBuild)
	if got := w.text(t, recordedGame); got != savedBuild+" default_old" {
		t.Errorf("recorded game = %q, want the saved one and its branch", got)
	}
	if got := w.text(t, skippedGames); got != laterBuild {
		t.Errorf("skipped games = %q, want the one left", got)
	}
	restores := jobsOfKind(t, w.db, "setup_restore")
	log := deref(jobRow(t, w.db, restores[0]).Log)
	for _, want := range []string{"updates leave Valheim 1.0.32 alone", "follows the Steam branch default_old"} {
		if !strings.Contains(log, want) {
			t.Errorf("the job log does not say %q:\n%s", want, log)
		}
	}
	setups, err := w.db.ListSetups(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	before := setups[0]
	if before.Name != "Before rolling back" || before.GameBuildID != laterBuild || before.BackupID == "" {
		t.Fatalf("the version saved before = %+v, want the later game with its world", before)
	}

	job = rollbackJob(t, w.rt, w.admin, before.ID, map[string]any{"game": true, "world": true})
	if job.Status != "succeeded" || deref(job.Message) != "version, game and world restored; the server is stopped" {
		t.Fatalf("undo = %s %q %q", job.Status, deref(job.Message), deref(job.Error))
	}
	setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+laterBuild)
	if got := w.text(t, recordedGame); got != laterBuild+" public" {
		t.Errorf("recorded game after the undo = %q, want the later one and its branch", got)
	}
	if got := w.text(t, skippedGames); got != "" {
		t.Errorf("skipped games after the undo = %q, want none", got)
	}
}

// TestARollbackKeepsTheGameUnlessAsked asserts a rollback without the game, or to a version of the installed one,
// leaves the game as it is.
func TestARollbackKeepsTheGameUnlessAsked(t *testing.T) {
	t.Parallel()
	for name, game := range map[string]bool{"not asked": false, "the same game": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "stopped")
			if game {
				seed(t, w.db, `UPDATE saved_setups SET game_build_id = ?`, laterBuild)
			}
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": game})
			if job.Status != "succeeded" || !strings.HasPrefix(deref(job.Message), "version restored") {
				t.Fatalf("rollback = %s %q %q", job.Status, deref(job.Message), deref(job.Error))
			}
			setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+laterBuild)
			if got := w.text(t, recordedGame); got != laterBuild+" public" {
				t.Errorf("recorded game = %q, want it untouched", got)
			}
		})
	}
}

// TestTheBranchStaysWhenItServesTheRestoredGame asserts a server keeps its branch when that is where the restored
// game is current, whatever branch the panel once downloaded it from.
func TestTheBranchStaysWhenItServesTheRestoredGame(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	if err := w.db.KVSet(t.Context(), instance.PublicBuildKey, instance.PublicBuild{
		BuildID: savedBuild, ObservedAt: time.Now().UTC(),
		Branches: []instance.SteamBranch{{Name: "public", BuildID: savedBuild}},
	}); err != nil {
		t.Fatal(err)
	}
	if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true}); job.Status != "succeeded" {
		t.Fatalf("rollback = %+v", job)
	}
	if got := w.text(t, recordedGame); got != savedBuild+" public" {
		t.Errorf("recorded game = %q, want the branch kept", got)
	}
}

// TestAGameThatCannotComeBackIsRefusedBeforeTheClick asserts the preview names what rules out bringing back a game
// or keeping the world with it, and that the request is then refused with the server running and no job made.
func TestAGameThatCannotComeBackIsRefusedBeforeTheClick(t *testing.T) {
	t.Parallel()
	facts := func(id string, world, items int) func(*testing.T, *gameRollback) {
		return func(t *testing.T, w *gameRollback) {
			t.Helper()
			seed(
				t,
				w.db,
				`UPDATE game_builds SET world_version = ?, item_version = ? WHERE build_id = ?`,
				world,
				items,
				id,
			)
		}
	}
	for name, tt := range map[string]struct {
		change func(t *testing.T, w *gameRollback)
		// problem is in the preview's list, and world is why it cannot keep the world.
		problem, world, code string
	}{
		"files gone": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.RemoveAll(filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), savedBuild)); err != nil {
				t.Fatal(err)
			}
		}, "no longer has the files of Valheim 1.0.21", "", "invalid_state"},
		"game never known": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			seed(t, w.db, `UPDATE saved_setups SET game_build_id = ''`)
		}, "not known which game", "", "invalid_state"},
		"server from an export": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := instance.MarkRestorePending(w.dataDir); err != nil {
				t.Fatal(err)
			}
		}, "installation export", "", "invalid_state"},
		"a linked folder": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.Symlink(t.TempDir(), instance.ParkedModsDir(w.dataDir)); err != nil {
				t.Fatal(err)
			}
		}, "mods-disabled is a link", "", "invalid_state"},
		"world the game cannot read":  {facts(savedBuild, 41, 110), "", "Valheim 1.0.21 reads up to 41", "world_too_new"},
		"game that states nothing":    {facts(savedBuild, 0, 0), "", "not known whether", "invalid_state"},
		"installed game says nothing": {facts(laterBuild, 0, 0), "", "not known whether", "invalid_state"},
		"items the game cannot read":  {facts(savedBuild, 42, 106), "", "whose items Valheim 1.0.21", "invalid_state"},
		"items not known":             {facts(laterBuild, 42, 0), "", "can read the items", "invalid_state"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "running")
			if p := w.preview(t); !p.Ready || unconfirmed(&p) != "" {
				t.Fatalf("preview before = %v, %q, want ready", p.Problems, unconfirmed(&p))
			}
			tt.change(t, w)
			p := w.preview(t)
			if problems := strings.Join(p.Problems, "; "); !strings.Contains(problems, tt.problem) ||
				p.Ready != (tt.problem == "") {
				t.Errorf("problems = %q, ready %t, want %q", problems, p.Ready, tt.problem)
			}
			if got := unconfirmed(&p); (got == "") != (tt.world == "") {
				t.Errorf("unconfirmed = %q, want something %t", got, tt.world != "")
			}
			if without := setupTestPreview(
				t,
				w.rt,
				w.admin,
				w.saved.ID,
			); !without.Ready ||
				unconfirmed(&without) != "" {
				t.Errorf(
					"preview without the game = %v, %q, want ready",
					without.Problems,
					unconfirmed(&without),
				)
			}
			before := countJobs(t, w.db)
			rec := rollback(t, w.rt, w.admin, w.saved.ID, "", map[string]any{"game": true})
			if rec.Code != http.StatusConflict || errCode(t, rec) != tt.code ||
				!strings.Contains(rec.Body.String(), tt.problem+tt.world) {
				t.Errorf("rollback = %d %s, want %s: %s", rec.Code, rec.Body, tt.code, tt.problem+tt.world)
			}
			if state := instAState(t, w.db); state != "running" || countJobs(t, w.db) != before {
				t.Errorf("state = %q with %d jobs, want running with %d", state, countJobs(t, w.db), before)
			}
		})
	}
}

// TestThePreviewSaysWhichWorldsTheGameReads asserts the preview of a rollback with the game marks each world backup
// by that game, and a backup it can read can be restored with it where the server's own world cannot stay.
func TestThePreviewSaysWhichWorldsTheGameReads(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	seed(t, w.db, `UPDATE instances SET backup_keep_cold = 10 WHERE id = 'inst-a'`)
	backUp := func(build string, world any) string {
		t.Helper()
		playWorld(t, w.db, store.NewID())
		if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != "succeeded" {
			t.Fatalf("backup = %+v", job)
		}
		id := newestBackupID(t, w.db)
		seed(t, w.db, `UPDATE backups SET game_build = ?, world_version = ? WHERE id = ?`, build, world, id)
		return id
	}
	older, newer := backUp(savedBuild, 37), backUp(laterBuild, 42)
	newerItems := backUp(laterBuild, 37)
	unknown, sameGame := backUp("", nil), backUp(savedBuild, nil)
	startedOnIt := backUp(savedBuild, 42)
	seed(t, w.db, `UPDATE game_builds SET world_version = 41, item_version = 106 WHERE build_id = ?`, savedBuild)
	fits := map[string]string{}
	for _, b := range w.preview(t).Setup.WorldBackups {
		switch {
		case b.FitsGame == nil:
			fits[b.ID] = "unknown"
		case *b.FitsGame:
			fits[b.ID] = "fits"
		default:
			fits[b.ID] = "too new"
		}
	}
	for id, want := range map[string]string{
		older: "fits", newer: "too new", newerItems: "too new", unknown: "unknown", sameGame: "fits",
		startedOnIt: "too new",
	} {
		if fits[id] != want {
			t.Errorf("a backup is marked %q, want %q (%v)", fits[id], want, fits)
		}
	}
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "", map[string]any{"game": true, "world_backup_id": newer})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "world_too_new" {
		t.Errorf("rollback with a newer world = %d %s, want world_too_new", rec.Code, rec.Body)
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true, "world_backup_id": older})
	if job.Status != "succeeded" {
		t.Errorf("rollback with a world of that game = %s %q", job.Status, deref(job.Error))
	}
	runBuild(t, w.db, w.dataDir, laterBuild, "public")
	job = rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true, "world_backup_id": unknown})
	if job.Status != "succeeded" {
		t.Errorf("rollback with a chosen world of an unknown game = %s %q", job.Status, deref(job.Error))
	}
}

// TestAWorldTheGamePlayedItselfNeedsNoVersions asserts a game that states nothing comes back on a world it played
// last itself, and on a server that has no world yet.
func TestAWorldTheGamePlayedItselfNeedsNoVersions(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, w *gameRollback){
		"played on it": func(t *testing.T, w *gameRollback) {
			t.Helper()
			seed(t, w.db, `UPDATE instances SET world_game_build = ? WHERE id = 'inst-a'`, savedBuild)
		},
		"no world": func(t *testing.T, w *gameRollback) {
			t.Helper()
			if err := os.RemoveAll(filepath.Join(w.dataDir, "worlds", "worlds_local")); err != nil {
				t.Fatal(err)
			}
		},
		"only player lists": func(t *testing.T, w *gameRollback) {
			t.Helper()
			worlds := instance.WorldsDir(w.dataDir)
			if err := os.RemoveAll(filepath.Join(worlds, "worlds_local")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(worlds, string(instance.AdminList)), []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "stopped")
			seed(t, w.db, `UPDATE game_builds SET world_version = 0, item_version = 0 WHERE build_id = ?`, savedBuild)
			if p := w.preview(t); unconfirmed(&p) == "" {
				t.Fatal("the preview sees no problem with a world of another game")
			}
			change(t, w)
			if p := w.preview(t); unconfirmed(&p) != "" {
				t.Errorf("unconfirmed = %q, want none", unconfirmed(&p))
			}
			if job := rollbackJob(
				t,
				w.rt,
				w.admin,
				w.saved.ID,
				map[string]any{"game": true},
			); job.Status != "succeeded" {
				t.Errorf("rollback = %s %q", job.Status, deref(job.Error))
			}
		})
	}
}

// TestAGameThatCannotBePutInPlaceChangesNothing asserts a rollback whose game copy has the wrong owner, or whose
// server folder becomes a link while it prepares, changes nothing and leaves nothing.
func TestAGameThatCannotBePutInPlaceChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change       func(t *testing.T, w *gameRollback)
		server, want string
	}{
		"wrong owner": {func(_ *testing.T, w *gameRollback) {
			w.rt.instances.ctl.SetupJobs.GameOwner = os.Getuid() + 1
		}, "the server keeps running.", "copy the game"},
		"a late link": {func(t *testing.T, w *gameRollback) {
			t.Helper()
			elsewhere := t.TempDir()
			w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
				if step != control.RestoreGameCopied {
					return
				}
				if err := os.Symlink(elsewhere, instance.ParkedModsDir(w.dataDir)); err != nil {
					t.Error(err)
				}
			}
		}, "the server is stopped.", "mods-disabled is a link"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "running")
			tt.change(t, w)
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true})
			if msg := deref(job.Error); job.Status != "failed" ||
				!strings.HasPrefix(msg, "Nothing was changed, and "+tt.server) || !strings.Contains(msg, tt.want) {
				t.Errorf("rollback = %s %q, want it to change nothing: %s", job.Status, msg, tt.want)
			}
			setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+laterBuild)
			if left, _ := filepath.Glob(filepath.Join(w.dataDir, ".rollback*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}

// TestAWorldThatChangesWhileTheRestoreWaitsIsCheckedAgain asserts a world that another job puts on the server while
// the restore waits for that job is checked against the older game too, and nothing is changed.
func TestAWorldThatChangesWhileTheRestoreWaitsIsCheckedAgain(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step != control.RestoreGameCopied {
			return
		}
		waits := make(chan struct{})
		var once sync.Once
		stop := w.rt.instances.Engine.Subscribe(jobsOfKind(t, w.db, "setup_rollback")[0], func(e jobs.Event) {
			if e.LogLine == "waiting for a restore job to finish" {
				once.Do(func() { close(waits) })
			}
		})
		t.Cleanup(stop)
		id := "inst-a"
		if _, err := w.rt.instances.Engine.Submit(t.Context(), &jobs.Spec{
			Kind: jobs.KindRestore, LockKey: jobs.InstanceLockKey(id), InstanceID: &id,
		}, func(context.Context, *jobs.Handle) jobs.Outcome {
			select {
			case <-waits:
			case <-time.After(10 * time.Second):
				t.Error("the restore never met this job's lock")
			}
			fwl := filepath.Join(w.dataDir, "worlds", "worlds_local", "World.fwl")
			if err := os.WriteFile(fwl, fwlBytes(43, "World"), 0o664); err != nil {
				t.Error(err)
			}
			return jobs.Outcome{Status: jobs.StatusSucceeded}
		}); err != nil {
			t.Error(err)
		}
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true})
	if job.Status != "failed" || deref(job.ErrorCode) != "world_too_new" ||
		!strings.HasPrefix(deref(job.Error), "Nothing was changed, and the server is stopped.") {
		t.Errorf("rollback = %s %q %q, want world_too_new with nothing changed",
			job.Status, deref(job.ErrorCode), deref(job.Error))
	}
	if restores := jobsOfKind(t, w.db, "setup_restore"); len(restores) != 1 {
		t.Errorf("%d restores ran, want the one that waited", len(restores))
	}
	setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+laterBuild)
}

// TestTheWorldIsCheckedForTheServerTheRestoreGets asserts a world last played on the older game passes although a
// backup had the server when the restore was handed over, since the restore then finds it stopped.
func TestTheWorldIsCheckedForTheServerTheRestoreGets(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	seed(t, w.db, `UPDATE instances SET world_game_build = ? WHERE id = 'inst-a'`, savedBuild)
	seed(t, w.db, `UPDATE game_builds SET item_version = 106 WHERE build_id = ?`, savedBuild)
	engine, id := w.rt.instances.Engine, "inst-a"
	waits := make(chan struct{})
	move := func(from, to instance.State) {
		if ok, err := instance.SetState(context.Background(), w.db, id, from, to); err != nil || !ok {
			t.Errorf("move from %s to %s = %t, %v", from, to, ok, err)
		}
	}
	backUp := func() {
		if _, err := engine.Submit(t.Context(), &jobs.Spec{
			Kind: jobs.KindBackup, LockKey: jobs.InstanceLockKey(id), InstanceID: &id,
		}, func(context.Context, *jobs.Handle) jobs.Outcome {
			select {
			case <-waits:
			case <-time.After(10 * time.Second):
				t.Error("the restore never met the backup")
			}
			move(instance.StateBackingUp, instance.StateStopped)
			return jobs.Outcome{Status: jobs.StatusSucceeded}
		}); err != nil {
			t.Error(err)
		}
		move(instance.StateStopped, instance.StateBackingUp)
	}
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step != control.RestoreGameCopied {
			return
		}
		var handed, waited sync.Once
		t.Cleanup(engine.Subscribe(jobsOfKind(t, w.db, "setup_rollback")[0], func(e jobs.Event) {
			if e.Message == "restoring the version" {
				handed.Do(backUp)
			}
			if e.LogLine == "waiting for a backup job to finish" {
				waited.Do(func() { close(waits) })
			}
		}))
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true})
	if job.Status != "succeeded" {
		t.Errorf("rollback = %s %q, want succeeded", job.Status, deref(job.Error))
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs WHERE kind = 'backup'`); n != 1 {
		t.Errorf("%d backups got in, want 1", n)
	}
}

// TestAGameThatChangesDuringThePreparationStopsTheRollback asserts a rollback that found the version's game
// installed does not pass for done when an update has replaced that game since.
func TestAGameThatChangesDuringThePreparationStopsTheRollback(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	runBuild(t, w.db, w.dataDir, savedBuild, "default_old")
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step == control.RestoreUnpacked {
			runBuild(t, w.db, w.dataDir, laterBuild, "public")
		}
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true})
	if job.Status != "failed" || !strings.HasPrefix(deref(job.Error), "Nothing was changed") ||
		!strings.Contains(deref(job.Error), "game was changed") {
		t.Errorf("rollback = %s %q, want it to notice the other game", job.Status, deref(job.Error))
	}
	if left, _ := filepath.Glob(filepath.Join(w.dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestAWorldSetAsideRefusesTheGameToo asserts a rollback with the game and a world is refused, with the server
// running, while an earlier restore's folder is in the world's way.
func TestAWorldSetAsideRefusesTheGameToo(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "running")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "?mode=hot").JobID); job.Status != "succeeded" {
		t.Fatalf("backup = %+v", job)
	}
	mkdirAllT(t, filepath.Join(w.dataDir, "worlds", "worlds_local"+backup.SupersededSuffix, "kept"))
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "",
		map[string]any{"game": true, "world_backup_id": newestBackupID(t, w.db)})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "invalid_state" {
		t.Errorf("rollback = %d %s, want 409 invalid_state", rec.Code, rec.Body)
	}
}

// sharesAllButTheGame is a disk on which every copy is free but the one from the game cache to the server.
func (w *gameRollback) sharesAllButTheGame(from, to string) bool {
	return from != instance.CacheDir(w.rt.instances.Cfg.Data.Root) || to != w.dataDir
}

// TestTheCopyOfAGameNeedsRoom asserts the preview and the request count the copy of the game, on a disk with room
// for the rest.
func TestTheCopyOfAGameNeedsRoom(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "running")
	cached := filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), savedBuild)
	if err := os.WriteFile(filepath.Join(cached, "big"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	space := w.rt.instances.ctl.Space
	space.SharesBlocks = w.sharesAllButTheGame
	space.Disk.Free = func(string) (uint64, error) { return 1 << 20, nil }
	if p := setupTestPreview(t, w.rt, w.admin, w.saved.ID); !p.Ready {
		t.Fatalf("preview without the game = %v, want ready", p.Problems)
	}
	if p := w.preview(t); p.Ready || !strings.Contains(strings.Join(p.Problems, ""), "not enough free disk space") {
		t.Errorf("preview = %v, want it to name the space", p.Problems)
	}
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "", map[string]any{"game": true})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "insufficient_disk" {
		t.Errorf("rollback = %d %s, want insufficient_disk", rec.Code, rec.Body)
	}
}

// TestTheUnpackedVersionGivesItsSpaceBack asserts a rollback holds space only for what it still writes once the new
// version is laid out: the server's own files, the copies to undo from, and the backup of the world.
func TestTheUnpackedVersionGivesItsSpaceBack(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "running")
	const free = 1 << 30
	disk := w.rt.instances.ctl.Space.Disk
	disk.Free = func(string) (uint64, error) { return free, nil }
	w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
		if step != control.RestoreGameCopied {
			return
		}
		size := func(dir string) int64 {
			n, err := instance.DirSize(dir)
			if err != nil {
				t.Error(err)
			}
			return n
		}
		left, err := disk.Unreserved(w.dataDir)
		if err != nil {
			t.Error(err)
		}
		mods, worlds := size(serverPath(w.dataDir, "BepInEx")), size(instance.WorldsDir(w.dataDir))
		if held, want := free-int64(left), 4*mods+worlds; held != want {
			t.Errorf("the rollback holds %d bytes, want %d", held, want)
		}
	}
	if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true}); job.Status != "succeeded" {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
}

// TestCancellingCutsTheCopyShort asserts a cancel ends a long copy of a game at once, and that the space of what is
// copied already was given back by then.
func TestCancellingCutsTheCopyShort(t *testing.T) {
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Skip("no cp on this host")
	}
	w := newGameRollback(t, "running")
	cached := filepath.Join(instance.CacheDir(w.rt.instances.Cfg.Data.Root), savedBuild)
	if err := os.WriteFile(filepath.Join(cached, "big"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" + cp + " \"$@\" && exec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "cp"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	space := w.rt.instances.ctl.Space
	space.SharesBlocks = w.sharesAllButTheGame
	const free = 1 << 30
	space.Disk.Free = func(string) (uint64, error) { return free, nil }
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "", map[string]any{"game": true})
	var accepted jobView
	decodeInto(t, rec, &accepted)
	most := int64(0)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		left, err := space.Disk.Unreserved(w.dataDir)
		if err != nil {
			t.Fatal(err)
		}
		held := free - int64(left)
		if most = max(most, held); most >= 1<<20 && held < 1<<19 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the copy holds %d of %d bytes once it is there", held, most)
		}
	}
	before := time.Now()
	if rec := as(w.rt, w.admin, httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+accepted.JobID+"/cancel",
		http.NoBody)); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body)
	}
	job := waitJob(t, w.rt, w.admin, accepted.JobID)
	if took := time.Since(before); job.Status != jobs.StatusCancelled || took > 10*time.Second {
		t.Errorf("rollback = %s after %s, want it cancelled at once", job.Status, took)
	}
	if left, _ := filepath.Glob(filepath.Join(w.dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

// TestUndoingAGameRollbackTouchesNoServerFile asserts settling a rollback that never got recorded only removes its
// folder, so a server that runs by then is neither changed nor stopped for it.
func TestUndoingAGameRollbackTouchesNoServerFile(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "running")
	dir := mkdirAllT(t, instance.RollbackDir(w.dataDir))
	journal := `{"job":"job","whole":true,"roots":[{"root":"server","paths":["BepInEx/plugins/Ns-One.dll"]}]}`
	if err := os.WriteFile(filepath.Join(dir, "journal.json"), []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.rt.supervisor.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Undoing it file by file would delete this one, of which there is no copy.
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
	if state := instAState(t, w.db); state != "running" {
		t.Errorf("state = %q, want running", state)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("rollback folder: %v, want it gone", err)
	}
}

// TestTheGameNeedsTheRightToUpdateIt asserts someone who may roll mods back but not update the game is refused the
// game and nothing else.
func TestTheGameNeedsTheRightToUpdateIt(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	seed(t, w.db, `UPDATE instance_grants SET role = 'viewer', perms = '["mods.manage"]'
		WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)
	if rec := rollback(
		t,
		w.rt,
		w.member,
		w.saved.ID,
		"",
		map[string]any{"game": true},
	); rec.Code != http.StatusForbidden {
		t.Errorf("rollback with the game = %d %s, want 403", rec.Code, rec.Body)
	}
	if job := rollbackJob(t, w.rt, w.member, w.saved.ID, map[string]any{}); job.Status != "succeeded" {
		t.Errorf("rollback without the game = %+v", job)
	}
}

// TestARollbackCanBeCancelledWhileItPrepares asserts a person who manages mods can cancel a rollback until it goes
// on to the server, which then runs on with nothing changed, left or held, and not after that.
func TestARollbackCanBeCancelledWhileItPrepares(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		step      string
		code      int
		status    string
		wantState string
	}{
		{control.RestoreUnpacked, http.StatusNoContent, jobs.StatusCancelled, "running"},
		{control.RestoreGameCopied, http.StatusNoContent, jobs.StatusCancelled, "running"},
		{control.RestoreArchivePlanned, http.StatusConflict, jobs.StatusSucceeded, "stopped"},
	} {
		t.Run(tt.step, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "running")
			seed(t, w.db, `UPDATE instance_grants SET role = 'viewer', perms = '["mods.manage"]'
				WHERE user_id = 'u-member' AND instance_id = 'inst-a'`)
			before := serverIs(t, w.db, w.dataDir)
			w.rt.instances.ctl.SetupJobs.Reached = func(step string) {
				if step != tt.step {
					return
				}
				id := jobsOfKind(t, w.db, "setup_rollback")[0]
				rec := as(
					w.rt,
					w.member,
					httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+id+"/cancel", http.NoBody),
				)
				if rec.Code != tt.code {
					t.Errorf("cancel at %q = %d %s, want %d", step, rec.Code, rec.Body, tt.code)
				}
			}
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true})
			if job.Status != tt.status {
				t.Fatalf("rollback = %s %q, want %s", job.Status, deref(job.Error), tt.status)
			}
			if msg := deref(job.Message); tt.status == jobs.StatusCancelled && msg != "cancelled; nothing was changed" {
				t.Errorf("message = %q, want it to say that nothing was changed", msg)
			}
			if state := instAState(t, w.db); state != tt.wantState {
				t.Errorf("state = %q, want %q", state, tt.wantState)
			}
			if after := serverIs(t, w.db, w.dataDir); (after == before) != (tt.status == jobs.StatusCancelled) {
				t.Errorf("the server is\n%s\n\nbefore it was\n%s", after, before)
			}
			disk := w.rt.instances.ctl.Space.Disk
			disk.Free = func(string) (uint64, error) { return 1 << 30, nil }
			if err := disk.Check(w.dataDir, 1<<30); err != nil {
				t.Errorf("the rollback still holds space: %v", err)
			}
		})
	}
}

// TestARunningServerKeepsItsGameFolder asserts a recorded rollback with a game is not put in place at a panel start
// while the server runs in Docker, that the game recorded for it stays, and that it is put in place once the server
// has stopped.
func TestARunningServerKeepsItsGameFolder(t *testing.T) {
	t.Parallel()
	run := rollBackRecordingEachStep(t, crashCase{mods: true, game: true})
	for i := range run.images {
		if run.images[i].step != control.RestoreCommitted {
			continue
		}
		containers, err := run.fake.List(t.Context(), nil)
		if err != nil || len(containers) != 1 {
			t.Fatalf("containers = %v, %v", containers, err)
		}
		if err := run.fake.Start(t.Context(), containers[0].ID); err != nil {
			t.Fatal(err)
		}
		db := run.restart(t, &run.images[i], nil)
		server := filepath.Join(
			run.rt.instances.Cfg.Data.Root,
			"instances",
			"inst-a",
			"server",
			"valheim_server.x86_64",
		)
		setupTestFile(t, server, "game "+laterBuild)
		inst, err := db.InstanceByID(t.Context(), "inst-a")
		if err != nil || deref(inst.GameBuildID) != savedBuild || inst.State != "error" {
			t.Errorf("server = %+v, %v, want it in error with the restored game recorded", inst, err)
		}
		if err := run.fake.Stop(t.Context(), containers[0].ID, "SIGINT", 0); err != nil {
			t.Fatal(err)
		}
		run.recover(t, db)
		setupTestFile(t, server, "game "+savedBuild)
		return
	}
	t.Fatal("no committed step")
}
