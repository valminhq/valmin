import type { GameKind, RuleKind } from '#lib/api/notifications.js';
import type { InboxKind } from '#lib/api/inbox.js';
import { CONDITION_SENTENCE } from '#lib/conditions.js';
import { GAME_EVENTS } from '#lib/game-events.js';
import type { NotifyEvent } from '#lib/message.js';
import { withDaemon, type DescribedEvent } from '#lib/notification-defaults.js';

/** An event the Notifications page sets up: a condition the panel watches, or a server's start,
 * stop or a power cut. Samples are made up for the preview. */
export type PanelEvent = NotifyEvent<
	Exclude<RuleKind, GameKind>,
	'Server status' | 'Problems' | 'Maintenance'
>;

const SERVER_TIME = '17 Oct 2026, 15:12 UTC';

/** A condition's event: its message fields, each with a sample value, and a sample of what to
 * do. */
function condition(
	kind: InboxKind,
	group: PanelEvent['group'],
	label: string,
	fields: [key: string, sample: string][],
	whatToDo: string
): DescribedEvent<PanelEvent['kind'], PanelEvent['group']> {
	return {
		kind,
		group,
		label,
		when: `${CONDITION_SENTENCE[kind]}.`,
		placeholders: [...fields.map(([key]) => key), 'what_to_do', 'server', 'event'],
		sample: { ...Object.fromEntries(fields), what_to_do: whatToDo }
	};
}

