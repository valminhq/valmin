package instance

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/valminhq/valmin/internal/runtime"
)

func line(text string) Line { return Line{Stream: StreamStdout, Text: text} }

func TestRingIsBoundedByLinesAndBytes(t *testing.T) {
	t.Run("lines", func(t *testing.T) {
		r := &Ring{}
		for i := range RingLines + 500 {
			r.Append(line(fmt.Sprintf("line %d", i)))
		}
		_, recent := r.Replay()
		if len(recent) != RingLines {
			t.Errorf("ring holds %d lines, want %d", len(recent), RingLines)
		}
		if recent[0].Seq != 501 {
			t.Errorf("oldest surviving line has seq %d, want 501", recent[0].Seq)
		}
	})

	// A line count alone is not a memory bound when one mod can log a megabyte, which is
	// why the byte bound exists at all (14 §4.2).
	t.Run("bytes", func(t *testing.T) {
		r := &Ring{}
		fat := strings.Repeat("x", MaxLineBytes)
		for range 400 { // 400 × 8 KiB = 3.2 MiB, far inside RingLines
			r.Append(line(fat))
		}
		_, recent := r.Replay()
		if len(recent) >= RingLines {
			t.Fatalf("the line bound was the only one applied: %d lines held", len(recent))
		}
		if total := len(recent) * MaxLineBytes; total > RingBytes+MaxLineBytes {
			t.Errorf("ring holds %d bytes, want at most %d", total, RingBytes)
		}
	})
}

// TestStartupSegmentSurvivesRotation is G8. On a busy server the boot lines are gone within
// minutes and they are the ones that explain a failed boot, so an operator opening the
// console at lunchtime must still be able to reach them.
func TestStartupSegmentSurvivesRotation(t *testing.T) {
	r := newReader(DefaultPatterns)
	r.append(line("[Message:   BepInEx] BepInEx 5.4.23.3 - valheim_server"))
	r.append(line("[Info   :   BepInEx] 1 plugin to load"))
	r.append(line("[Info   :   BepInEx] Loading [Jotunn 2.29.2]"))
	// Readiness seals the segment: everything after this is the running server, not the boot.
	r.append(line("08/20/2026 08:17:58: Game server connected"))

	for i := range 5000 {
		r.append(line(fmt.Sprintf("noise %d", i)))
	}

	startup, recent := r.Ring.Replay()
	if len(startup) != 4 {
		t.Fatalf("startup segment holds %d lines, want 4: %+v", len(startup), startup)
	}
	if !strings.Contains(startup[2].Text, "Jotunn") {
		t.Errorf("the mods-loaded line is not in the startup segment: %+v", startup)
	}
	if strings.Contains(recent[0].Text, "BepInEx") {
		t.Errorf("the ring did not rotate; this test proves nothing")
	}
}

// TestStartupSegmentIsCappedWithoutAReadinessLine: a vanilla server logs no chainloader
// sequence and a server that never comes up logs no readiness line, so the seal cannot
// depend on either arriving.
func TestStartupSegmentIsCappedWithoutAReadinessLine(t *testing.T) {
	r := &Ring{}
	for i := range StartupLines * 3 {
		r.Append(line(fmt.Sprintf("line %d", i)))
	}
	startup, _ := r.Replay()
	if len(startup) != StartupLines {
		t.Errorf("startup segment grew to %d lines, want it capped at %d", len(startup), StartupLines)
	}
}

// TestSubscriberSeesResetAndSeq: seq is what lets a subscriber notice its own dropped
// messages without comparing content, and the reset entry is what tells it to clear the view
// rather than splice (14 §4.2).
func TestSubscriberSeesResetAndSeq(t *testing.T) {
	r := newReader(DefaultPatterns)
	entries := make(chan Entry, 8)
	cancel := r.Subscribe(func(e Entry) { entries <- e })
	defer cancel()

	r.append(line("first"))
	r.append(line("second"))
	r.reset()

	var got []Entry
	for range 3 {
		select {
		case e := <-entries:
			got = append(got, e)
		case <-time.After(time.Second):
			t.Fatal("subscriber received nothing")
		}
	}
	if got[0].Seq != 1 || got[1].Seq != 2 {
		t.Errorf("sequence numbers are %d, %d; want 1, 2", got[0].Seq, got[1].Seq)
	}
	if !got[2].Reset {
		t.Errorf("the third message is not a stream.reset: %+v", got[2])
	}
	// Sequence numbers do not reset when the stream does.
	r.append(line("third"))
	if e := <-entries; e.Seq != 3 {
		t.Errorf("seq restarted at %d after a reset", e.Seq)
	}
}

