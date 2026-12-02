package api

import (
	"testing"

	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/contracttest"
	"github.com/valminhq/valmin/internal/store"
)

// view is one response shape as the web checks it: every key it can carry, and what an empty
// row sends, which shows the keys it omits and the ones that go out as null.
type view struct {
	Full any `json:"full"`
	Zero any `json:"zero"`
}

// TestContract checks the response views the SPA's types are checked against, and rewrites
// them under make contract.
func TestContract(t *testing.T) {
	contracttest.Check(t, "api", map[string]any{
		"views": map[string]view{
			"instance": {
				Full: contracttest.Full[instanceView](),
				Zero: instanceView{Instance: &store.Instance{}},
			},
			"job":  {Full: contracttest.Full[jobView](), Zero: toJobView(&store.Job{})},
			"user": {Full: contracttest.Full[store.User](), Zero: store.User{}},
			"permissions": {
				Full: contracttest.Full[myPermissions](),
				Zero: myPermissions{AllowedActions: []authz.Action{}, Instances: []instancePermissions{}},
			},
			"backup": {Full: contracttest.Full[backupView](), Zero: toBackupView(&store.Backup{})},
			"page":   {Full: contracttest.Full[Page[struct{}]](), Zero: NewPage[struct{}](nil, nil)},
		},
	})
}
