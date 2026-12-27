package instance

import (
	"regexp"
	"strings"
)

// LoaderError is one error the BepInEx log recorded in its last run: the line that opened it and
// the untagged lines that followed, such as a stack trace.
type LoaderError struct {
	Line   string
	Detail []string
	// Count is how many times the run logged this error, the same opening line and stack.
	Count int
	// frames and names are the match keys the error's lines held, kept from every line even past
	// the shown detail, since a Harmony patch names the guilty mod at the bottom of its stack.
	frames, names []string
}

// Bounds on what a run's errors may hold, so a server that throws on every frame cannot grow
// a mod list response without limit. Repeats of one error are counted, not kept.
const (
	maxLoaderErrors = 200
	maxErrorDetail  = 20
	maxErrorKeys    = 64
)

// The shapes an error takes in captured BepInEx logs. Each is matched loosely, so a padding,
// casing or framing difference costs a match key rather than the error.
var (
	// errorTag is a BepInEx Error or Fatal tag, capturing its source: a plugin's logger name,
	// "Unity Log" or "BepInEx".
	errorTag = regexp.MustCompile(`(?i)^\[\s*(?:error|fatal)\s*:\s*([^\]]*?)\s*\]`)
	// exceptionHeadline is an untagged exception, as Unity prints one to stdout. Its name runs
	// straight into ": ", which a stack frame mentioning an exception type never does.
	exceptionHeadline = regexp.MustCompile("^[\\w.`]*Exception: ")
	// assemblyName is a .NET message naming an assembly, as in "from assembly 'X'" or
	// "Could not load file or assembly 'X, Version=…'".
	assemblyName = regexp.MustCompile(`(?i)assembly\s+['"]([^'",]+)`)
	// pluginFolder is the folder under BepInEx's plugins directory in a path.
	pluginFolder = regexp.MustCompile(`(?i)plugins[/\\]([^/\\\s'"]+)`)
	// frameRoot is the first segment of a stack frame's method, with or without the "at " of
	// Mono's stdout form: `at Jotunn.Main.Awake () [0x0] in <…>:0`, `AtosArrows.Plugin.Awake
	// () (at <…>:0)` and `UnityEngine.Object:Instantiate(GameObject)` all qualify. A trace's
	// own annotations (`Stack trace:`, `Rethrow as …`, `(wrapper …)`) never do.
	frameRoot = regexp.MustCompile("^\\s*(?:at\\s+)?([A-Za-z_][\\w`]*)[.:+]")
	// dottedRoot is the first segment of a dotted identifier anywhere in a message.
	dottedRoot = regexp.MustCompile(`\b([A-Za-z_]\w*)\.[A-Za-z_]`)
	// exceptionType is the exception a reason opens with, as in "MissingFieldException: Field…".
	exceptionType = regexp.MustCompile("^([\\w.+`]+): ")
	// unwoundFrame is a stack line an exception passed through, which Unity prints as `X.Awake ()
	// (at <…>:0)`, or the line on which it was rethrown. A call still running when the error was
	// logged reads `X:Awake()` instead.
	unwoundFrame = regexp.MustCompile(`^(?:[^(]+ \(.*\) \(at .+:\d+\)|Rethrow as .+)$`)
)

// The calls through which the chainloader creates a plugin, as they stand in a Unity stack trace.
const (
	addPluginFrame   = "UnityEngine.GameObject:AddComponent(Type)"
	chainloaderFrame = "BepInEx.Bootstrap.Chainloader:Start()"
)

// errorCollector gathers a run's errors a line at a time. Untagged lines continue the open
// error until a tagged or blank line.
type errorCollector struct {
	errors []LoaderError
	// seen maps an error's signature to its place in errors, to count a repeat there.
	seen map[string]int
	// current is the error still taking lines, or nil.
	current *LoaderError
	// loading is the plugin whose load the chainloader announced last, or nil outside its run.
	loading *LoadedPlugin
	// above is the two lines before the current one in the open error, the nearest last.
	above [2]string
	// crashed is every plugin whose load an exception ended.
	crashed []CrashedPlugin
	// afterTag is whether the previous line was tagged, so an untagged exception on this one is
	// that message's own detail rather than an error standing alone.
	afterTag bool
}

