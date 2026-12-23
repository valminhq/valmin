package instance

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Asserts a crash is told apart by plugin name and exception type, whatever the plugin's version
// and its stack, and is unknown when the earlier run did not reach the plugin.
func TestCompareCrashes(t *testing.T) {
	plugin := func(name, version string) LoadedPlugin { return LoadedPlugin{Name: name, Version: version} }
	now := &PluginLoad{Crashed: []CrashedPlugin{
		{LoadedPlugin: plugin("Fine", "2.0"), Type: "BoomException"},
		{LoadedPlugin: plugin("Broken", "2.0"), Type: "BoomException", Reason: "BoomException: now"},
		{LoadedPlugin: plugin("Broken", "2.0"), Type: "OtherException"},
		{LoadedPlugin: plugin("New", "1.0"), Type: "BoomException"},
		{LoadedPlugin: plugin("Refused", "2.0"), Type: "BoomException"},
		{LoadedPlugin: plugin("Last", "2.0"), Type: "BoomException"},
	}}
	before := &PluginLoad{
		Complete: true,
		Plugins: []LoadedPlugin{
			plugin("Fine", "1.0"), plugin("Broken", "1.0"), plugin("Refused", "1.0"), plugin("Last", "1.0"),
		},
		Failed: []FailedPlugin{{LoadedPlugin: plugin("Refused", "1.0")}},
		Crashed: []CrashedPlugin{
			{LoadedPlugin: plugin("Broken", "1.0"), Type: "BoomException", Reason: "BoomException: then"},
		},
	}
	history := func(load, before *PluginLoad) []CrashBefore {
		crashes := load.CompareCrashes(before)
		out := make([]CrashBefore, len(crashes))
		for i, c := range crashes {
			out[i] = c.Before
		}
		return out
	}
	want := []CrashBefore{
		CrashBeforeLoaded, CrashBeforeCrashed, CrashBeforeLoaded, CrashBeforeUnknown, CrashBeforeUnknown,
		CrashBeforeLoaded,
	}
	if got := history(now, before); !slices.Equal(got, want) {
		t.Errorf("against a run = %q, want %q", got, want)
	}
	before.Complete = false
	want[5] = CrashBeforeUnknown
	if got := history(now, before); !slices.Equal(got, want) {
		t.Errorf("against a run that broke off = %q, want %q", got, want)
	}
	unknown := slices.Repeat([]CrashBefore{CrashBeforeUnknown}, len(now.Crashed))
	if got := history(now, nil); !slices.Equal(got, unknown) {
		t.Errorf("against no run = %q, want %q", got, unknown)
	}
	if got := history(nil, before); len(got) != 0 {
		t.Errorf("of no run = %q, want nothing", got)
	}
}

// Asserts keeping a loader log takes it away from the instance's own and keeps when it was
// written, and that an instance without one is left alone.
func TestKeepPluginLog(t *testing.T) {
	dataDir := writeBepInExLog(t, bootLog)
	written, err := os.Stat(filepath.Join(dataDir, filepath.FromSlash(bepinexLog)))
	if err != nil {
		t.Fatal(err)
	}
	if err := KeepPluginLog(dataDir); err != nil {
		t.Fatal(err)
	}
	if own, err := ReadPluginLoad(dataDir, DefaultPatterns); own != nil || err != nil {
		t.Errorf("own log = %+v, %v; want none", own, err)
	}
	kept, err := ReadKeptPluginLoad(dataDir, DefaultPatterns)
	if err != nil || kept == nil || len(kept.Plugins) != 2 || !kept.ObservedAt.Equal(written.ModTime()) {
		t.Fatalf("kept log = %+v, %v; want the run it held", kept, err)
	}
	if err := KeepPluginLog(dataDir); err != nil {
		t.Errorf("keeping a missing log = %v, want nil", err)
	}
}
