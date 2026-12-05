package authz

import (
	"maps"
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the action names the SPA's actions table is checked against.
func TestContract(t *testing.T) {
	contracttest.Check(t, "authz", slices.Sorted(maps.Keys(byName)))
}
