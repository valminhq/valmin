package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/mods/manager"
	"github.com/valminhq/valmin/internal/mods/source"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

func installedMod(fullName, version string) store.InstanceMod {
	return store.InstanceMod{FullName: fullName, Version: version, Source: source.Thunderstore}
}

func TestDiffModsListsOnlyChangedVersions(t *testing.T) {
	t.Parallel()
	from := []store.InstanceMod{
		installedMod("A-Same", "1.0.0"), installedMod("B-Moved", "1.0.0"), installedMod("D-Gone", "2.0.0"),
	}
	copied := []store.InstanceMod{
		installedMod("A-Same", "1.0.0"), installedMod("B-Moved", "1.1.0"), installedMod("C-New", "3.0.0"),
	}
	want := []manager.UpdateTarget{
		{FullName: "B-Moved", Source: "thunderstore", FromVersion: "1.0.0", Version: "1.1.0"},
	}
	if got := diffMods(from, copied); !reflect.DeepEqual(got, want) {
		t.Errorf("diffMods = %+v, want %+v", got, want)
	}
}

// TestDiffModsLeavesOutAPackageTheSourceMovedPast asserts an apply never puts back an older
// version than the server runs, as after the server was updated on its own since the test.
func TestDiffModsLeavesOutAPackageTheSourceMovedPast(t *testing.T) {
	t.Parallel()
	from := []store.InstanceMod{installedMod("A-Mod", "1.3.0")}
	copied := []store.InstanceMod{installedMod("A-Mod", "1.2.0")}
	if got := diffMods(from, copied); len(got) != 0 {
		t.Errorf("diffMods over a downgrade = %+v, want nothing", got)
	}
}

func TestGameNewer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		source, copy string
		want         bool
	}{
		{"newer", "21981590", "22110001", true},
		{"same", "21981590", "21981590", false},
		{"older, as when the server moved on after the test", "22110001", "21981590", false},
		{"not numbers but different", "a", "b", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := TestChanges{SourceBuildID: tt.source, CopyBuildID: tt.copy}
			if got := c.GameNewer(); got != tt.want {
				t.Errorf("GameNewer(source %q, copy %q) = %v, want %v", tt.source, tt.copy, got, tt.want)
			}
		})
	}
}

func TestTestCPULimit(t *testing.T) {
	t.Parallel()
	limited, tiny := 6.0, 1.5
	tests := []struct {
		name string
		cpus int
		src  *float64
		want float64
	}{
		{"half of the server's limit", 16, &limited, 3},
		{"half of the host without a limit", 8, nil, 4},
		{"never below one core", 16, &tiny, 1},
		{"one-core host", 1, nil, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tester := &UpdateTester{CPUs: tt.cpus}
			got := tester.testCPULimit(&store.Instance{CPULimit: tt.src})
			if *got != tt.want {
				t.Errorf("testCPULimit(%v) on %d cores = %v, want %v", tt.src, tt.cpus, *got, tt.want)
			}
		})
	}
}

func TestCheckMemoryRefusesACopyTheHostCannotHold(t *testing.T) {
	t.Parallel()
	src := &store.Instance{ID: "src", MemLimitMB: 4096}
	tests := []struct {
		name      string
		available func() (int, error)
		wantErr   bool
	}{
		{"enough", func() (int, error) { return 8192, nil }, false},
		{"exactly enough", func() (int, error) { return 4096, nil }, false},
		{"short", func() (int, error) { return 2048, nil }, true},
		{"unreadable is let through", func() (int, error) { return 0, errors.New("no meminfo") }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tester := &UpdateTester{AvailableMemoryMB: tt.available}
			err := tester.checkMemory(t.Context(), src)
			var low *LowMemoryError
			if got := errors.As(err, &low); got != tt.wantErr {
				t.Fatalf("checkMemory = %v, want a LowMemoryError: %v", err, tt.wantErr)
			}
			if tt.wantErr && (low.AvailableMB != 2048 || low.NeededMB != 4096) {
				t.Errorf("LowMemoryError = %+v, want 2048 available and 4096 needed", low)
			}
		})
	}
}

