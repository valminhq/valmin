package store

import (
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the audit actions the SPA's labels and phrases are checked against.
func TestContract(t *testing.T) {
	all := AuditActions()
	actions := make([]string, 0, len(all))
	for _, a := range all {
		actions = append(actions, a.String())
	}
	slices.Sort(actions)
	contracttest.Check(t, "audit", struct {
		Actions []string `json:"actions"`
	}{actions})
}