const DESCRIBED: DescribedEvent<PanelEvent['kind'], PanelEvent['group']>[] = [
	{
		kind: 'server_started',
		group: 'Server status',
		label: 'Server started',
		when: 'Valmin started or restarted a server and its world has loaded. On crossplay, once it has a join code.',
		placeholders: ['server_name', 'world', 'join_code', 'port', 'time', 'server', 'event'],
		sample: {
			server_name: 'Midgard PvE',
			world: 'Dedicated',
			join_code: '482913',
			port: '2456',
			time: SERVER_TIME
		}
	},
	{
		kind: 'server_stopped',
		group: 'Server status',
		label: 'Server stopped',
		when: 'Valmin stopped a server: by hand, by auto-stop or for a power cut.',
		placeholders: ['reason', 'server_name', 'world', 'time', 'server', 'event'],
		sample: {
			reason: 'Stopped by alex',
			server_name: 'Midgard PvE',
			world: 'Dedicated',
			time: SERVER_TIME
		}
	},
	{
		kind: 'instance_down',
		group: 'Server status',
		label: 'Stopped unexpectedly',
		when: 'A server stopped or restarted on its own: a crash, an out-of-memory kill or a host reboot.',
		placeholders: ['status', 'reason', 'what_to_do', 'time', 'server', 'event'],
		sample: {
			status: 'Running again',
			reason: 'Container exited.',
			what_to_do:
				'Anyone playing was disconnected. Check the server’s console log for why it went down.',
			time: SERVER_TIME
		}
	},
	{
		kind: 'backup_failed',
		group: 'Server status',
		label: 'Backup failed',
		when: 'A backup failed. Sent for every failure; Job failed covers every kind of job and posts once until the job next succeeds.',
		placeholders: ['reason', 'what_to_do', 'job_id', 'server', 'event'],
		sample: {
			reason: 'The archive could not be written.',
			what_to_do:
				'Open Operations on the server’s overview for the full log, then run the backup again.',
			job_id: '019a4c2e-7b1d-7f3a-9c55-2d8e4b6a1f00'
		}
	},
	{
		kind: 'game_updated',
		group: 'Server status',
		label: 'Server updated',
		when: 'A new game build or tested mod updates were installed on a server.',
		placeholders: ['build', 'mods', 'time', 'server', 'event'],
		sample: {
			build: '20012345',
			mods: 'ValheimModding-Jotunn 2.20.2',
			time: SERVER_TIME
		}
	},
	{
		kind: 'new_game_build',
		group: 'Server status',
		label: 'New game build',
		when: 'Steam published a game build Valmin has not seen before. Sent once for each build; Update available posts for each server that is behind.',
		placeholders: ['build', 'what_to_do', 'event'],
		sample: {
			build: '20012345',
			what_to_do: 'Stop each server, then update it from its page in Valmin.'
		}
	},
	{
		kind: 'update_test_finished',
		group: 'Maintenance',
		label: 'Update test finished',
		when: 'An update test on a copy of a server ended, whether every mod loaded or not.',
		placeholders: ['status', 'build', 'mods', 'failed_mods', 'time', 'server', 'event'],
		sample: {
			status: 'Not every mod loaded: 1 failed: EpicLoot. Not applied.',
			build: '21981590 to 22110001',
			mods: 'ValheimModding-Jotunn 2.20.2, RandyKnapp-EpicLoot 0.10.4',
			failed_mods: 'RandyKnapp-EpicLoot',
			time: SERVER_TIME
		}
	},
	{
		kind: 'power_cut',
		group: 'Server status',
		label: 'Power cut soon',
		when: 'A planned power cut is seven minutes away and running servers are about to stop.',
		placeholders: ['power_off', 'stop_at', 'servers', 'event'],
		sample: {
			power_off: '17 Oct 2026, 23:00 UTC',
			stop_at: '17 Oct 2026, 22:55 UTC',
			servers: 'Midgard, Ashlands'
		}
	},
	{
		kind: 'sign_ins_blocked',
		group: 'Server status',
		label: 'Sign-ins blocked',
		when: 'Too many failed sign-ins for one account, from anywhere, and the panel starts refusing it. Sent at most once an hour for each account.',
		placeholders: ['username', 'address', 'event'],
		sample: { username: 'bea', address: '203.0.113.7' }
	},
	condition(
		'crash_loop',
		'Problems',
		'Crash loop',
		[['stops', '3 in the last 30 minutes']],
		'Check the server’s console log for the error that stops it.'
	),
	condition(
		'instance_error',
		'Problems',
		'Server error',
		[['reason', 'The server used all 4096 MB its memory limit allows, so the kernel stopped it.']],
		'Open the server in Valmin and choose Check this server. Its last failed job has the cause.'
	),
	condition(
		'unclean_stop',
		'Problems',
		'Unclean stop',
		[['job', 'Stop']],
		'Recent progress may be lost. Check the world before players rejoin, and restore a backup if it is damaged.'
	),
	condition(
		'world_not_loaded',
		'Problems',
		'World not loaded',
		[['since', '26 Dec 2026, 14:02 UTC']],
		'Stop the server so nobody plays in the new world, then restore the newest backup from before that. Another start can delete what was played since.'
	),
	condition(
		'save_overdue',
		'Problems',
		'Save overdue',
		[['last_save', '17 Oct 2026, 14:02 UTC']],
		'Stopping the server now may lose everything since then. Check free disk space and the console first.'
	),
	condition(
		'job_failed',
		'Problems',
		'Job failed',
		[['reason', 'The archive could not be written.']],
		'Open Operations on the server’s overview for the full log, then try the job again.'
	),
	condition(
		'backup_attention',
		'Problems',
		'Backup needs a look',
		[
			['backup', '1 Nov 2026, 18:44 UTC'],
			[
				'findings',
				'the world is 4.0 MiB, under half of the 17.2 MiB in the archive of 2026-10-21 19:24 UTC'
			]
		],
		'Check the server log around the time of that backup. If the world is damaged, restore the newest backup without a warning from before the warnings began; if the change was intended, acknowledge the warning on the Backups page.'
	),
	condition(
		'mods_failed',
		'Problems',
		'Mods failed to load',
		[
			['mods', 'Jotunn, EpicLoot (skipped)'],
			['reason', 'Error loading [Jotunn 2.20.1]: missing dependency']
		],
		'Open the server’s Mods page, where the loader log says why. Update or disable the named mods, then restart the server.'
	),
	condition(
		'job_stuck',
		'Problems',
		'Job stuck',
		[['running', '1 hour 12 minutes']],
		'Check the job’s progress in Valmin, and cancel it if it is not moving.'
	),
	condition(
		'update_available',
		'Maintenance',
		'Update available',
		[
			['installed', '19841237'],
			['available', '20012345']
		],
		'Stop the server, then update it from its page in Valmin.'
	),
	condition(
		'mod_updates',
		'Maintenance',
		'Mod updates',
		[
			['count', '2'],
			['mods', 'RandyKnapp-EpicLoot 0.10.3 → 0.10.4, ValheimModding-Jotunn 2.20.1 → 2.20.2']
		],
		'Review the updates on the server’s Mods page. Test them on a copy first if friends are playing.'
	),
	condition(
		'restart_required',
		'Maintenance',
		'Restart required',
		[],
		'Restart the server when no one is playing.'
	),
	condition(
		'stale_backup',
		'Maintenance',
		'Backups stale',
		[
			['schedule', 'Every 6 hours'],
			['last_backup', '17 Oct 2026, 03:00 UTC']
		],
		'Check the server’s recent backup jobs for failures.'
	),
	condition(
		'low_disk',
		'Maintenance',
		'Low disk',
		[
			['free', '4.5 GB'],
			['alarm', '10 GB']
		],
		'Delete old backups, worlds, saved setups or, on the Cache page, older game versions, or free space on the host. Backups and updates fail once the disk is full.'
	)
];

