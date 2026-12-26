package api

import (
	"testing"

	"github.com/valminhq/valmin/internal/authz"
	"github.com/valminhq/valmin/internal/contracttest"
	"github.com/valminhq/valmin/internal/instance"
	"github.com/valminhq/valmin/internal/instance/control"
	"github.com/valminhq/valmin/internal/store"
)

// TestContract checks the response views and schedule kinds the SPA is checked against, and
// rewrites them under make contract.
func TestContract(t *testing.T) {
	type scheduleKindView struct {
		Action authz.Action `json:"action"`
		Global bool         `json:"global"`
		// PlayerAware is whether the kind takes the player policy.
		PlayerAware bool `json:"player_aware"`
	}
	kinds := map[string]scheduleKindView{}
	for name, k := range scheduleKinds {
		kinds[name] = scheduleKindView{Action: k.action, Global: k.global, PlayerAware: k.playerAware || k.playerSteps}
	}

	contracttest.Check(t, "api", map[string]any{
		"schedule_kinds": kinds,
		"views": map[string]contracttest.View{
			"instance": {
				Full: contracttest.Full[instanceView](),
				Zero: instanceView{Instance: &store.Instance{}},
			},
			"stats": {Full: contracttest.Full[statsView](), Zero: statsView{}},
			"job":   {Full: contracttest.Full[jobView](), Zero: toJobView(&store.Job{})},
			"job_entry": {
				Full: contracttest.Full[jobEntryView](), Zero: jobEntryView{jobView: toJobView(&store.Job{})},
			},
			"user": {Full: contracttest.Full[store.User](), Zero: store.User{}},
			"permissions": {
				Full: contracttest.Full[myPermissions](),
				Zero: myPermissions{AllowedActions: []authz.Action{}, Instances: []instancePermissions{}},
			},
			"backup": {Full: contracttest.Full[backupView](), Zero: toBackupView(&store.Backup{})},
			"page":   {Full: contracttest.Full[Page[struct{}]](), Zero: NewPage[struct{}](nil, nil)},

			"capabilities": {
				Full: contracttest.Full[capabilities](),
				Zero: capabilities{AllowedCommands: []string{}, AllowedActions: []authz.Action{}},
			},
			"schedule": {
				Full: contracttest.Full[scheduleView](),
				Zero: toScheduleView(&store.Schedule{}, nil),
			},
			"installed_mod": {
				Full: contracttest.Full[installedModView](),
				Zero: toInstalledModView(&store.InstanceMod{}, nil, nil),
			},
			"alert_rule": {Full: contracttest.Full[alertRuleView](), Zero: toAlertRuleView(&store.AlertRule{})},
			"webhook":    {Full: contracttest.Full[webhookView](), Zero: toWebhookView(&store.Webhook{})},
			"delivery":   {Full: contracttest.Full[deliveryView](), Zero: deliveryView{}},
			"audit":      {Full: contracttest.Full[auditView](), Zero: toAuditView(&store.AuditRecord{})},
			"operation": {
				Full: contracttest.Full[operationView](),
				Zero: toOperationView(&store.Operation{}, []control.OperationStep{}),
			},
			"grant": {
				Full: contracttest.Full[grantView](),
				Zero: grantView{GrantRecord: store.GrantRecord{Perms: []string{}}},
			},
			"setup_detail": {
				Full: contracttest.Full[setupDetailView](),
				Zero: setupDetailView{Mods: setupModsView(nil), Configs: []setupConfigView{}},
			},
			"setup_game": {Full: contracttest.Full[setupGameView](), Zero: setupGameView{}},
			"world":      {Full: contracttest.Full[worldView](), Zero: worldView{}},
			"mod_summary": {
				Full: contracttest.Full[modSummary](),
				Zero: toModSummary(t.Context(), &store.ModPackage{}),
			},
			"config_file": {Full: contracttest.Full[configFileView](), Zero: configFileView{InstalledMods: []string{}}},
			"inbox_item":  {Full: contracttest.Full[inboxItem](), Zero: inboxItem{}},
			"seen_player": {Full: contracttest.Full[seenPlayerView](), Zero: seenPlayerView{Names: nameViews(nil)}},
			"update_test": {
				Full: contracttest.Full[updateTestView](),
				Zero: updateTestView{
					Problems: []string{}, ModChanges: []testModChange{}, Failed: []failedModView{}, NotSeen: []string{},
					Crashed: []crashedModView{},
				},
			},
			"diagnosis": {
				Full: contracttest.Full[diagnosisView](),
				Zero: diagnosisView{Findings: []instance.Finding{}},
			},
			"start_changes": {
				Full: contracttest.Full[startChangesView](),
				Zero: startChangesView{Jobs: []jobView{}, Configs: []configEditView{}},
			},
			"config_revision": {
				Full: contracttest.Full[configRevisionView](),
				Zero: toConfigRevisionView(&store.ConfigRevision{}),
			},
			"discord": {
				Full: contracttest.Full[discordView](),
				Zero: discordView{Links: []store.DiscordLink{}, AdminIDs: []string{}},
			},
			"shutdown": {Full: contracttest.Full[shutdownView](), Zero: shutdownView{}},
			"cache_entry": {
				Full: contracttest.Full[cacheEntryView](),
				Zero: toCacheInventoryView([]control.CacheEntry{{}}).Items[0],
			},
		},
	})
}
