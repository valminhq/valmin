import type { AuditEntry, AuditOutcome } from '#lib/api/admin.js';
import { describeSteps, type ChainStep } from '#lib/api/schedules.js';
import { formatInstant } from '#lib/format.js';
import type { BadgeVariant } from '#lib/components/ui/badge/index.js';

type Detail = Record<string, unknown>;

/** One field of a recorded change, with values already rendered as text. */
export interface ChangeRow {
	field: string;
	from: string;
	to: string;
	secret: boolean;
}

/** What each action the daemon writes is called; the contract test holds it to the daemon's list. */
export const LABELS = {
	'instances.create': 'Server created',
	'instances.start': 'Server started',
	'instances.stop': 'Server stopped',
	'instances.restart': 'Server restarted',
	'instances.delete': 'Server deleted',
	'instances.game.update': 'Game updated',
	'instances.game.skip': 'Game build skipped',
	'instances.game.allow': 'Game builds allowed again',
	'instances.update_test.start': 'Update test started',
	'instances.update_test.apply': 'Update test applied',
	'instances.backups.create': 'Backup created',
	'instances.backups.restore': 'Backup restored',
	'instances.backups.delete': 'Backup deleted',
	'instances.setups.save': 'Setup saved',
	'instances.setups.restore': 'Setup restored',
	'instances.setups.rollback': 'Rolled back to a setup',
	'instances.setups.delete': 'Setup deleted',
	'instances.setups.keep': 'Setup kept or released',
	'instances.worlds.import': 'World imported',
	'instances.worlds.restore': 'World restored',
	'instances.worlds.delete': 'World deleted',
	'instances.worlds.keep': 'New world kept',
	'instances.operation.resume': 'Operation resumed',
	'instances.operation.abandon': 'Operation abandoned',
	'jobs.cancel': 'Job cancelled',
	'instances.mods.install': 'Mod installed',
	'instances.mods.update': 'Mods updated',
	'instances.mods.uninstall': 'Mods uninstalled',
	'instances.mods.enable': 'Mod enabled',
	'instances.mods.disable': 'Mod disabled',
	'instances.mods.lock': 'Mod version locked',
	'instances.mods.unlock': 'Mod version unlocked',
	'instances.mods.skip': 'Mod version skipped',
	'instances.mods.allow': 'Mod versions allowed again',
	'instances.settings.update': 'Settings changed',
	'instances.configs.write': 'Config file edited',
	'instances.configs.delete': 'Config file deleted',
	'instances.commands.send': 'Command sent',
	'instances.players.adminlist.txt.write': 'Admins list edited',
	'instances.players.bannedlist.txt.write': 'Banned list edited',
	'instances.players.permittedlist.txt.write': 'Allowlist edited',
	'schedules.create': 'Schedule created',
	'schedules.update': 'Schedule changed',
	'schedules.delete': 'Schedule deleted',
	'schedules.run': 'Schedule run now',
	'users.password.change': 'Password changed',
	'users.session.revoke': 'Device signed out',
	'auth.login.blocked': 'Sign-ins blocked',
	'users.create': 'User created',
	'users.update': 'User changed',
	'users.delete': 'User deleted',
	'users.password.reset': 'Password reset',
	'instance.clone': 'Server cloned',
	'instances.password.read': 'Server password viewed',
	'panel.settings': 'Panel settings',
	'orphans.remove': 'Orphan container removed',
	'leftovers.delete': "Deleted server's data removed",
	'instances.grants.write': 'Access given',
	'instances.grants.delete': 'Access removed',
	'invites.issue': 'Invite created',
	'invites.redeem': 'Invite used',
	'invites.revoke': 'Invite revoked',
	'instance.adopt': 'Container adopted',
	'instances.backups.remote_copy': 'Remote upload started',
	'instances.backups.remote_retry': 'Remote upload retried',
	'instances.backups.remote_cancel': 'Remote upload cancelled',
	'instances.backups.acknowledge_world': 'Backup warning acknowledged',
	'instances.backups.keep': 'Backup kept or released',
	'instances.acknowledge': 'Error state cleared',
	'instances.worlds.import_backup': "World imported from a server's backup",
	'instances.world_tools.run': 'World tool run',
	'instances.status.update': 'Status page changed',
	'instances.status.published': 'Status page published',
	'instances.status.unpublished': 'Status page unpublished',
	'remote_backups.destination.update': 'Remote destination changed',
	'remote_backups.destination.test': 'Remote destination tested',
	'remote_backups.connection.create': 'Rclone connection set up',
	'shutdowns.create': 'Host shutdown scheduled',
	'shutdowns.delete': 'Host shutdown cancelled',
	'notifications.manage': 'Notifications changed'
} satisfies Record<string, string>;

