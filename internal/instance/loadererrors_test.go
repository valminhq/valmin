package instance

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runtimeManifests are the packages the runtime-errors fixture's lines name, each with the
// plugin its manifest placed, plus the BepInEx pack, which places none.
var runtimeManifests = map[string][]string{
	"ValheimModding-Jotunn": {"BepInEx/plugins/ValheimModding-Jotunn/Jotunn.dll"},
	"Atokal-AtosArrows":     {"BepInEx/plugins/Atokal-AtosArrows/AtosArrows.dll"},
	"ItsKaa-VChat":          {"BepInEx/plugins/ItsKaa-VChat/VChat.dll"},
	"RandyKnapp-EpicLoot": {
		"BepInEx/plugins/RandyKnapp-EpicLoot/EpicLoot.dll",
		"BepInEx/plugins/RandyKnapp-EpicLoot/EpicLoot-UnityLib.dll",
	},
	"Azumatt-AzuCraftyBoxes":       {"BepInEx/plugins/Azumatt-AzuCraftyBoxes/AzuCraftyBoxes.dll"},
	"RustyMods-BuildableBossStone": {"BepInEx/plugins/RustyMods-BuildableBossStone/BuildableBossStone.dll"},
	"denikson-BepInExPack_Valheim": {"BepInEx/core/BepInEx.dll", "BepInEx/core/0Harmony.dll"},
}

func readRuntimeErrors(t *testing.T) *PluginLoad {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "bepinex-runtime-errors.log"))
	if err != nil {
		t.Fatal(err)
	}
	load, err := ReadPluginLoad(writeBepInExLog(t, string(body)), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	return load
}

// Asserts every error of the run is kept, after the chainloader finished too, with its stack
// trace as detail, and that the preloader's error before the run is not.
func TestPluginLoadKeepsEveryErrorOfTheRun(t *testing.T) {
	load := readRuntimeErrors(t)
	want := []string{
		"[Error  :Jotunn.Managers.GUIManager] Syst",
		"[Error  : Unity Log] Unable to open archi",
		"[Error  : Unity Log] NullReferenceExcepti",
		"[Error  : Unity Log] ArgumentException: U",
		"TypeLoadException: Could not load type 'E",
		"[Error  : Unity Log] NullReferenceExcepti",
		"[Error  : Unity Log] NullReferenceExcepti",
		"[Error  : Unity Log] HarmonyException: Pa",
	}
	heads := make([]string, 0, len(load.Errors))
	for _, e := range load.Errors {
		heads = append(heads, e.Line)
	}
	same := len(heads) == len(want)
	for i := 0; same && i < len(want); i++ {
		same = strings.HasPrefix(heads[i], want[i])
	}
	if !same {
		t.Fatalf("errors =\n%s\nwant lines starting\n%s", strings.Join(heads, "\n"), strings.Join(want, "\n"))
	}
	if got := load.Errors[2].Detail; len(got) != 4 || got[0] != "Stack trace:" ||
		!strings.HasPrefix(got[1], "AtosArrows.AtosArrows.Awake") {
		t.Errorf("AtosArrows detail = %q, want its stack trace up to the blank line", got)
	}
	if got := load.Errors[4].Detail; len(got) != maxErrorDetail {
		t.Errorf("TypeLoadException detail = %d lines, want the first %d of its stack", len(got), maxErrorDetail)
	}
	if got := load.Errors[5].Detail; len(got) != 3 {
		t.Errorf("PlatformPrefs detail = %q, want its stack up to the next tagged line", got)
	}
}

// Asserts each error goes to the package its most telling key names, and the ones naming no
// installed plugin go nowhere.
func TestErrorsByModAssignsEachErrorByItsKeys(t *testing.T) {
	byMod := readRuntimeErrors(t).ErrorsByMod(runtimeManifests)
	want := map[string][]string{
		// The plugin's own logger is the source tag.
		"ValheimModding-Jotunn": {"[Error  :Jotunn.Managers.GUIManager]"},
		// A path under plugins/, then a stack frame.
		"Atokal-AtosArrows": {"[Error  : Unity Log] Unable to open", "[Error  : Unity Log] NullReferenceException"},
		// No frame of its own; the patch method named in the message.
		"ItsKaa-VChat": {"[Error  : Unity Log] ArgumentException"},
		// An untagged exception after untagged game lines stands alone, and the frame at the
		// bottom of its Harmony stack outranks the assembly the message names: EpicLoot lacks
		// the type, AzuCraftyBoxes asked for it.
		"Azumatt-AzuCraftyBoxes": {"TypeLoadException"},
	}
	got := map[string][]string{}
	for mod, errs := range byMod {
		for _, e := range errs {
			got[mod] = append(got[mod], e.Line)
		}
	}
	for mod, prefixes := range want {
		if len(got[mod]) != len(prefixes) {
			t.Errorf("%s errors = %q, want %d starting %q", mod, got[mod], len(prefixes), prefixes)
			continue
		}
		for i, p := range prefixes {
			if !strings.HasPrefix(got[mod][i], p) {
				t.Errorf("%s error %d = %q, want it to start %q", mod, i, got[mod][i], p)
			}
		}
	}
	// PlatformPrefs, a bundled PieceManager frame and a game-only Harmony patch name no package,
	// and BepInEx's own frames name the pack, which has no plugin.
	for mod := range got {
		if _, ok := want[mod]; !ok {
			t.Errorf("%s was given %q, want nothing", mod, got[mod])
		}
	}
}

