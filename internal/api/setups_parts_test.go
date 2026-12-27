package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/setupblob"
)

// modState reads what the panel records about inst-a's mods: the rows, the skips and the queue.
func (w *waitingRollback) modState(t *testing.T) string {
	t.Helper()
	var state string
	if err := w.db.Reader.QueryRowContext(t.Context(), `SELECT
		(SELECT GROUP_CONCAT(full_name || version || installed_at || file_manifest) FROM instance_mods) || ' skips ' ||
		(SELECT COALESCE(GROUP_CONCAT(full_name || version), '') FROM update_skips) || ' queued ' ||
		(SELECT COALESCE(GROUP_CONCAT(full_name || version), '') FROM queued_mod_installs)`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// TestPartsThatStayAreLeftAlone asserts a rollback of the configs alone changes nothing the panel records about the
// mods, and one of the mods alone writes no history of a config.
func TestPartsThatStayAreLeftAlone(t *testing.T) {
	t.Parallel()
	changed := func(t *testing.T) *waitingRollback {
		t.Helper()
		w := newWaitingRollback(t, "stopped")
		writeServerFile(t, w.dataDir, "BepInEx/config/late.cfg", "a = 1\n")
		setupTestMod(t, w.db, w.dataDir, "Ns-One", source.Thunderstore, "2.0.0", "two", false, true, false, "unknown")
		setupTestMod(t, w.db, w.dataDir, "Ns-Late", source.Thunderstore, "1.0.0", "late", false, true, false, "unknown")
		seed(t, w.db, `INSERT INTO update_skips VALUES ('inst-a', 'Ns-One', '1.5.0', '2026-01-01T00:00:00Z')`)
		seed(t, w.db, `INSERT INTO queued_mod_installs (instance_id, full_name, version, created_at)
			VALUES ('inst-a', 'Ns-Late', '1.1.0', '2026-01-01T00:00:00Z')`)
		return w
	}
	const revisions = `SELECT COUNT(*) FROM config_revisions`

	w := changed(t)
	before := w.modState(t)
	p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?mods=false")
	if !p.Ready || len(p.Skips) != 0 {
		t.Errorf("preview = ready %t (%v) skipping %v, want ready and no skips", p.Ready, p.Problems, p.Skips)
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"mods": false})
	if job.Status != jobs.StatusSucceeded ||
		deref(job.Message) != "configs and settings restored; the server is stopped" {
		t.Errorf("rollback of the configs = %s %q", job.Status, deref(job.Message))
	}
	if got := w.modState(t); got != before {
		t.Errorf("the mods are\n%s\nwant\n%s", got, before)
	}
	if _, err := os.Stat(serverPath(w.dataDir, "BepInEx/config/late.cfg")); !os.IsNotExist(err) {
		t.Errorf("the config the version lacks: %v, want it gone", err)
	}
	if n := countRows(t, w.db, revisions); n == 0 {
		t.Error("the removed config is not in its history")
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs
		WHERE kind = 'setup_restore' AND payload LIKE '%"keep_mods":true%'`); n != 1 {
		t.Error("the restore does not record that the mods stayed")
	}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM backups`); n != 0 {
		t.Errorf("%d world backups were taken for a change of configs", n)
	}

	w = changed(t)
	job = rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"configs": false})
	if job.Status != jobs.StatusSucceeded || deref(job.Message) != "mods and settings restored; the server is stopped" {
		t.Errorf("rollback of the mods = %s %q", job.Status, deref(job.Message))
	}
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/config/late.cfg"), "a = 1\n")
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/plugins/Ns-One.dll"), "one")
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM job_runs
		WHERE kind = 'setup_restore' AND payload LIKE '%"keep_configs":true%'`); n != 1 {
		t.Error("the restore does not record that the configs stayed")
	}
	if n := countRows(t, w.db, revisions); n != 0 {
		t.Errorf("%d revisions of configs that stayed", n)
	}
}

// TestARollbackNeedsAPart asserts a rollback and its preview that bring nothing back are refused, for a member who may
// not restore settings too.
func TestARollbackNeedsAPart(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	grantMember(t, w.db, "mods.manage")
	nothing := map[string]any{"mods": false, "configs": false}
	for _, tt := range []struct {
		name  string
		user  string
		query string
		body  map[string]any
		want  int
	}{
		{
			"nothing", "admin", "?mods=false&configs=false&mods_only=true",
			map[string]any{"mods": false, "configs": false, "mods_only": true},
			http.StatusUnprocessableEntity,
		},
		{"nothing a member may restore", "member", "?mods=false&configs=false", nothing, http.StatusUnprocessableEntity},
		{"only settings", "admin", "?mods=false&configs=false", nothing, http.StatusOK},
	} {
		u := w.admin
		if tt.user == "member" {
			u = w.member
		}
		if rec := previewRecorder(t, w.rt, u, w.saved.ID, tt.query); rec.Code != tt.want {
			t.Errorf("%s: preview = %d %s, want %d", tt.name, rec.Code, rec.Body, tt.want)
		}
		want := tt.want
		if want == http.StatusOK {
			want = http.StatusAccepted
		}
		if rec := rollback(t, w.rt, u, w.saved.ID, "", tt.body); rec.Code != want {
			t.Errorf("%s: rollback = %d %s, want %d", tt.name, rec.Code, rec.Body, want)
		}
	}
}

// TestAPartThatStaysNeedsNoFiles asserts lost files of a version keep only the part they belong to from going back.
func TestAPartThatStaysNeedsNoFiles(t *testing.T) {
	t.Parallel()
	for _, part := range []string{"mods", "configs"} {
		t.Run(part, func(t *testing.T) {
			t.Parallel()
			w := newWaitingRollback(t, "stopped")
			if part == "configs" {
				writeServerFile(t, w.dataDir, "BepInEx/config/one.cfg", "a = 1\n")
				w.saved = setupTestSave(t, w.rt, w.db, w.admin, "configs only")
			}
			if err := os.RemoveAll(setupblob.Dir(w.rt.instances.Cfg.Data.Root)); err != nil {
				t.Fatal(err)
			}
			if p := setupTestPreview(t, w.rt, w.admin, w.saved.ID); p.Ready {
				t.Error("a version without the files of a part is ready")
			}
			if p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?"+part+"=false"); !p.Ready {
				t.Errorf("without that part it is not ready: %v", p.Problems)
			}
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{part: false})
			if job.Status != jobs.StatusSucceeded {
				t.Errorf("rollback without that part = %s %q", job.Status, deref(job.Error))
			}
		})
	}
}

// TestSettingsThatStayAreNotChecked asserts saved settings that can no longer be applied keep only a rollback that
// brings them back from running.
func TestSettingsThatStayAreNotChecked(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	seed(t, w.db, `UPDATE saved_setups SET snapshot_json = json_remove(snapshot_json, '$.instance.backup_keep_cold')`)
	if p := setupTestPreview(t, w.rt, w.admin, w.saved.ID); p.Ready ||
		notices(&p, control.PartSettings, control.LevelBlock) == "" {
		t.Errorf("a version with broken settings is ready: %v", p.Notices)
	}
	if p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?mods_only=true"); !p.Ready {
		t.Errorf("without its settings it is not ready: %v", p.Problems)
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"mods_only": true})
	w.wantRolledBack(t, &job, "stopped")
}

// TestAWorldRestoredWithoutItsModsIsPlayedWithTheKeptOnes asserts a restored world whose backup names no mods counts
// as played with the mods that stay.
func TestAWorldRestoredWithoutItsModsIsPlayedWithTheKeptOnes(t *testing.T) {
	t.Parallel()
	w := newWaitingRollback(t, "stopped")
	setupTestMod(t, w.db, w.dataDir, "Ns-Late", source.Thunderstore, "1.0.0", "late", false, true, false, "unknown")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != jobs.StatusSucceeded {
		t.Fatalf("backup = %+v", job)
	}
	backup := newestBackupID(t, w.db)
	seed(t, w.db, `UPDATE backups SET mods_fingerprint = NULL`)
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"mods": false, "world_backup_id": backup})
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	mods := []control.SetupMod{{FullName: "Ns-Late", Version: "1.0.0", Enabled: true}}
	if n := countRows(t, w.db, `SELECT COUNT(*) FROM instances WHERE world_mods_fingerprint = '`+
		control.ModsFingerprint(mods)+`'`); n != 1 {
		t.Error("the world is not recorded as played with the mods that stayed")
	}
}