/** An action the daemon writes. */
export type AuditActionName = keyof typeof LABELS;

const OUTCOMES: Record<AuditOutcome, { label: string; variant: BadgeVariant }> = {
	requested: { label: 'In progress', variant: 'outline' },
	succeeded: { label: 'Completed', variant: 'secondary' },
	failed: { label: 'Failed', variant: 'destructive' },
	cancelled: { label: 'Cancelled', variant: 'outline' }
};

/** A schedule or job kind in words; a chain is what the schedule form calls a sequence. */
const spaced = (name: string) => (name === 'chain' ? 'sequence' : name.replaceAll('_', ' '));

/** A table entry by its own key: an action named like an Object method finds nothing. */
const own = <T>(table: Record<string, T>, key: string): T | undefined =>
	Object.hasOwn(table, key) ? table[key] : undefined;

const upperFirst = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** A readable name for an action: the known label, else the dotted name in words. */
export function label(action: string): string {
	return own(LABELS, action) ?? upperFirst(spaced(action.replaceAll('.', ' ')));
}

/** The badge text for an outcome, or null when the entry carries none. */
export function outcomeLabel(outcome: AuditOutcome | null): string | null {
	return outcome ? (own(OUTCOMES, outcome)?.label ?? outcome) : null;
}

export function outcomeVariant(outcome: AuditOutcome | null): BadgeVariant {
	return (outcome && own(OUTCOMES, outcome)?.variant) || 'outline';
}

type Subject = Pick<AuditEntry, 'actor' | 'user_id'>;

/** The actor as the trail names them: the name at the time, or what became of them. */
export function actorName(entry: Subject): string {
	return entry.actor ?? (entry.user_id ? 'deleted user' : 'the panel');
}

type Target = Pick<AuditEntry, 'instance' | 'instance_id'>;

/** The server's name at the time, "deleted server" once it is gone, null for no server. */
export function serverName(entry: Target): string | null {
	return entry.instance ?? (entry.instance_id ? 'deleted server' : null);
}

/** Parses an entry's detail as an object; null when it is anything else. */
function parse(raw: string | null): Detail | null {
	if (!raw) return {};
	try {
		const value: unknown = JSON.parse(raw);
		return isObject(value) ? value : null;
	} catch {
		return null;
	}
}

function isObject(value: unknown): value is Detail {
	return value !== null && typeof value === 'object' && !Array.isArray(value);
}

const text = (value: unknown): string =>
	typeof value === 'string' ? value : typeof value === 'number' ? String(value) : '';

const objects = (value: unknown): Detail[] => (Array.isArray(value) ? value.filter(isObject) : []);

/** Whether a recorded schedule step can be described; anything else is skipped. */
const isStep = (value: unknown): value is ChainStep =>
	isObject(value) && typeof value.type === 'string';

/** A value as it reads in a change: absent and empty are said so rather than left blank. */
function show(value: unknown): string {
	if (value === undefined || value === null) return '(none)';
	if (value === '') return '(empty)';
	return typeof value === 'object' ? JSON.stringify(value) : String(value);
}

