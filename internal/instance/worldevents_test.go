package instance

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

// worldLog reads the captured boot testdata/worlds/name.
func worldLog(t *testing.T, name string) string {
	t.Helper()
	log, err := os.ReadFile(filepath.Join("testdata", "worlds", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(log)
}

// TestABootSaysWhetherTheSavedWorldLoaded asserts every captured boot matches exactly one of the two
// world lines, before its save.
func TestABootSaysWhetherTheSavedWorldLoaded(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]EventKind{
		"loaded.log":             EventWorldLoaded,
		"loaded-upgrade.log":     EventWorldLoaded,
		"loaded-pre-1.0.log":     EventWorldLoaded,
		"first-start.log":        EventWorldMissing,
		"unreadable.log":         EventWorldMissing,
		"unreadable-pre-1.0.log": EventWorldMissing,
		"set-aside.log":          EventWorldMissing,
		"upgrade-set-aside.log":  EventWorldMissing,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got []EventKind
			for text := range strings.Lines(worldLog(t, name)) {
				ev, ok := DefaultPatterns.Match(strings.TrimSuffix(text, "\n"))
				if ok && slices.Contains([]EventKind{EventWorldLoaded, EventWorldMissing, EventSaveComplete}, ev.Kind) {
					got = append(got, ev.Kind)
				}
			}
			if !slices.Equal(got, []EventKind{want, EventSaveComplete}) {
				t.Errorf("world events = %v, want %s and then the save", got, want)
			}
		})
	}
}

// TestWorldLinesMatchInEveryForm asserts the world lines are recognised as the loader copies them too,
// and that lines which only look like them are not.
func TestWorldLinesMatchInEveryForm(t *testing.T) {
	t.Parallel()
	const none = EventKind("")
	for _, tt := range []struct {
		line string
		want EventKind
	}{
		{"ZDOMan.LoadChunks done [22ms]", EventWorldLoaded},
		{"[Info   : Unity Log] 12/26/2026 18:37:48: ZDOMan.LoadChunks done [2,293ms]", EventWorldLoaded},
		{"09/08/2026 08:27:12: Connecting Portals, Spawners & ZSyncTransforms", EventWorldLoaded},
		{"  missing /opt/valheim/worlds/worlds_local/World.db", EventWorldMissing},
		{"12/23/2026 22:21:21:   missing /opt/valheim/worlds/worlds_local/My World/_main.406.db2", EventWorldMissing},
		{
			"[Info   : Unity Log] 12/23/2026 22:14:15:   missing /opt/valheim/worlds/worlds_local/World.db",
			EventWorldMissing,
		},
		{"12/23/2026 22:14:19: ZDOMan.LoadChunks => Loading ZDOs done [2,373ms]", none},
		{"12/23/2026 22:14:16: ZDOMan.LoadChunks - Starting to load 440,718 zdos from 42 Chunks.", none},
		{"12/26/2026 20:03:11: ZDOMan.Load - Starting to load 81 zdos. SessionID: -29797875, WorldVersion: 37", none},
		{"12/26/2026 20:03:11: ZDOMan.Load :: Loading ZDOs done [5ms]", none},
		{"09/08/2026 08:27:12: Loading 81 zdos, my sessionID: 515335857, data version: 37", none},
		{"12/23/2026 22:14:19: ZDOMan.LoadChunks => Connecting Portals done [11ms]", none},
		{"12/23/2026 22:14:11: Missing audio clip in music respawn", none},
		{"  missing /opt/valheim/server/BepInEx/config/World.db", none},
		{"  missing /opt/valheim/worlds/worlds_local/World.fwl", none},
	} {
		if ev, _ := DefaultPatterns.Match(tt.line); ev.Kind != tt.want {
			t.Errorf("Match(%q) = %q, want %q", tt.line, ev.Kind, tt.want)
		}
	}
}

// TestAMissingWorldIsReadWhateverItsName asserts the line of a missing world named like a control line is
// not taken for that line.
func TestAMissingWorldIsReadWhateverItsName(t *testing.T) {
	t.Parallel()
	const line = "  missing /opt/valheim/worlds/worlds_local/World save writing finished.db"
	if ev, _ := DefaultPatterns.Match(line); ev.Kind != EventWorldMissing {
		t.Errorf("Match(%q) = %q, want %q", line, ev.Kind, EventWorldMissing)
	}
}

