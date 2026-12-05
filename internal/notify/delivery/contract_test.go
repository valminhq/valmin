package delivery

import (
	"fmt"
	"slices"
	"testing"

	"github.com/valminhq/valmin/internal/alerts"
	"github.com/valminhq/valmin/internal/contracttest"
	"github.com/valminhq/valmin/internal/notify"
	"github.com/valminhq/valmin/internal/store"
)

// TestContract checks the notification defaults the SPA shows and previews, read from the
// tables the notifier sends from, and rewrites them under make contract.
func TestContract(t *testing.T) {
	type ruleKind struct {
		Template string `json:"template"`
		// Headline is what the kind's message says; a condition about a job names a backup.
		Headline  string `json:"headline"`
		Accent    string `json:"accent"`
		Condition bool   `json:"condition"`
		HostWide  bool   `json:"host_wide"`
	}
	kinds := map[string]ruleKind{}
	for _, k := range alerts.RuleKinds() {
		condition := slices.Contains(alerts.Kinds(), k)
		sent, headline := notify.KindAlertOpened, summarize(&store.AlertCondition{
			Kind: k.String(), Detail: map[string]string{alerts.DetailJob: "backup"},
		}, store.EdgeOpened)
		if !condition {
			sent = eventKinds[k]
			headline = sent.Headline()
		}
		kinds[k.String()] = ruleKind{
			Template: defaultTemplates[k], Headline: headline, Accent: fmt.Sprintf("#%06X", sent.Accent()),
			Condition: condition, HostWide: alerts.HostWide(k),
		}
	}

	d := alerts.Params{}.Defaults()
	contracttest.Check(t, "notifications", map[string]any{
		"rule_kinds": kinds,
		"defaults": map[string]any{
			"crash_count":          d.CrashCount,
			"crash_window_seconds": int(d.CrashWindow.Seconds()),
			"stuck_after_seconds":  int(d.StuckAfter.Seconds()),
			"stale_factor":         d.StaleFactor,
		},
		"max_template": alerts.MaxTemplate,
		"layouts":      notify.Layouts,
	})
}
