package errcode

import (
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the error codes the SPA's errorCodes table is checked against.
func TestContract(t *testing.T) {
	rows := registryRows(t)
	names := make([]string, 0, len(rows))
	for _, c := range rows {
		names = append(names, c.name)
	}
	contracttest.Check(t, "errcode", names)
}
