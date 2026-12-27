package instance

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/valminhq/valmin/internal/mods/fsutil"
)

// bepinexLog is BepInEx's own log file, relative to an instance's data directory. Load
// verification reads it rather than the container's stdout, which BepInEx reaches only while
// `[Logging.Console] Enabled` is true (03 §5.5) — the setting whose absence this feature exists
// to notice.
const bepinexLog = "server/BepInEx/LogOutput.log"

// LoadedPlugin is one plugin BepInEx's chainloader named, from `Loading [Name Version]`.
type LoadedPlugin struct {
	Name    string
	Version string
}

// PluginLoad is what the most recent chainloader run in the log said. The most recent
// one, not the whole file: whether BepInEx truncates its log per boot or appends to it has
// not been measured, and taking everything after the last count line is correct either way.
type PluginLoad struct {
	// Declared is the number from `(\d+) plugins? to load`, or -1 if the run named none.
	// 03 §5.3 prefers *counting* the per-plugin lines and using this as a cross-check, so
	// it is kept beside them rather than trusted over them.
	Declared int
	Plugins  []LoadedPlugin
	// Failed is every plugin the chainloader said it could not load, with the line that said
	// so (Q38). A plugin whose load threw is named by a `Loading [...]` line first, so it is in
	// Plugins as well; Failed is what decides.
	Failed []FailedPlugin
	// Crashed is every plugin that threw while it was being loaded, once per exception type. The
	// chainloader does not notice, so each is in Plugins as well.
	Crashed []CrashedPlugin
	// FirstError is the run's first Error or Fatal line that names no plugin failure, as
	// failureReason bounds it, or "" if there was none.
	FirstError string
	// Complete is whether the chainloader logged that it finished. Until it does, plugins after
	// the last named one may still load or fail.
	Complete bool
	// Errors is every distinct error the run logged, in log order, up to maxLoaderErrors, each
	// with how often it repeated. Plugin failures are in Failed instead.
	Errors []LoaderError
	// ObservedAt is when BepInEx last wrote to the log, which is the run these results come
	// from. The lines themselves carry no timestamp (03 §5.3's captures), so this is the
	// file's own — near enough to say which boot, and not presented as more than that.
	ObservedAt time.Time
}

// FailedPlugin is one plugin the chainloader refused or could not load.
type FailedPlugin struct {
	LoadedPlugin
	// Reason is the log line that named the failure, without BepInEx's level prefix, bounded
	// to maxFailureReason bytes. It is the loader's own wording, shown as it was written.
	Reason string
	// Skipped is a plugin left out because a plugin it depends on failed, rather than one that
	// failed on its own.
	Skipped bool
}

// CrashedPlugin is one plugin that threw out of its own startup code while the chainloader was
// loading it. What it had set up by then stays in place, so it may work in part.
type CrashedPlugin struct {
	LoadedPlugin
	// Type is the exception's type, such as MissingFieldException, or "" when the line names none.
	Type string
	// Reason is the line that opened the error, bounded like a FailedPlugin's.
	Reason string
}

// maxFailureReason bounds a failure line, which can carry a whole exception message.
const maxFailureReason = 300

// bepinexPrefix is the `[Error  :   BepInEx] ` level-and-source tag, of variable padding.
var bepinexPrefix = regexp.MustCompile(`^\[[^\]]*\]\s*`)

// ReadPluginLoad parses the chainloader run in an instance's BepInEx log. A nil result with a
// nil error is a server with no such log, never started since BepInEx was installed or never
// modded: an absence of information rather than a failure to report. The game writes the log,
// so it is opened through an os.Root and must be a regular file: a symlink out of the instance
// or a named pipe in its place is an error, never read.
func ReadPluginLoad(dataDir string, patterns PatternSet) (*PluginLoad, error) {
	return readPluginLoad(dataDir, bepinexLog, patterns)
}

