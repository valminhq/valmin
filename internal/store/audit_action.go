package store

import (
	"fmt"
	"strconv"
)

// AuditAction is what an audit entry records was done. The set is closed to this file: a name
// is persisted in audit_log.action, filtered on and exported, so it is never renamed, and an
// action written anywhere else is a compile error rather than a label the SPA lacks.
type AuditAction struct{ name string }

// String is the persisted name.
func (a AuditAction) String() string { return a.name }

// auditActions lists every action in declaration order; newAuditAction fills it.
var auditActions []AuditAction

// newAuditAction registers name, panicking on a duplicate so two variables cannot share one.
func newAuditAction(name string) AuditAction {
	for _, a := range auditActions {
		if a.name == name {
			panic(fmt.Sprintf("store: audit action %q declared twice", name))
		}
	}
	a := AuditAction{name}
	auditActions = append(auditActions, a)
	return a
}

// AuditActions returns every action this build writes.
func AuditActions() []AuditAction { return append([]AuditAction(nil), auditActions...) }

// Server lifecycle and settings.
var (
	AuditInstancesCreate            = newAuditAction("instances.create")
	AuditInstancesStart             = newAuditAction("instances.start")
	AuditInstancesStop              = newAuditAction("instances.stop")
	AuditInstancesRestart           = newAuditAction("instances.restart")
	AuditInstancesDelete            = newAuditAction("instances.delete")
	AuditInstancesAcknowledge       = newAuditAction("instances.acknowledge")
	AuditInstancesSettingsUpdate    = newAuditAction("instances.settings.update")
	AuditInstancesPasswordRead      = newAuditAction("instances.password.read")
	AuditInstancesGameUpdate        = newAuditAction("instances.game.update")
	AuditInstancesGameSkip          = newAuditAction("instances.game.skip")
	AuditInstancesGameAllow         = newAuditAction("instances.game.allow")
	AuditInstancesUpdateTestStart   = newAuditAction("instances.update_test.start")
	AuditInstancesUpdateTestApply   = newAuditAction("instances.update_test.apply")
	AuditInstancesOperationResume   = newAuditAction("instances.operation.resume")
	AuditInstancesOperationAbandon  = newAuditAction("instances.operation.abandon")
	AuditInstancesStatusUpdate      = newAuditAction("instances.status.update")
	AuditInstancesStatusPublished   = newAuditAction("instances.status.published")
	AuditInstancesStatusUnpublished = newAuditAction("instances.status.unpublished")
	AuditInstanceClone              = newAuditAction("instance.clone")
	AuditInstanceAdopt              = newAuditAction("instance.adopt")
	AuditJobsCancel                 = newAuditAction("jobs.cancel")
)

// Backups, worlds and saved setups.
var (
	AuditInstancesBackupsCreate           = newAuditAction("instances.backups.create")
	AuditInstancesBackupsRestore          = newAuditAction("instances.backups.restore")
	AuditInstancesBackupsDelete           = newAuditAction("instances.backups.delete")
	AuditInstancesBackupsAcknowledgeWorld = newAuditAction("instances.backups.acknowledge_world")
	AuditInstancesBackupsKeep             = newAuditAction("instances.backups.keep")
	AuditInstancesBackupsRemoteCopy       = newAuditAction("instances.backups.remote_copy")
	AuditInstancesBackupsRemoteRetry      = newAuditAction("instances.backups.remote_retry")
	AuditInstancesBackupsRemoteCancel     = newAuditAction("instances.backups.remote_cancel")
	AuditInstancesWorldsImport            = newAuditAction("instances.worlds.import")
	AuditInstancesWorldsImportBackup      = newAuditAction("instances.worlds.import_backup")
	AuditInstancesWorldsRestore           = newAuditAction("instances.worlds.restore")
	AuditInstancesWorldsDelete            = newAuditAction("instances.worlds.delete")
	AuditInstancesWorldsKeep              = newAuditAction("instances.worlds.keep")
	AuditInstancesWorldToolsRun           = newAuditAction("instances.world_tools.run")
	AuditInstancesSetupsSave              = newAuditAction("instances.setups.save")
	AuditInstancesSetupsRestore           = newAuditAction("instances.setups.restore")
	AuditInstancesSetupsRollback          = newAuditAction("instances.setups.rollback")
	AuditInstancesSetupsDelete            = newAuditAction("instances.setups.delete")
	AuditInstancesSetupsKeep              = newAuditAction("instances.setups.keep")
)