// parseErrors reads one run of a loader log made of lines.
func parseErrors(t *testing.T, lines ...string) *PluginLoad {
	t.Helper()
	body := "[Info   :   BepInEx] 1 plugin to load\n" + strings.Join(lines, "\n") + "\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	return load
}

// Asserts the keys come in priority order, so an error naming two packages goes to the one its
// logger names rather than one in its stack.
func TestErrorKeysPutTheLoggerFirst(t *testing.T) {
	load := parseErrors(t,
		"[Error  :VChat.Patches] crashed in a call from assembly 'Jotunn'",
		"  at Jotunn.Managers.ItemManager.Register () [0x0] in <a>:0")
	byMod := load.ErrorsByMod(runtimeManifests)
	if len(byMod["ItsKaa-VChat"]) != 1 || len(byMod["ValheimModding-Jotunn"]) != 0 {
		t.Errorf("ErrorsByMod = %v, want the error with VChat alone", byMod)
	}
}

// Asserts an assembly a .NET message names is matched to the package that placed it, without a
// frame or dotted name to fall back on.
func TestAnAssemblyNamedInAMessageNamesItsPackage(t *testing.T) {
	load := parseErrors(t, "[Error  : Unity Log] FileNotFoundException: Could not load file or assembly "+
		"'EpicLoot-UnityLib, Version=1.0.0.0' or one of its dependencies")
	if byMod := load.ErrorsByMod(runtimeManifests); len(byMod["RandyKnapp-EpicLoot"]) != 1 {
		t.Errorf("ErrorsByMod = %v, want the error with EpicLoot", byMod)
	}
}

// Asserts an alias two packages share names neither of them.
func TestErrorsByModDropsASharedAlias(t *testing.T) {
	manifests := map[string][]string{
		"One-Shared": {"BepInEx/plugins/One-Shared/Shared.dll"},
		"Two-Shared": {"BepInEx/plugins/Two-Shared/Shared.dll"},
	}
	if byMod := parseErrors(t, "[Error  :Shared] boom").ErrorsByMod(manifests); len(byMod) != 0 {
		t.Errorf("ErrorsByMod = %v, want nothing for an alias two packages share", byMod)
	}
}

// Asserts the errors and their detail are bounded, and that a stack arriving past the bound is
// not laid on the last error kept.
func TestLoaderErrorsAreBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("[Info   :   BepInEx] 1 plugin to load\n")
	for i := range maxLoaderErrors + 5 {
		fmt.Fprintf(&b, "[Error  : Unity Log] NullReferenceException: %d\nStack trace:\n", i)
		frames := maxErrorDetail + 5
		if i == maxLoaderErrors-1 {
			frames = 1
		}
		for range frames {
			b.WriteString("Frame.Method ()\n")
		}
	}
	load, err := ReadPluginLoad(writeBepInExLog(t, b.String()), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if len(load.Errors) != maxLoaderErrors {
		t.Fatalf("errors = %d, want %d", len(load.Errors), maxLoaderErrors)
	}
	if n := len(load.Errors[0].Detail); n != maxErrorDetail {
		t.Errorf("detail = %d lines, want %d", n, maxErrorDetail)
	}
	if n := len(load.Errors[maxLoaderErrors-1].Detail); n != 2 {
		t.Errorf("last kept error's detail = %d lines, want its own 2", n)
	}
}

