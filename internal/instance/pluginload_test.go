package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// bootLog is the measured boot sequence (03 §5.3), with the padding BepInEx actually emits.
const bootLog = `[Message:   BepInEx] BepInEx 5.4.23.3 - valheim_server (8/20/2026 9:14:02 PM)
[Message:   BepInEx] Preloader started
[Info   :   BepInEx] Patching [UnityEngine.CoreModule] with [BepInEx.Chainloader]
[Message:   BepInEx] Chainloader ready
[Message:   BepInEx] Chainloader started
[Info   :   BepInEx] 2 plugins to load
[Info   :   BepInEx] Loading [Jotunn 2.29.2]
[Info   :   BepInEx] Loading [Sailing 1.1.8]
[Message:   BepInEx] Chainloader startup complete
`

func writeBepInExLog(t *testing.T, body string) string {
	t.Helper()
	dataDir := t.TempDir()
	p := filepath.Join(dataDir, filepath.FromSlash(bepinexLog))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

// TestReadPluginLoadCountsWhatWasNamed is 03 §5.3's preferred order: the per-plugin lines
// are counted, and the count line is kept beside them as a cross-check rather than trusted
// over them.
func TestReadPluginLoadCountsWhatWasNamed(t *testing.T) {
	load, err := ReadPluginLoad(writeBepInExLog(t, bootLog), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if load == nil {
		t.Fatal("ReadPluginLoad = nil for a log that exists")
	}
	if load.Declared != 2 || len(load.Plugins) != 2 {
		t.Fatalf("declared %d, named %d; want 2 and 2", load.Declared, len(load.Plugins))
	}
	if got := load.Plugins[0]; got.Name != "Jotunn" || got.Version != "2.29.2" {
		t.Errorf("first plugin = %+v, want Jotunn 2.29.2", got)
	}
	if d := load.Discrepancy(); d != "" {
		t.Errorf("Discrepancy = %q on a log that agrees with itself", d)
	}
	if load.ObservedAt.IsZero() {
		t.Error("ObservedAt is zero; the boot these results come from is not identified")
	}
}

// TestReadPluginLoadHandlesTheSingularCountLine is E9, at this level as well as in the
// pattern set: exactly one plugin logs "plugin", and the symptom of a pattern without the
// `?` is a blank indicator and no error at all.
func TestReadPluginLoadHandlesTheSingularCountLine(t *testing.T) {
	body := "[Info   :   BepInEx] 1 plugin to load\n[Info   :   BepInEx] Loading [Sailing 1.1.8]\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if load.Declared != 1 {
		t.Errorf("declared = %d, want 1 — the singular count line was not matched", load.Declared)
	}
	if !load.Loaded("Smoothbrain-Sailing", []string{"BepInEx/plugins/Smoothbrain-Sailing/Sailing.dll"}) {
		t.Error("the one installed plugin did not report loaded")
	}
	if d := load.Discrepancy(); d != "" {
		t.Errorf("Discrepancy = %q; one declared and one named agree", d)
	}
}

// TestDiscrepancyIsReportedNotResolved: when BepInEx says it will load three plugins and
// names two, the panel says so. Resolving toward either number hides the one case that
// matters — a plugin the chainloader meant to load and never did.
func TestDiscrepancyIsReportedNotResolved(t *testing.T) {
	body := strings.Replace(bootLog, "2 plugins to load", "3 plugins to load", 1)
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	d := load.Discrepancy()
	if d == "" {
		t.Fatal("Discrepancy = \"\" when the count line and the plugin lines disagree")
	}
	if !strings.Contains(d, "3") || !strings.Contains(d, "2") {
		t.Errorf("Discrepancy = %q; it must carry both numbers", d)
	}
	// Neither number was quietly adopted as the truth.
	if load.Declared != 3 || len(load.Plugins) != 2 {
		t.Errorf("declared %d, named %d; both must survive the disagreement",
			load.Declared, len(load.Plugins))
	}
}

// TestPluginLoadReadsOnlyTheMostRecentRun. Whether BepInEx truncates its log per boot or
// appends to it is not measured, and taking everything after the last count line is right
// either way — a previous boot's plugins must not be reported as this one's, which is the
// same failure the container-log scoping fixed for readiness.
func TestPluginLoadReadsOnlyTheMostRecentRun(t *testing.T) {
	load, err := ReadPluginLoad(writeBepInExLog(t, bootLog+
		"[Info   :   BepInEx] 1 plugin to load\n[Info   :   BepInEx] Loading [Sailing 1.1.8]\n"), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if load.Declared != 1 || len(load.Plugins) != 1 {
		t.Fatalf("declared %d, named %d; want the second run alone", load.Declared, len(load.Plugins))
	}
	if load.Loaded("ValheimModding-Jotunn", []string{"BepInEx/plugins/Jotunn.dll"}) {
		t.Error("a plugin from the previous boot was reported as loaded in this one")
	}
}

// TestReadPluginLoadOnAServerThatHasNoLog is the difference between "not loading" and "no
// information". A server that has not been started since a mod was installed has no
// chainloader run to read, and reporting its mods as not loading would be a false alarm on
// every fresh install.
func TestReadPluginLoadOnAServerThatHasNoLog(t *testing.T) {
	load, err := ReadPluginLoad(t.TempDir(), DefaultPatterns)
	if load != nil || err != nil {
		t.Errorf("ReadPluginLoad of a server with no BepInEx log = %+v, %v; want nil, nil", load, err)
	}
}

// TestReadPluginLoadRefusesAFileThatIsNotTheInstancesOwn covers a mod replacing the log with a
// symlink out of the instance or a named pipe: neither is read, and neither blocks.
func TestReadPluginLoadRefusesAFileThatIsNotTheInstancesOwn(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte(bootLog), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		plant  func(path string) error
		wantIs error
	}{
		{"symlink out of the instance", func(p string) error { return os.Symlink(outside, p) }, nil},
		{"named pipe", func(p string) error { return syscall.Mkfifo(p, 0o644) }, fsutil.ErrNotRegular},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataDir := t.TempDir()
			p := filepath.Join(dataDir, filepath.FromSlash(bepinexLog))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := tt.plant(p); err != nil {
				t.Fatal(err)
			}
			load, err := ReadPluginLoad(dataDir, DefaultPatterns)
			if load != nil || err == nil {
				t.Fatalf("ReadPluginLoad = %+v, %v; want nil and an error", load, err)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("ReadPluginLoad error = %v, want %v", err, tt.wantIs)
			}
		})
	}
}