// TestTheReaderReportsWorldEvents asserts the hook gets the world's line and the first finished save of
// each boot with the time they were logged, and nothing twice or from an earlier boot of the same container.
func TestTheReaderReportsWorldEvents(t *testing.T) {
	t.Parallel()
	boot := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	r := readingBoot(boot)
	var got []WorldEvent
	r.onWorld = func(ev WorldEvent) { got = append(got, ev) }

	logAt(r, boot.Add(-time.Hour), "ZDOMan.LoadChunks done [22ms]")
	logAt(r, boot.Add(time.Minute), "  missing /opt/valheim/worlds/worlds_local/World.db")
	logAt(r, boot.Add(2*time.Minute), "Game server connected")
	logAt(r, boot.Add(30*time.Minute), saveLine)
	logAt(r, boot.Add(time.Hour), saveLine)
	logAt(r, boot.Add(time.Minute), "  missing /opt/valheim/worlds/worlds_local/World.db")
	again := boot.Add(2 * time.Hour)
	r.bootAt = again
	r.syncBoot(again)
	logAt(r, again.Add(time.Minute), "ZDOMan.LoadChunks done [22ms]")

	want := []WorldEvent{
		{Kind: EventWorldMissing, At: boot.Add(time.Minute)},
		{Kind: EventSaveComplete, At: boot.Add(30 * time.Minute)},
		{Kind: EventWorldLoaded, At: again.Add(time.Minute)},
	}
	if !slices.Equal(got, want) {
		t.Errorf("world events = %v, want %v", got, want)
	}
}

// TestStreamsNameTheServerOfAWorldEvent asserts the registry's hook says which server logged the line.
func TestStreamsNameTheServerOfAWorldEvent(t *testing.T) {
	t.Parallel()
	rt := runtime.NewFake()
	rt.OnStart = func(c *runtime.FakeContainer) { c.Stdout(worldLog(t, "loaded.log")) }
	type report struct {
		instanceID string
		kind       EventKind
	}
	reports := make(chan report, 2)
	streams := NewStreams(rt, DefaultPatterns, StreamHooks{
		OnWorld: func(id string, ev WorldEvent) { reports <- report{id, ev.Kind} },
	})
	defer streams.Shutdown()
	id := labelledContainer(t, rt)
	startContainer(t, rt, id)
	streams.Open("inst-a", id)

	for _, want := range []report{{"inst-a", EventWorldLoaded}, {"inst-a", EventSaveComplete}} {
		select {
		case got := <-reports:
			if got != want {
				t.Errorf("report = %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no report of %v", want)
		}
	}
}

// TestAReaderSaysWhetherTheWorldLoaded asserts a reader knows nothing of the world until this boot logs a line
// about it, that a missing world wins over a line that says it loaded, and that the next boot starts over.
func TestAReaderSaysWhetherTheWorldLoaded(t *testing.T) {
	t.Parallel()
	const (
		loaded  = "12/26/2026 18:37:48: ZDOMan.LoadChunks done [22ms]"
		missing = "  missing /opt/valheim/worlds/worlds_local/World.db"
		unknown = "unknown"
	)
	boot := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	world := func(r *Reader) string {
		got := r.WorldLoaded()
		if got == nil {
			return unknown
		}
		return strconv.FormatBool(*got)
	}
	for name, tt := range map[string]struct {
		lines []string
		want  string
	}{
		"nothing about the world": {[]string{saveLine, connectionsLine}, unknown},
		"loaded":                  {[]string{loaded, saveLine}, "true"},
		"missing":                 {[]string{missing, saveLine}, "false"},
		"both":                    {[]string{loaded, missing}, "false"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := readingBoot(boot)
			logAt(r, boot.Add(-time.Minute), loaded)
			if got := world(r); got != unknown {
				t.Errorf("before this boot said anything: %s, want %s", got, unknown)
			}
			for _, line := range tt.lines {
				logAt(r, boot.Add(time.Minute), line)
			}
			if got := world(r); got != tt.want {
				t.Errorf("WorldLoaded = %s, want %s", got, tt.want)
			}
			r.bootAt = boot.Add(time.Hour)
			r.syncBoot(r.bootAt)
			if got := world(r); got != unknown {
				t.Errorf("after the next boot began: %s, want %s", got, unknown)
			}
		})
	}
}
