package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/jobs"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/store"
)

// TestVerdictResult asserts a test with a doubt needs a look unless the mod loader said something
// is broken, and that a problem without a doubt fails it.
func TestVerdictResult(t *testing.T) {
	t.Parallel()
	loaded := &instance.PluginLoad{Declared: -1, Complete: true}
	broken := &instance.PluginLoad{Declared: -1, Complete: true, Failed: []instance.FailedPlugin{{}}}
	partial := &instance.PluginLoad{Declared: 2}
	crash := func(before instance.CrashBefore) []instance.ComparedCrash {
		return []instance.ComparedCrash{{Before: before}}
	}
	tests := []struct {
		name    string
		verdict *TestVerdict
		want    TestResult
	}{
		{"unreadable", nil, TestNeedsLook},
		{"every mod loaded", &TestVerdict{Load: loaded}, TestPassed},
		{"no mods", &TestVerdict{NoMods: true}, TestPassed},
		{"no mods, late", &TestVerdict{NoMods: true, Doubt: DoubtNotReady}, TestNeedsLook},
		{"every mod loaded, unsaved", &TestVerdict{Load: loaded, Doubt: DoubtNotSaved}, TestNeedsLook},
		{"world shrunk", &TestVerdict{Load: loaded, Doubt: DoubtWorldShrunk}, TestNeedsLook},
		{"a new world", &TestVerdict{Load: loaded, Doubt: DoubtNewWorld}, TestFailed},
		{"no mods, a new world", &TestVerdict{NoMods: true, Doubt: DoubtNewWorld}, TestFailed},
		{"late, loader still running", &TestVerdict{Load: partial, Doubt: DoubtNotReady}, TestNeedsLook},
		{"late, no loader log yet", &TestVerdict{Doubt: DoubtNotReady}, TestNeedsLook},
		{"late, a mod failed", &TestVerdict{Load: broken, Doubt: DoubtNotReady}, TestFailed},
		{
			"late, a mod not named",
			&TestVerdict{Load: loaded, NotSeen: []string{"A-Mod"}, Doubt: DoubtNotReady},
			TestFailed,
		},
		{"a mod failed", &TestVerdict{Load: broken}, TestFailed},
		{"no loader log", &TestVerdict{}, TestFailed},
		{"loader cut short", &TestVerdict{Load: partial}, TestFailed},
		{"a new crash", &TestVerdict{Load: loaded, Crashed: crash(instance.CrashBeforeLoaded)}, TestFailed},
		{
			"a crash the server has too",
			&TestVerdict{Load: loaded, Crashed: crash(instance.CrashBeforeCrashed)},
			TestPassed,
		},
		{
			"a crash with nothing to compare",
			&TestVerdict{Load: loaded, Crashed: crash(instance.CrashBeforeUnknown)}, TestNeedsLook,
		},
		{
			"a new crash on a late copy",
			&TestVerdict{Load: partial, Doubt: DoubtNotReady, Crashed: crash(instance.CrashBeforeLoaded)}, TestFailed,
		},
		{
			"a crash with nothing to compare, loader cut short",
			&TestVerdict{Load: partial, Crashed: crash(instance.CrashBeforeUnknown)}, TestFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.verdict.Result(); got != tt.want {
				t.Errorf("Result() = %s, want %s", got, tt.want)
			}
		})
	}
}

// missingWorldLine is what the game logs when it finds no data for its world and starts a new one.
const missingWorldLine = "12/23/2026 22:21:21:   missing /opt/valheim/worlds/worlds_local/World.db\n"

// saveOnStop makes a stopped container log a finished world save.
func saveOnStop(c *runtime.FakeContainer) {
	c.Stdout("World save writing starting\n")
	c.Stdout("World save writing finished\n")
}

// worldFile is the path of the data file of the world saved in dataDir.
func worldFile(dataDir string) string {
	return filepath.Join(instance.WorldsDir(dataDir), instance.WorldsLocalDir, "World.db")
}

