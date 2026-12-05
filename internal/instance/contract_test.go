package instance

import (
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the instance states the SPA's instanceStates table is checked against,
// read from the transition table so there is no second list.
func TestContract(t *testing.T) {
	states := make([]string, 0, 2*len(edgeList))
	for _, e := range edgeList {
		states = append(states, string(e.from), string(e.to))
	}
	slices.Sort(states)
	contracttest.Check(t, "instance", slices.Compact(states))
}
