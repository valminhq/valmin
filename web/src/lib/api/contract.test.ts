import { describe, expect, it } from 'vitest';
import type { Backup } from '#lib/api/backups.js';
import type { AuditEntry, DiscordSettings, PlannedShutdown } from '#lib/api/admin.js';
import type { ConfigFile, ConfigRevision } from '#lib/api/configs.js';
import type { Grant } from '#lib/api/grants.js';
import type { InboxItem } from '#lib/api/inbox.js';
import type { InstalledMod, ModSummary } from '#lib/api/mods.js';
import type { AlertRule, Delivery, Webhook } from '#lib/api/notifications.js';
import type { Operation } from '#lib/api/operations.js';
import type { SeenPlayer } from '#lib/api/players.js';
import type { Schedule } from '#lib/api/schedules.js';
import type { SetupDetail } from '#lib/api/setups.js';
import type { CommandCapabilities, Instance, UpdateTest, WorldOnDisk } from '#lib/api/instances.js';
import type { Job, MyPermissions, Page, User } from '#lib/api/types.js';
import type {
	ConsoleMessage,
	ErrorMessage,
	GapMessage,
	JobMessage,
	JoinCodeMessage,
	MaintenanceMessage,
	ModsMessage,
	PongMessage,
	StateMessage,
	StatsMessage,
	StreamResetMessage,
	SubscribedMessage
} from '#lib/socket/messages.js';
import { backup, instance, job } from '#lib/testing/daemon.js';
import api from './contract/api.json';
import ws from './contract/ws.json';

// The response types checked against what the daemon sends. The Go tests write ./contract
// (`make contract`): `full` carries every key a view can send, `zero` what an empty row sends.
// These assignments are checked by svelte-check, which names the field that no longer matches:
// - a full or zero view not assignable: a type or nullability mismatch, or a required field
//   the daemon can leave out;
// - a key in the Record: a field the daemon never sends, or one it always sends that the type
//   marks optional.

/** T as JSON carries it: literal unions widened to their primitive. */
type Wire<T> = T extends string
	? string
	: T extends number
		? number
		: T extends boolean
			? boolean
			: T extends readonly (infer U)[]
				? Wire<U>[]
				: T extends object
					? { [K in keyof T]: Wire<T[K]> }
					: T;

/** Keys of T the daemon never sends, and keys it always sends that T marks optional. */
type Drift<T, Full, Zero> =
	| Exclude<keyof T, keyof Full>
	| { [K in keyof T & keyof Zero]-?: undefined extends T[K] ? K : never }[keyof T & keyof Zero];

type Checked<T, View extends { full: unknown; zero: unknown }> = [
	Wire<T>,
	Wire<T>,
	Record<Drift<T, View['full'], View['zero']>, never>
];