function rowOf(change: Detail): ChangeRow {
	const secret = change.secret === true;
	return {
		field: text(change.field) || '(unnamed)',
		from: secret ? '' : show(change.from),
		to: secret ? '' : show(change.to),
		secret
	};
}

/** The structured changes an entry recorded, empty when its detail carries none. */
export function changes(detail: string | null): ChangeRow[] {
	const d = parse(detail);
	if (!d) return [];
	if (Array.isArray(d.changes)) return objects(d.changes).map(rowOf);
	if (Array.isArray(d.packages)) {
		return objects(d.packages).map((p) => rowOf({ field: p.full_name, from: p.from, to: p.to }));
	}
	if (text(d.full_name) && d.to !== undefined) {
		return [rowOf({ field: d.full_name, from: d.from, to: d.to })];
	}
	return [];
}

/** The first two items, then a count of the rest. */
function listed(items: string[]): string {
	if (items.length <= 2) return items.join(' and ');
	return `${items[0]}, ${items[1]} and ${items.length - 2} more`;
}

function changePhrase(row: ChangeRow): string {
	return row.secret ? `the ${row.field}` : `${row.field} from ${row.from} to ${row.to}`;
}

/** A schedule change, with a chain's new steps said as the schedule list says them. */
function schedulePhrase(row: ChangeRow): string {
	const steps = row.field === 'steps' ? parse(row.to)?.steps : undefined;
	return Array.isArray(steps)
		? `steps to "${describeSteps(steps.filter(isStep))}"`
		: changePhrase(row);
}

function configPhrase(row: ChangeRow): string {
	return row.secret ? `${row.field} (value hidden)` : `${row.field} ${row.from} → ${row.to}`;
}

const clip = (raw: string, max = 120) => (raw.length > max ? `${raw.slice(0, max)}…` : raw);

/** What a rollback brought back. Its entry names only what differs from mods, config files and settings. */
function rolledBack(d: Detail): string {
	const name = text(d.name) || '(unnamed)';
	const world = d.world ? ['world'] : [];
	const more = [...(d.game ? ['game'] : []), ...world];
	const consent = d.allow_new_world ? ', accepting that a new world may start' : '';
	if (d.mods !== false && d.configs !== false) {
		const its = more.length > 0 ? ` and its ${more.join(' and ')}` : '';
		return `rolled back to setup ${name}${its}${consent}`;
	}
	const parts = [
		...(d.mods === false ? [] : ['mods']),
		...(d.configs === false ? [] : ['config files']),
		...(d.mods_only ? [] : ['settings']),
		...more
	];
	return `rolled back only the ${new Intl.ListFormat('en-GB').format(parts)} to setup ${name}${consent}`;
}

/**
 * Builds the phrase that follows the actor, or "" to fall back to the raw detail. `server` is the name to say for the server the
 * entry is about, empty when there is none; `on` is the same as a trailing " on X". `who` names
 * a user id the detail carries.
 */
type Phrase = (d: Detail, server: string, on: string, who: (id: unknown) => string) => string;

/** Channel and rule changes, audited as notifications.manage for one server and as
 * panel.settings for the shared ones. */
export const NOTIFY_OPERATIONS: Record<string, string> = {
	alert_rule_create: 'added a notification rule',
	alert_rule_update: 'changed a notification rule',
	alert_rule_delete: 'deleted a notification rule',
	alert_rule_test: 'sent a test notification',
	webhook_create: 'added a notification channel',
	webhook_update: 'changed a notification channel',
	webhook_delete: 'deleted a notification channel',
	webhook_test: 'tested a notification channel'
};