func TestLogsOpenReadsAndCloseKeepsTheBuffer(t *testing.T) {
	fake := runtime.NewFake()
	id, err := fake.Create(t.Context(), &runtime.ContainerSpec{User: containerUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	fake.Get(id).Stdout("Game server connected\nready to play\n")

	streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()
	r := streams.Open("inst-a", id)
	waitFor(t, func() bool { _, recent := r.Ring.Replay(); return len(recent) == 2 })

	// 14 §8: stopping keeps the ring. The console of a stopped server is the most useful
	// moment it has — it is where the reason it stopped is written.
	streams.Close("inst-a")
	if _, recent := streams.Reader("inst-a").Ring.Replay(); len(recent) != 2 {
		t.Errorf("the ring buffer was discarded when the reader stopped")
	}
}

// TestReaderStopsWhenTheContainerIsGone: a stream that ended because the server exited is
// not a stream to re-open, or the reader emits a reset every couple of seconds until the
// next reconcile pass notices.
func TestReaderStopsWhenTheContainerIsGone(t *testing.T) {
	fake := runtime.NewFake()
	id, err := fake.Create(t.Context(), &runtime.ContainerSpec{User: containerUser})
	if err != nil {
		t.Fatal(err)
	}
	fake.Get(id).Stdout("Game - OnApplicationQuit\nWorld save writing finished\n")
	fake.Get(id).Exit(0)

	streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()
	r := streams.Open("inst-a", id)
	waitFor(t, func() bool { return r.loop.running() == "" })

	if _, recent := r.Ring.Replay(); len(recent) != 2 {
		t.Errorf("the exited container's last words were not kept: %+v", recent)
	}
}

// TestJoinCodeLatchesAndClearsPerContainer is Q25. Whether the session line repeats is
// unmeasured, so the reader latches the code rather than leaving callers to find it in a ring
// that has since rotated; a new container drops it, because a previous boot's code sends a
// friend to a session that no longer exists.
func TestJoinCodeLatchesAndClearsPerContainer(t *testing.T) {
	fake := runtime.NewFake()
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()

	// The measured line, cut before its trailing player count: this file is scanned for that
	// literal (Q7) and the pattern does not read it.
	first := runContainer(t, fake, `Session "ese" with join code 793106 and IP 1.2.3.4:2456 is active`+"\n")
	r := streams.Open("inst-a", first)
	waitFor(t, func() bool { return r.JoinCode() == "793106" })

	for i := range 5000 {
		r.append(line(fmt.Sprintf("noise %d", i)))
	}
	if got := r.JoinCode(); got != "793106" {
		t.Errorf("the code was lost when the ring rotated: %q", got)
	}

	streams.Open("inst-a", runContainer(t, fake, "Game server connected\n"))
	if got := r.JoinCode(); got != "" {
		t.Errorf("a new container kept the previous session's code %q", got)
	}
}

// TestJoinCodeClearsWhenTheStreamCloses is the other half of Q25's latch: a code names a live
// session, so a server nobody is reading a log for has none. The announcement carries the
// clear, since a panel that only re-read the code on a page load would leave an ended
// session's code on screen.
func TestJoinCodeClearsWhenTheStreamCloses(t *testing.T) {
	fake := runtime.NewFake()
	var announced []string
	var mu sync.Mutex
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{OnJoinCode: func(instanceID string, s JoinSession) {
		mu.Lock()
		defer mu.Unlock()
		announced = append(announced, instanceID+"="+s.Code)
	}})
	defer streams.Shutdown()

	id := runContainer(t, fake, `Session "ese" with join code 793106 and IP 1.2.3.4:2456 is active`+"\n")
	r := streams.Open("inst-a", id)
	waitFor(t, func() bool { return r.JoinCode() == "793106" })

	streams.Close("inst-a")
	if got := r.JoinCode(); got != "" {
		t.Errorf("a stopped server kept the code %q of the session it no longer runs", got)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"inst-a=793106", "inst-a="}
	if !slices.Equal(announced, want) {
		t.Errorf("announced %q, want %q", announced, want)
	}
}

// sessionLine is the measured session line with address in the place the game prints its own.
func sessionLine(address string) string {
	return `Session "a and IP b" with join code 793106 and IP ` + address + ` is active with 0 player(s)`
}

// TestJoinSessionReadsTheAddressTheGameRegistered asserts that a session line without a usable
// address is told apart from one that has an address in any form it could take.
func TestJoinSessionReadsTheAddressTheGameRegistered(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		missing       bool
	}{
		{"measured IPv4 and port", "203.0.113.10:2471", false},
		{"IPv4 alone", "203.0.113.10", false},
		{"IPv6 and port", "[2001:db8::1]:2456", false},
		{"IPv6 in brackets", "[2001:db8::1]", false},
		{"IPv6 alone", "2001:db8::1", false},
		{"IPv6 and port without brackets", "2001:db8:0:0:0:0:0:1:24560", false},
		{"text reported by other server owners", "<RESOLVING>", true},
		{"blank", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReader(DefaultPatterns)
			r.append(line(sessionLine(tc.address)))
			want := JoinSession{Code: "793106", AddressMissing: tc.missing}
			if got := r.JoinSession(); got != want {
				t.Errorf("session after address %q = %+v, want %+v", tc.address, got, want)
			}
		})
	}
}

