package instance

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

// readFixture parses the loader log testdata/name.
func readFixture(t *testing.T, name string) *PluginLoad {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	load, err := ReadPluginLoad(writeBepInExLog(t, string(body)), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	return load
}

// crashes lists a run's crashes as "plugin version: exception type".
func crashes(load *PluginLoad) []string {
	out := make([]string, 0, len(load.Crashed))
	for _, c := range load.Crashed {
		out = append(out, c.Name+" "+c.Version+": "+c.Type)
	}
	return out
}

// Asserts an exception that ends a plugin's load is a crash of that plugin, whatever its stack
// depth, and that errors a plugin caught, logged, or threw outside its own load are not.
func TestPluginLoadFindsThePluginsThatCrashed(t *testing.T) {
	tests := []struct {
		fixture string
		want    []string
	}{
		{"bepinex-load-crash.log", []string{
			"Throws In Awake 1.0.0: InvalidOperationException",
			"Throws In Cctor 1.0.0: MissingFieldException",
			"Throws Deep 1.0.0: ArgumentException",
			"Throws In OnEnable 1.0.0: InvalidOperationException",
		}},
		{"bepinex-load-crash-real-mods.log", []string{
			"AzuCraftyBoxes 1.8.15: MissingFieldException",
			"Seasonality 3.8.0: MissingFieldException",
		}},
		{"bepinex-runtime-errors.log", []string{"AtosArrows 0.1.2: NullReferenceException"}},
		{"bepinex-failed.log", []string{}},
		{"crossplay-session.log", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			if got := crashes(readFixture(t, tt.fixture)); !slices.Equal(got, tt.want) {
				t.Errorf("crashed = %q, want %q", got, tt.want)
			}
		})
	}
}

// Asserts the measured refusal lines of the current loader are read as a failure and its cascade.
func TestPluginLoadReadsTheMeasuredFailureLines(t *testing.T) {
	load := readFixture(t, "bepinex-load-crash.log")
	if len(load.Failed) != 2 || load.Failed[0].Name != "Missing Dependency" || load.Failed[0].Skipped ||
		load.Failed[1].Name != "Needs Missing Dependency" || !load.Failed[1].Skipped {
		t.Errorf("failed = %+v, want the missing dependency and the plugin skipped with it", load.Failed)
	}
	if d := load.Discrepancy(); d != "" || !load.Complete {
		t.Errorf("Discrepancy = %q, Complete = %v; want a finished run that adds up", d, load.Complete)
	}
}

const crashTrace = `Stack trace:
Example.Plugin.Awake () (at <e341b733e981497c95aa2048ee52d542>:0)
UnityEngine.GameObject:AddComponent(Type)
BepInEx.Bootstrap.Chainloader:Start()`

// Asserts a crash is counted once per plugin and exception type, only between a plugin's loading
// line and the end of the loader's run, and that a new run starts afresh.
func TestACrashBelongsToThePluginBeingLoaded(t *testing.T) {
	nre := "[Error  : Unity Log] NullReferenceException: no object\n" + crashTrace
	arg := "[Error  : Unity Log] ArgumentException: bad\n" + crashTrace
	load := parseErrors(t,
		nre,
		"[Info   :   BepInEx] Loading [One 1.0]", nre, "", nre, "", arg, "",
		"[Info   :   BepInEx] Loading [Two 2.0]",
		"[Message:   BepInEx] Chainloader startup complete",
		nre, "", "[Info   :   BepInEx] Loading [Imposter 9.9]", nre)
	want := []string{"One 1.0: NullReferenceException", "One 1.0: ArgumentException"}
	if got := crashes(load); !slices.Equal(got, want) {
		t.Errorf("crashed = %q, want %q", got, want)
	}
	if got := load.Crashed[0].Reason; got != "NullReferenceException: no object" {
		t.Errorf("reason = %q, want the exception without its tag", got)
	}

	elsewhere := parseErrors(t, "[Info   :   BepInEx] Loading [One 1.0]",
		strings.Replace(nre, addPluginFrame, "Example.Other:Call()", 1))
	if got := crashes(elsewhere); len(got) != 0 {
		t.Errorf("crashed = %q, want nothing for a stack that did not end in creating the plugin", got)
	}

	rerun := parseErrors(t, "[Info   :   BepInEx] Loading [One 1.0]", nre, "",
		"[Info   :   BepInEx] 1 plugin to load", "[Info   :   BepInEx] Loading [One 1.0]")
	if got := crashes(rerun); len(got) != 0 {
		t.Errorf("crashed = %q, want nothing from the earlier run", got)
	}
}

// Asserts a mod's status is crashed when one of its plugins crashed, and failed when the loader
// refused one as well.
func TestModStatusOfACrashedMod(t *testing.T) {
	load := readFixture(t, "bepinex-load-crash-real-mods.log")
	paths := []string{"BepInEx/plugins/Azumatt-AzuCraftyBoxes/AzuCraftyBoxes.dll"}
	status, reason := load.ModStatus("Azumatt-AzuCraftyBoxes", paths)
	if status != ModCrashed || !strings.HasPrefix(reason, "MissingFieldException: Field not found") {
		t.Errorf("ModStatus = %q, %q; want crashed with its exception", status, reason)
	}
	if status, _ := load.ModStatus("Jotunn-Jotunn", []string{"BepInEx/plugins/Jotunn.dll"}); status != ModLoaded {
		t.Errorf("Jotunn = %q, want loaded", status)
	}
	load.Failed = []FailedPlugin{{LoadedPlugin: LoadedPlugin{Name: "AzuCraftyBoxes"}, Reason: "refused"}}
	if status, reason := load.ModStatus("Azumatt-AzuCraftyBoxes", paths); status != ModFailed || reason != "refused" {
		t.Errorf("ModStatus = %q, %q; want the loader's refusal to outrank the crash", status, reason)
	}
}

// Asserts a crashed mod is explained once, by its package, as a warning after the refused mods.
func TestDiagnoseExplainsACrashedMod(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	load := readFixture(t, "bepinex-load-crash.log")
	load.ObservedAt = started.Add(time.Minute)
	load.Crashed = append(load.Crashed, CrashedPlugin{LoadedPlugin: load.Crashed[0].LoadedPlugin, Type: "Other"})
	got := Diagnose(&Evidence{
		State: StateRunning, Modded: true, Plugins: load,
		Container: &runtime.Container{Running: true, StartedAt: started},
		Mods: []ModRef{{
			FullName: "Probe-Awake", ManifestPaths: []string{"BepInEx/plugins/ThrowsInAwake.dll"},
		}},
	})
	want := []string{"plugin_failed", "plugin_crashed", "plugin_crashed", "plugin_crashed", "plugin_crashed"}
	if !slices.Equal(codes(got), want) {
		t.Fatalf("findings = %v, want %v", codes(got), want)
	}
	f := got[1]
	if f.Title != "Probe-Awake crashed while loading" || f.Severity != SeverityWarning ||
		f.Evidence != "InvalidOperationException: probe: awake" || f.Target != TargetMods || f.Mod != "Probe-Awake" {
		t.Errorf("finding = %+v", f)
	}
	if got[2].Mod != "" {
		t.Errorf("a plugin no installed mod placed is given to %q", got[2].Mod)
	}
}
