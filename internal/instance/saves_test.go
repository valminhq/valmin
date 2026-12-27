package instance

import (
	"slices"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

// saveLine is the line the game writes once a world save is complete.
const saveLine = "World save writing finished"

// readingBoot returns a reader following a boot that began at boot, whose stream opened with it.
func readingBoot(boot time.Time, args ...string) *Reader {
	r := newReader(DefaultPatterns)
	r.bootAt = boot
	r.syncBoot(boot)
	r.latch().setSaveInterval(saveInterval(&runtime.Container{Spec: runtime.ContainerSpec{Cmd: args}}))
	r.streamOpened(boot)
	return r
}

// logAt appends text to r stamped at.
func logAt(r *Reader, at time.Time, text string) {
	r.append(Line{Stream: StreamStdout, TS: at, Text: text})
}

// health is what r says about its server's saves at now.
func health(r *Reader, now time.Time) SaveHealth {
	p := r.Pulse()
	return p.Saves(now)
}

// TestSavesAreOverdueAfterTwoMissedSaves asserts how many status lines without a finished save it
// takes for each save interval, counted from the start and again from each save, and that a save
// which only began does not count.
func TestSavesAreOverdueAfterTwoMissedSaves(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"the default interval", nil, 7},
		{"an hour", []string{"-saveinterval", "3600"}, 13},
		{"two minutes", []string{"-saveinterval", "120"}, 2},
		{"not a number", []string{"-saveinterval", "often"}, 7},
		{"zero", []string{"-saveinterval", "0"}, 7},
		{"zero beside another", []string{"-saveinterval", "120", "-saveinterval", "0"}, 7},
		{"no value", []string{"-saveinterval"}, 7},
		{"the longest of two", []string{"-saveinterval", "3600", "-saveinterval", "120"}, 13},
		{"the longest of two, one unreadable", []string{"-saveinterval", "120", "-saveinterval", "x"}, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			r := readingBoot(at, tc.args...)
			for _, from := range []string{"the start", "a save"} {
				for n := 1; n <= tc.want; n++ {
					at = at.Add(10 * time.Minute)
					logAt(r, at, "World save writing starting")
					logAt(r, at, connectionsLine)
					want := SavesOnTime
					if n == tc.want {
						want = SavesOverdue
					}
					if got := health(r, at.Add(time.Second)); got != want {
						t.Fatalf("after %d status lines since %s: %v, want %v", n, from, got, want)
					}
				}
				logAt(r, at.Add(time.Minute), saveLine)
				if got := health(r, at.Add(2*time.Minute)); got != SavesOnTime {
					t.Fatalf("after a finished save: %v, want on time", got)
				}
			}
		})
	}
}

// TestRereadLinesDoNotMoveTheSaveCount asserts lines read again after the stream reopens neither
// count a status line twice nor take an old save for a new one, and that a new boot starts over.
func TestRereadLinesDoNotMoveTheSaveCount(t *testing.T) {
	t.Parallel()
	boot := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	r := readingBoot(boot)
	replay := func() {
		logAt(r, boot.Add(30*time.Minute), saveLine)
		for n := 4; n <= 9; n++ {
			logAt(r, boot.Add(time.Duration(n)*10*time.Minute), connectionsLine)
		}
	}
	replay()
	replay()
	p := r.Pulse()
	if p.BeatsSinceSave != 6 || !p.Saved.Equal(boot.Add(30*time.Minute)) {
		t.Fatalf("after reading the lines twice: %d status lines since the save at %v, want 6 since 10:30",
			p.BeatsSinceSave, p.Saved)
	}
	if at := r.LastSaved(); at == nil || !at.Equal(p.Saved) {
		t.Errorf("LastSaved = %v, want %v", at, p.Saved)
	}

	r.bootAt = boot.Add(3 * time.Hour)
	r.syncBoot(r.bootAt)
	if p := r.Pulse(); p.BeatsSinceSave != 0 || !p.Saved.IsZero() || r.LastSaved() != nil {
		t.Errorf("a new boot starts with %+v, want no save and no lines", p)
	}
}

// TestSavesAreUnknownWhileTheLogIsNotReadUpToDate asserts nothing is said about saves without an
// open stream, or in the first minute of one, however many status lines were counted.
func TestSavesAreUnknownWhileTheLogIsNotReadUpToDate(t *testing.T) {
	t.Parallel()
	opened := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	overdue := Pulse{BeatsSinceSave: 7, SaveInterval: 30 * time.Minute}
	reading := overdue
	reading.Open = opened
	for _, tc := range []struct {
		name  string
		pulse Pulse
		now   time.Time
		want  SaveHealth
	}{
		{"no stream", overdue, opened.Add(time.Hour), SavesUnknown},
		{"just opened", reading, opened.Add(59 * time.Second), SavesUnknown},
		{"open for a minute", reading, opened.Add(time.Minute), SavesOverdue},
	} {
		if got := tc.pulse.Saves(tc.now); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestAReaderTakesTheSaveIntervalAndCountFromTheRunningContainer asserts a reader started on a
// server that has been up for a while, as after a daemon restart, recovers both from its container.
func TestAReaderTakesTheSaveIntervalAndCountFromTheRunningContainer(t *testing.T) {
	t.Parallel()
	rt := runtime.NewFake()
	rt.OnStart = func(c *runtime.FakeContainer) {
		c.Stdout(saveLine + "\n")
		c.Stdout(connectionsLine + "\n")
		c.Stdout(connectionsLine + "\n")
	}
	id := labelledContainer(t, rt, "-saveinterval", "3600")
	startContainer(t, rt, id)
	streams := NewStreams(rt, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()
	r := streams.Open("inst-a", id)

	var p Pulse
	for deadline := time.Now().Add(5 * time.Second); p.BeatsSinceSave != 2 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
		p = r.Pulse()
	}
	if p.BeatsSinceSave != 2 || p.SaveInterval != time.Hour || p.Saved.IsZero() {
		t.Errorf("Pulse = %+v, want a save, two status lines after it and an hour's interval", p)
	}
}

// TestLinesBeforeTheStartAreTheLastBoots asserts the save and the status line a server logged just before it was
// started again count for nothing in the new boot, though the reader allows for a little disagreement between clocks.
func TestLinesBeforeTheStartAreTheLastBoots(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	var got []WorldEvent
	r := readingBoot(bootOf(&runtime.Container{StartedAt: started}))
	r.onWorld = func(ev WorldEvent) { got = append(got, ev) }

	logAt(r, started.Add(-400*time.Millisecond), connectionsLine)
	logAt(r, started.Add(-300*time.Millisecond), saveLine)
	if p := r.Pulse(); !p.Beat.IsZero() || !p.Saved.IsZero() || p.BeatsSinceSave != 0 || len(got) != 0 {
		t.Errorf("the lines before the start left %+v and %v, want nothing", p, got)
	}
	beat, save := started.Add(time.Minute), started.Add(2*time.Minute)
	logAt(r, beat, connectionsLine)
	logAt(r, save, saveLine)
	if p := r.Pulse(); !p.Beat.Equal(beat) || !p.Saved.Equal(save) {
		t.Errorf("status line at %v and save at %v, want %v and %v", p.Beat, p.Saved, beat, save)
	}
	if want := []WorldEvent{{Kind: EventSaveComplete, At: save}}; !slices.Equal(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}
