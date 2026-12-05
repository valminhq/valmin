package jobs

import (
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the job kinds the SPA's per-kind tables are checked against.
func TestContract(t *testing.T) {
	kinds := Kinds()
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		names = append(names, k.String())
	}
	contracttest.Check(t, "jobs", names)
}