func TestApplyReport(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		payload UpdateApplyPayload
		applied appliedUpdate
		want    string
	}{
		{
			"both, server running",
			UpdateApplyPayload{BuildID: "123", Mods: make([]manager.UpdateTarget, 2)},
			appliedUpdate{running: true, gameUpdate: "Game updated from 1 to 2."},
			"Game updated from 1 to 2. 2 mods updated. The server is running.",
		},
		{
			"mods only, server stopped",
			UpdateApplyPayload{Mods: make([]manager.UpdateTarget, 1)},
			appliedUpdate{},
			"1 mod updated. The server is stopped.",
		},
		{"nothing", UpdateApplyPayload{}, appliedUpdate{}, "No changes were needed. The server is stopped."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := applyReport(&tt.payload, &tt.applied); got != tt.want {
				t.Errorf("applyReport = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestVerdictProblems asserts a verdict says every mod loaded only when the loader finished,
// kept its count and named every enabled plugin package without a failure.
func TestVerdictProblems(t *testing.T) {
	t.Parallel()
	done := func(plugins int, failed ...instance.FailedPlugin) *instance.PluginLoad {
		load := &instance.PluginLoad{Declared: plugins, Complete: true, Failed: failed}
		for range plugins {
			load.Plugins = append(load.Plugins, instance.LoadedPlugin{Name: "P"})
		}
		return load
	}
	tests := []struct {
		name    string
		verdict TestVerdict
		want    int
	}{
		{"every mod loaded", TestVerdict{Load: done(2)}, 0},
		{"no loader log", TestVerdict{}, 1},
		{"no mod framework, so nothing to check", TestVerdict{NoMods: true}, 0},
		{"loader not finished", TestVerdict{Load: &instance.PluginLoad{Declared: 0}}, 1},
		{
			"loader not finished, with packages still to come",
			TestVerdict{Load: &instance.PluginLoad{Declared: 3}, NotSeen: []string{"A-Mod"}},
			1,
		},
		{
			"a plugin failed",
			TestVerdict{Load: done(1, instance.FailedPlugin{LoadedPlugin: instance.LoadedPlugin{Name: "P"}})},
			1,
		},
		{"a package not named", TestVerdict{Load: done(1), NotSeen: []string{"A-Mod"}}, 1},
		{"count not kept", TestVerdict{Load: &instance.PluginLoad{Declared: 3, Complete: true}}, 1},
		{"every mod loaded, but a doubt", TestVerdict{Load: done(2), Doubt: DoubtNotSaved}, 1},
		{"no mods, but a doubt", TestVerdict{NoMods: true, Doubt: DoubtNotReady}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.verdict.Problems(); len(got) != tt.want {
				t.Errorf("Problems() = %q, want %d problems", got, tt.want)
			}
		})
	}
}

// TestApplyDecision asserts tested updates are applied unattended only when every mod loaded and
// the server is stopped, or running with a known count of nobody.
func TestApplyDecision(t *testing.T) {
	t.Parallel()
	none, one, three := 0, 1, 3
	clean := &TestVerdict{Load: &instance.PluginLoad{Declared: 0, Complete: true}}
	unfinished := &TestVerdict{Load: &instance.PluginLoad{Declared: 2}}
	doubted := &TestVerdict{Load: clean.Load, Doubt: DoubtNotReady}
	tests := []struct {
		name    string
		verdict *TestVerdict
		state   instance.State
		players *int
		want    bool
	}{
		{"clean and empty", clean, instance.StateRunning, &none, true},
		{"clean and stopped", clean, instance.StateStopped, nil, true},
		{"players on", clean, instance.StateRunning, &three, false},
		{"one player on", clean, instance.StateRunning, &one, false},
		{"player count unknown", clean, instance.StateRunning, nil, false},
		{"server busy", clean, instance.StateStopping, &none, false},
		{"loader not finished", unfinished, instance.StateStopped, nil, false},
		{"mods not checked", nil, instance.StateStopped, nil, false},
		{"needs a look", doubted, instance.StateStopped, nil, false},
		{"no mods and stopped", &TestVerdict{NoMods: true}, instance.StateStopped, nil, true},
		{"no mods, players on", &TestVerdict{NoMods: true}, instance.StateRunning, &one, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, why := applyDecision(tt.verdict, tt.state, tt.players)
			if got != tt.want {
				t.Errorf("applyDecision = %v (%q), want %v", got, why, tt.want)
			}
			if !got && why == "" {
				t.Error("applyDecision refused without saying why")
			}
		})
	}
}

// TestSubmitCloneTakesTheNextNameWhenOneIsTaken asserts a copy whose usual name belongs to
// another server is queued under that name with a number appended.
func TestSubmitCloneTakesTheNextNameWhenOneIsTaken(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateStopped))
	seed(t, w.db, `INSERT INTO instances (
		id, name, state, data_dir, base_port, server_name, world_name, password,
		crossplay_instance_id, created_at, updated_at
	) VALUES ('inst-b', 'inst-a update test', 'stopped', '/srv/b', 2556, 'Server', 'World', 'x',
		'cp-inst-b', ?, ?)`, store.Now(), store.Now())
	src, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	copyID := store.NewID()
	run := &CloneRun{
		Source: src, UpdateTest: true, ArchiveID: store.NewID(), ArchivePath: t.TempDir() + "/seed.tar.gz",
		Destination: &store.Instance{
			ID: copyID, Name: "inst-a update test", DataDir: instance.DataDir(w.cfg.Data.Root, copyID),
		},
	}

	if _, err := w.c.UpdateTester.submitClone(t.Context(), run); err != nil {
		t.Fatalf("submitClone = %v, want the copy queued", err)
	}
	if want := "inst-a update test 2"; run.Destination.Name != want {
		t.Errorf("copy named %q, want %q", run.Destination.Name, want)
	}
}