// TestConfirmSave asserts a stopped copy is doubted when it confirms no save, when something else
// stopped it or holds it, when it saved a world of under half the size it was given, or when its log
// says by then that it started a new one.
func TestConfirmSave(t *testing.T) {
	tests := []struct {
		name  string
		state instance.State
		stop  func(t *testing.T, w *world) func(*runtime.FakeContainer)
		want  TestDoubt
	}{
		{
			"saved", instance.StateRunning,
			func(*testing.T, *world) func(*runtime.FakeContainer) { return saveOnStop }, "",
		},
		{
			"no save confirmed", instance.StateRunning,
			func(*testing.T, *world) func(*runtime.FakeContainer) { return nil }, DoubtNotSaved,
		},
		{
			"already stopped", instance.StateStopped,
			func(*testing.T, *world) func(*runtime.FakeContainer) { return saveOnStop }, DoubtNotSaved,
		},
		{
			"busy with another job", instance.StateRunning,
			func(t *testing.T, w *world) func(*runtime.FakeContainer) {
				release := make(chan struct{})
				t.Cleanup(func() { close(release) })
				if _, err := w.c.Chainer.Engine.Submit(t.Context(), &jobs.Spec{
					Kind: jobs.KindStop, LockKey: jobs.InstanceLockKey(seededInstanceID), Payload: struct{}{},
				}, func(ctx context.Context, _ *jobs.Handle) jobs.Outcome {
					select {
					case <-release:
					case <-ctx.Done():
					}
					return jobs.Outcome{Status: jobs.StatusSucceeded}
				}); err != nil {
					t.Fatal(err)
				}
				return saveOnStop
			}, DoubtNotSaved,
		},
		{
			"a new world, said late", instance.StateRunning,
			func(*testing.T, *world) func(*runtime.FakeContainer) {
				return func(c *runtime.FakeContainer) {
					c.Stdout(missingWorldLine)
					saveOnStop(c)
				}
			}, DoubtNewWorld,
		},
		{
			"a new, smaller world", instance.StateRunning,
			func(t *testing.T, w *world) func(*runtime.FakeContainer) {
				return func(c *runtime.FakeContainer) {
					file := worldFile(instance.DataDir(w.cfg.Data.HostRoot, seededInstanceID))
					if err := os.WriteFile(file, []byte("tiny"), 0o644); err != nil {
						t.Error(err)
					}
					saveOnStop(c)
				}
			}, DoubtWorldShrunk,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.fake.OnStop = tt.stop(t, w)
			seedInstance(t, w, string(tt.state))
			seedWorldFiles(t, w)
			inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			given, err := worldBytes(inst)
			if err != nil || given == 0 {
				t.Fatalf("worldBytes = %d, %v; want the seeded world", given, err)
			}
			got := copied{world: true, worldBytes: given}
			var doubt TestDoubt
			if err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) (err error) {
				doubt, err = w.c.UpdateTester.confirmSave(ctx, jh, inst, got)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if doubt != tt.want {
				t.Errorf("confirmSave = %q, want %q", doubt, tt.want)
			}
		})
	}
}

// TestConfirmSaveInterruptedIsAnError asserts a stop whose job is being shut down gives no result
// rather than a clean one.
func TestConfirmSaveInterruptedIsAnError(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateRunning))
	inst, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	err = inJob(t, w, func(ctx context.Context, jh *jobs.Handle) error {
		ctx, cancel := context.WithCancel(ctx)
		w.fake.OnStop = func(c *runtime.FakeContainer) {
			saveOnStop(c)
			cancel()
		}
		_, err := w.c.UpdateTester.confirmSave(ctx, jh, inst, copied{})
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("confirmSave = %v, want the cancelled context", err)
	}
}