// TestAnOverriddenSessionLineWithoutAnAddressPartIsNotAWarning asserts that a line an operator's
// own pattern matched says nothing about the address when it has no part for one.
func TestAnOverriddenSessionLineWithoutAnAddressPartIsNotAWarning(t *testing.T) {
	patterns, err := DefaultPatterns.WithOverrides(map[string]string{"crossplay_session": `lobby code (\d+)`})
	if err != nil {
		t.Fatal(err)
	}
	r := newReader(patterns)
	r.append(line("lobby code 793106"))
	if got, want := r.JoinSession(), (JoinSession{Code: "793106"}); got != want {
		t.Errorf("session = %+v, want %+v", got, want)
	}
}

// TestJoinSessionFollowsTheNewestLine asserts that a later line with an address clears the
// warning, and that the change is announced although the code stays the same.
func TestJoinSessionFollowsTheNewestLine(t *testing.T) {
	r := newReader(DefaultPatterns)
	var announced []JoinSession
	r.onJoinCode = func(s JoinSession) { announced = append(announced, s) }

	r.append(line(sessionLine("<RESOLVING>")))
	r.append(line(sessionLine("<RESOLVING>")))
	r.append(line(sessionLine("203.0.113.10:2471")))

	want := []JoinSession{{Code: "793106", AddressMissing: true}, {Code: "793106"}}
	if !slices.Equal(announced, want) {
		t.Errorf("announced %+v, want %+v", announced, want)
	}
}

// TestJoinSessionEndsWithItsBoot asserts that a container Docker started again drops the session
// of its earlier boot, and that a line of that boot read late does not bring it back.
func TestJoinSessionEndsWithItsBoot(t *testing.T) {
	r := newReader(DefaultPatterns)
	first := time.Now()
	r.bootAt = first
	r.syncBoot(first)
	r.append(Line{TS: first.Add(time.Second), Text: sessionLine("203.0.113.10:2471")})
	r.syncBoot(first)
	if got := r.JoinCode(); got != "793106" {
		t.Fatalf("the code is %q after re-reading the same boot, want 793106", got)
	}

	next := first.Add(time.Minute)
	r.bootAt = next
	r.syncBoot(next)
	if got := r.JoinSession(); got != (JoinSession{}) {
		t.Errorf("the new boot kept the session %+v", got)
	}
	r.append(Line{TS: first.Add(2 * time.Second), Text: sessionLine("203.0.113.10:2471")})
	if got := r.JoinSession(); got != (JoinSession{}) {
		t.Errorf("a line of the earlier boot brought back the session %+v", got)
	}
}

// TestTheReaderAnnouncesEveryAccountTheLogNames. Both measured grammars reach the recorder:
// the history entry, which carries a display name, and the socket line, which carries only
// the id. The socket line is a connection attempt and is announced anyway — an operator
// filling a ban list wants the account that tried.
func TestTheReaderAnnouncesEveryAccountTheLogNames(t *testing.T) {
	fake := runtime.NewFake()
	seen := make(chan PlayerIdentity, 4)
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{
		OnIdentity: func(instanceID string, id PlayerIdentity) { seen <- id },
	})
	defer streams.Shutdown()

	id := runContainer(t, fake,
		"Player history entry with index 0:  Troll (Steam_76561190000000000, 6754E9E0F16375A4)\n"+
			"PlayFab socket with remote ID playfab/BFB3B9AADC0CDC42 "+
			"received local Platform ID Steam_76561190000000001\n")
	streams.Open("inst-a", id)

	want := []PlayerIdentity{
		{PlatformID: "Steam_76561190000000000", Name: "Troll", Remembered: true},
		{PlatformID: "Steam_76561190000000001"},
	}
	for _, w := range want {
		select {
		case got := <-seen:
			if got.PlatformID != w.PlatformID || got.Name != w.Name || got.Remembered != w.Remembered {
				t.Errorf("announced %q/%q remembered=%v, want %q/%q remembered=%v",
					got.PlatformID, got.Name, got.Remembered, w.PlatformID, w.Name, w.Remembered)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the reader never announced %s", w.PlatformID)
		}
	}
}

