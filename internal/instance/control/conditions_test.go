package control

import (
	"testing"

	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/store"
)

// TestOccupied asserts only a running server can be occupied, and an unknown count follows the
// schedule.
func TestOccupied(t *testing.T) {
	t.Parallel()
	zero, two := 0, 2
	tests := []struct {
		name    string
		state   instance.State
		players *int
		unknown string
		want    bool
	}{
		{"running, empty", instance.StateRunning, &zero, store.UnknownPlayersWait, false},
		{"running, two players", instance.StateRunning, &two, store.UnknownPlayersRun, true},
		{"running, unknown, wait", instance.StateRunning, nil, store.UnknownPlayersWait, true},
		{"running, unknown, run", instance.StateRunning, nil, store.UnknownPlayersRun, false},
		{"stopped, two players", instance.StateStopped, &two, store.UnknownPlayersWait, false},
		{"stopped, unknown, wait", instance.StateStopped, nil, store.UnknownPlayersWait, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Occupied(tt.state, tt.players, tt.unknown); got != tt.want {
				t.Errorf("Occupied = %v, want %v", got, tt.want)
			}
		})
	}
}
