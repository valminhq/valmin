import { describe, expect, it } from 'vitest';
import type { Backup } from '#lib/api/backups.js';
import type { AuditEntry, CacheEntry, DiscordSettings, PlannedShutdown } from '#lib/api/admin.js';
import type { ConfigFile, ConfigRevision } from '#lib/api/configs.js';
import type { Grant } from '#lib/api/grants.js';
import type { InboxItem } from '#lib/api/inbox.js';
import { sourceLabel, type InstalledMod, type ModSummary } from '#lib/api/mods.js';
import type { AlertRule, Delivery, Webhook } from '#lib/api/notifications.js';
import type { Operation } from '#lib/api/operations.js';
import type { SeenPlayer } from '#lib/api/players.js';
import { globalScheduleKinds, scheduleKinds, type Schedule } from '#lib/api/schedules.js';
import type { SetupDetail, SetupGame } from '#lib/api/setups.js';
import {
	actions,
	instanceStates,
	type CommandCapabilities,
	type Diagnosis,
	type Instance,
	type StartChanges,
	type UpdateTest,
	type WorldOnDisk,
	type StatsReading
} from '#lib/api/instances.js';
import { errorCodes } from '#lib/api/errors.js';
import { LABELS, NOTIFY_OPERATIONS, PANEL_OPERATIONS } from '#lib/audit.js';
import { KIND_NAMES, nextActions } from '#lib/job-history.js';
import { LAYOUTS } from '#lib/message.js';
import { NOTIFY_EVENTS } from '#lib/notification-events.js';
import type { Job, JobEntry, MyPermissions, Page, User } from '#lib/api/types.js';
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
import {
	backup,
	capabilities,
	grant,
	installedMod,
	instance,
	job,
	savedSetup,
	user
} from '#lib/testing/daemon.js';
import api from './contract/api.json';
import audit from './contract/audit.json';
import authz from './contract/authz.json';
import errcode from './contract/errcode.json';
import states from './contract/instance.json';
import jobs from './contract/jobs.json';
import notifications from './contract/notifications.json';
import sources from './contract/source.json';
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
/** Each daemon view and the SPA type it is checked against; a view missing here does not compile. */
const _views = {
	instance: [v.instance.full, v.instance.zero, {}] satisfies Checked<Instance, typeof v.instance>,
	stats: [v.stats.full, v.stats.zero, {}] satisfies Checked<StatsReading, typeof v.stats>,
	job: [v.job.full, v.job.zero, {}] satisfies Checked<Job, typeof v.job>,
	job_entry: [v.job_entry.full, v.job_entry.zero, {}] satisfies Checked<
		JobEntry,
		typeof v.job_entry
	>,
	user: [v.user.full, v.user.zero, {}] satisfies Checked<User, typeof v.user>,
	permissions: [v.permissions.full, v.permissions.zero, {}] satisfies Checked<
		MyPermissions,
		typeof v.permissions
	>,
	backup: [v.backup.full, v.backup.zero, {}] satisfies Checked<Backup, typeof v.backup>,
	page: [v.page.full, v.page.zero, {}] satisfies Checked<Page<unknown>, typeof v.page>,
	capabilities: [v.capabilities.full, v.capabilities.zero, {}] satisfies Checked<
		CommandCapabilities,
		typeof v.capabilities
	>,
	schedule: [v.schedule.full, v.schedule.zero, {}] satisfies Checked<Schedule, typeof v.schedule>,
	installed_mod: [v.installed_mod.full, v.installed_mod.zero, {}] satisfies Checked<
		InstalledMod,
		typeof v.installed_mod
	>,
	alert_rule: [v.alert_rule.full, v.alert_rule.zero, {}] satisfies Checked<
		AlertRule,
		typeof v.alert_rule
	>,
	webhook: [v.webhook.full, v.webhook.zero, {}] satisfies Checked<Webhook, typeof v.webhook>,
	delivery: [v.delivery.full, v.delivery.zero, {}] satisfies Checked<Delivery, typeof v.delivery>,
	audit: [v.audit.full, v.audit.zero, {}] satisfies Checked<AuditEntry, typeof v.audit>,
	operation: [v.operation.full, v.operation.zero, {}] satisfies Checked<
		Operation,
		typeof v.operation
	>,
	grant: [v.grant.full, v.grant.zero, {}] satisfies Checked<Grant, typeof v.grant>,
	setup_detail: [v.setup_detail.full, v.setup_detail.zero, {}] satisfies Checked<
		SetupDetail,
		typeof v.setup_detail
	>,
	setup_game: [v.setup_game.full, v.setup_game.zero, {}] satisfies Checked<
		SetupGame,
		typeof v.setup_game
	>,
	world: [v.world.full, v.world.zero, {}] satisfies Checked<WorldOnDisk, typeof v.world>,
	mod_summary: [v.mod_summary.full, v.mod_summary.zero, {}] satisfies Checked<
		ModSummary,
		typeof v.mod_summary
	>,
	config_file: [v.config_file.full, v.config_file.zero, {}] satisfies Checked<
		ConfigFile,
		typeof v.config_file
	>,
	inbox_item: [v.inbox_item.full, v.inbox_item.zero, {}] satisfies Checked<
		InboxItem,
		typeof v.inbox_item
	>,
	seen_player: [v.seen_player.full, v.seen_player.zero, {}] satisfies Checked<
		SeenPlayer,
		typeof v.seen_player
	>,
	update_test: [v.update_test.full, v.update_test.zero, {}] satisfies Checked<
		UpdateTest,
		typeof v.update_test
	>,
	diagnosis: [v.diagnosis.full, v.diagnosis.zero, {}] satisfies Checked<
		Diagnosis,
		typeof v.diagnosis
	>,
	start_changes: [v.start_changes.full, v.start_changes.zero, {}] satisfies Checked<
		StartChanges,
		typeof v.start_changes
	>,
	config_revision: [v.config_revision.full, v.config_revision.zero, {}] satisfies Checked<
		ConfigRevision,
		typeof v.config_revision
	>,
	discord: [v.discord.full, v.discord.zero, {}] satisfies Checked<
		DiscordSettings,
		typeof v.discord
	>,
	shutdown: [v.shutdown.full, v.shutdown.zero, {}] satisfies Checked<
		PlannedShutdown,
		typeof v.shutdown
	>,
	cache_entry: [v.cache_entry.full, v.cache_entry.zero, {}] satisfies Checked<
		CacheEntry,
		typeof v.cache_entry
	>
} satisfies Record<keyof typeof v, unknown>;

