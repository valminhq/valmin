package history

import (
	"context"
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/instance"
)

// TestWorldEventsAreJudgedAgainstTheSavesBefore asserts which boots report a world that was not loaded,
// each case being the events of one or more boots in log order.
func TestWorldEventsAreJudgedAgainstTheSavesBefore(t *testing.T) {
	start := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	at := func(minutes int, kind instance.EventKind) instance.WorldEvent {
		return instance.WorldEvent{Kind: kind, At: start.Add(time.Duration(minutes) * time.Minute)}
	}
	const loaded, missing, saved = instance.EventWorldLoaded, instance.EventWorldMissing, instance.EventSaveComplete
	for _, tt := range []struct {
		name string
		// onDisk is whether the panel found a saved world before the start.
		onDisk bool
		events []instance.WorldEvent
		// lost is the minute the report names, -1 for no report.
		lost int
	}{
		{"a saved world loads", true, []instance.WorldEvent{at(1, loaded), at(30, saved)}, -1},
		{"a saved world is missing", true, []instance.WorldEvent{at(1, missing), at(30, saved)}, 1},
		{"a new server", false, []instance.WorldEvent{at(1, missing), at(30, saved)}, -1},
		{
			"a new server read again after a panel restart", false,
			[]instance.WorldEvent{at(1, missing), at(30, saved), at(1, missing), at(30, saved)},
			-1,
		},
		{
			"a new server that crashed after a save", false,
			[]instance.WorldEvent{at(1, missing), at(30, saved), at(61, missing)},
			61,
		},
		{
			"a server the panel did not start that crashed", false,
			[]instance.WorldEvent{at(1, loaded), at(61, missing)},
			61,
		},
		{
			"the new world loads at the next start", true,
			[]instance.WorldEvent{at(1, missing), at(30, saved), at(61, loaded), at(90, saved)},
			1,
		},
		{"missing twice", true, []instance.WorldEvent{at(1, missing), at(61, missing)}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := historyDB(t)
			if tt.onDisk {
				if err := db.SetWorldSaved(t.Context(), "inst-a", start); err != nil {
					t.Fatal(err)
				}
			}
			var reports []string
			p := New(db)
			p.WorldNotLoaded = func(_ context.Context, id string) { reports = append(reports, id) }
			for _, ev := range tt.events {
				p.World("inst-a", ev)
			}
			for len(p.worlds) > 0 {
				p.writeWorld(t.Context(), <-p.worlds)
			}

			inst, err := db.InstanceByID(t.Context(), "inst-a")
			if err != nil {
				t.Fatal(err)
			}
			if tt.lost < 0 {
				if inst.WorldNotLoadedAt != nil || len(reports) != 0 {
					t.Errorf("reported %v at %v, want no report", reports, inst.WorldNotLoadedAt)
				}
				return
			}
			want := start.Add(time.Duration(tt.lost) * time.Minute)
			if inst.WorldNotLoadedAt == nil || !inst.WorldNotLoadedAt.Equal(want) || len(reports) != 1 {
				t.Errorf("reported %v at %v, want once at %v", reports, inst.WorldNotLoadedAt, want)
			}
		})
	}
}

// TestAFullWorldQueueNeverBlocksTheReader asserts an event is dropped rather than waited on.
func TestAFullWorldQueueNeverBlocksTheReader(t *testing.T) {
	p := New(nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range worldQueue * 2 {
			p.World("inst-a", instance.WorldEvent{Kind: instance.EventSaveComplete, At: time.Now()})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the recorder blocked its caller when the queue filled")
	}
}