/** The panel operations audited under panel.settings that read as a sentence. */
export const PANEL_OPERATIONS: Record<string, Phrase> = {
	deep_checks: () => 'ran the deep checks',
	cache_prune: (d) =>
		Array.isArray(d.builds)
			? `deleted cached game ${d.builds.length === 1 ? 'build' : 'builds'} ${d.builds.join(', ')}`
			: 'pruned the unused cache',
	discord_update: () => 'changed the Discord bot settings',
	discord_delete: () => 'removed the Discord bot',
	key_rotate: () => 'rotated the master key',
	export: (d) => `exported the panel${text(d.mode) ? ` (${text(d.mode)})` : ''}`,
	export_download: (d) => `downloaded the panel export ${text(d.filename)}`.trim(),
	support_bundle: () => 'downloaded a support bundle',
	// Without a server the channel or rule is a shared one; a test names a single channel.
	...Object.fromEntries(
		Object.entries(NOTIFY_OPERATIONS).map(([op, said]) => [
			op,
			() =>
				op.endsWith('_test') ? said : said.replace(' a notification ', ' a shared notification ')
		])
	)
};

/** World tool actions by what they do. */
const WORLD_TOOLS: Record<string, (d: Detail) => string> = {
	zones_reset: () => 'reset zones',
	world_clean: () => 'cleaned the world',
	upgrade: (d) => `ran the Upgrade World operation ${text(d.operation)}`.trim(),
	run: () => 'ran FreshWorld'
};

const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** A player list saved, with how many entries it now holds when the entry records it. */
const playerList =
	(list: string): Phrase =>
	(d, _, on) =>
		`edited the ${list}${on}${typeof d.entries === 'number' ? ` (${count(d.entries, 'entry', 'entries')})` : ''}`;

/** What a start confirmed about a world its game cannot read, "" for an ordinary start. */
function unreadableWorld(d: Record<string, unknown>): string {
	if (d.allow_new_world !== true) return '';
	const backup = d.back_up_first === true ? ', after a backup' : ', without a backup';
	return ` with a world its game cannot read${backup}`;
}