// TestLoadedMatchesAPackageToItsPlugin covers the heuristic and its limits, both stated:
// the name half of the full name and the base names of the `.dll` files the package's own
// manifest placed are everything the panel knows about what a plugin will call itself.
func TestLoadedMatchesAPackageToItsPlugin(t *testing.T) {
	load := &PluginLoad{Plugins: []LoadedPlugin{
		{Name: "Jotunn", Version: "2.29.2"},
		{Name: "AAACrafting", Version: "2.1.6"},
		{Name: "Some Spaced Name", Version: "1.0"},
	}}
	tests := []struct {
		name     string
		fullName string
		paths    []string
		want     bool
	}{
		{"by the name half", "ValheimModding-Jotunn", []string{"BepInEx/plugins/Jotunn.dll"}, true},
		{
			"by a dll whose name differs from the package", "Azumatt-Whatever",
			[]string{"BepInEx/plugins/Azumatt-Whatever/AAA_Crafting.dll"},
			true,
		},
		{"separators and case are not a difference", "Azumatt-AAA_Crafting", nil, true},
		{"a plugin name with spaces", "Ns-Some_Spaced_Name", nil, true},
		{"nothing named it", "Ns-Absent", []string{"BepInEx/plugins/Ns-Absent/Absent.dll"}, false},
		{
			"a different character is a different plugin", "Ns-Jotun",
			[]string{"BepInEx/plugins/Ns-Jotun/Jotun.dll"},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := load.Loaded(tt.fullName, tt.paths); got != tt.want {
				t.Errorf("Loaded(%q, %v) = %v, want %v", tt.fullName, tt.paths, got, tt.want)
			}
		})
	}
}