// keptBackups counts the backups of inst-a that the operator keeps.
const keptBackups = `SELECT COUNT(*) FROM backups WHERE kept`

// TestAnUnreadableWorldStaysWithConsent asserts a rollback that leaves a world the game may not read runs once a person
// agreed, with the world in a kept backup before the server starts.
func TestAnUnreadableWorldStaysWithConsent(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change, says string
		body         map[string]any
	}{
		"the game cannot read it": {
			`UPDATE game_builds SET world_version = 36 WHERE build_id = '` + savedBuild + `'`,
			"Valheim 1.0.21 cannot read this world and starts a new, empty one.",
			map[string]any{"game": true},
		},
		"it is not known": {
			`UPDATE game_builds SET world_version = 0, item_version = 0 WHERE build_id = '` + savedBuild + `'`,
			"Valmin does not know whether Valheim 1.0.21 can read this world.",
			map[string]any{"game": true},
		},
		"the game may not read its items": {
			`UPDATE game_builds SET item_version = 106 WHERE build_id = '` + savedBuild + `'`,
			"Valheim 1.0.21 may not read items saved by Valheim 1.0.32.",
			map[string]any{"game": true},
		},
		"its items are not known": {
			`UPDATE game_builds SET item_version = 0 WHERE build_id = '` + laterBuild + `'`,
			"Valmin does not know whether Valheim 1.0.21 can read the items in this world.",
			map[string]any{"game": true},
		},
		"the installed game cannot read it": {
			`UPDATE game_builds SET world_version = 36 WHERE build_id = '` + laterBuild + `'`,
			"Valheim 1.0.32 cannot read this world and starts a new, empty one.",
			map[string]any{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGameRollback(t, "stopped")
			seed(t, w.db, tt.change)
			tt.body["start"] = true
			query := "?start=true"
			if tt.body["game"] == true {
				query += "&game=true"
			}
			p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, query+"&allow_new_world=true")
			got := unconfirmed(&p)
			if !p.Ready || !strings.Contains(got, tt.says) || !strings.Contains(got, "and that backup is kept") {
				t.Errorf("ready %t (%v), asks %q, want %q", p.Ready, p.Problems, got, tt.says)
			}
			if rec := rollback(t, w.rt, w.admin, w.saved.ID, "", tt.body); rec.Code != http.StatusConflict {
				t.Errorf("without consent = %d %s, want 409", rec.Code, rec.Body)
			}

			keptAtStart := -1
			w.rt.instances.Runtime.(*runtime.Fake).OnStart = func(c *runtime.FakeContainer) {
				keptAtStart = countRows(t, w.db, keptBackups)
				c.Stdout("Game server connected\n")
			}
			tt.body["allow_new_world"] = true
			job := rollbackJob(t, w.rt, w.admin, w.saved.ID, tt.body)
			if job.Status != jobs.StatusSucceeded || instAState(t, w.db) != "running" {
				t.Errorf("with consent = %s %q, server %s", job.Status, deref(job.Error), instAState(t, w.db))
			}
			if keptAtStart != 1 {
				t.Errorf("%d kept backups when the server started, want 1", keptAtStart)
			}
			if n := countRows(t, w.db, `SELECT COUNT(*) FROM audit_log
				WHERE action = 'instances.setups.rollback' AND detail LIKE '%"allow_new_world":true%'`); n != 1 {
				t.Errorf("%d audit entries name the consent, want 1", n)
			}
		})
	}
}