/** The sentence for each action the daemon writes. */
const PHRASES: Record<AuditActionName, Phrase> = {
	'orphans.remove': (d) =>
		`removed the unrecoverable container ${text(d.container_name) || ''}`.trim(),
	'leftovers.delete': (d) =>
		`removed the worlds and backups ${text(d.name) || text(d.instance_id) || 'a deleted server'} left`,
	'instances.create': (d) => {
		const name = text(d.name) || 'a server';
		return d.source === 'manifest' ? `created ${name} from a template` : `created ${name}`;
	},
	'instances.start': (d, s) => `started ${s || 'a server'}${unreadableWorld(d)}`,
	'instances.stop': (_, s) => `stopped ${s || 'a server'}`,
	'instances.restart': (_, s) => `restarted ${s || 'a server'}`,
	'instances.delete': (d, s) => {
		const worlds =
			d.keep_worlds === true
				? ' and kept its worlds'
				: d.keep_worlds === false
					? ' and its worlds'
					: '';
		return `deleted ${s || 'a server'}${worlds}`;
	},
	'instances.game.update': (d, _, on) =>
		`updated the game${on}${d.allow_new_world === true ? ' to a build that cannot read its world' : ''}`,
	'instances.game.skip': (d, _, on) => `skipped game build ${text(d.build_id) || '(unknown)'}${on}`,
	'instances.game.allow': (_, __, on) => `allowed every game build again${on}`,
	'instances.update_test.start': (_, __, on) => `started an update test on a copy${on}`,
	'instances.update_test.apply': (_, __, on) => `applied the tested update${on}`,
	'instances.backups.create': (_, __, on) => `created a backup${on}`,
	'instances.backups.restore': (_, __, on) => `restored a backup${on}`,
	'instances.backups.delete': (_, __, on) => `deleted a backup${on}`,
	'instances.setups.save': (d, _, on) =>
		`saved mod history version ${text(d.name) || '(unnamed)'}${on}`,
	'instances.setups.restore': (d, _, on) => `restored setup ${text(d.name) || '(unnamed)'}${on}`,
	'instances.setups.rollback': (d, _, on) => rolledBack(d) + on,
	'instances.setups.delete': (d, _, on) => `deleted setup ${text(d.name) || '(unnamed)'}${on}`,
	'instances.setups.keep': (d, _, on) => {
		const name = text(d.name) || '(unnamed)';
		return d.kept === false
			? `stopped keeping setup ${name}${on}`
			: `marked setup ${name}${on} to be kept`;
	},
	'instances.worlds.import': (d, _, on) => `imported world ${text(d.world) || '(unnamed)'}${on}`,
	'instances.worlds.restore': (d, _, on) => `restored world ${text(d.world) || '(unnamed)'}${on}`,
	'instances.worlds.delete': (d, _, on) => `deleted world ${text(d.world) || '(unnamed)'}${on}`,
	'instances.worlds.keep': (_, __, on) => `kept the new world${on}`,
	'instances.operation.resume': (_, __, on) => `resumed an interrupted operation${on}`,
	'instances.operation.abandon': (_, __, on) => `abandoned an interrupted operation${on}`,
	'jobs.cancel': (d, _, on) => `cancelled a ${spaced(text(d.kind)) || 'background'} job${on}`,
	'instances.mods.install': (d, _, on) => {
		const name = text(d.full_name) || 'a mod';
		const from = text(d.from);
		const to = text(d.to);
		if (from && to) return `changed ${name} from ${from} to ${to}${on}`;
		return `installed ${name}${to ? ` ${to}` : ''}${on}`;
	},
	'instances.mods.update': (d, _, on) => {
		const packages = objects(d.packages);
		if (packages.length !== 1) {
			return `updated ${packages.length > 1 ? `${packages.length} mods` : 'mods'}${on}`;
		}
		const [p] = packages;
		const name = text(p.full_name) || 'a mod';
		return text(p.from) && text(p.to)
			? `updated ${name} from ${text(p.from)} to ${text(p.to)}${on}`
			: `updated ${name}${on}`;
	},
	'instances.mods.uninstall': (d, _, on) => {
		const names = Array.isArray(d.full_names) ? d.full_names.map(text).filter(Boolean) : [];
		return names.length === 1
			? `uninstalled ${names[0]}${on}`
			: `uninstalled ${names.length > 1 ? `${names.length} mods` : 'mods'}${on}`;
	},
	'instances.mods.enable': (d, _, on) => `enabled ${text(d.full_name) || 'a mod'}${on}`,
	'instances.mods.disable': (d, _, on) => `disabled ${text(d.full_name) || 'a mod'}${on}`,
	'instances.mods.lock': (d, _, on) => {
		const version = text(d.version);
		return `locked ${text(d.full_name) || 'a mod'}${version ? ` at ${version}` : ''}${on}`;
	},
	'instances.mods.unlock': (d, _, on) => `unlocked ${text(d.full_name) || 'a mod'}${on}`,
	'instances.mods.skip': (d, _, on) =>
		`skipped ${text(d.full_name) || 'a mod'} ${text(d.version) || '(unknown version)'}${on}`,
	'instances.mods.allow': (d, _, on) =>
		`allowed ${text(d.full_name) ? `${text(d.full_name)} updates` : 'every mod update'} again${on}`,
	'instances.settings.update': (d, _, on) => {
		const rows = objects(d.changes).map(rowOf);
		return rows.length ? `changed ${listed(rows.map(changePhrase))}${on}` : `changed settings${on}`;
	},
	'instances.configs.write': (d, _, on) => {
		const file = text(d.file) || 'a config file';
		const rows = objects(d.changes).map(rowOf);
		return rows.length
			? `edited ${file}${on}: ${listed(rows.map(configPhrase))}`
			: `edited ${file}${on}`;
	},
	'instances.configs.delete': (d, _, on) => `deleted ${text(d.file) || 'a config file'}${on}`,
	'instances.players.adminlist.txt.write': playerList('admins list'),
	'instances.players.bannedlist.txt.write': playerList('banned list'),
	'instances.players.permittedlist.txt.write': playerList('allowlist'),
	'instances.commands.send': (d, _, on) => {
		const command = text(d.command);
		return command ? `sent command '${command}'${on}` : `sent a command${on}`;
	},
	'schedules.create': (d, _, on) => {
		const cron = text(d.cron);
		return `created a ${spaced(text(d.kind)) || 'maintenance'} schedule${cron ? ` (${cron})` : ''}${
			d.enabled === false ? ', disabled' : ''
		}${on}`;
	},
	'schedules.update': (d, _, on) => {
		const rows = objects(d.changes).map(rowOf);
		return `changed the ${spaced(text(d.kind)) || 'maintenance'} schedule${on}${
			rows.length ? `: ${listed(rows.map(schedulePhrase))}` : ''
		}`;
	},
	'schedules.run': (d, _, on) =>
		`ran the ${spaced(text(d.kind)) || 'maintenance'} schedule now${on}`,
	'schedules.delete': (d, _, on) => {
		const cron = text(d.cron);
		return `deleted the ${spaced(text(d.kind)) || 'maintenance'} schedule${cron ? ` (${cron})` : ''}${on}`;
	},
	'instance.clone': (d, s) =>
		`cloned ${s || 'a server'}${text(d.destination_name) ? ` as ${text(d.destination_name)}` : ''}`,
	'instances.password.read': (_, s) => `viewed the password of ${s || 'a server'}`,
	'users.create': (d) =>
		`created the user ${text(d.username) || '(unnamed)'}${text(d.role) ? ` as ${text(d.role)}` : ''}`,
	'users.update': (d) =>
		`changed ${text(d.username) || 'a user'} to ${text(d.role) || 'their role'}, ${
			d.disabled === true ? 'disabled' : 'enabled'
		}`,
	'users.delete': (d) => `deleted the user ${text(d.username) || '(unnamed)'}`,
	'users.password.reset': (d) => `reset the password of ${text(d.username) || 'a user'}`,
	'users.session.revoke': () => 'signed one of their devices out',
	'auth.login.blocked': (d) =>
		`blocked sign-ins to ${text(d.username) || 'an account'} after repeated failures`,
	'users.password.change': (d) => (text(d.target_user_id) ? 'changed their password' : ''),
	'instances.grants.write': (d, s, _, who) => {
		const extras = Array.isArray(d.perms) ? d.perms.length : 0;
		return `gave ${who(d.user_id)} ${text(d.role) || 'some'} access to ${s || 'a server'}${
			extras ? ` with ${count(extras, 'extra capability', 'extra capabilities')}` : ''
		}`;
	},
	'instances.grants.delete': (d, s, _, who) =>
		`removed the access of ${who(d.user_id)} to ${s || 'a server'}`,
	'invites.issue': (d) => {
		const servers = Array.isArray(d.instance_ids) ? d.instance_ids.length : 0;
		return `created an invite${servers ? ` to ${count(servers, 'server', 'servers')}` : ''}${
			text(d.grant_role) ? ` as ${text(d.grant_role)}` : ''
		}`;
	},
	'invites.redeem': () => 'joined with an invite',
	'invites.revoke': () => 'revoked an invite',
	'instance.adopt': (_, s) => `adopted the existing container of ${s || 'a server'}`,
	'instances.backups.remote_copy': (_, __, on) => `started uploading a backup${on}`,
	'instances.backups.remote_retry': (_, __, on) => `retried a remote upload${on}`,
	'instances.backups.remote_cancel': (_, __, on) => `cancelled a remote upload${on}`,
	'instances.backups.acknowledge_world': (_, __, on) => `acknowledged the warning on a backup${on}`,
	'instances.backups.keep': (d, _, on) =>
		d.kept === false ? `stopped keeping a backup${on}` : `marked a backup${on} to be kept`,
	'instances.acknowledge': (_, s) => `cleared the error state of ${s || 'a server'}`,
	'instances.worlds.import_backup': (d, _, on) =>
		`imported world ${text(d.world) || '(unnamed)'} from a server's backup${on}`,
	'instances.world_tools.run': (d, _, on) => {
		const tool = own(WORLD_TOOLS, text(d.action));
		return tool ? `${tool(d)}${on}` : '';
	},
	'instances.status.update': (d, _, on) => {
		const rows = objects(d.changes).map(rowOf);
		return rows.length
			? `changed the status page${on}: ${listed(rows.map(changePhrase))}`
			: `changed the status page${on}`;
	},
	'instances.status.published': (_, s) => `published the status page of ${s || 'a server'}`,
	'instances.status.unpublished': (_, s) => `unpublished the status page of ${s || 'a server'}`,
	'remote_backups.destination.update': (d) =>
		`changed the remote backup destination${
			typeof d.enabled === 'boolean' ? `, ${d.enabled ? 'on' : 'off'}` : ''
		}`,
	'remote_backups.destination.test': () => 'tested the remote backup destination',
	'remote_backups.connection.create': (d) =>
		`set up the rclone connection ${text(d.name) || '(unnamed)'}${
			text(d.provider) ? ` (${text(d.provider)})` : ''
		}`,
	'shutdowns.create': (d) =>
		text(d.power_off_at)
			? `scheduled a host shutdown for ${formatInstant(text(d.power_off_at))}`
			: 'scheduled a host shutdown',
	'shutdowns.delete': () => 'cancelled a scheduled host shutdown',
	'notifications.manage': (d, _, on) => {
		const said = own(NOTIFY_OPERATIONS, text(d.operation));
		return said ? `${said}${on}` : '';
	},
	// Only operations with a sentence; the rest keep their raw detail, which names them.
	'panel.settings': (d, s, on, who) =>
		own(PANEL_OPERATIONS, text(d.operation))?.(d, s, on, who) ?? ''
};