// TestVerifyOfACopyWithoutModsHasNothingToCheck asserts a copy without the mod framework is judged
// by its boot alone: its verdict carries no loader problems, while a copy with the framework and
// no loader log still has one.
func TestVerifyOfACopyWithoutModsHasNothingToCheck(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateRunning))
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}

	verdict, err := w.c.UpdateTester.Verify(t.Context(), inst)
	if err != nil {
		t.Fatal(err)
	}
	if !verdict.NoMods || len(verdict.Problems()) != 0 {
		t.Errorf("verdict without mods = %+v, problems %q; want NoMods and none", verdict, verdict.Problems())
	}

	doorstop := filepath.Join(inst.DataDir, "server", "doorstop_libs", "libdoorstop_x64.so")
	if err := os.MkdirAll(filepath.Dir(doorstop), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doorstop, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	verdict, err = w.c.UpdateTester.Verify(t.Context(), inst)
	if err != nil {
		t.Fatal(err)
	}
	if verdict.NoMods || len(verdict.Problems()) == 0 {
		t.Errorf("verdict with the framework and no log = %+v, want a problem", verdict)
	}
}

// inJob runs fn inside a job of its own, so code that needs a job handle can be tested alone, and
// returns what fn returned.
func inJob(t *testing.T, w *world, fn func(ctx context.Context, jh *jobs.Handle) error) error {
	t.Helper()
	got := make(chan error, 1)
	job, err := w.c.Chainer.Engine.Submit(t.Context(), &jobs.Spec{
		Kind: jobs.KindChain, LockKey: "test:" + store.NewID(), Payload: struct{}{},
	}, func(ctx context.Context, jh *jobs.Handle) jobs.Outcome {
		got <- fn(ctx, jh)
		return jobs.Outcome{Status: jobs.StatusSucceeded}
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitJob(t, w, job.ID)
	return <-got
}

// TestAwaitCopyEndsWithACancel asserts a cancel ends the wait for a ready copy's log to say which world it opened.
func TestAwaitCopyEndsWithACancel(t *testing.T) {
	w, _ := chainWorld(t, instance.StateRunning)
	w.c.UpdateTester.WorldWait = 5 * time.Second
	var cancelled bool
	var took time.Duration
	log := jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		time.AfterFunc(300*time.Millisecond, func() {
			if err := w.c.Chainer.Engine.Cancel(ctx, jh.ID()); err != nil {
				t.Error(err)
			}
		})
		start := time.Now()
		_, failed := w.c.UpdateTester.awaitCopy(ctx, jh, seededInstanceID, copied{world: true})
		took = time.Since(start)
		cancelled = failed != nil && errors.Is(failed, jobs.ErrCancelRequested)
		return nil
	})
	if !cancelled || took >= w.c.UpdateTester.WorldWait || !strings.Contains(log, "the copy is ready") {
		t.Errorf("cancelled: %v after %v, want it to end the wait of a ready copy\n%s", cancelled, took, log)
	}
}

