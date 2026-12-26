package api

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valminhq/valmin/internal/backup"
	"github.com/valminhq/valmin/internal/command"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// diskImage is a server's data and database as a dead panel leaves them.
type diskImage struct {
	step     string
	root, db string
	// committed is whether the restored version was recorded by then.
	committed bool
}

// crashedRollback is a rollback with a copy of the disk at each of its steps.
type crashedRollback struct {
	rt       *Server
	fake     *runtime.Fake
	images   []diskImage
	old, new string
}

// diskTree is every file under root with its content, one a line.
func diskTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		rel, _ := filepath.Rel(root, path)
		out = append(out, fmt.Sprintf("%s %q", rel, raw))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// serverIs is everything a rollback changes of inst-a: its files, its mods and settings, its game with the branch
// and the skips, what its world was played with, and its versions.
func serverIs(t *testing.T, db *store.DB, dataDir string) string {
	t.Helper()
	var name, played, build, branch, skips string
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT server_name, COALESCE(world_game_build, ''),
		COALESCE(game_build_id, ''), game_branch || ' ' || COALESCE(game_branch_password, 'no password'),
		(SELECT COALESCE(GROUP_CONCAT(version), '') FROM update_skips WHERE instance_id = 'inst-a' AND full_name = '')
		FROM instances WHERE id = 'inst-a'`).Scan(&name, &played, &build, &branch, &skips); err != nil {
		t.Fatal(err)
	}
	lines := append(diskTree(t, dataDir), "server name "+name, "world played on "+played,
		"game "+build, "branch "+branch, "skips game "+skips)
	rows, err := db.InstanceMods(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		lines = append(lines, fmt.Sprintf("mod %s %s enabled %v", rows[i].FullName, rows[i].Version, rows[i].Enabled))
	}
	var skipped string
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COALESCE(GROUP_CONCAT(full_name || ' ' || version), '')
		FROM update_skips WHERE instance_id = 'inst-a' AND full_name <> ''`).Scan(&skipped); err != nil {
		t.Fatal(err)
	}
	lines = append(lines, "skips mod "+skipped)
	setups, err := db.ListSetups(t.Context(), "inst-a")
	if err != nil {
		t.Fatal(err)
	}
	for i := range setups {
		lines = append(lines, fmt.Sprintf("version %s linked %v", setups[i].Name, setups[i].BackupID != ""))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

// crashCase is a rollback in the crash tests. The server always differs from the version in its configs and settings.
type crashCase struct {
	// mods is whether it differs in its mods too.
	mods bool
	// world and game are whether the rollback restores them, and the others what it leaves as the server has it.
	world, game                         bool
	keepMods, keepConfigs, keepSettings bool
	// gone is whether the panel no longer has the version's packages.
	gone bool
}

// body is the request of the rollback, with the world backup world.
func (c crashCase) body(world string) map[string]any {
	body := map[string]any{"game": c.game}
	if c.world {
		body["world_backup_id"] = world
	}
	if c.keepMods {
		body["mods"] = false
	}
	if c.keepConfigs {
		body["configs"] = false
	}
	if c.keepSettings {
		body["mods_only"] = true
	}
	return body
}

// The game builds of the rollback tests: a server saved on the first and updated to the second.
const (
	savedBuild = "90"
	laterBuild = "100"
)

// writeBuild makes serverDir hold the game build id from branch, with a file only that build has.
func writeBuild(t *testing.T, serverDir, id, branch string) {
	t.Helper()
	dataDir := filepath.Dir(serverDir)
	if filepath.Base(serverDir) != "server" {
		dataDir = t.TempDir()
	}
	writeManifest(t, dataDir, id, branch)
	writeServerFile(t, dataDir, "valheim_server.x86_64", "game "+id)
	writeServerFile(t, dataDir, "valheim_server_Data/only-"+id, "data of "+id)
	if filepath.Base(serverDir) != "server" {
		if err := os.CopyFS(serverDir, os.DirFS(filepath.Join(dataDir, "server"))); err != nil {
			t.Fatal(err)
		}
	}
}

// keepBuild gives the panel a copy of the game build id, which states version and reads the worlds of Valheim 1.0.
func keepBuild(t *testing.T, rt *Server, db *store.DB, id, branch, version string) {
	t.Helper()
	writeBuild(t, filepath.Join(instance.CacheDir(rt.instances.Cfg.Data.Root), id), id, branch)
	if err := db.SaveGameBuild(t.Context(), &store.GameBuild{
		BuildID: id, GameVersion: version, WorldVersion: 42, NetworkVersion: 42, ItemVersion: 110, Downloaded: true,
	}); err != nil {
		t.Fatal(err)
	}
	rt.instances.ctl.SetupJobs.GameOwner = os.Getuid()
}

// runBuild puts the game build id, of which the panel has a copy, on inst-a in place of the one it runs.
func runBuild(t *testing.T, db *store.DB, dataDir, id, branch string) {
	t.Helper()
	server := instance.ServerDir(dataDir)
	old, err := filepath.Glob(filepath.Join(server, "valheim_server_Data", "only-*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range old {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	writeBuild(t, server, id, branch)
	seed(t, db, `UPDATE instances SET game_build_id = ?, world_game_build = ?, game_branch = ? WHERE id = 'inst-a'`,
		id, id, branch)
}

// rollBackRecordingEachStep rolls a server back to a version with other configs and settings, and with the mods
// and the world of its case, and copies the disk at every step.
func rollBackRecordingEachStep(t *testing.T, changes crashCase) *crashedRollback {
	t.Helper()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	seedInstance(t, rt, db, fake, "stopped")
	root := rt.instances.Cfg.Data.Root
	dataDir := filepath.Join(root, "instances", "inst-a")
	setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore, "1.0.0", "one v1", false, true, false, "unknown")
	setupTestMod(t, db, dataDir, "Ns-Off", source.Thunderstore, "1.0.0", "off", true, false, false, "unknown")
	writeServerFile(t, dataDir, "BepInEx/config/one.cfg", "a = 1\n")
	seedWorldOnDisk(t, db)
	seed(t, db, `UPDATE instances SET world_game_build = '90', server_name = 'Then' WHERE id = 'inst-a'`)
	if changes.game {
		keepBuild(t, rt, db, savedBuild, "default_old", "1.0.21")
		keepBuild(t, rt, db, laterBuild, "public", "1.0.32")
		runBuild(t, db, dataDir, savedBuild, "default_old")
	}
	if job := waitJob(t, rt, admin, postBackup(t, rt, admin, "").JobID); job.Status != "succeeded" {
		t.Fatalf("backup job = %+v", job)
	}
	world := newestBackupID(t, db)
	saved := setupTestSave(t, rt, db, admin, "known good")
	if changes.gone {
		seed(t, db, `DELETE FROM saved_setup_artifacts`)
	}

	if changes.mods {
		seed(t, db, `DELETE FROM instance_mods WHERE instance_id = 'inst-a'`)
		if err := os.RemoveAll(instance.ParkedModsDir(dataDir)); err != nil {
			t.Fatal(err)
		}
		setupTestMod(t, db, dataDir, "Ns-One", source.Thunderstore, "2.0.0", "one v2", false, true, false, "unknown")
		setupTestMod(t, db, dataDir, "Ns-Extra", source.Thunderstore, "1.0.0", "extra", false, true, false, "unknown")
		setupTestMod(t, db, dataDir, "Ns-Gone", source.Thunderstore, "1.0.0", "gone", true, false, false, "unknown")
		// A mod can have files that a game update would not carry over by itself.
		seed(t, db, `UPDATE instance_mods SET file_manifest = json_insert(file_manifest, '$[#]',
			json_object('path', 'extra/data.txt', 'sha256', '')) WHERE full_name = 'Ns-Extra'`)
		writeServerFile(t, dataDir, "extra/data.txt", "extra data")
	}
	writeServerFile(t, dataDir, "BepInEx/config/one.cfg", "a = 2\n")
	writeServerFile(t, dataDir, "BepInEx/config/one.cfg.pending", "a = 3\n")
	writeServerFile(t, dataDir, "BepInEx/config/new.cfg", "b = 1\n")
	playWorld(t, db, "played since")
	writeAuto := filepath.Join(worldsDirOf(t, db), "worlds_local", "World_backup_auto-1.db")
	if err := os.WriteFile(writeAuto, []byte("auto"), 0o664); err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET world_game_build = '100', server_name = 'Now' WHERE id = 'inst-a'`)
	if changes.game {
		runBuild(t, db, dataDir, laterBuild, "public")
		seed(t, db, `UPDATE instances SET game_branch_password = 'sealed' WHERE id = 'inst-a'`)
	}
	writeServerFile(t, dataDir, "BepInEx/plugins/mine.dll", "added by hand")
	writeServerFile(t, dataDir, "BepInEx/config/"+command.ConfigFile, "password of now")
	writeServerFile(t, dataDir, "added.cfg", "by hand")
	parkedByHand := filepath.Join(instance.ParkedModsDir(dataDir), "Ns-Hand", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(parkedByHand), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(parkedByHand, []byte("by hand"), 0o644); err != nil {
		t.Fatal(err)
	}

	run := &crashedRollback{rt: rt, fake: fake, old: serverIs(t, db, dataDir)}
	stash := t.TempDir()
	record := func(step string) {
		at := diskImage{step: step, root: filepath.Join(stash, fmt.Sprint(len(run.images)))}
		at.db = at.root + ".db"
		if err := os.CopyFS(at.root, os.DirFS(root)); err != nil {
			t.Error(err)
		}
		if _, err := db.Writer.ExecContext(t.Context(), `VACUUM INTO ?`, at.db); err != nil {
			t.Error(err)
		}
		at.committed = step == control.RestoreCommitted || step == control.RestoreFilesInPlace ||
			step == control.RollbackRestored
		run.images = append(run.images, at)
	}
	setups := rt.instances.ctl.SetupJobs
	setups.Reached = record
	setups.Apply = func(inst *store.Instance, staging string, current, target control.SetupFiles) error {
		if err := control.ApplySetupPaths(inst, staging, current, nil); err != nil {
			return err
		}
		record("old files removed")
		return control.ApplySetupPaths(inst, staging, nil, target)
	}
	job := rollbackJob(t, rt, admin, saved.ID, changes.body(world))
	if job.Status != "succeeded" {
		t.Fatalf("rollback = %+v, want succeeded", job)
	}
	run.new = serverIs(t, db, dataDir)
	if changes.world == strings.Contains(run.new, "played since") {
		t.Fatalf("the rollback left the wrong world:\n%s", run.new)
	}
	run.checkParts(t, changes)
	if run.new == run.old {
		t.Fatal("the rollback changed nothing, so the test proves nothing")
	}
	return run
}

// checkParts asserts the rolled back server has the version's part wherever changes restores it, with nothing left of
// the later one, its own part wherever not, and always the files no setup manages.
func (c *crashedRollback) checkParts(t *testing.T, changes crashCase) {
	t.Helper()
	own, configs := changes.mods && changes.keepMods, changes.keepConfigs
	for want, there := range map[string]bool{
		"game " + savedBuild: changes.game, "data of " + savedBuild: changes.game, "data of " + laterBuild: false,
		"branch default_old no password": changes.game, "skips game " + laterBuild: changes.game,
		"added by hand": true, "password of now": true, "server/added.cfg": true, "Ns-Hand/notes.txt": true,
		// The mods, as files and as rows.
		"one v1": !own, "Ns-Off.dll": !own, "mod Ns-Off 1.0.0 enabled false": !own,
		"one v2": own, "Ns-Extra.dll": own, "Ns-Gone.dll": own, "extra data": own,
		"mod Ns-One 2.0.0 enabled true": own, "mod Ns-Gone 1.0.0 enabled false": own,
		"skips mod Ns-One 2.0.0": changes.mods && !own,
		// The configs, with an edit that was not yet saved.
		"a = 1": !configs, "a = 2": configs, "config/new.cfg": configs, "one.cfg.pending": configs,
		"server name Then": !changes.keepSettings, "server name Now": changes.keepSettings,
	} {
		if strings.Contains(c.new, want) != there {
			t.Errorf("the rolled back server has %q: %t, want %t in\n%s", want, !there, there, c.new)
		}
	}
}

// restart puts image back on the disk and starts a panel on it, returning its database.
func (c *crashedRollback) restart(t *testing.T, image *diskImage, change func(dataDir string)) *store.DB {
	t.Helper()
	root := c.rt.instances.Cfg.Data.Root
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(root, os.DirFS(image.root)); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(filepath.Join(root, "instances", "inst-a"))
	}
	dir := t.TempDir()
	raw, err := os.ReadFile(image.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "panel.db"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), "sqlite", "file:"+filepath.Join(dir, "panel.db"), store.CataloguePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c.recover(t, db)
	return db
}

// withEarlierMark is a copy of the database file path in which an earlier rollback of inst-a is not yet closed.
func withEarlierMark(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	marked := filepath.Join(dir, "panel.db")
	if err := os.WriteFile(marked, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), "sqlite", "file:"+marked, store.CataloguePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	seed(t, db, `UPDATE instances SET unfinished_rollback = 'earlier' WHERE id = 'inst-a'`)
	if _, err := db.Writer.ExecContext(t.Context(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return marked
}

// recover runs what a panel does with its jobs and servers at its start.
func (c *crashedRollback) recover(t *testing.T, db *store.DB) {
	t.Helper()
	cfg := c.rt.instances.Cfg
	ctl, err := control.New(cfg, &control.Deps{
		DB: db, Engine: testEngine(t, db, cfg), Runtime: c.fake, Keeper: c.rt.instances.Keeper,
		Streams: instance.NewStreams(c.fake, instance.DefaultPatterns, instance.StreamHooks{}),
		Worlds:  &control.Worlds{DataRoot: cfg.Data.Root, Runtime: c.fake, DB: db},
		ReadMods: func(ctx context.Context, inst *store.Instance) ([]store.InstanceMod, error) {
			return db.InstanceMods(ctx, inst.ID)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ctl.Supervisor.Recover(t.Context()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
}

// check asserts db and the disk hold the server wholly as before the rollback, or wholly as after it when
// committed, that no file, lock or open job is left, and that a further start changes nothing.
func (c *crashedRollback) check(t *testing.T, db *store.DB, committed bool) {
	t.Helper()
	root := c.rt.instances.Cfg.Data.Root
	dataDir := filepath.Join(root, "instances", "inst-a")
	want := c.old
	if committed {
		want = c.new
	}
	for _, when := range []string{"after the restart", "after another one"} {
		if got := serverIs(t, db, dataDir); got != want {
			t.Errorf("%s the server is\n%s\n\nwant\n%s", when, got, want)
		}
		if got := instAState(t, db); got != "stopped" {
			t.Errorf("%s the state is %q, want stopped", when, got)
		}
		c.recover(t, db)
	}
	if held, err := db.HeldLockKeys(t.Context()); err != nil || len(held) != 0 {
		t.Errorf("locks held = %v, %v", held, err)
	}
	inst, err := db.InstanceByID(t.Context(), "inst-a")
	if err != nil || inst.UnfinishedRollback != "" {
		t.Errorf("unfinished rollback = %+v, %v, want none", inst, err)
	}
	for _, kind := range []string{"setup_rollback", "setup_restore"} {
		var id string
		if err := db.Reader.QueryRowContext(t.Context(),
			`SELECT COALESCE(MAX(id), '') FROM job_runs WHERE kind = ?`, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id == "" {
			continue
		}
		wantStatus := jobs.StatusFailed
		if committed {
			wantStatus = jobs.StatusSucceeded
		}
		if job := jobRow(t, db, id); job.Status != wantStatus {
			t.Errorf("%s = %s (%s), want %s", kind, job.Status, deref(job.Error), wantStatus)
		}
	}
	left, err := filepath.Glob(filepath.Join(root, "backups", "inst-a", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded int
	if err := db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM backups`).Scan(&recorded); err != nil ||
		recorded != len(left) {
		t.Errorf("%d backups recorded (%v) for the files %v", recorded, err, left)
	}
	if staged, _ := filepath.Glob(filepath.Join(root, "staging", "*", "*")); len(staged) != 0 {
		t.Errorf("staging holds %v", staged)
	}
}

// TestAPanelKilledAtAnyStepOfARollbackLeavesOneVersion asserts a panel that dies at any step of a rollback
// leaves, once it has started again, a server that is wholly as it was or wholly rolled back, also when a power
// cut takes back what the database had not flushed, such as the end of an earlier rollback.
func TestAPanelKilledAtAnyStepOfARollbackLeavesOneVersion(t *testing.T) {
	t.Parallel()
	for name, changes := range map[string]crashCase{
		"only configs": {}, "keeping the world": {mods: true}, "restoring the world": {mods: true, world: true},
		"only the game": {game: true}, "the game, keeping the world": {mods: true, game: true},
		"the game and the world":        {mods: true, world: true, game: true},
		"only mods":                     {mods: true, keepConfigs: true, keepSettings: true},
		"only configs, with other mods": {mods: true, keepMods: true, keepSettings: true},
		"only the world of a version without its packages": {
			mods: true, world: true, gone: true, keepMods: true, keepConfigs: true, keepSettings: true,
		},
		"the game alone":             {mods: true, game: true, keepMods: true, keepConfigs: true, keepSettings: true},
		"the game with kept mods":    {mods: true, game: true, keepMods: true},
		"the game with kept configs": {mods: true, game: true, keepConfigs: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := rollBackRecordingEachStep(t, changes)
			if len(run.images) < 10 {
				t.Fatalf("only %d steps were recorded", len(run.images))
			}
			flushed := run.images[0].db
			for i := range run.images {
				image := run.images[i]
				t.Run("killed at "+image.step, func(t *testing.T) {
					run.check(t, run.restart(t, &image, nil), image.committed)
				})
				if image.step == control.RestoreArchivePlanned || image.step == control.RestoreCommitted {
					flushed = image.db
				}
				t.Run("power cut at "+image.step, func(t *testing.T) {
					cut := image
					cut.db = flushed
					run.check(t, run.restart(t, &cut, nil), image.committed)
				})
				if image.committed {
					continue
				}
				t.Run("power cut that takes back the end of an earlier rollback at "+image.step, func(t *testing.T) {
					cut := image
					cut.db = withEarlierMark(t, flushed)
					run.check(t, run.restart(t, &cut, nil), false)
				})
			}
		})
	}
}