// TestJudge asserts only a failed test is recorded on the copy, which makes later scheduled runs
// wait, while one that needs a look is neither passed nor failed.
func TestJudge(t *testing.T) {
	tests := []struct {
		name           string
		verdict        *TestVerdict
		passed, failed bool
	}{
		{"passed", &TestVerdict{NoMods: true}, true, false},
		{"needs a look", &TestVerdict{NoMods: true, Doubt: DoubtNotSaved}, false, false},
		{"failed", &TestVerdict{}, false, true},
		{"unreadable", nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := chainWorld(t, instance.StateStopped)
			test := &runTest{
				copyID: seedTestCopy(t, w, true, time.Now().UTC()), result: &UpdateTestResult{Verdict: tt.verdict},
			}
			if err := w.c.Chainer.judge(t.Context(), test); err != nil {
				t.Fatal(err)
			}
			row, err := w.db.InstanceByID(t.Context(), test.copyID)
			if err != nil {
				t.Fatal(err)
			}
			if test.passed != tt.passed || row.TestFailed != tt.failed || (test.reason == "") != tt.passed {
				t.Errorf("passed = %v (%q), copy failed = %v; want %v, %v",
					test.passed, test.reason, row.TestFailed, tt.passed, tt.failed)
			}
		})
	}
}

// crashingLog is a loader log of one plugin at version that threw exception while loading, or
// loaded when exception is empty. module is the assembly's build id in the stack trace.
func crashingLog(version, exception, module string) string {
	log := "[Info   :   BepInEx] 1 plugin to load\n[Info   :   BepInEx] Loading [Mod " + version + "]\n"
	if exception != "" {
		log += "[Error  : Unity Log] " + exception + ": boom\nStack trace:\n" +
			"Mod.Plugin.Awake () (at <" + module + ">:0)\n" +
			"UnityEngine.GameObject:AddComponent(Type)\nBepInEx.Bootstrap.Chainloader:Start()\n\n"
	}
	return log + "[Message:   BepInEx] Chainloader startup complete\n"
}

// TestVerifyComparesCrashesWithTheServer asserts a copy's crash speaks against the test unless the
// server's own last start had it too, rebuilt assembly or not.
func TestVerifyComparesCrashesWithTheServer(t *testing.T) {
	const kind = "MissingFieldException"
	tests := []struct {
		name, before string
		want         TestResult
		problem      string
	}{
		{"new", crashingLog("1.0", "", ""), TestFailed, "1 newly crashed while loading: Mod"},
		{
			"another exception",
			crashingLog("1.0", "IOException", "aa"),
			TestFailed,
			"1 newly crashed while loading: Mod",
		},
		{"on the server too", crashingLog("1.0", kind, "aa"), TestPassed, ""},
		{"no earlier start", "", TestNeedsLook, "does not say whether it did there: Mod"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateRunning))
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			server := instance.ServerDir(inst.DataDir)
			putFile(t, server, "doorstop_libs/libdoorstop_x64.so", "")
			if tt.before != "" {
				putFile(t, server, "BepInEx/LogOutput.log", tt.before)
				if err := instance.KeepPluginLog(inst.DataDir); err != nil {
					t.Fatal(err)
				}
			}
			putFile(t, server, "BepInEx/LogOutput.log", crashingLog("2.0", kind, "bb"))

			verdict, err := w.c.UpdateTester.Verify(t.Context(), inst)
			if err != nil {
				t.Fatal(err)
			}
			problems := strings.Join(verdict.Problems(), "; ")
			if verdict.Result() != tt.want || !strings.Contains(problems, tt.problem) ||
				(problems == "") != (tt.problem == "") {
				t.Errorf("result = %s, problems %q; want %s, %q", verdict.Result(), problems, tt.want, tt.problem)
			}
			if apply, _ := applyDecision(verdict, instance.StateStopped, nil); apply != (tt.want == TestPassed) {
				t.Errorf("applied unattended = %v, want %v", apply, tt.want == TestPassed)
			}
		})
	}
}

