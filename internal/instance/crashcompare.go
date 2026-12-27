package instance

import (
	"errors"
	"fmt"
	"os"
)

// keptPluginLog is the loader log of the server an update-test copy was made from, as it stood
// then. It is outside server/, which a game update on the copy replaces.
const keptPluginLog = "logs/loader-before-test.log"

// KeepPluginLog moves the loader log a copy brought from its server out of the way of the copy's
// own, for ReadKeptPluginLoad. A missing log is not an error.
func KeepPluginLog(dataDir string) error {
	if err := EnsureInstanceDirs(dataDir); err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return fmt.Errorf("open instance: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.Rename(bepinexLog, keptPluginLog); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("keep %s: %w", bepinexLog, err)
	}
	return nil
}

// ReadKeptPluginLoad reads the run KeepPluginLog kept, as ReadPluginLoad reads a server's own.
func ReadKeptPluginLoad(dataDir string, patterns PatternSet) (*PluginLoad, error) {
	return readPluginLoad(dataDir, keptPluginLog, patterns)
}

// CrashBefore is what an earlier run said about a plugin that crashed in a later one.
type CrashBefore string

const (
	// CrashBeforeLoaded is a plugin the earlier run loaded without this crash, though it may have
	// crashed there with another exception.
	CrashBeforeLoaded CrashBefore = "loaded"
	// CrashBeforeCrashed is a plugin that crashed the same way in the earlier run.
	CrashBeforeCrashed CrashBefore = "crashed"
	// CrashBeforeUnknown is a plugin the earlier run refused or was not seen to finish loading, or
	// there was no such run.
	CrashBeforeUnknown CrashBefore = "unknown"
)

// ComparedCrash is a crash with what an earlier run said about the same plugin.
type ComparedCrash struct {
	CrashedPlugin
	Before CrashBefore
}

// CompareCrashes sets this run's crashes against the run before, which may be nil. Two crashes are
// the same when the plugin's name and the exception's type are: stack traces change with every
// rebuilt assembly, and an update changes the version.
func (l *PluginLoad) CompareCrashes(before *PluginLoad) []ComparedCrash {
	if l == nil || len(l.Crashed) == 0 {
		return nil
	}
	type crash struct{ name, exception string }
	loaded, crashed := map[string]bool{}, map[crash]bool{}
	if before != nil {
		loaded = before.finishedLoading()
		for _, c := range before.Crashed {
			crashed[crash{c.Name, c.Type}] = true
		}
	}
	out := make([]ComparedCrash, 0, len(l.Crashed))
	for _, c := range l.Crashed {
		was := CrashBeforeUnknown
		switch {
		case crashed[crash{c.Name, c.Type}]:
			was = CrashBeforeCrashed
		case loaded[c.Name]:
			was = CrashBeforeLoaded
		}
		out = append(out, ComparedCrash{CrashedPlugin: c, Before: was})
	}
	return out
}

// finishedLoading is the names of the plugins the loader got past: announced, not refused, and not
// the one a log that breaks off ends with.
func (l *PluginLoad) finishedLoading() map[string]bool {
	announced := l.Plugins
	if !l.Complete && len(announced) > 0 {
		announced = announced[:len(announced)-1]
	}
	names := make(map[string]bool, len(announced))
	for _, p := range announced {
		names[p.Name] = true
	}
	for _, f := range l.Failed {
		delete(names, f.Name)
	}
	return names
}