// TestConfigOwnersAssignsEachFileToOnePackage covers each way a package claims a config file,
// and that a file nothing claims or two packages claim belongs to neither.
func TestConfigOwnersAssignsEachFileToOnePackage(t *testing.T) {
	manifests := map[string][]string{
		"ValheimModding-Jotunn":  {"BepInEx/plugins/Jotunn.dll"},
		"Azumatt-AzuCraftyBoxes": {"BepInEx/plugins/AzuCraftyBoxes.dll"},
		"RandyKnapp-EpicLoot":    {"BepInEx/plugins/EpicLoot.dll", "BepInEx/config/EpicLoot/loot.json"},
		"Ns-Placer":              {"BepInEx/config/placed.cfg"},
		"Ns-Twin":                {"BepInEx/plugins/Twin.dll"},
		"Other-Twin":             {"BepInEx/plugins/Twin.dll"},
		"Ns-SideFile":            {"BepInEx/plugins/SideFile.dll"},
	}
	plugins := map[string]string{
		"com.jotunn.jotunn.cfg":      "Jotunn 2.29.2",
		"Azumatt.AzuCraftyBoxes.cfg": "",
		"randyknapp.mods.cfg":        "Epic Loot 0.10.5",
		"placed.cfg":                 "",
		"Twin.cfg":                   "Twin 1.0",
		"Gone.Mod.cfg":               "Gone Mod 1.0",
		"BepInEx.cfg":                "",
		"SideFile_BotToken.cfg":      "",
	}
	want := map[string][]string{
		"ValheimModding-Jotunn":  {"com.jotunn.jotunn.cfg"},
		"Azumatt-AzuCraftyBoxes": {"Azumatt.AzuCraftyBoxes.cfg"},
		"RandyKnapp-EpicLoot":    {"randyknapp.mods.cfg"},
		"Ns-Placer":              {"placed.cfg"},
		"Ns-SideFile":            {"SideFile_BotToken.cfg"},
	}
	if got := ConfigOwners(manifests, plugins); !reflect.DeepEqual(got, want) {
		t.Errorf("ConfigOwners = %v, want %v", got, want)
	}
	claims := ConfigClaims(manifests, plugins)
	if got, want := claims["Twin.cfg"], []string{"Ns-Twin", "Other-Twin"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ConfigClaims[Twin.cfg] = %v, want %v", got, want)
	}
	if got, ok := claims["Gone.Mod.cfg"]; ok {
		t.Errorf("ConfigClaims[Gone.Mod.cfg] = %v, want no claim", got)
	}
}

// TestConfigClaimsMatchTextFilesAndFolders asserts a YAML or JSON file is matched by its name
// without the extension, and a file in a subfolder by that folder.
func TestConfigClaimsMatchTextFilesAndFolders(t *testing.T) {
	manifests := map[string][]string{
		"Azumatt-AzuAntiCheat": nil,
		"RandyKnapp-EpicLoot":  nil,
		"Ns-Json":              nil,
	}
	plugins := map[string]string{
		"Azumatt.AzuAntiCheat_Whitelist.yml": "",
		"EpicLoot/patches/a.json":            "",
		"other/x.json":                       "",
	}
	want := map[string][]string{
		"Azumatt.AzuAntiCheat_Whitelist.yml": {"Azumatt-AzuAntiCheat"},
		"EpicLoot/patches/a.json":            {"RandyKnapp-EpicLoot"},
	}
	if got := ConfigClaims(manifests, plugins); !reflect.DeepEqual(got, want) {
		t.Errorf("ConfigClaims = %v, want %v", got, want)
	}
}

// TestIsPluginExcludesWhatBepInExNeverLoads. The framework package puts its assemblies in
// BepInEx/core/ and is never named by a Loading line; calling it `not_seen` would be a
// permanent warning about the one package whose presence *is* the mod loader.
func TestIsPluginExcludesWhatBepInExNeverLoads(t *testing.T) {
	tests := map[string]struct {
		paths []string
		want  bool
	}{
		"the framework pack": {[]string{
			"BepInEx/core/BepInEx.Preloader.dll", "doorstop_libs/libdoorstop_x64.so", "winhttp.dll",
		}, false},
		"a config-only package": {[]string{"BepInEx/config/Thing/en.yml"}, false},
		"a plugin":              {[]string{"BepInEx/plugins/Ns-Thing/Thing.dll"}, true},
		"a plugin with assets": {[]string{
			"BepInEx/plugins/Ns-Thing/assets.bundle", "BepInEx/plugins/Ns-Thing/Thing.DLL",
		}, true},
		"nothing at all": {nil, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := IsPlugin(tt.paths); got != tt.want {
				t.Errorf("IsPlugin(%v) = %v, want %v", tt.paths, got, tt.want)
			}
		})
	}
}

