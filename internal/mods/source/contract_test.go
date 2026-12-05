package source

import (
	"testing"

	"github.com/valminhq/valmin/internal/contracttest"
)

// TestContract checks the registry names the SPA's ModSource type is checked against.
func TestContract(t *testing.T) {
	sources := All()
	names := make([]string, 0, len(sources))
	for _, s := range sources {
		names = append(names, s.String())
	}
	contracttest.Check(t, "source", names)
}
