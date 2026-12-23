package scan

import (
	"testing"
	"time"

	"github.com/valminhq/valmin/internal/alerts"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
	"github.com/valminhq/valmin/internal/store/storetest"
)

// TestScanFollowsAServersSaves asserts the overdue-save condition opens on a running server whose
// saves are overdue, stays exactly as it is while the log says nothing yet, and clears on a
// finished save or once the server is not running. A log that says nothing opens none.
func TestScanFollowsAServersSaves(t *testing.T) {
	t.Parallel()
	boot := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	saved := boot.Add(30 * time.Minute)
	overdue := instance.Pulse{
		Boot: boot, Open: boot, Saved: saved, BeatsSinceSave: 7, SaveInterval: 30 * time.Minute,
	}
	healthy := overdue
	healthy.BeatsSinceSave = 0
	reopened := overdue
	reopened.Open = time.Now()

	type step struct {
		name  string
		state instance.State
		pulse instance.Pulse
		open  bool
	}
	for name, steps := range map[string][]step{
		"cleared by a save": {
			{"nothing known", instance.StateRunning, instance.Pulse{}, false},
			{"overdue", instance.StateRunning, overdue, true},
			{"no reader after a daemon restart", instance.StateRunning, instance.Pulse{}, true},
			{"a stream just reopened", instance.StateRunning, reopened, true},
			{"saved", instance.StateRunning, healthy, false},
		},
		"cleared by a stop": {
			{"overdue", instance.StateRunning, overdue, true},
			{"stopped", instance.StateStopped, overdue, false},
		},
		"a stopped server": {{"stopped", instance.StateStopped, overdue, false}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := storetest.Open(t)
			var pulse instance.Pulse
			s := &Scanner{
				DB: db, DataRoot: t.TempDir(),
				AlarmFloor: func([]store.Instance) uint64 { return 0 },
				Pulse:      func(string) instance.Pulse { return pulse },
			}
			if _, err := db.Writer.ExecContext(t.Context(), `INSERT INTO instances (
				id, name, state, data_dir, base_port, server_name, world_name, password,
				crossplay_instance_id, created_at, updated_at
			) VALUES ('i1', 'i1', 'running', ?, 2456, 'Server', 'World', 'v1.k.n.ct', 'cp', ?, ?)`,
				t.TempDir(), store.Now(), store.Now()); err != nil {
				t.Fatal(err)
			}
			for _, st := range steps {
				pulse = st.pulse
				if _, err := db.Writer.ExecContext(t.Context(),
					`UPDATE instances SET state = ? WHERE id = 'i1'`, string(st.state)); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Scan(t.Context()); err != nil {
					t.Fatal(err)
				}
				open, err := db.OpenConditions(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if (len(open) == 1) != st.open || len(open) > 1 {
					t.Fatalf("%s: open conditions = %+v, want one %v", st.name, open, st.open)
				}
				if st.open && (open[0].Kind != alerts.KindSaveOverdue.String() ||
					open[0].Detail[alerts.DetailLast] != saved.Format(time.RFC3339) ||
					open[0].Detail[alerts.DetailStarted] != boot.Format(time.RFC3339)) {
					t.Errorf("%s: condition = %+v, want the save at %v", st.name, open[0], saved)
				}
			}
		})
	}
}