/**
 * One sentence for an entry: who did what to which server. An action this file does not know,
 * or a detail that is not the JSON object the action records, reads as the action's name and
 * the detail as stored. `names` maps user ids to usernames, for a user the detail names.
 */
export function describe(entry: AuditEntry, names?: ReadonlyMap<string, string>): string {
	// A username is kept as written; only the stand-ins for a missing one are capitalised.
	const actor = entry.actor ?? upperFirst(actorName(entry));
	const phrase = own(PHRASES, entry.action);
	const detail = phrase ? parse(entry.detail) : null;
	if (phrase && detail) {
		const server = entry.instance ?? (entry.instance_id ? 'a deleted server' : '');
		const who = (id: unknown) => names?.get(text(id)) || 'a user';
		const said = phrase(detail, server, server ? ` on ${server}` : '', who);
		if (said) return `${actor} ${said}`;
	}
	const raw = entry.detail ? `: ${clip(entry.detail)}` : '';
	return `${actor}: ${label(entry.action)}${raw}`;
}

const DAY = /^\d{4}-\d{2}-\d{2}$/;

function startOf(day: string): number {
	if (!DAY.test(day)) return NaN;
	const [year, month, date] = day.split('-').map(Number);
	const start = new Date(year, month - 1, date);
	return start.getFullYear() === year && start.getMonth() === month - 1 && start.getDate() === date
		? start.getTime()
		: NaN;
}

/**
 * The half-open window covering local days from `from` to `to` inclusive, as the daemon takes
 * it. An empty or malformed day leaves that end open.
 */
export function dayRange(from: string, to: string): { since?: string; until?: string } {
	const start = startOf(from);
	const end = startOf(to);
	const iso = (ms: number) => new Date(ms).toISOString().replace('.000Z', 'Z');
	const nextDay = (day: string) => {
		const [year, month, date] = day.split('-').map(Number);
		return new Date(year, month - 1, date + 1).getTime();
	};
	return {
		since: Number.isNaN(start) ? undefined : iso(start),
		until: Number.isNaN(end) ? undefined : iso(nextDay(to))
	};
}
