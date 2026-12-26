package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/runtime"
	"github.com/valminhq/valmin/internal/ws"
)

func startedStub(t *testing.T, fake *runtime.Fake) string {
	t.Helper()
	id, err := fake.Create(t.Context(), &runtime.ContainerSpec{User: testContainerUser})
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestManyTabsShareOneLogStream is 02 §4.5's rule stated as a number: one Docker stream per
// *container*, never one per browser tab. Three admins watching one console is one reader
// and three subscribers, and the only way that claim rots unnoticed is if nobody counts.
func TestManyTabsShareOneLogStream(t *testing.T) {
	t.Parallel()
	fake := runtime.NewFake()
	id := startedStub(t, fake)
	fake.Get(id).Stdout("Game server connected\n")

	streams := instance.NewStreams(fake, instance.DefaultPatterns, instance.StreamHooks{})
	defer streams.Shutdown()
	reader := streams.Open("inst-a", id)
	waitForRing(t, reader, 1)

	socks := &sockets{streams: streams}
	for tab := range 3 {
		replay, cancel := socks.console("inst-a", func(ws.Message) {})
		t.Cleanup(cancel)
		// Every tab is served from the ring the one reader filled. A subscription that
		// opened a stream of its own would start empty and fill from Tail — which is how
		// "one per tab" looks from here, before it looks like N containers' worth of
		// Docker connections.
		if len(replay) != 1 {
			t.Fatalf("tab %d replayed %d lines, want the 1 the shared reader holds", tab, len(replay))
		}
	}

	if got := fake.LogsCalls(); got != 1 {
		t.Errorf("the log stream was opened %d times for one container and three tabs", got)
	}
}

// TestConsoleReplayIsDeduplicatedBySequence asserts the replay carries the pinned startup
// segment first and each line once, in sequence order, although the startup segment and the
// ring behind it overlap (14 §4.2).
func TestConsoleReplayIsDeduplicatedBySequence(t *testing.T) {
	t.Parallel()
	fake := runtime.NewFake()
	id := startedStub(t, fake)
	fake.Get(id).Stdout("[Info   :   BepInEx] 1 plugin to load\nGame server connected\nplaying\n")

	streams := instance.NewStreams(fake, instance.DefaultPatterns, instance.StreamHooks{})
	defer streams.Shutdown()
	reader := streams.Open("inst-a", id)
	waitForRing(t, reader, 3)

	socks := &sockets{streams: streams}
	replay, cancel := socks.console("inst-a", func(ws.Message) {})
	defer cancel()

	if len(replay) != 3 {
		t.Fatalf("replay holds %d messages, want 3: %+v", len(replay), replay)
	}
	// The pinned startup segment comes first and is not repeated by the ring behind it
	// (G8, 14 §4.2) — those lines are the ones that explain a failed boot.
	seen := map[uint64]bool{}
	for i, m := range replay {
		if seen[m.Seq] {
			t.Errorf("message %d repeats seq %d", i, m.Seq)
		}
		seen[m.Seq] = true
		if i > 0 && m.Seq <= replay[i-1].Seq {
			t.Errorf("replay is out of order at %d: %d after %d", i, m.Seq, replay[i-1].Seq)
		}
	}
	if got := replay[0].Payload.(ws.ConsoleMsg); got.Line != "[Info   :   BepInEx] 1 plugin to load" {
		t.Errorf("first replayed line = %q", got.Line)
	}
}

// TestConsoleSurvivesTheContainerItWasOpenedBefore: a console opened on a stopped server
// must still show the boot when it starts. The subscription is to the instance, not to
// whichever reader happened to exist at subscribe time.
func TestConsoleSurvivesTheContainerItWasOpenedBefore(t *testing.T) {
	t.Parallel()
	fake := runtime.NewFake()
	streams := instance.NewStreams(fake, instance.DefaultPatterns, instance.StreamHooks{})
	defer streams.Shutdown()

	socks := &sockets{streams: streams}
	send, live := collect()
	replay, cancel := socks.console("inst-a", send)
	defer cancel()
	if len(replay) != 0 {
		t.Fatalf("a never-run instance replayed %d lines", len(replay))
	}

	id := startedStub(t, fake)
	fake.Get(id).Stdout("[Message:   BepInEx] BepInEx 5.4.23.3 - valheim_server\n")
	streams.Open("inst-a", id)

	select {
	case m := <-live:
		got, ok := m.Payload.(ws.ConsoleMsg)
		if !ok {
			t.Fatalf("first live message is %T, want a console line", m.Payload)
		}
		if got.Line != "[Message:   BepInEx] BepInEx 5.4.23.3 - valheim_server" {
			t.Errorf("live line = %q", got.Line)
		}
		if m.Seq != 1 {
			t.Errorf("seq = %d, want 1: this is the instance's first line", m.Seq)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the boot of a container started after the subscribe was never delivered")
	}
}

// TestStatsAreForwardedWithTheirNulls: E7 and E10 have to survive the adapter, or the wire
// carries a confident zero for something the panel does not know.
func TestStatsAreForwardedWithTheirNulls(t *testing.T) {
	t.Parallel()
	fake := runtime.NewFake()
	id := startedStub(t, fake)
	fake.Get(id).Stats = runtime.Stats{
		CPUNanos: 1e9, SystemNanos: 10e9, OnlineCPUs: 2, MemBytes: 1 << 20, MemLimit: 1 << 30,
	}

	streams := instance.NewStreams(fake, instance.DefaultPatterns, instance.StreamHooks{})
	defer streams.Shutdown()

	socks := &sockets{streams: streams}
	send, live := collect()
	_, cancel := socks.stats("inst-a", send)
	defer cancel()
	// The first sample is taken as soon as the streams open.
	streams.Open("inst-a", id)

	select {
	case m := <-live:
		got := m.Payload.(ws.StatsMsg)
		if got.CPUPct != nil {
			t.Errorf("cpu_pct = %v on the first sample, want null (E10)", *got.CPUPct)
		}
		if got.Players != nil {
			t.Errorf("players = %v, want null: the fake logs no player lines (E7)", *got.Players)
		}
		if got.RxBytesPerSecond != nil || got.TxBytesPerSecond != nil {
			t.Errorf(
				"network rates = %v / %v on the first sample, want null",
				got.RxBytesPerSecond,
				got.TxBytesPerSecond,
			)
		}
		if got.MemBytes != 1<<20 || got.MemLimit != 1<<30 {
			t.Errorf("memory = %d / %d", got.MemBytes, got.MemLimit)
		}
	case <-time.After(instance.SampleInterval * 4):
		t.Fatal("no sample arrived")
	}
}

// TestAFinishedSaveReachesTheStatsAndTheAlertScan asserts the save a running server logged is in the
// socket's samples and the one-shot read, and that the alert scan reads the same log.
func TestAFinishedSaveReachesTheStatsAndTheAlertScan(t *testing.T) {
	t.Parallel()
	rt, db, fake, admin, _ := lifecycleWorld(t)
	id := seedInstance(t, rt, db, fake, "running")
	if p := rt.instances.alerts.Pulse("inst-a"); p != (instance.Pulse{}) {
		t.Fatalf("Pulse of a server nothing reads = %+v, want zero", p)
	}
	fake.Get(id).Stdout("World save writing finished\n")
	reader := rt.instances.Streams.Open("inst-a", id)
	waitForRing(t, reader, 1)

	send, live := collect()
	_, cancel := (&sockets{streams: rt.instances.Streams}).stats("inst-a", send)
	defer cancel()
	deadline := time.After(instance.SampleInterval * 4)
	for saved := false; !saved; {
		select {
		case m := <-live:
			saved = m.Payload.(ws.StatsMsg).LastSavedAt != nil
		case <-deadline:
			t.Fatal("no sample carried the finished save")
		}
	}

	var got statsView
	decodeInto(
		t,
		as(rt, admin, httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/stats", http.NoBody)),
		&got,
	)
	want := reader.LastSaved()
	if want == nil || got.LastSavedAt == nil || !got.LastSavedAt.Equal(*want) {
		t.Errorf("last_saved_at = %v, want the logged save, %v", got.LastSavedAt, want)
	}
	if p := rt.instances.alerts.Pulse("inst-a"); !p.Saved.Equal(*want) {
		t.Errorf("the alert scan reads a last save of %v, want %v", p.Saved, want)
	}
}

// TestALoadedWorldReachesTheStats asserts whether a running server loaded its world is in the socket's samples
// and the one-shot read, null when its log has not said.
func TestALoadedWorldReachesTheStats(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ log, want string }{
		"loaded":  {"ZDOMan.LoadChunks done [22ms]\n", "true"},
		"missing": {"  missing /opt/valheim/worlds/worlds_local/World.db\n", "false"},
		"unknown": {"", "null"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt, db, fake, admin, _ := lifecycleWorld(t)
			id := seedInstance(t, rt, db, fake, "running")
			send, live := collect()
			_, cancel := (&sockets{streams: rt.instances.Streams}).stats("inst-a", send)
			defer cancel()
			// The save comes last, so a sample that carries it was taken once every line was read.
			fake.Get(id).Stdout(tt.log + "World save writing finished\n")
			rt.instances.Streams.Open("inst-a", id)

			deadline := time.After(instance.SampleInterval * 4)
			var sample ws.StatsMsg
			for sample.LastSavedAt == nil {
				select {
				case m := <-live:
					sample = m.Payload.(ws.StatsMsg)
				case <-deadline:
					t.Fatal("no sample carried the finished save")
				}
			}
			var read statsView
			decodeInto(t, as(rt, admin,
				httptest.NewRequest(http.MethodGet, "/api/v1/instances/inst-a/stats", http.NoBody)), &read)
			for from, got := range map[string]*bool{"socket": sample.WorldLoaded, "one-shot read": read.WorldLoaded} {
				if raw, err := json.Marshal(got); err != nil || string(raw) != tt.want {
					t.Errorf("world_loaded of the %s = %s, %v, want %s", from, raw, err, tt.want)
				}
			}
		})
	}
}

// collect returns a send that queues what a source hands it on live.
func collect() (send func(ws.Message), live <-chan ws.Message) {
	ch := make(chan ws.Message, 64)
	return func(m ws.Message) {
		select {
		case ch <- m:
		default:
		}
	}, ch
}

func waitForRing(t *testing.T, r *instance.Reader, want int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if _, recent := r.Ring.Replay(); len(recent) >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the ring did not reach %d lines", want)
}