// TestAPanelKilledWhileItSwapsTheGameSettlesItAgain asserts a panel that dies between two moves of putting another
// game in place completes that at the next start, also when Docker made an empty folder where the server's was.
func TestAPanelKilledWhileItSwapsTheGameSettlesItAgain(t *testing.T) {
	t.Parallel()
	run := rollBackRecordingEachStep(t, crashCase{mods: true, world: true, game: true})
	i := slices.IndexFunc(run.images, func(image diskImage) bool { return image.step == control.RestoreCommitted })
	if i < 0 {
		t.Fatal("no committed step")
	}
	move := func(from, to string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	aside := func(d, name string) {
		move(filepath.Join(d, name), filepath.Join(instance.RollbackDir(d), "old", name))
	}
	inPlace := func(d, name string) { move(filepath.Join(instance.NextDir(d), name), filepath.Join(d, name)) }
	for name, change := range map[string]func(d string){
		"server set aside": func(d string) { aside(d, "server") },
		"server set aside and made again by Docker": func(d string) {
			aside(d, "server")
			if err := os.Mkdir(filepath.Join(d, "server"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"server in place": func(d string) {
			aside(d, "server")
			inPlace(d, "server")
		},
		"disabled mods set aside": func(d string) {
			aside(d, "server")
			inPlace(d, "server")
			aside(d, "mods-disabled")
		},
		"all in place": func(d string) {
			for _, dir := range []string{"server", "mods-disabled"} {
				aside(d, dir)
				inPlace(d, dir)
			}
		},
	} {
		t.Run(name, func(t *testing.T) { run.check(t, run.restart(t, &run.images[i], change), true) })
	}
}

// TestAPanelKilledWhileItSettlesARollbackSettlesItAgain asserts a panel that dies between two moves of settling
// a rollback, whether it finishes or undoes it, completes that at the next start.
func TestAPanelKilledWhileItSettlesARollbackSettlesItAgain(t *testing.T) {
	t.Parallel()
	run := rollBackRecordingEachStep(t, crashCase{mods: true, world: true})
	at := func(step string) *diskImage {
		i := slices.IndexFunc(run.images, func(image diskImage) bool { return image.step == step })
		if i < 0 {
			t.Fatalf("no step %q in %d images", step, len(run.images))
		}
		return &run.images[i]
	}
	live := func(dataDir string) string { return filepath.Join(dataDir, "worlds", "worlds_local") }
	move := func(from, to string) {
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(path string) {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name   string
		image  *diskImage
		change func(dataDir string)
	}{
		{"old world set aside", at(control.RestoreCommitted), func(d string) {
			move(live(d), live(d)+backup.SupersededSuffix)
		}},
		{"new world in place", at(control.RestoreCommitted), func(d string) {
			move(live(d), live(d)+backup.SupersededSuffix)
			move(live(d)+backup.StagedSuffix, live(d))
		}},
		{"unpacked version removed", at(control.RestoreFilesReplaced), func(d string) {
			remove(filepath.Join(instance.RollbackDir(d), "target"))
		}},
		{"some files put back", at(control.RestoreFilesReplaced), func(d string) {
			remove(filepath.Join(d, "server", "BepInEx", "plugins", "Ns-One.dll"))
		}},
		{"folder half removed after finishing", at(control.RestoreFilesInPlace), func(d string) {
			if err := os.MkdirAll(instance.RollbackDir(d)+".trash", 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			run.check(t, run.restart(t, tt.image, tt.change), tt.image.committed)
		})
	}
}