// Mods, config files, commands and player lists.
var (
	AuditInstancesModsInstall               = newAuditAction("instances.mods.install")
	AuditInstancesModsUpdate                = newAuditAction("instances.mods.update")
	AuditInstancesModsUninstall             = newAuditAction("instances.mods.uninstall")
	AuditInstancesModsEnable                = newAuditAction("instances.mods.enable")
	AuditInstancesModsDisable               = newAuditAction("instances.mods.disable")
	AuditInstancesModsSkip                  = newAuditAction("instances.mods.skip")
	AuditInstancesModsAllow                 = newAuditAction("instances.mods.allow")
	AuditInstancesModsLock                  = newAuditAction("instances.mods.lock")
	AuditInstancesModsUnlock                = newAuditAction("instances.mods.unlock")
	AuditInstancesConfigsWrite              = newAuditAction("instances.configs.write")
	AuditInstancesConfigsDelete             = newAuditAction("instances.configs.delete")
	AuditInstancesCommandsSend              = newAuditAction("instances.commands.send")
	AuditInstancesPlayersAdminlistWrite     = newAuditAction("instances.players.adminlist.txt.write")
	AuditInstancesPlayersBannedlistWrite    = newAuditAction("instances.players.bannedlist.txt.write")
	AuditInstancesPlayersPermittedlistWrite = newAuditAction("instances.players.permittedlist.txt.write")
)

// Schedules, access, accounts and panel administration.
var (
	AuditSchedulesCreate                = newAuditAction("schedules.create")
	AuditSchedulesUpdate                = newAuditAction("schedules.update")
	AuditSchedulesDelete                = newAuditAction("schedules.delete")
	AuditSchedulesRun                   = newAuditAction("schedules.run")
	AuditInstancesGrantsWrite           = newAuditAction("instances.grants.write")
	AuditInstancesGrantsDelete          = newAuditAction("instances.grants.delete")
	AuditUsersCreate                    = newAuditAction("users.create")
	AuditUsersUpdate                    = newAuditAction("users.update")
	AuditUsersDelete                    = newAuditAction("users.delete")
	AuditUsersPasswordChange            = newAuditAction("users.password.change")
	AuditUsersPasswordReset             = newAuditAction("users.password.reset")
	AuditUsersSessionRevoke             = newAuditAction("users.session.revoke")
	AuditAuthLoginBlocked               = newAuditAction("auth.login.blocked")
	AuditInvitesIssue                   = newAuditAction("invites.issue")
	AuditInvitesRedeem                  = newAuditAction("invites.redeem")
	AuditInvitesRevoke                  = newAuditAction("invites.revoke")
	AuditPanelSettings                  = newAuditAction("panel.settings")
	AuditNotificationsManage            = newAuditAction("notifications.manage")
	AuditOrphansRemove                  = newAuditAction("orphans.remove")
	AuditLeftoversDelete                = newAuditAction("leftovers.delete")
	AuditRemoteBackupsDestinationUpdate = newAuditAction("remote_backups.destination.update")
	AuditRemoteBackupsDestinationTest   = newAuditAction("remote_backups.destination.test")
	AuditRemoteBackupsConnectionCreate  = newAuditAction("remote_backups.connection.create")
	AuditShutdownsCreate                = newAuditAction("shutdowns.create")
	AuditShutdownsDelete                = newAuditAction("shutdowns.delete")
)

// AuditOperation names what a panel.settings or notifications.manage entry changed, as the
// "operation" key of its detail. Like AuditAction, the set is closed to this file and persisted.
type AuditOperation struct{ name string }

// String is the persisted name.
func (o AuditOperation) String() string { return o.name }

// MarshalJSON writes the operation as its name.
func (o AuditOperation) MarshalJSON() ([]byte, error) { return []byte(strconv.Quote(o.name)), nil }

// auditOperations lists every operation in declaration order; newAuditOperation fills it.
var auditOperations []AuditOperation

// newAuditOperation registers name, panicking on a duplicate.
func newAuditOperation(name string) AuditOperation {
	for _, o := range auditOperations {
		if o.name == name {
			panic(fmt.Sprintf("store: audit operation %q declared twice", name))
		}
	}
	o := AuditOperation{name}
	auditOperations = append(auditOperations, o)
	return o
}

// AuditOperations returns every operation this build writes.
func AuditOperations() []AuditOperation { return append([]AuditOperation(nil), auditOperations...) }

// Panel-wide changes, recorded as panel.settings.
var (
	AuditOpDeepChecks     = newAuditOperation("deep_checks")
	AuditOpSupportBundle  = newAuditOperation("support_bundle")
	AuditOpCachePrune     = newAuditOperation("cache_prune")
	AuditOpKeyRotate      = newAuditOperation("key_rotate")
	AuditOpExport         = newAuditOperation("export")
	AuditOpExportDownload = newAuditOperation("export_download")
	AuditOpDiscordUpdate  = newAuditOperation("discord_update")
	AuditOpDiscordDelete  = newAuditOperation("discord_delete")
)

// Notification channel and rule changes: panel.settings for the shared ones, notifications.manage
// for one server's.
var (
	AuditOpWebhookCreate   = newAuditOperation("webhook_create")
	AuditOpWebhookUpdate   = newAuditOperation("webhook_update")
	AuditOpWebhookDelete   = newAuditOperation("webhook_delete")
	AuditOpWebhookTest     = newAuditOperation("webhook_test")
	AuditOpAlertRuleCreate = newAuditOperation("alert_rule_create")
	AuditOpAlertRuleUpdate = newAuditOperation("alert_rule_update")
	AuditOpAlertRuleDelete = newAuditOperation("alert_rule_delete")
	AuditOpAlertRuleTest   = newAuditOperation("alert_rule_test")
)