// TestConsentIsNotForABackup asserts agreeing to a new world does not let a rollback replace the world with a backup
// that its game cannot read.
func TestConsentIsNotForABackup(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != jobs.StatusSucceeded {
		t.Fatalf("backup = %+v", job)
	}
	backup := newestBackupID(t, w.db)
	seed(t, w.db, `UPDATE backups SET world_version = 42, game_build = ?`, laterBuild)
	seed(t, w.db, `UPDATE game_builds SET world_version = 41 WHERE build_id = ?`, savedBuild)
	rec := rollback(t, w.rt, w.admin, w.saved.ID, "",
		map[string]any{"game": true, "world_backup_id": backup, "allow_new_world": true})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "world_too_new" {
		t.Errorf("rollback = %d %s, want world_too_new", rec.Code, rec.Body)
	}
}

// TestConsentNeedsTheRightToUpdateTheGame asserts someone who may start the server but not update its game cannot agree
// to start it on a world the game cannot read.
func TestConsentNeedsTheRightToUpdateTheGame(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	grantMember(t, w.db, "mods.manage")
	if job := waitJob(t, w.rt, w.admin, postBackup(t, w.rt, w.admin, "").JobID); job.Status != jobs.StatusSucceeded {
		t.Fatalf("backup = %+v", job)
	}
	rec := rollback(t, w.rt, w.member, w.saved.ID, "", map[string]any{"start": true, "allow_new_world": true})
	if rec.Code != http.StatusForbidden {
		t.Errorf("rollback = %d %s, want 403", rec.Code, rec.Body)
	}
	if n := countRows(t, w.db, keptBackups); n != 0 {
		t.Errorf("%d backups are kept, want none", n)
	}
	if rec := rollback(
		t,
		w.rt,
		w.member,
		w.saved.ID,
		"",
		map[string]any{"start": true},
	); rec.Code != http.StatusAccepted {
		t.Errorf("rollback without consent = %d %s, want 202", rec.Code, rec.Body)
	}
}