// TestTheReaderAttributesAWrongPasswordToItsSocket asserts a refusal is announced for the account
// its socket presented even when another socket connected in between, and a refusal naming a
// socket that presented no account is not announced at all.
func TestTheReaderAttributesAWrongPasswordToItsSocket(t *testing.T) {
	capture, err := os.ReadFile("testdata/wrong-password.log")
	if err != nil {
		t.Fatal(err)
	}
	fake := runtime.NewFake()
	seen := make(chan PlayerIdentity, 4)
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{
		OnIdentity: func(instanceID string, id PlayerIdentity) { seen <- id },
	})
	defer streams.Shutdown()
	streams.Open("inst-a", runContainer(t, fake, string(capture)))

	var got []PlayerIdentity
	for len(got) < 3 {
		select {
		case id := <-seen:
			got = append(got, id)
		case <-time.After(5 * time.Second):
			t.Fatalf("announced %+v, want two attempts and one refusal", got)
		}
	}
	refusal := got[2]
	if got[0].WrongPassword || got[1].WrongPassword || !refusal.WrongPassword ||
		refusal.PlatformID != "Steam_76561190000000001" {
		t.Errorf("announced %+v, want two attempts then the refusal for Steam_76561190000000001", got)
	}
	select {
	case id := <-seen:
		t.Errorf("announced %+v for a refusal of a socket that presented no account", id)
	case <-time.After(100 * time.Millisecond):
	}
}

// runContainer creates and starts a fake container holding stdout.
func runContainer(t *testing.T, fake *runtime.Fake, stdout string) string {
	t.Helper()
	id, err := fake.Create(t.Context(), &runtime.ContainerSpec{User: containerUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	fake.Get(id).Stdout(stdout)
	return id
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not met within 5s")
}

// TestARestartedContainerIsReadFromItsNewBoot asserts that reopening the stream of a container
// that stopped and started again reads only the new boot: the previous session's join code is
// not taken up and the startup segment is this boot's.
func TestARestartedContainerIsReadFromItsNewBoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := runtime.NewFake()
		streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
		defer streams.Shutdown()

		id := runContainer(t, fake, `Session "ese" with join code 793106 and IP 1.2.3.4:2456 is active`+"\n")
		r := streams.Open("inst-a", id)
		waitFor(t, func() bool { return r.JoinCode() == "793106" })
		streams.Close("inst-a")
		if err := fake.Stop(t.Context(), id, "SIGINT", time.Second); err != nil {
			t.Fatal(err)
		}

		time.Sleep(2 * bootStartMargin)
		if err := fake.Start(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		fake.Get(id).Stdout("Game server connected\n")
		r = streams.Open("inst-a", id)
		waitFor(t, func() bool {
			startup, _ := r.Ring.Replay()
			return len(startup) > 0
		})

		startup, _ := r.Ring.Replay()
		if startup[0].Text != "Game server connected" {
			t.Errorf("startup segment begins %q, want this boot's first line", startup[0].Text)
		}
		if got := r.JoinCode(); got != "" {
			t.Errorf("the previous session's join code %q was taken up again", got)
		}
	})
}

// TestAReaderEndsWhenItsContainerIsRemoved asserts that a stream whose container was removed
// while running ends rather than retrying for good.
func TestAReaderEndsWhenItsContainerIsRemoved(t *testing.T) {
	fake := runtime.NewFake()
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()

	id := runContainer(t, fake, "Game server connected\n")
	r := streams.Open("inst-a", id)
	waitFor(t, func() bool { return r.loop.running() == id })
	if err := fake.ForceRemove(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return r.loop.running() == "" })
}

// TestReopeningTheSameBootReprimesInsteadOfRereadingIt asserts a reader started again against the
// boot it already read tells subscribers to reset, rather than appending that boot's lines twice.
func TestReopeningTheSameBootReprimesInsteadOfRereadingIt(t *testing.T) {
	fake := runtime.NewFake()
	streams := NewStreams(fake, DefaultPatterns, StreamHooks{})
	defer streams.Shutdown()
	id := runContainer(t, fake, "Game server connected\n")
	r := streams.Open("inst-a", id)
	waitFor(t, func() bool { _, recent := r.Ring.Replay(); return len(recent) == 1 })

	var mu sync.Mutex
	var resets int
	cancel := r.Subscribe(func(e Entry) {
		if e.Reset {
			mu.Lock()
			resets++
			mu.Unlock()
		}
	})
	defer cancel()
	streams.Close("inst-a")
	streams.Open("inst-a", id)

	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return resets == 1 })
}