// readPluginLoad is ReadPluginLoad for the log at name, relative to dataDir.
func readPluginLoad(dataDir, name string, patterns PatternSet) (*PluginLoad, error) {
	f, info, err := openPluginLog(dataDir, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	load := parsePluginLoad(f, patterns)
	load.ObservedAt = info.ModTime()
	return &load, nil
}

// OpenPluginLog opens an instance's BepInEx log for reading. The game writes it, so it is
// opened through an os.Root and must be a regular file. An error wrapping os.ErrNotExist is a
// server with no log yet. The caller closes the file.
func OpenPluginLog(dataDir string) (*os.File, fs.FileInfo, error) {
	return openPluginLog(dataDir, bepinexLog)
}

// openPluginLog is OpenPluginLog for the log at name, relative to dataDir.
func openPluginLog(dataDir, name string) (*os.File, fs.FileInfo, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()

	f, info, err := fsutil.OpenRegularIn(root, name)
	if err != nil {
		return nil, nil, fmt.Errorf("read plugin log: %w", err)
	}
	return f, info, nil
}

// ClearPluginLog removes an instance's BepInEx log, so what ReadPluginLoad reads next comes
// from the instance's own next boot. A missing log is not an error.
func ClearPluginLog(dataDir string) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(bepinexLog); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", bepinexLog, err)
	}
	return nil
}

// parsePluginLoad reads the log a line at a time, keeping only the last run's state: the file
// holds a server's whole mod output and can be large. Matching goes through patterns, so no
// literal is minted here.
func parsePluginLoad(r io.Reader, patterns PatternSet) PluginLoad {
	load := PluginLoad{Declared: -1}
	var errs errorCollector
	br := bufio.NewReader(r)
	for {
		line, err := readBoundedLine(br)
		var ev LogEvent
		matched := false
		if line != "" {
			ev, matched = patterns.Match(line)
			switch {
			case !matched:
			case ev.Kind == EventPluginCount:
				// A count line begins a run: everything before it belongs to an earlier
				// one, whether that is a previous boot in an appended file or BepInEx's
				// own second preloader pass (02 §4.5).
				n, convErr := strconv.Atoi(ev.Groups[1])
				if convErr != nil {
					n = -1
				}
				load = PluginLoad{Declared: n}
			case load.Complete:
				// After the chainloader finished, until the next run's count line.
			case ev.Kind == EventChainloaderDone:
				load.Complete = true
			case ev.Kind == EventPluginLoading:
				load.Plugins = append(load.Plugins, parseLoadedPlugin(ev.Groups[1]))
			case ev.Kind == EventPluginFailed || ev.Kind == EventPluginSkipped:
				load.Failed = append(load.Failed, FailedPlugin{
					LoadedPlugin: parseLoadedPlugin(ev.Groups[1]),
					Reason:       failureReason(ev.Line),
					Skipped:      ev.Kind == EventPluginSkipped,
				})
			case ev.Kind == EventLoaderError && load.FirstError == "":
				load.FirstError = failureReason(ev.Line)
			}
		}
		errs.observe(line, ev, matched, !load.Complete)
		if err != nil {
			load.Errors = errs.result()
			load.Crashed = errs.crashed
			return load
		}
	}
}

// readBoundedLine reads one line, without its line ending, keeping at most MaxLineBytes of it
// and discarding the rest, so one enormous line cannot grow the read without bound.
func readBoundedLine(br *bufio.Reader) (string, error) {
	var b []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if room := MaxLineBytes - len(b); room > 0 {
			b = append(b, chunk[:min(len(chunk), room)]...)
		}
		if err != nil || !isPrefix {
			return string(b), err
		}
	}
}

// failureReason is a failure line as the operator should read it: the loader's sentence, not
// its level tag, and not an unbounded exception message.
func failureReason(line string) string {
	return bounded(strings.TrimSpace(bepinexPrefix.ReplaceAllLiteralString(line, "")))
}