// TestThePreviewSaysWhenModsAndGameDiffer asserts the preview names both games when mods come from another one than the
// server then runs, whether they go back or stay, and says nothing when they do not change.
func TestThePreviewSaysWhenModsAndGameDiffer(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	says := func(query string) string {
		t.Helper()
		p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, query)
		return notices(&p, control.PartMods, control.LevelNote)
	}
	for _, query := range []string{"", "?mods=false&game=true"} {
		if got := says(query); got != "" {
			t.Errorf("preview%s of mods that do not change says %q, want nothing", query, got)
		}
	}
	setupTestMod(t, w.db, w.dataDir, "Ns-Late", source.Thunderstore, "1.0.0", "late", false, true, false, "unknown")
	for query, want := range map[string]string{
		"":           "These mods were used with Valheim 1.0.21 and may not work on Valheim 1.0.32.",
		"?game=true": "", "?mods=false": "",
		"?mods=false&game=true": "The installed mods stay and may not work on Valheim 1.0.21.",
	} {
		if got := says(query); got != want {
			t.Errorf("preview%s says %q, want %q", query, got, want)
		}
	}
}

// TestALegacyVersionWithAnotherGameKeepsWhatItLacks asserts a rollback with the game to a version that holds only
// top-level configs keeps every other config, whichever of its own parts stay.
func TestALegacyVersionWithAnotherGameKeepsWhatItLacks(t *testing.T) {
	t.Parallel()
	for part, want := range map[string][2]string{
		"mods": {"saved config", "late"}, "configs": {"changed config", ""}, "": {"saved config", ""},
	} {
		w := newGameRollback(t, "stopped")
		makeSetupLegacy(t, w.db, &w.saved)
		writeServerFile(t, w.dataDir, "BepInEx/config/Mod.cfg", "changed config")
		writeServerFile(t, w.dataDir, "BepInEx/config/EWD/a.yaml", "own yaml")
		setupTestMod(t, w.db, w.dataDir, "Ns-Late", source.Thunderstore, "1.0.0", "late", false, true, false, "unknown")
		body := map[string]any{"game": true}
		if part != "" {
			body[part] = false
		}
		if job := rollbackJob(t, w.rt, w.admin, w.saved.ID, body); job.Status != jobs.StatusSucceeded {
			t.Fatalf("keeping %q: rollback = %s %q", part, job.Status, deref(job.Error))
		}
		setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+savedBuild)
		setupTestFile(t, serverPath(w.dataDir, "BepInEx/config/Mod.cfg"), want[0])
		setupTestFile(t, serverPath(w.dataDir, "BepInEx/config/EWD/a.yaml"), "own yaml")
		late, err := os.ReadFile(serverPath(w.dataDir, "BepInEx/plugins/Ns-Late.dll"))
		if string(late) != want[1] || (want[1] == "") != os.IsNotExist(err) {
			t.Errorf("keeping %q: the later mod is %q, %v, want %q", part, late, err, want[1])
		}
	}
}