// add takes one line of the log. A tagged error opens an error. An untagged exception opens
// one too, unless it continues an open error or sits right under another tagged message, such
// as a warning that logged a handled exception. Any other tagged line, or a blank one, closes
// the open error.
func (c *errorCollector) add(line string) {
	line = strings.TrimSpace(gameTimestamp.ReplaceAllLiteralString(line, ""))
	afterTag := c.afterTag
	c.afterTag = strings.HasPrefix(line, "[")
	switch {
	case errorTag.MatchString(line) ||
		(c.current == nil && !afterTag && exceptionHeadline.MatchString(line)):
		c.finish()
		c.current = &LoaderError{Line: bounded(withoutTimestamp(line)), Detail: []string{}, Count: 1}
		c.above = [2]string{}
		c.current.take(line)
	case c.afterTag || line == "":
		c.finish()
	case c.current != nil:
		if len(c.current.Detail) < maxErrorDetail {
			c.current.Detail = append(c.current.Detail, bounded(line))
		}
		if m := frameRoot.FindStringSubmatch(line); m != nil && len(c.current.frames) < maxErrorKeys {
			c.current.frames = append(c.current.frames, m[1])
		}
		c.current.take(line)
		c.noteCrash(line)
		c.above = [2]string{c.above[1], line}
	}
}

// noteCrash records the plugin being loaded as crashed when line completes the end of a stack
// whose exception unwound all the way to the chainloader. One the plugin caught, or that ended
// only something the plugin was creating, has a call of the plugin's own there. Each plugin is
// recorded once per exception type.
func (c *errorCollector) noteCrash(line string) {
	if c.loading == nil || line != chainloaderFrame || c.above[1] != addPluginFrame ||
		!unwoundFrame.MatchString(c.above[0]) {
		return
	}
	crash := CrashedPlugin{LoadedPlugin: *c.loading, Reason: failureReason(c.current.Line)}
	if m := exceptionType.FindStringSubmatch(crash.Reason); m != nil {
		crash.Type = m[1]
	}
	for _, seen := range c.crashed {
		if seen.LoadedPlugin == crash.LoadedPlugin && seen.Type == crash.Type {
			return
		}
	}
	c.crashed = append(c.crashed, crash)
}

// take records the assembly and plugin folder names a line holds.
func (e *LoaderError) take(line string) {
	for _, m := range assemblyName.FindAllStringSubmatch(line, -1) {
		e.addName(m[1])
	}
	for _, m := range pluginFolder.FindAllStringSubmatch(line, -1) {
		e.addName(m[1])
		if _, name, ok := strings.Cut(m[1], "-"); ok {
			e.addName(name)
		}
	}
}

func (e *LoaderError) addName(name string) {
	if len(e.names) < maxErrorKeys {
		e.names = append(e.names, name)
	}
}

// finish closes the current error: a repeat of one already kept is counted there, a new one is
// kept while there is room.
func (c *errorCollector) finish() {
	e := c.current
	c.current = nil
	if e == nil {
		return
	}
	// Every match key is part of the signature, so two errors that differ only past the shown
	// detail stay apart.
	signature := strings.Join([]string{
		e.Line, strings.Join(e.Detail, "\n"), strings.Join(e.frames, "\n"), strings.Join(e.names, "\n"),
	}, "\x00")
	if i, ok := c.seen[signature]; ok {
		c.errors[i].Count++
		return
	}
	if len(c.errors) >= maxLoaderErrors {
		return
	}
	if c.seen == nil {
		c.seen = map[string]int{}
	}
	c.seen[signature] = len(c.errors)
	c.errors = append(c.errors, *e)
}