// TestReadPluginLoadNamesFailuresWithTheirIDs asserts a loader that prints each plugin's ID after
// its name reports the same failures as one that does not, and that a plugin left out by a process
// filter is still not one of them.
func TestReadPluginLoadNamesFailuresWithTheirIDs(t *testing.T) {
	body := "[Info   :   BepInEx] 5 plugins to load\n" +
		"[Error  :   BepInEx] Could not load [Needy 1.0.0] (com.needy) because it has missing dependencies: " +
		"com.example.gone\n" +
		"[Warning:   BepInEx] Skipping [Downstream 2.0.0] (com.downstream) because it has a dependency that was " +
		"not loaded. See previous errors for details.\n" +
		"[Warning:   BepInEx] Skipping [ClientOnly 1.0.0] (com.client) because of process filters (valheim.exe)\n" +
		"[Info   :   BepInEx] Loading [Thrower 3.1.0] (com.thrower)\n" +
		"[Error  :   BepInEx] Error loading [Thrower 3.1.0] (com.thrower) : Object reference not set\n" +
		"[Info   :   BepInEx] Loading [Steady 1.0.0] (com.steady)\n" +
		"[Message:   BepInEx] Chainloader startup complete (1 loaded, 2 skipped, 2 failed)\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	failed := make([]string, 0, len(load.Failed))
	for _, f := range load.Failed {
		failed = append(failed, fmt.Sprintf("%s %s %v", f.Name, f.Version, f.Skipped))
	}
	want := []string{"Needy 1.0.0 false", "Downstream 2.0.0 true", "Thrower 3.1.0 false"}
	if !slices.Equal(failed, want) {
		t.Errorf("failed = %q, want %q", failed, want)
	}
	if !load.Complete || load.LoadedCount() != 1 {
		t.Errorf("complete = %v with %d loaded, want a finished run with 1", load.Complete, load.LoadedCount())
	}
}