// TestLinksAmongTheConfigsAreNamedWhenTheyGetLost asserts the preview of a rollback with the game names a link in the
// config tree that the new folder does not get, and not one to a config file, whose content it gets.
func TestLinksAmongTheConfigsAreNamedWhenTheyGetLost(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	writeServerFile(t, w.dataDir, "BepInEx/config/real.cfg", "a = 1\n")
	if err := os.Symlink("real.cfg", serverPath(w.dataDir, "BepInEx/config/linked.cfg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), serverPath(w.dataDir, "BepInEx/config/Shared")); err != nil {
		t.Fatal(err)
	}
	p := setupTestPreviewOf(t, w.rt, w.admin, w.saved.ID, "?game=true&configs=false")
	got := notices(&p, control.PartGame, control.LevelNote)
	if !strings.Contains(got, "These links among the config files are removed: Shared.") {
		t.Errorf("the notes are %q, want only the lost link named", got)
	}
	if n := strings.Count(got, "Shared"); n != 1 {
		t.Errorf("the notes name the lost link %d times, want once: %q", n, got)
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true, "configs": false})
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/config/linked.cfg"), "a = 1\n")
	if _, err := os.Lstat(serverPath(w.dataDir, "BepInEx/config/Shared")); !os.IsNotExist(err) {
		t.Errorf("the link to a folder: %v, want it gone as the preview says", err)
	}
}

// TestTheWarningAboutLaterStartsIsTrue asserts a person is told that later starts give no warning only when the game
// that goes back is the one that states nothing.
func TestTheWarningAboutLaterStartsIsTrue(t *testing.T) {
	t.Parallel()
	for build, warns := range map[string]bool{savedBuild: true, laterBuild: false} {
		w := newGameRollback(t, "running")
		seed(t, w.db, `UPDATE game_builds SET world_version = 0 WHERE build_id = ?`, build)
		p := w.preview(t)
		got := unconfirmed(&p)
		if !strings.Contains(got, "does not know whether Valheim 1.0.21 can read this world") ||
			strings.Contains(got, "cannot warn you at later starts") != warns {
			t.Errorf("without the facts of build %s it asks %q, want the warning %t", build, got, warns)
		}
	}
}

// TestAKeptModThatMissesAFileStaysAsItIs asserts a game rollback that keeps the mods copies what is there of them.
func TestAKeptModThatMissesAFileStaysAsItIs(t *testing.T) {
	t.Parallel()
	w := newGameRollback(t, "stopped")
	setupTestMod(t, w.db, w.dataDir, "Ns-Late", source.Thunderstore, "1.0.0", "late", false, true, false, "unknown")
	setupTestMod(t, w.db, w.dataDir, "Ns-Link", source.Thunderstore, "1.0.0", "link", false, true, false, "unknown")
	for _, name := range []string{"Ns-One", "Ns-Link"} {
		if err := os.Remove(serverPath(w.dataDir, "BepInEx/plugins/"+name+".dll")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("nowhere.dll", serverPath(w.dataDir, "BepInEx/plugins/Ns-Link.dll")); err != nil {
		t.Fatal(err)
	}
	job := rollbackJob(t, w.rt, w.admin, w.saved.ID, map[string]any{"game": true, "mods": false})
	if job.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback = %s %q", job.Status, deref(job.Error))
	}
	setupTestFile(t, serverPath(w.dataDir, "BepInEx/plugins/Ns-Late.dll"), "late")
	setupTestFile(t, serverPath(w.dataDir, "valheim_server.x86_64"), "game "+savedBuild)
	if left, _ := filepath.Glob(filepath.Join(w.dataDir, ".rollback*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