/** Each socket message and the SPA type it is checked against. */
const _messages = {
	subscribed: [ws.subscribed.full, ws.subscribed.zero, {}] satisfies Checked<
		SubscribedMessage,
		typeof ws.subscribed
	>,
	console: [ws.console.full, ws.console.zero, {}] satisfies Checked<
		ConsoleMessage,
		typeof ws.console
	>,
	stats: [ws.stats.full, ws.stats.zero, {}] satisfies Checked<StatsMessage, typeof ws.stats>,
	state: [ws.state.full, ws.state.zero, {}] satisfies Checked<StateMessage, typeof ws.state>,
	join_code: [ws.join_code.full, ws.join_code.zero, {}] satisfies Checked<
		JoinCodeMessage,
		typeof ws.join_code
	>,
	maintenance: [ws.maintenance.full, ws.maintenance.zero, {}] satisfies Checked<
		MaintenanceMessage,
		typeof ws.maintenance
	>,
	mods: [ws.mods.full, ws.mods.zero, {}] satisfies Checked<ModsMessage, typeof ws.mods>,
	job: [ws.job.full, ws.job.zero, {}] satisfies Checked<JobMessage, typeof ws.job>,
	gap: [ws.gap.full, ws.gap.zero, {}] satisfies Checked<GapMessage, typeof ws.gap>,
	'stream.reset': [ws['stream.reset'].full, ws['stream.reset'].zero, {}] satisfies Checked<
		StreamResetMessage,
		(typeof ws)['stream.reset']
	>,
	pong: [ws.pong.full, ws.pong.zero, {}] satisfies Checked<PongMessage, typeof ws.pong>,
	error: [ws.error.full, ws.error.zero, {}] satisfies Checked<ErrorMessage, typeof ws.error>
} satisfies Record<keyof typeof ws, unknown>;

describe('screen test builders', () => {
	it.each([
		['instance', instance(), v.instance.full],
		['job', job(), v.job.full],
		['backup', backup(), v.backup.full],
		['user', user(), v.user.full],
		['grant', grant(), v.grant.full],
		['installed mod', installedMod(), v.installed_mod.full],
		['saved setup', savedSetup(), v.setup_detail.full],
		['capabilities', capabilities(), v.capabilities.full]
	])('%s carries only keys the daemon sends', (_name, built, full) => {
		expect(Object.keys(built).filter((key) => !(key in full))).toEqual([]);
	});
});

/** The entries of ours the daemon does not have. */
const notInDaemon = (ours: readonly string[], daemon: readonly string[]) =>
	ours.filter((name) => !daemon.includes(name));

describe('closed sets the daemon owns', () => {
	it('names only actions the daemon has', () => {
		expect(notInDaemon(Object.values(actions), authz)).toEqual([]);
	});

	it('branches only on error codes the daemon has', () => {
		expect(notInDaemon(errorCodes, errcode)).toEqual([]);
	});

	it('labels every audit action the daemon writes and no other', () => {
		expect(Object.keys(LABELS).sort()).toEqual(audit.actions);
	});

	it('says every audit operation the daemon writes and no other', () => {
		expect(Object.keys(PANEL_OPERATIONS).sort()).toEqual(audit.operations);
	});

	it('says notification changes only as operations the daemon writes', () => {
		expect(notInDaemon(Object.keys(NOTIFY_OPERATIONS), audit.operations)).toEqual([]);
	});

	it('knows every instance state and no other', () => {
		expect([...instanceStates].sort()).toEqual(states);
	});

	it('names only job kinds the daemon has', () => {
		expect(notInDaemon([...Object.keys(KIND_NAMES), ...Object.keys(nextActions)], jobs)).toEqual(
			[]
		);
	});

	it('knows every mod registry and no other', () => {
		expect(Object.keys(sourceLabel).sort()).toEqual([...sources].sort());
	});

	it('offers every kind a rule can route and no other', () => {
		expect(NOTIFY_EVENTS.map((e) => e.kind).sort()).toEqual(
			Object.keys(notifications.rule_kinds).sort()
		);
	});

	it('knows every message layout and no other', () => {
		expect(LAYOUTS.map((l) => l.value)).toEqual(notifications.layouts);
	});

	it('gates each schedule kind as the daemon does', () => {
		const ours = Object.fromEntries([
			...scheduleKinds.map((k) => [
				k.kind,
				{ action: k.action, global: false, player_aware: k.playerAware }
			]),
			...globalScheduleKinds.map((kind) => [
				kind,
				{ action: actions.schedulesGlobal, global: true, player_aware: false }
			])
		]);
		expect(ours).toEqual(api.schedule_kinds);
	});
});