// TestANewWorldFailsTheTestWhateverTheLoaderSays asserts a copy that started a new world fails its test when the
// mod loader's log cannot be read, which leaves any other test without a verdict.
func TestANewWorldFailsTheTestWhateverTheLoaderSays(t *testing.T) {
	w := newWorld(t)
	seedInstance(t, w, string(instance.StateRunning))
	inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
	if err != nil {
		t.Fatal(err)
	}
	server := instance.ServerDir(inst.DataDir)
	putFile(t, server, "doorstop_libs/libdoorstop_x64.so", "")
	if err := os.MkdirAll(filepath.Join(server, "BepInEx", "LogOutput.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		doubt TestDoubt
		want  TestResult
	}{{DoubtNewWorld, TestFailed}, {DoubtNotSaved, TestNeedsLook}} {
		inst.TestDoubt = string(tt.doubt)
		verdict, err := w.c.UpdateTester.Verify(t.Context(), inst)
		if got := verdict.Result(); got != tt.want || (err == nil) != (tt.want == TestFailed) {
			t.Errorf("with the doubt %q: %s, %v, want %s", tt.doubt, got, err, tt.want)
		}
	}
}

// TestTheReportSaysOnceHowTheCopyStarted asserts the last line of a test's job names a new world without saying
// before it that the copy started, as it does of any other copy.
func TestTheReportSaysOnceHowTheCopyStarted(t *testing.T) {
	for _, tt := range []struct {
		name   string
		doubt  TestDoubt
		modded bool
		want   string
	}{
		{"a new world", DoubtNewWorld, false, DoubtNewWorld.Reason()},
		{"a new world, modded", DoubtNewWorld, true, "1 mods loaded; " + DoubtNewWorld.Reason()},
		{"late", DoubtNotReady, false, "the copy started; " + DoubtNotReady.Reason()},
		{"late, modded", DoubtNotReady, true, "the copy started; 1 mods loaded; " + DoubtNotReady.Reason()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			seedInstance(t, w, string(instance.StateRunning))
			inst, err := w.db.InstanceByID(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			if tt.modded {
				server := instance.ServerDir(inst.DataDir)
				putFile(t, server, "doorstop_libs/libdoorstop_x64.so", "")
				putFile(t, server, "BepInEx/LogOutput.log", crashingLog("1.0", "", ""))
			}
			inst.TestDoubt = string(tt.doubt)
			var got string
			jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) error {
				got = w.c.UpdateTester.bootReport(ctx, jh, inst)
				return nil
			})
			if got != tt.want {
				t.Errorf("bootReport = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestATrialKeepsTheServersLoaderLog asserts an update test's copy is judged against the loader log
// the server had when it was copied: an unattended test of a new crash fails and leaves the copy
// running, and one of a crash the server has too passes.
func TestATrialKeepsTheServersLoaderLog(t *testing.T) {
	if os.Geteuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	for before, want := range map[string]TestResult{"": TestFailed, "IOException": TestPassed} {
		t.Run("the server's crash: "+before, func(t *testing.T) {
			w := newWorld(t)
			copyServer := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, "copy-a"))
			w.fake.OnStart = func(c *runtime.FakeContainer) {
				putFile(t, copyServer, "BepInEx/LogOutput.log", crashingLog("1.0", "IOException", "bb"))
				c.Stdout("Game server connected\n")
			}
			w.fake.OnStop = saveOnStop
			seedInstance(t, w, string(instance.StateStopped))
			seedWorldFiles(t, w)
			server := instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID))
			putBuild(t, server, oldBuild)
			putFile(t, server, "doorstop_libs/libdoorstop_x64.so", "")
			putFile(t, server, "BepInEx/LogOutput.log", crashingLog("1.0", before, "aa"))
			src, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			var copyInst *store.Instance
			log := jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) (err error) {
				copyInst, err = w.c.UpdateTester.trial(ctx, jh, src, &trialSpec{
					CopyID: "copy-a", Unattended: true, Progress: func(int, string) {},
				})
				return err
			})
			verdict, err := w.c.UpdateTester.Verify(t.Context(), copyInst)
			if err != nil {
				t.Fatal(err)
			}
			now, err := w.c.Chainer.fresh(t.Context(), "copy-a")
			if err != nil {
				t.Fatal(err)
			}
			if stopped := instance.State(
				now.State,
			) == instance.StateStopped; verdict.Result() != want ||
				stopped != (want == TestPassed) {
				t.Errorf(
					"result = %s (%q), copy is %s; want %s\n%s",
					verdict.Result(),
					verdict.Problems(),
					now.State,
					want,
					log,
				)
			}
		})
	}
}

