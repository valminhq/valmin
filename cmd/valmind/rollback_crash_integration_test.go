//go:build integration

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/installer"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// The builds of the server that is rolled back: the one its version was saved on, and the one it runs.
const (
	thenBuild = "90"
	nowBuild  = "100"
)

// bulkFiles is how many files a build and the mod have. It holds each phase open long enough to be killed in.
const bulkFiles = 6000

const (
	thenBranch = "default_old"
	// gameData is the folder of a build that has the bulk files.
	gameData   = "valheim_server_Data"
	wideMod    = "Ns-Wide"
	offMod     = "Ns-Off"
	pluginsDir = "BepInEx/plugins"
	// journalFile is in the rollback's folder from before a file is replaced until everything is in place.
	journalFile = "journal.json"
)

// killedRollback is a running server that was updated after a version of it was saved, on a real panel.
type killedRollback struct {
	p             *panel
	db            *store.DB
	d             *runtime.Docker
	id, container string
	dataDir       string
	// version is the saved version, and backup the world backup saved with it, "" without one.
	version, backup string
	// before and saved are the server's files and records as they are now and as the version has them, and the worlds
	// the same for its world.
	before, saved           string
	worldBefore, worldSaved map[string]string
	job                     string
}

// writeBulk writes files into dir named after what, each with content of its own.
func writeBulk(t *testing.T, dir, what string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range bulkFiles {
		path := filepath.Join(dir, fmt.Sprintf("part-%04d.dat", i))
		if err := os.WriteFile(path, []byte(fmt.Sprintf("%s %d\n", what, i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeGame writes the game build with its bulk files into the server folder dir, in place of the one there.
func writeGame(t *testing.T, dir, build, branch string) {
	t.Helper()
	writeBulk(t, filepath.Join(dir, gameData, "bulk"), "game "+build)
	for rel, body := range map[string]string{
		"valheim_server.x86_64": "game " + build,
		"steamapps/appmanifest_896660.acf": `"AppState" { "appid" "896660" "buildid" "` + build +
			`" "UserConfig" { "BetaKey" "` + branch + `" } }`,
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const insertMod = `INSERT INTO instance_mods (instance_id, full_name, source, version, installed_as, side, enabled,
	locked, file_manifest, installed_at) VALUES (?, ?, 'thunderstore', ?, 'explicit', 'unknown', ?, FALSE, ?, ?)`

// change puts the game build and the version mod of a wide and a disabled mod on the server, with keep as a setting.
func (r *killedRollback) change(t *testing.T, build, branch, mod string, keep int) {
	t.Helper()
	server := instance.ServerDir(r.dataDir)
	writeGame(t, server, build, branch)
	const wide = pluginsDir + "/" + wideMod
	writeBulk(t, filepath.Join(server, filepath.FromSlash(wide)), "mod "+mod)
	off := filepath.Join(instance.ParkedModsDir(r.dataDir), offMod, filepath.FromSlash(pluginsDir), offMod+".dll")
	if err := os.MkdirAll(filepath.Dir(off), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(off, []byte("disabled "+mod), 0o644); err != nil {
		t.Fatal(err)
	}
	offSum := sha256.Sum256([]byte("disabled " + mod))
	manifest := make([]installer.ManifestEntry, bulkFiles)
	for i := range manifest {
		sum := sha256.Sum256([]byte(fmt.Sprintf("mod %s %d\n", mod, i)))
		manifest[i] = installer.ManifestEntry{
			Path: fmt.Sprintf("%s/part-%04d.dat", wide, i), SHA256: hex.EncodeToString(sum[:]),
		}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	offRaw, err := json.Marshal([]installer.ManifestEntry{{
		Path: pluginsDir + "/" + offMod + ".dll", SHA256: hex.EncodeToString(offSum[:]), Parked: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(server, filepath.FromSlash(instance.ConfigDir), "wide.cfg")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("version = "+mod+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM instance_mods WHERE instance_id = ?`, []any{r.id}},
		{insertMod, []any{r.id, wideMod, mod, true, string(raw), store.Now()}},
		{insertMod, []any{r.id, offMod, mod, false, string(offRaw), store.Now()}},
		{
			`UPDATE instances SET game_build_id = ?, world_game_build = ?, game_branch = ?, backup_keep_cold = ? WHERE id = ?`,
			[]any{build, build, branch, keep, r.id},
		},
	} {
		if _, err := r.db.Writer.ExecContext(t.Context(), q.query, q.args...); err != nil {
			t.Fatal(err)
		}
	}
}

// is what the server is: its files, those of disabled mods, its mods, its game and its settings.
func (r *killedRollback) is(t *testing.T) string {
	t.Helper()
	var row string
	if err := r.db.Reader.QueryRowContext(t.Context(), `SELECT game_build_id || ' ' || game_branch || ' keeps ' ||
		backup_keep_cold || ' ' || (SELECT GROUP_CONCAT(full_name || ' ' || version || ' ' || enabled ORDER BY full_name)
		FROM instance_mods WHERE instance_id = instances.id) FROM instances WHERE id = ?`, r.id).Scan(&row); err != nil {
		t.Fatal(err)
	}
	return row + "\n" + treeHash(t, r.dataDir) + "\n" + folderHash(t, instance.ParkedModsDir(r.dataDir))
}

// newKilledRollback starts a panel with a running server that differs from its saved version in everything. Its world
// is large, which holds its backup open, or with restoresWorld small and changed since the version was saved with it.
func newKilledRollback(t *testing.T, restoresWorld bool) *killedRollback {
	t.Helper()
	r := &killedRollback{p: newPanel(t, nil), d: docker(t)}
	r.id, r.container = seedInstance(t, r.p, r.d, "rollback-crash")
	r.dataDir = filepath.Join(r.p.root, "instances", r.id)
	r.db = openPanelDB(t, r.p)
	t.Cleanup(func() { _ = r.db.Close() })

	live := filepath.Join(instance.WorldsDir(r.dataDir), instance.WorldsLocalDir)
	if restoresWorld {
		writeSmallWorld(t, live, "as saved")
	} else {
		writeCrashWorld(t, live)
	}
	header := binary.LittleEndian.AppendUint32(nil, 37)
	header = append(append(header, byte(len("World"))), "World"...)
	header = append(binary.LittleEndian.AppendUint32(nil, uint32(len(header))), header...)
	if err := os.WriteFile(filepath.Join(live, "World.fwl"), header, 0o644); err != nil {
		t.Fatal(err)
	}
	r.worldSaved = crashWorldHashes(t, live)
	for build, branch := range map[string]string{thenBuild: thenBranch, nowBuild: instance.PublicBranch} {
		writeGame(t, filepath.Join(instance.CacheDir(r.p.root), build), build, branch)
		if err := r.db.SaveGameBuild(t.Context(), &store.GameBuild{
			BuildID: build, GameVersion: "1.0." + build, WorldVersion: 42, NetworkVersion: 42, ItemVersion: 110,
			Downloaded: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	r.change(t, thenBuild, thenBranch, "1.0.0", 3)
	byHand := filepath.Join(instance.ServerDir(r.dataDir), filepath.FromSlash(pluginsDir), "mine.dll")
	if err := os.WriteFile(byHand, []byte("added by hand"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.saved = r.is(t)

	r.p.start()
	r.p.setup()
	if job := r.p.awaitJob(
		r.post(t, "/setups", map[string]any{"name": "known good", "back_up_world": restoresWorld}),
	); job.Status != jobs.StatusSucceeded {
		t.Fatalf("save the version = %v", job)
	}
	versions, err := r.db.ListSetups(t.Context(), r.id)
	if err != nil || len(versions) != 1 {
		t.Fatalf("versions = %+v, %v, want the saved one", versions, err)
	}
	r.version, r.backup = versions[0].ID, versions[0].BackupID
	if restoresWorld {
		writeSmallWorld(t, live, "played since")
	}
	r.worldBefore = crashWorldHashes(t, live)
	r.change(t, nowBuild, instance.PublicBranch, "2.0.0", 5)
	r.before = r.is(t)
	if r.before == r.saved {
		t.Fatal("the version does not differ from the server, so the test proves nothing")
	}
	if job := r.p.awaitJob(r.p.submit("/api/v1/instances/" + r.id + "/start")); job.Status != jobs.StatusSucceeded {
		t.Fatalf("start = %v", job)
	}
	return r
}

// writeSmallWorld writes content as the world's data in the folder live.
func writeSmallWorld(t *testing.T, live, content string) {
	t.Helper()
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(live, "World.db"),
		[]byte(strings.Repeat(content+" ", 500)),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
}

// post submits body to path under the server and returns the job.
func (r *killedRollback) post(t *testing.T, path string, body map[string]any) string {
	t.Helper()
	resp := r.p.do(http.MethodPost, "/api/v1/instances/"+r.id+path, body)
	var accepted struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal([]byte(resp.body), &accepted); resp.status != http.StatusAccepted || err != nil {
		t.Fatalf("POST %s = %d %s, want 202", path, resp.status, resp.body)
	}
	return accepted.JobID
}

// killWhen kills the panel as soon as now holds, which must be before the rollback ends.
func (r *killedRollback) killWhen(t *testing.T, now func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if now() {
			r.p.kill()
			return
		}
		if job := r.row(t); job.FinishedAt != nil {
			t.Fatalf("the rollback ended before the kill: %s %q", job.Status, stringValue(job.Error))
		}
	}
	t.Fatal("the rollback never got to where it is killed")
}

// row reads the rollback's job from the database, which works without a panel.
func (r *killedRollback) row(t *testing.T) *store.Job {
	t.Helper()
	job, err := r.db.JobByID(t.Context(), r.job)
	if err != nil || job == nil {
		t.Fatalf("read the rollback: %+v, %v", job, err)
	}
	return job
}

// under is a path in the rollback's folder.
func (r *killedRollback) under(parts ...string) string {
	return filepath.Join(append([]string{instance.RollbackDir(r.dataDir)}, parts...)...)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// recorded reports whether the rollback has recorded its version.
func (r *killedRollback) recorded(t *testing.T) bool {
	t.Helper()
	job := r.row(t)
	return job.Checkpoint != nil && *job.Checkpoint == control.RestoreCommitted
}

// TestAPanelKilledDuringARollbackLeavesOneVersion asserts a panel that gets SIGKILL in the middle of a rollback leaves,
// once it runs again, a server and world that are wholly as they were or wholly rolled back, and never starts it. Each
// case first proves from the disk that the kill hit the moment it is about.
func TestAPanelKilledDuringARollbackLeavesOneVersion(t *testing.T) {
	if os.Geteuid() != instance.WantCloneUID {
		t.Skipf("a rollback of the game requires uid %d", instance.WantCloneUID)
	}
	t.Parallel()
	for name, tt := range map[string]struct {
		body map[string]any
		// when is the moment to kill the panel at, and hit whether the dead panel left the disk as it is then.
		when func(*testing.T, *killedRollback) bool
		hit  func(*testing.T, *killedRollback) bool
		// runs is whether the server still runs, and rolledBack whether it ends up as the version, with the world saved
		// with that.
		runs, rolledBack bool
	}{
		"while the game is copied": {
			body: map[string]any{"game": true, "start": true}, runs: true,
			when: func(_ *testing.T, r *killedRollback) bool {
				return exists(instance.CloneStaging(r.under("new", "server")) + "/" + gameData)
			},
			hit: func(_ *testing.T, r *killedRollback) bool {
				// A finished copy goes by its final name.
				next := r.under("new", "server")
				return exists(instance.CloneStaging(next)) && !exists(next)
			},
		},
		"after the stop, while the world is backed up": {
			body: map[string]any{"game": true, "start": true},
			when: func(_ *testing.T, r *killedRollback) bool { return len(r.archives("*.part")) > 0 },
			hit: func(_ *testing.T, r *killedRollback) bool {
				return len(r.archives("*.part")) == 1 && len(r.archives("*")) == 1
			},
		},
		"while the mod's files are replaced": {
			body: map[string]any{"start": true},
			when: func(_ *testing.T, r *killedRollback) bool {
				return exists(r.under(journalFile)) && !exists(r.wide(bulkFiles-1))
			},
			hit: func(t *testing.T, r *killedRollback) bool {
				t.Helper()
				// The last file is removed last and written last.
				return exists(r.under(journalFile)) && !r.recorded(t) && !exists(r.wide(bulkFiles-1))
			},
		},
		"after the version is recorded": {
			body: map[string]any{"game": true, "start": true}, rolledBack: true,
			when: func(t *testing.T, r *killedRollback) bool { t.Helper(); return r.recorded(t) },
			hit: func(t *testing.T, r *killedRollback) bool {
				t.Helper()
				// The journal goes once every folder is in place.
				return r.recorded(t) && exists(r.under(journalFile))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newKilledRollback(t, tt.rolledBack)
			started := inspect(t, r.d, r.container).StartedAt
			if tt.rolledBack {
				tt.body["world_backup_id"] = r.backup
			}
			r.job = r.post(t, "/setups/"+r.version+"/rollback", tt.body)
			r.killWhen(t, func() bool { return tt.when(t, r) })
			if !tt.hit(t, r) {
				left, _ := filepath.Glob(r.under("*"))
				t.Fatalf("the kill missed its moment: checkpoint %q, rollback folder %v, archives %v",
					stringValue(r.row(t).Checkpoint), left, r.archives("*"))
			}
			if running := inspect(t, r.d, r.container).Running; running != tt.runs {
				t.Fatalf("the server runs at the kill: %t, want %t", running, tt.runs)
			}

			r.p.restart()
			status, want, world, skips, state := jobs.StatusFailed, r.before, r.worldBefore, "", string(
				instance.StateStopped,
			)
			if tt.rolledBack {
				status, want, world = jobs.StatusSucceeded, r.saved, r.worldSaved
				skips = " " + nowBuild + "," + offMod + " 2.0.0," + wideMod + " 2.0.0"
			}
			if tt.runs {
				state = string(instance.StateRunning)
			}
			if job := r.p.awaitJob(r.job); job.Status != status {
				t.Errorf("the rollback = %v, want %s", job, status)
			}
			if got := r.p.state(r.id); got != state {
				t.Errorf("the server is %s, want %s", got, state)
			}
			r.wantServer(t, want, world, skips)
			after := inspect(t, r.d, r.container)
			if after.Running != tt.runs || !after.StartedAt.Equal(started) {
				t.Errorf(
					"the container runs %t since %s, want %t since %s",
					after.Running,
					after.StartedAt,
					tt.runs,
					started,
				)
			}
		})
	}
}

// wide is the wide mod's file number i on the server.
func (r *killedRollback) wide(i int) string {
	name := fmt.Sprintf("part-%04d.dat", i)
	return filepath.Join(instance.ServerDir(r.dataDir), filepath.FromSlash(pluginsDir), wideMod, name)
}

// archives lists the server's backup files that match pattern.
func (r *killedRollback) archives(pattern string) []string {
	found, _ := filepath.Glob(filepath.Join(instance.BackupsDir(r.p.root), r.id, pattern))
	return found
}

// wantServer asserts the server is want with the world and the skipped versions skips, that nothing of the rollback is
// left, and that every archive on the disk is a recorded backup.
func (r *killedRollback) wantServer(t *testing.T, want string, world map[string]string, skips string) {
	t.Helper()
	if got := r.is(t); got != want {
		t.Errorf("the server is neither old nor new:\n%s", firstDifference(got, want))
	}
	assertCrashWorld(t, filepath.Join(instance.WorldsDir(r.dataDir), instance.WorldsLocalDir), world)
	var skipped string
	if err := r.db.Reader.QueryRowContext(t.Context(), `SELECT COALESCE(GROUP_CONCAT(full_name || ' ' || version
		ORDER BY full_name), '') FROM update_skips WHERE instance_id = ?`, r.id).Scan(&skipped); err != nil {
		t.Fatal(err)
	}
	if skipped != skips {
		t.Errorf("updates skip %q, want %q", skipped, skips)
	}
	for _, pattern := range []string{
		instance.RollbackDir(r.dataDir) + "*", filepath.Join(instance.WorldsDir(r.dataDir), instance.WorldsLocalDir+".*"),
	} {
		if left, _ := filepath.Glob(pattern); len(left) != 0 {
			t.Errorf("left %v", left)
		}
	}
	var recorded int
	if err := r.db.Reader.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM backups WHERE instance_id = ?`, r.id).
		Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if files := r.archives("*"); len(files) != recorded {
		t.Errorf("%d backups are recorded for the files %v", recorded, files)
	}
	inst, err := r.db.InstanceByID(t.Context(), r.id)
	if err != nil || inst == nil || inst.UnfinishedRollback != "" {
		t.Errorf("the server is still marked with a rollback: %+v, %v", inst, err)
	}
	held, err := r.db.HeldLockKeys(t.Context())
	if err != nil || held[jobs.InstanceLockKey(r.id)] || held[jobs.ChainLockKey(r.id)] ||
		held[control.SetupArtifactLock] {
		t.Errorf("locks held = %v, %v", held, err)
	}
}

// firstDifference is the first line in which got differs from want, since either lists thousands of files.
func firstDifference(got, want string) string {
	a, b := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return fmt.Sprintf("line %d is %q, want %q", i, a[i], b[i])
		}
	}
	return fmt.Sprintf("%d lines, want %d", len(a), len(b))
}