// Asserts a repeat of an error, the same line and stack, is counted on the first, while the same
// line over a different stack is an error of its own.
func TestARepeatedErrorIsCountedNotKept(t *testing.T) {
	nre := "[Error  : Unity Log] NullReferenceException: Object reference not set to an instance of an object\n"
	body := "[Info   :   BepInEx] 1 plugin to load\n" +
		nre + "Stack trace:\nOne.Plugin.Update ()\n" +
		nre + "Stack trace:\nOne.Plugin.Update ()\n" +
		nre + "Stack trace:\nTwo.Plugin.Update ()\n" +
		nre + "Stack trace:\nOne.Plugin.Update ()\n"
	load, err := ReadPluginLoad(writeBepInExLog(t, body), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if len(load.Errors) != 2 || load.Errors[0].Count != 3 || load.Errors[1].Count != 1 {
		t.Fatalf("errors = %+v, want One's three times and Two's once", load.Errors)
	}
}

// Asserts an untagged exception continues an open error, is a warning's own detail right under
// it, and otherwise stands alone, after a blank line or after untagged game output alike.
func TestAnUntaggedExceptionContinuesTheMessageAboveIt(t *testing.T) {
	load := parseErrors(t,
		"[Error  :MyMod] Failed to read config:",
		"System.IO.FileNotFoundException: Could not find file 'x.yml'",
		"  at MyMod.Config.Load () [0x0] in <a>:0",
		"[Warning:MyMod] Falling back to defaults:",
		"System.FormatException: Input string was not in a correct format.",
		"  at MyMod.Config.Parse () [0x0] in <a>:0",
		"",
		"TypeLoadException: Could not load type 'X' from assembly 'Y'.",
		"  at Foo.Bar () [0x0] in <a>:0",
		"InvalidOperationException: thrown while reporting the first",
		"[Info   :Jotunn.Managers.PrefabManager] Adding 211 custom prefabs to the ZNetScene",
		"OnGUI function detected on MonoBehaviour, but not called, because IMGUI module is stripped.",
		"ArgumentNullException: Value cannot be null.")
	heads := make([]string, 0, len(load.Errors))
	for _, e := range load.Errors {
		heads = append(heads, e.Line)
	}
	want := []string{
		"[Error  :MyMod] Failed to read config:",
		"TypeLoadException: Could not load type 'X' from assembly 'Y'.",
		"ArgumentNullException: Value cannot be null.",
	}
	if !slices.Equal(heads, want) {
		t.Fatalf("errors = %q, want %q", heads, want)
	}
	if d := load.Errors[0].Detail; len(d) != 2 || !strings.HasPrefix(d[0], "System.IO.FileNotFoundException") {
		t.Errorf("tagged error's detail = %q, want the exception and its frame", d)
	}
	if d := load.Errors[1].Detail; len(d) != 2 || !strings.HasPrefix(d[1], "InvalidOperationException") {
		t.Errorf("standalone error's detail = %q, want its frame and the exception inside it", d)
	}
}

// Asserts the same error logged at different times, Unity Log's timestamp after the tag, is one
// error repeated.
func TestATimestampAfterTheTagDoesNotSplitARepeat(t *testing.T) {
	load := parseErrors(t,
		"[Error  : Unity Log] 02/04/2026 12:00:01: Failed to spawn",
		"[Error  : Unity Log] 02/04/2026 12:00:02: Failed to spawn")
	if len(load.Errors) != 1 || load.Errors[0].Count != 2 ||
		load.Errors[0].Line != "[Error  : Unity Log] Failed to spawn" {
		t.Errorf("errors = %+v, want one, without its time, logged twice", load.Errors)
	}
}

// Asserts a mod frame past the shown detail still names the mod, and keeps apart two errors that
// differ only there.
func TestAFrameBeyondTheShownDetailStillCounts(t *testing.T) {
	stack := func(mod string) []string {
		lines := []string{"[Error  : Unity Log] HarmonyException: Patching exception in method null", "Stack trace:"}
		for range maxErrorDetail {
			lines = append(lines, "HarmonyLib.PatchClassProcessor.Patch () (at <a>:0)")
		}
		return append(lines, mod+".Plugin.Awake () (at <b>:0)")
	}
	lines := append(stack("VChat"), stack("AtosArrows")...)
	byMod := parseErrors(t, lines...).ErrorsByMod(runtimeManifests)
	if len(byMod["ItsKaa-VChat"]) != 1 || len(byMod["Atokal-AtosArrows"]) != 1 {
		t.Errorf("ErrorsByMod = %v, want one error each for VChat and AtosArrows", byMod)
	}
}

// Asserts a plugin failure stays in Failed and is not kept again as an error.
func TestAPluginFailureIsNotKeptTwice(t *testing.T) {
	load, err := ReadPluginLoad(writeBepInExLog(t, `[Info   :   BepInEx] 1 plugin to load
[Error  :   BepInEx] Error loading [Jotunn 2.30.2] : Could not load type 'PieceTable' from assembly 'assembly_valheim'
`), DefaultPatterns)
	if err != nil {
		t.Fatal(err)
	}
	if len(load.Failed) != 1 || len(load.Errors) != 0 {
		t.Errorf("failed = %d, errors = %v; want the failure once, in Failed", len(load.Failed), load.Errors)
	}
}