// TestAwaitCopyBlamesOnlyACrashOnTheCopy asserts a copy that crashes while its log is read for its world failed to
// boot, so it is kept, and that a container that cannot be read is no failure of the copy.
func TestAwaitCopyBlamesOnlyACrashOnTheCopy(t *testing.T) {
	for name, tt := range map[string]struct {
		happens func(w *world, id string) error
		boot    bool
	}{
		"a crash": {func(w *world, id string) error {
			return w.fake.Stop(context.Background(), id, "", 0)
		}, true},
		"a failed read": {func(w *world, id string) error {
			return w.fake.ForceRemove(context.Background(), id)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateRunning)
			w.c.UpdateTester.WorldWait = 5 * time.Second
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			time.AfterFunc(300*time.Millisecond, func() {
				if err := tt.happens(w, *inst.ContainerID); err != nil {
					t.Error(err)
				}
			})
			var failed *phaseError
			log := jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				_, failed = w.c.UpdateTester.awaitCopy(ctx, jh, seededInstanceID, copied{world: true})
				return nil
			})
			if failed == nil || failed.boot != tt.boot || !strings.Contains(log, "the copy is ready") {
				t.Errorf("awaitCopy = %+v, want a failure of a ready copy with boot %v\n%s", failed, tt.boot, log)
			}
		})
	}
}

// TestAwaitCopyWhileThePanelShutsDown asserts a new world is noticed when the readers of the logs have stopped,
// which a job that is still running outlives.
func TestAwaitCopyWhileThePanelShutsDown(t *testing.T) {
	w := newWorld(t)
	w.fake.OnStart = func(c *runtime.FakeContainer) { c.Stdout(missingWorldLine + "Game server connected\n") }
	seedInstance(t, w, string(instance.StateRunning))
	w.c.UpdateTester.Streams.Shutdown()
	var doubt TestDoubt
	if err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		got, failed := w.c.UpdateTester.awaitCopy(ctx, jh, seededInstanceID, copied{world: true})
		if doubt = got; failed != nil {
			return failed
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if doubt != DoubtNewWorld {
		t.Errorf("awaitCopy = %q, want %q", doubt, DoubtNewWorld)
	}
}

// TestAwaitCopy asserts a copy that runs but is late is doubted rather than failed, with or without
// mods, as is one that started a new world instead of the one it got, and that one that stopped or
// lost its mod framework fails.
func TestAwaitCopy(t *testing.T) {
	const ready = "Game server connected\n"
	logs := func(lines string) func(*runtime.FakeContainer) {
		return func(c *runtime.FakeContainer) { c.Stdout(lines) }
	}
	for _, tc := range []struct {
		name          string
		start         func(*runtime.FakeContainer)
		got           copied
		copyKeepsMods bool
		doubt         TestDoubt
		ok            bool
	}{
		{"no mods, ready", logs(ready), copied{}, false, "", true},
		{"no mods, never ready", nil, copied{}, false, DoubtNotReady, true},
		{"modded, ready", logs(ready), copied{framework: true}, true, "", true},
		{"modded, never ready", nil, copied{framework: true}, true, DoubtNotReady, true},
		{"modded, framework removed", logs(ready), copied{framework: true}, false, "", false},
		{"exited", func(c *runtime.FakeContainer) { c.Exit(1) }, copied{}, false, "", false},
		{"ready after more than a server's timeout", func(c *runtime.FakeContainer) {
			time.AfterFunc(450*time.Millisecond, func() { c.Stdout(ready) })
		}, copied{}, false, "", true},
		{"its world loaded", logs("ZDOMan.LoadChunks done [22ms]\n" + ready), copied{world: true}, false, "", true},
		{"nothing about its world", logs(ready), copied{world: true}, false, "", true},
		{"a new world", logs(missingWorldLine + ready), copied{world: true}, false, DoubtNewWorld, true},
		{"a new world, late", logs(missingWorldLine), copied{world: true}, false, DoubtNewWorld, true},
		{"a new world, said after it was ready", func(c *runtime.FakeContainer) {
			c.Stdout(ready)
			time.AfterFunc(100*time.Millisecond, func() { c.Stdout(missingWorldLine) })
		}, copied{world: true}, false, DoubtNewWorld, true},
		{"a new world, as on the server", logs(missingWorldLine + ready), copied{}, false, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.c.UpdateTester.ReadyTimeout = 300 * time.Millisecond
			w.c.UpdateTester.WorldWait = time.Second
			w.fake.OnStart = tc.start
			seedInstance(t, w, string(instance.StateRunning))
			if tc.copyKeepsMods {
				writeDoorstop(t, instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
			}
			var doubt TestDoubt
			err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				got, failed := w.c.UpdateTester.awaitCopy(ctx, jh, seededInstanceID, tc.got)
				if doubt = got; failed != nil {
					return failed
				}
				return nil
			})
			if (err == nil) != tc.ok || doubt != tc.doubt {
				t.Errorf("awaitCopy = %q, %v; want %q, ok %v", doubt, err, tc.doubt, tc.ok)
			}
		})
	}
}