// observe takes one line of the log with what the patterns made of it. Errors are kept for the
// whole run, after the chainloader finished as well; a count line starts a new run. A plugin
// failure is already in PluginLoad.Failed, so it is not kept twice. inRun is whether the
// chainloader is still loading plugins, since a loading line after that is a mod's own output.
func (c *errorCollector) observe(line string, ev LogEvent, matched, inRun bool) {
	switch {
	case matched && ev.Kind == EventPluginCount:
		*c = errorCollector{afterTag: true}
	case matched && (ev.Kind == EventPluginFailed || ev.Kind == EventPluginSkipped):
		c.finish()
		c.afterTag = true
	default:
		c.add(line)
	}
	switch {
	case !inRun:
		c.loading = nil
	case matched && ev.Kind == EventPluginLoading:
		plugin := parseLoadedPlugin(ev.Groups[1])
		c.loading = &plugin
	}
}

// result is every error the run kept, the last one closed.
func (c *errorCollector) result() []LoaderError {
	c.finish()
	return c.errors
}

// ErrorsByMod assigns this run's errors to the installed packages they name. manifests maps each
// package's full name to the paths its manifest placed. An error goes to the package behind its
// most telling key: the logger that wrote it, the first stack frame that belongs to a package, a
// plugin folder or assembly it names, then any dotted name in its message. A frame outranks an
// assembly because "could not load type from assembly X" names the assembly that lacks the type,
// not the code that asked for it. An error naming no package is left out, as is one that names
// only a package with no plugin of its own.
//
// ponytail: matching is by name, so a frame from a library several mods bundle (PieceManager,
// ServerSync) names none of them, and a library that is a package of its own (Jotunn,
// YamlDotNet) is named for errors its callers caused; resolve frames to assemblies if that misleads.
func (l *PluginLoad) ErrorsByMod(manifests map[string][]string) map[string][]LoaderError {
	if l == nil || len(l.Errors) == 0 {
		return nil
	}
	owners := aliasOwners(manifests)
	out := map[string][]LoaderError{}
	for _, e := range l.Errors {
		for _, key := range errorKeys(&e) {
			if owner := owners[key]; owner != "" {
				out[owner] = append(out[owner], e)
				break
			}
		}
	}
	return out
}

// aliasOwners maps each alias of a plugin package to that package's full name. An alias two
// packages share maps to "", since it cannot say which of them an error means.
func aliasOwners(manifests map[string][]string) map[string]string {
	owners := map[string]string{}
	for fullName, paths := range manifests {
		if !IsPlugin(paths) {
			continue
		}
		for alias := range pluginAliases(fullName, paths) {
			if alias == "" {
				continue
			}
			if prev, seen := owners[alias]; seen && prev != fullName {
				owners[alias] = ""
				continue
			}
			owners[alias] = fullName
		}
	}
	return owners
}

// errorKeys lists the names an error mentions that could be a package's alias, most telling
// first, each normalised as pluginAliases normalises.
func errorKeys(e *LoaderError) []string {
	var keys []string
	add := func(s string) {
		if k := normalisePluginName(s); k != "" {
			keys = append(keys, k)
		}
	}
	message := e.Line
	if m := errorTag.FindStringSubmatchIndex(e.Line); m != nil {
		source := e.Line[m[2]:m[3]]
		add(source)
		add(firstSegment(source))
		message = e.Line[m[1]:]
	}
	for _, f := range e.frames {
		add(f)
	}
	for _, n := range e.names {
		add(n)
	}
	for _, m := range dottedRoot.FindAllStringSubmatch(message, -1) {
		add(m[1])
	}
	return keys
}

// withoutTimestamp drops the game's timestamp from just after a tag, as Unity Log lines carry
// it, so the same error logged a second apart is one error repeated.
func withoutTimestamp(line string) string {
	m := errorTag.FindStringIndex(line)
	if m == nil {
		return line
	}
	rest := strings.TrimLeft(line[m[1]:], " ")
	return line[:m[1]] + " " + gameTimestamp.ReplaceAllLiteralString(rest, "")
}

// firstSegment is s up to its first dot, colon or space: `Jotunn.Managers.GUIManager` is
// `Jotunn`.
func firstSegment(s string) string {
	if i := strings.IndexAny(s, ".: "); i >= 0 {
		return s[:i]
	}
	return s
}