const v = api.views;
const _instance: Checked<Instance, typeof v.instance> = [v.instance.full, v.instance.zero, {}];
const _job: Checked<Job, typeof v.job> = [v.job.full, v.job.zero, {}];
const _user: Checked<User, typeof v.user> = [v.user.full, v.user.zero, {}];
const _permissions: Checked<MyPermissions, typeof v.permissions> = [
	v.permissions.full,
	v.permissions.zero,
	{}
];
const _backup: Checked<Backup, typeof v.backup> = [v.backup.full, v.backup.zero, {}];
const _page: Checked<Page<unknown>, typeof v.page> = [v.page.full, v.page.zero, {}];
const _capabilities: Checked<CommandCapabilities, typeof v.capabilities> = [
	v.capabilities.full,
	v.capabilities.zero,
	{}
];
const _schedule: Checked<Schedule, typeof v.schedule> = [v.schedule.full, v.schedule.zero, {}];
const _installedMod: Checked<InstalledMod, typeof v.installed_mod> = [
	v.installed_mod.full,
	v.installed_mod.zero,
	{}
];
const _alertRule: Checked<AlertRule, typeof v.alert_rule> = [
	v.alert_rule.full,
	v.alert_rule.zero,
	{}
];
const _webhook: Checked<Webhook, typeof v.webhook> = [v.webhook.full, v.webhook.zero, {}];
const _delivery: Checked<Delivery, typeof v.delivery> = [v.delivery.full, v.delivery.zero, {}];
const _audit: Checked<AuditEntry, typeof v.audit> = [v.audit.full, v.audit.zero, {}];
const _operation: Checked<Operation, typeof v.operation> = [v.operation.full, v.operation.zero, {}];
const _grant: Checked<Grant, typeof v.grant> = [v.grant.full, v.grant.zero, {}];
const _setupDetail: Checked<SetupDetail, typeof v.setup_detail> = [
	v.setup_detail.full,
	v.setup_detail.zero,
	{}
];
const _world: Checked<WorldOnDisk, typeof v.world> = [v.world.full, v.world.zero, {}];
const _modSummary: Checked<ModSummary, typeof v.mod_summary> = [
	v.mod_summary.full,
	v.mod_summary.zero,
	{}
];
const _configFile: Checked<ConfigFile, typeof v.config_file> = [
	v.config_file.full,
	v.config_file.zero,
	{}
];
const _inboxItem: Checked<InboxItem, typeof v.inbox_item> = [
	v.inbox_item.full,
	v.inbox_item.zero,
	{}
];
const _seenPlayer: Checked<SeenPlayer, typeof v.seen_player> = [
	v.seen_player.full,
	v.seen_player.zero,
	{}
];
const _updateTest: Checked<UpdateTest, typeof v.update_test> = [
	v.update_test.full,
	v.update_test.zero,
	{}
];
const _configRevision: Checked<ConfigRevision, typeof v.config_revision> = [
	v.config_revision.full,
	v.config_revision.zero,
	{}
];
const _discord: Checked<DiscordSettings, typeof v.discord> = [v.discord.full, v.discord.zero, {}];
const _shutdown: Checked<PlannedShutdown, typeof v.shutdown> = [
	v.shutdown.full,
	v.shutdown.zero,
	{}
];

const m = ws;
const _subscribedMessage: Checked<SubscribedMessage, typeof m.subscribed> = [
	m.subscribed.full,
	m.subscribed.zero,
	{}
];
const _consoleMessage: Checked<ConsoleMessage, typeof m.console> = [
	m.console.full,
	m.console.zero,
	{}
];
const _statsMessage: Checked<StatsMessage, typeof m.stats> = [m.stats.full, m.stats.zero, {}];
const _stateMessage: Checked<StateMessage, typeof m.state> = [m.state.full, m.state.zero, {}];
const _joinCodeMessage: Checked<JoinCodeMessage, typeof m.join_code> = [
	m.join_code.full,
	m.join_code.zero,
	{}
];
const _maintenanceMessage: Checked<MaintenanceMessage, typeof m.maintenance> = [
	m.maintenance.full,
	m.maintenance.zero,
	{}
];
const _modsMessage: Checked<ModsMessage, typeof m.mods> = [m.mods.full, m.mods.zero, {}];
const _jobMessage: Checked<JobMessage, typeof m.job> = [m.job.full, m.job.zero, {}];
const _gapMessage: Checked<GapMessage, typeof m.gap> = [m.gap.full, m.gap.zero, {}];
const _streamResetMessage: Checked<StreamResetMessage, (typeof m)['stream.reset']> = [
	m['stream.reset'].full,
	m['stream.reset'].zero,
	{}
];
const _pongMessage: Checked<PongMessage, typeof m.pong> = [m.pong.full, m.pong.zero, {}];
const _errorMessage: Checked<ErrorMessage, typeof m.error> = [m.error.full, m.error.zero, {}];

describe('screen test builders', () => {
	it.each([
		['instance', instance(), v.instance.full],
		['job', job(), v.job.full],
		['backup', backup(), v.backup.full]
	])('%s carries only keys the daemon sends', (_name, built, full) => {
		expect(Object.keys(built).filter((key) => !(key in full))).toEqual([]);
	});
});