// TestAnApplySavesOneSetupForTheGameAndTheMods asserts an apply that changes both saves one setup named after
// both, with the game update, and that an apply of either alone leaves naming it to that update.
func TestAnApplySavesOneSetupForTheGameAndTheMods(t *testing.T) {
	mods := []manager.UpdateTarget{
		{FullName: "Ns-A", Source: "thunderstore", FromVersion: "1.0.0", Version: "2.0.0"},
		{FullName: "Ns-B", Source: "thunderstore", FromVersion: "1.0.0", Version: "2.0.0"},
	}
	for _, tt := range []struct {
		name      string
		payload   UpdateApplyPayload
		setupName string
	}{
		{"game and mods", UpdateApplyPayload{BuildID: newBuild, Mods: mods}, "Before updating the game and 2 mods"},
		{"game and one mod", UpdateApplyPayload{BuildID: newBuild, Mods: mods[:1]}, "Before updating the game and Ns-A"},
		{"game", UpdateApplyPayload{BuildID: newBuild}, "Before updating the game"},
		{"mods", UpdateApplyPayload{Mods: mods}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedUpdatable(t, w)
			w.c.UpdateTester.Installer = &manager.Installer{
				DB: w.db, Engine: w.c.Chainer.Engine, DataRoot: w.cfg.Data.Root,
			}
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			for _, step := range w.c.UpdateTester.applySteps(inst, &tt.payload, &ChainSubmission{}, false, &appliedUpdate{}) {
				jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
					// The mod update cannot succeed here; what it was asked to do is what counts.
					_ = step.run(ctx, jh)
					return nil
				})
				seed(t, w.db, `UPDATE instances SET state = 'stopped'`)
			}

			setups, err := w.db.ListSetups(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			names := make([]string, 0, len(setups))
			for i := range setups {
				names = append(names, setups[i].Name)
			}
			if got := strings.Join(names, ", "); got != tt.setupName {
				t.Errorf("the game update saved %q, want %q", got, tt.setupName)
			}
			if len(tt.payload.Mods) == 0 {
				return
			}
			var raw string
			if err := w.db.Reader.QueryRowContext(t.Context(), `SELECT payload FROM job_runs WHERE kind = ?`,
				jobs.KindModInstall.String()).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var install manager.InstallPayload
			if err := json.Unmarshal([]byte(raw), &install); err != nil {
				t.Fatal(err)
			}
			if install.SetupSaved != (tt.payload.BuildID != "") || !install.Backup ||
				len(install.Updates) != len(tt.payload.Mods) {
				t.Errorf("mod update = %+v; want it to save a setup: %v", install, tt.payload.BuildID == "")
			}
		})
	}
}