// bounded cuts s to maxFailureReason bytes on a character boundary.
func bounded(s string) string {
	if len(s) <= maxFailureReason {
		return s
	}
	cut := maxFailureReason
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// parseLoadedPlugin splits `Jotunn 2.29.2` into its name and version. A plugin name can
// contain spaces, so the version is taken from the last one; a bracket with no space at all
// is all name.
func parseLoadedPlugin(inner string) LoadedPlugin {
	inner = strings.TrimSpace(inner)
	if i := strings.LastIndex(inner, " "); i > 0 {
		return LoadedPlugin{Name: inner[:i], Version: inner[i+1:]}
	}
	return LoadedPlugin{Name: inner}
}

// Discrepancy reports the count line and the per-plugin lines disagreeing, as a sentence, or ""
// when they agree or there was no count line. It is reported and never resolved: picking a
// winner would hide a plugin BepInEx meant to load and never named (03 §5.3).
//
// A plugin refused before loading is named by its failure line alone, so it counts as named:
// the gap this reports is a plugin nothing in the log accounts for, and a refused one is
// accounted for, as a failure.
func (l *PluginLoad) Discrepancy() string {
	if l == nil || l.Declared < 0 {
		return ""
	}
	named := len(l.Plugins) + len(l.refusedUnnamed())
	if l.Declared == named {
		return ""
	}
	return fmt.Sprintf("BepInEx said %d plugin(s) to load and named %d", l.Declared, named)
}

// refusedUnnamed is the failures with no `Loading [...]` line of their own: plugins refused
// before the loader tried them.
func (l *PluginLoad) refusedUnnamed() []FailedPlugin {
	loading := make(map[LoadedPlugin]bool, len(l.Plugins))
	for _, p := range l.Plugins {
		loading[p] = true
	}
	var out []FailedPlugin
	for _, f := range l.Failed {
		if !loading[f.LoadedPlugin] {
			out = append(out, f)
		}
	}
	return out
}

// LoadedCount is how many plugins this run named and did not then report failing.
func (l *PluginLoad) LoadedCount() int {
	if l == nil {
		return 0
	}
	failed := make(map[LoadedPlugin]bool, len(l.Failed))
	for _, f := range l.Failed {
		failed[f.LoadedPlugin] = true
	}
	n := 0
	for _, p := range l.Plugins {
		if !failed[p] {
			n++
		}
	}
	return n
}

// FailedFor reports whether this run said it could not load a plugin belonging to an installed
// package, and the line that said so. It matches on the same aliases Loaded does, so the two
// cannot disagree about which package a plugin name belongs to.
func (l *PluginLoad) FailedFor(fullName string, manifestPaths []string) (reason string, ok bool) {
	if l == nil {
		return "", false
	}
	aliases := pluginAliases(fullName, manifestPaths)
	for _, f := range l.Failed {
		if aliases[normalisePluginName(f.Name)] {
			return f.Reason, true
		}
	}
	return "", false
}

// CrashedFor reports whether a plugin belonging to an installed package crashed while loading, and
// the exception that ended it, matching names as FailedFor does.
func (l *PluginLoad) CrashedFor(fullName string, manifestPaths []string) (reason string, ok bool) {
	if l == nil {
		return "", false
	}
	aliases := pluginAliases(fullName, manifestPaths)
	for _, c := range l.Crashed {
		if aliases[normalisePluginName(c.Name)] {
			return c.Reason, true
		}
	}
	return "", false
}

// Loaded reports whether this run named a plugin belonging to an installed package.
//
// The match is a heuristic: a `Loading [...]` line carries the assembly's plugin name, which
// nothing binds to the package's own. A package is matched by the name half of its full name and
// by the base names of the `.dll` files its manifest placed, which is all the panel knows. A miss
// reads as `not_seen` rather than as a broken mod.
func (l *PluginLoad) Loaded(fullName string, manifestPaths []string) bool {
	if l == nil {
		return false
	}
	aliases := pluginAliases(fullName, manifestPaths)
	for _, p := range l.Plugins {
		if aliases[normalisePluginName(p.Name)] {
			return true
		}
	}
	return false
}

// ModLoad is what a chainloader run said about one installed package.
type ModLoad string

// ModLoad values. ModNotSeen is a plugin the run said nothing about, which stays the superset
// for a failure no failure line describes. ModCrashed is a plugin that threw while loading, which
// the loader itself counts as loaded.
const (
	ModLoaded  ModLoad = "loaded"
	ModNotSeen ModLoad = "not_seen"
	ModFailed  ModLoad = "failed"
	ModCrashed ModLoad = "crashed"
)

// ModStatus reports what this run said about the package fullName whose manifest placed paths,
// with the loader's line when it failed or crashed. "" is no answer: there is no run, or the
// package places no plugin. A failure line outranks a crash, and both outrank a load line, since a
// plugin whose load threw was named `Loading [...]` on its way to the exception.
func (l *PluginLoad) ModStatus(fullName string, paths []string) (status ModLoad, reason string) {
	if l == nil || !IsPlugin(paths) {
		return "", ""
	}
	if why, failed := l.FailedFor(fullName, paths); failed {
		return ModFailed, why
	}
	if why, crashed := l.CrashedFor(fullName, paths); crashed {
		return ModCrashed, why
	}
	if l.Loaded(fullName, paths) {
		return ModLoaded, ""
	}
	return ModNotSeen, ""
}

// IsPlugin reports whether a package places anything BepInEx would load. A framework package's
// assemblies live under `BepInEx/core/` and a config-only package ships none, so neither is ever
// named by a `Loading [...]` line and neither has a load status to report.
func IsPlugin(manifestPaths []string) bool {
	for _, p := range manifestPaths {
		if strings.HasPrefix(p, pluginRoot) && strings.EqualFold(path.Ext(p), ".dll") {
			return true
		}
	}
	return false
}

const pluginRoot = "BepInEx/plugins/"

// ConfigOwners assigns config files to the installed packages they belong to, returning each
// package's files sorted. A file claimed by no package, or by more than one, is left out.
func ConfigOwners(manifests map[string][]string, plugins map[string]string) map[string][]string {
	owned := map[string][]string{}
	for file, by := range ConfigClaims(manifests, plugins) {
		if len(by) == 1 {
			owned[by[0]] = append(owned[by[0]], file)
		}
	}
	for _, files := range owned {
		slices.Sort(files)
	}
	return owned
}

// ConfigClaims maps each config file to the installed packages that claim it, sorted. A package
// claims a file its manifest placed, and one whose header plugin, file name, last
// dot-separated part of the file name or top folder matches the aliases Loaded uses. A file no
// package claims is absent.
//
// manifests maps a full name to its manifest paths; plugins maps a config file name to the
// plugin its header names, version included, or an empty string.
func ConfigClaims(manifests map[string][]string, plugins map[string]string) map[string][]string {
	claims := map[string][]string{}
	for fullName, paths := range manifests {
		aliases := pluginAliases(fullName, paths)
		placed := map[string]bool{}
		for _, p := range paths {
			if file, ok := strings.CutPrefix(p, ConfigDir+"/"); ok {
				placed[file] = true
			}
		}
		for file, plugin := range plugins {
			if placed[file] || configMatches(aliases, file, plugin) {
				claims[file] = append(claims[file], fullName)
			}
		}
	}
	for _, by := range claims {
		slices.Sort(by)
	}
	return claims
}

// configMatches reports whether a config file's names match a package's aliases. Plugins name
// their file after their GUID, such as `Azumatt.AzuCraftyBoxes.cfg`, their header after the
// plugin itself, followed by its version, and a side file after the plugin and its purpose, such
// as `FiresDiscordIntegration_BotToken.cfg`. A file in a subfolder is also matched by the
// folder directly under the config directory, such as `EpicLoot/patches/x.json`.
func configMatches(aliases map[string]bool, file, plugin string) bool {
	if i := strings.LastIndex(plugin, " "); i >= 0 {
		plugin = plugin[:i]
	}
	stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
	last := stem[strings.LastIndex(stem, ".")+1:]
	head, _, _ := strings.Cut(last, "_")
	top, _, _ := strings.Cut(path.Dir(file), "/")
	for _, name := range []string{plugin, stem, last, head, top} {
		if n := normalisePluginName(name); n != "" && aliases[n] {
			return true
		}
	}
	return false
}

func pluginAliases(fullName string, manifestPaths []string) map[string]bool {
	aliases := map[string]bool{}
	// The name half of Namespace-Name: the namespace is everything before the first dash
	// (03 §6.2), so what remains is the package's own name.
	if _, name, ok := strings.Cut(fullName, "-"); ok && name != "" {
		aliases[normalisePluginName(name)] = true
	}
	for _, p := range manifestPaths {
		if !strings.HasPrefix(p, pluginRoot) || !strings.EqualFold(path.Ext(p), ".dll") {
			continue
		}
		aliases[normalisePluginName(strings.TrimSuffix(path.Base(p), path.Ext(p)))] = true
	}
	return aliases
}

// normalisePluginName drops case and the separators packages and assemblies spell differently,
// such as `AAA_Crafting` against `AAACrafting`. Deliberately not a fuzzy match: two names
// differing by an actual character stay different.
func normalisePluginName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
