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
// stopped it or holds it, or when it saved a world of under half the size it was given.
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
			var doubt TestDoubt
			if err := inJob(t, w, func(ctx context.Context, jh *jobs.Handle) (err error) {
				doubt, err = w.c.UpdateTester.confirmSave(ctx, jh, inst, given)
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
		_, err := w.c.UpdateTester.confirmSave(ctx, jh, inst, 0)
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

// TestATrialStopsItsCopyOnlyWhenNobodyLooks asserts an unattended trial that came out clean stops
// its copy to confirm the save, and that a person's copy, or one with a doubt already, keeps
// running.
func TestATrialStopsItsCopyOnlyWhenNobodyLooks(t *testing.T) {
	if os.Geteuid() != instance.WantCloneUID {
		t.Skip("copying a server requires uid 10000; run make test-integration-as-panel")
	}
	ready := func(c *runtime.FakeContainer) { c.Stdout("Game server connected\n") }
	tests := []struct {
		name       string
		unattended bool
		start      func(*runtime.FakeContainer)
		stop       func(*runtime.FakeContainer)
		doubt      TestDoubt
		state      instance.State
	}{
		{"a person's test", false, ready, saveOnStop, "", instance.StateRunning},
		{"unattended", true, ready, saveOnStop, "", instance.StateStopped},
		{"unattended, not saved", true, ready, nil, DoubtNotSaved, instance.StateStopped},
		{"unattended, late", true, nil, saveOnStop, DoubtNotReady, instance.StateRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.c.UpdateTester.ReadyTimeout = 200 * time.Millisecond
			w.fake.OnStart, w.fake.OnStop = tt.start, tt.stop
			seedInstance(t, w, string(instance.StateStopped))
			seedWorldFiles(t, w)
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