// TestATrialStopsItsCopyOnlyWhenNobodyLooks asserts an unattended trial that came out clean stops
// its copy to confirm the save, and that a person's copy, or one with a doubt already, keeps
// running. A copy that starts a new world is doubted only when the server has a saved one.
func TestATrialStopsItsCopyOnlyWhenNobodyLooks(t *testing.T) {
	if os.Geteuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	ready := func(c *runtime.FakeContainer) { c.Stdout("Game server connected\n") }
	noData := func(c *runtime.FakeContainer) { c.Stdout(missingWorldLine + "Game server connected\n") }
	tests := []struct {
		name       string
		unattended bool
		noWorld    bool
		start      func(*runtime.FakeContainer)
		stop       func(*runtime.FakeContainer)
		doubt      TestDoubt
		state      instance.State
	}{
		{"a person's test", false, false, ready, saveOnStop, "", instance.StateRunning},
		{"unattended", true, false, ready, saveOnStop, "", instance.StateStopped},
		{"unattended, not saved", true, false, ready, nil, DoubtNotSaved, instance.StateStopped},
		{"unattended, late", true, false, nil, saveOnStop, DoubtNotReady, instance.StateRunning},
		{"a person's test, a new world", false, false, noData, saveOnStop, DoubtNewWorld, instance.StateRunning},
		{"unattended, a new world", true, false, noData, saveOnStop, DoubtNewWorld, instance.StateRunning},
		{"unattended, a server without a world", true, true, noData, saveOnStop, "", instance.StateStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.c.UpdateTester.ReadyTimeout = 200 * time.Millisecond
			w.fake.OnStart, w.fake.OnStop = tt.start, tt.stop
			seedInstance(t, w, string(instance.StateStopped))
			seedWorldFiles(t, w)
			if data := worldFile(instance.DataDir(w.cfg.Data.Root, seededInstanceID)); tt.noWorld {
				for _, file := range []string{data, strings.TrimSuffix(data, ".db") + ".fwl"} {
					if err := os.Remove(file); err != nil {
						t.Fatal(err)
					}
				}
			}
			putBuild(t, instance.ServerDir(instance.DataDir(w.cfg.Data.Root, seededInstanceID)), oldBuild)
			src, err := w.c.Chainer.fresh(t.Context(), seededInstanceID)
			if err != nil {
				t.Fatal(err)
			}
			var copyInst *store.Instance
			log := jobLog(t, w, func(ctx context.Context, jh *jobs.Handle) (err error) {
				copyInst, err = w.c.UpdateTester.trial(ctx, jh, src, &trialSpec{
					CopyID: "copy-a", Unattended: tt.unattended, Progress: func(int, string) {},
				})
				return err
			})
			now, err := w.c.Chainer.fresh(t.Context(), "copy-a")
			if err != nil {
				t.Fatal(err)
			}
			if copyInst.TestDoubt != string(tt.doubt) || instance.State(now.State) != tt.state {
				t.Errorf("doubt = %q, copy is %s; want %q and %s\n%s",
					copyInst.TestDoubt, now.State, tt.doubt, tt.state, log)
			}
			if saved := strings.Contains(log, "the copy saved its world"); saved != (tt.unattended && tt.doubt == "") {
				t.Errorf("log says the world was saved: %v\n%s", saved, log)
			}
		})
	}
}
