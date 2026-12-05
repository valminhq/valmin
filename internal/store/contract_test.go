package store

import (
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the audit actions and operations the SPA's sentences are checked against.
func TestContract(t *testing.T) {
	actions := AuditActions()
	operations := AuditOperations()
	contract := struct {
		Actions    []string `json:"actions"`
		Operations []string `json:"operations"`
	}{make([]string, 0, len(actions)), make([]string, 0, len(operations))}
	for _, a := range actions {
		contract.Actions = append(contract.Actions, a.String())
	}
	for _, o := range operations {
		contract.Operations = append(contract.Operations, o.String())
	}
	slices.Sort(contract.Actions)
	slices.Sort(contract.Operations)
	contracttest.Check(t, "audit", contract)
}