// TestReadPluginLoadRecordsEachFailureShape is Q38 against the three chainloader failure
// lines: a load that threw, a plugin refused over a dependency, and one skipped because its
// dependency was refused. A plugin skipped by process filter is intended and is not a failure.
func TestReadPluginLoadRecordsEachFailureShape(t *testing.T) {
	body := "[Info   :   BepInEx] 4 plugins to load\n" +
		"[Error  :   BepInEx] Could not load [Needy 1.0.0] because it has missing dependencies: " +
		"com.example.gone\n" +
		"[Warning:   BepInEx] Skipping [Downstream 2.0.0] because it has a dependency that was " +
		"not loaded. See previous errors for details.\n" +
		"[Warning:   BepInEx] Skipping [ClientOnly 1.0.0] because of process filters (valheim.exe)\n" +
		"[Info   :   BepInEx] Loading [Thrower 3.1.0]\n" +
		"[Error  :   BepInEx] Error loading [Thrower 3.1.0] : Object reference not set\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(load.Failed))
	for _, f := range load.Failed {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "Needy,Downstream,Thrower" {
		t.Errorf("failed = %v, want Needy, Downstream and Thrower in log order", names)
	}
	for _, f := range load.Failed {
		if f.Skipped != (f.Name == "Downstream") {
			t.Errorf("%s skipped = %v; only the plugin left out over a dependency is", f.Name, f.Skipped)
		}
	}
	if load.LoadedCount() != 0 {
		t.Errorf("LoadedCount = %d; the one plugin named Loading then failed", load.LoadedCount())
	}
	reason, ok := load.FailedFor("Example-Needy", []string{"BepInEx/plugins/Example-Needy/Needy.dll"})
	if !ok || !strings.HasPrefix(reason, "Could not load [Needy 1.0.0] because") {
		t.Errorf("FailedFor(Needy) = %q, %v", reason, ok)
	}
	if _, ok := load.FailedFor("Example-ClientOnly", nil); ok {
		t.Error("a process-filtered plugin is reported failed")
	}
	// Four declared: three accounted for by their failures, one skipped by filter with no
	// line of either kind. That one is the gap the discrepancy is for.
	if d := load.Discrepancy(); d != "BepInEx said 4 plugin(s) to load and named 3" {
		t.Errorf("Discrepancy = %q", d)
	}
}

// TestAFailureReasonIsBounded asserts an exception message cannot make a row unbounded.
func TestAFailureReasonIsBounded(t *testing.T) {
	line := "[Error  :   BepInEx] Error loading [Big 1.0] : " + strings.Repeat("é", 400)
	load, err := ReadPluginLoad(writeBepInExLog(t, line+"\n"), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if len(load.Failed) != 1 {
		t.Fatalf("failed = %+v", load.Failed)
	}
	reason := load.Failed[0].Reason
	if len(reason) > maxFailureReason+len("…") || !strings.HasSuffix(reason, "…") {
		t.Errorf("reason is %d bytes, want it cut at %d", len(reason), maxFailureReason)
	}
	if !utf8.ValidString(reason) {
		t.Error("the cut split a character")
	}
}

// TestCompleteIsTheChainloadersFinishLine asserts a run counts as complete only once the
// chainloader logged that it finished, and that a later run starts incomplete again.
func TestCompleteIsTheChainloadersFinishLine(t *testing.T) {
	t.Parallel()
	cut := strings.Replace(bootLog, "[Message:   BepInEx] Chainloader startup complete\n", "", 1)
	tests := []struct {
		name, log string
		want      bool
	}{
		{"finished", bootLog, true},
		{"cut off while loading", cut, false},
		{"a finished run followed by one still loading", bootLog + cut, false},
		{"two finished runs", bootLog + bootLog, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			load, err := ReadPluginLoad(writeBepInExLog(t, tt.log), DefaultPatterns)
			if err != nil || load == nil {
				t.Fatalf("ReadPluginLoad = %v, %v", load, err)
			}
			if load.Complete != tt.want {
				t.Errorf("Complete = %v, want %v", load.Complete, tt.want)
			}
		})
	}
}

// TestPluginLinesAfterTheChainloaderAreNotCounted asserts that once the chainloader finished, a
// line of the same shape, from BepInEx or from a mod under its own name, is not counted.
func TestPluginLinesAfterTheChainloaderAreNotCounted(t *testing.T) {
	log := bootLog +
		"[Info   :   BepInEx] Loading [LateThing 1.0.0]\n" +
		"[Info   :SomeMod] Could not load [Sailing 1.1.8] settings\n" +
		"[Info   :SomeMod] Loading [ItsOwnAssets 2.0]\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, log), DefaultPatterns)
	if err != nil || load == nil {
		t.Fatalf("ReadPluginLoad = %v, %v", load, err)
	}
	if len(load.Plugins) != 2 || len(load.Failed) != 0 {
		t.Errorf("named %d, failed %d; want 2 and 0", len(load.Plugins), len(load.Failed))
	}
	if d := load.Discrepancy(); d != "" {
		t.Errorf("Discrepancy = %q from lines after the chainloader", d)
	}
}

// TestAnOverlongLineIsCut asserts that one enormous line is read only up to the line cap.
func TestAnOverlongLineIsCut(t *testing.T) {
	log := "[Info   :   BepInEx] 1 plugin to load\n" + strings.Repeat("x", 3*MaxLineBytes) + "\n" +
		"[Info   :   BepInEx] Loading [Jotunn 2.29.2]\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, log), DefaultPatterns)
	if err != nil || load == nil {
		t.Fatalf("ReadPluginLoad = %v, %v", load, err)
	}
	if len(load.Plugins) != 1 {
		t.Errorf("named %d plugins after an overlong line, want 1", len(load.Plugins))
	}
}