/** Every panel event a rule can send, with what the daemon sends for it. */
export const PANEL_EVENTS: PanelEvent[] = DESCRIBED.map((e) => withDaemon(e));

/** Every event a rule can send, in the order the rule editor offers them. */
export const NOTIFY_EVENTS: NotifyEvent[] = [...PANEL_EVENTS, ...GAME_EVENTS];

/** The event a rule kind sends. */
export const eventOf = (kind: RuleKind): NotifyEvent =>
	NOTIFY_EVENTS.find((e) => e.kind === kind) ?? NOTIFY_EVENTS[0];

/** The groups events are offered in, each with when its messages go out. */
export const GROUPS: { name: string; note: string; game?: boolean }[] = [
	{ name: 'Server status', note: 'Sent each time it happens, and not at all during quiet hours.' },
	{
		name: 'Problems',
		note: 'Sent when the problem starts. When it clears, the same message is edited to show it’s resolved.'
	},
	{
		name: 'Maintenance',
		note: 'Sent when it starts. When it clears, the same message is edited to show it’s resolved.'
	},
	{
		name: 'Players',
		note: 'A player’s joins and leaves are posted at most once a minute.',
		game: true
	},
	{
		name: 'Bosses',
		note: 'Bosses are found from the game itself, so modded bosses are reported too.',
		game: true
	},
	{
		name: 'Raids',
		note: 'A raid already running when the server restarts is not posted again.',
		game: true
	}
];

/** The rules Add starter rules creates: what an administrator has to know about a server, and low
 * disk and new game builds where rules may be host-wide. */
export const starterKinds = (hostWide: boolean): RuleKind[] => [
	'instance_down',
	'world_not_loaded',
	'backup_failed',
	'mods_failed',
	'backup_attention',
	'save_overdue',
	...(hostWide ? (['low_disk', 'new_game_build'] as const) : [])
];
/** Kinds whose messages show a time, so a rule can choose the zone. */
export const TIMED: RuleKind[] = [
	'power_cut',
	'server_started',
	'server_stopped',
	'stale_backup',
	'backup_attention',
	'save_overdue',
	'world_not_loaded',
	'instance_down',
	'game_updated',
	'update_test_finished'
];

/** A template without the lines that show any of hidden, for a rule that hid fields before
 * templates could. */
export function withoutFields(template: string, hidden: string[]): string {
	return template
		.split('\n')
		.filter((line) => !hidden.some((key) => line.includes(`{${key}}`)))
		.join('\n');
}

/** Minutes from midnight as the HH:MM a time input holds. */
export function clock(minutes: number): string {
	const pad = (n: number) => String(n).padStart(2, '0');
	return `${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`;
}

/** An HH:MM time as minutes from midnight. */
export const minutesOf = (hhmm: string) => Number(hhmm.slice(0, 2)) * 60 + Number(hhmm.slice(3, 5));
