import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AuditEntry, AuditOutcome } from '#lib/api/admin.js';
import {
	actorName,
	changes,
	dayRange,
	describe as summarise,
	label,
	outcomeLabel,
	outcomeVariant,
	serverName
} from './audit';

function entry(overrides: Partial<AuditEntry> = {}): AuditEntry {
	return {
		id: 'a-1',
		user_id: 'u-1',
		actor: 'Alex',
		instance_id: 'inst-a',
		instance: 'Viking World',
		action: 'instances.start',
		detail: '{}',
		ip: '203.0.113.7',
		outcome: 'succeeded',
		job_id: null,
		job_error: null,
		created_at: '2026-09-20T12:00:00Z',
		...overrides
	};
}

const json = JSON.stringify;

describe('summaries of recorded actions', () => {
	const cases: [name: string, action: string, detail: unknown, expected: string][] = [
		['start', 'instances.start', {}, 'Alex started Viking World'],
		[
			'start anyway',
			'instances.start',
			{ allow_new_world: true },
			'Alex started Viking World with a world its game cannot read, without a backup'
		],
		[
			'start anyway after a backup',
			'instances.start',
			{ allow_new_world: true, back_up_first: true },
			'Alex started Viking World with a world its game cannot read, after a backup'
		],
		[
			'update to a build that cannot read the world',
			'instances.game.update',
			{ allow_new_world: true },
			'Alex updated the game on Viking World to a build that cannot read its world'
		],
		[
			'a ban list edit',
			'instances.players.bannedlist.txt.write',
			{ entries: 3 },
			'Alex edited the banned list on Viking World (3 entries)'
		],
		[
			'an admin list edit',
			'instances.players.adminlist.txt.write',
			{ entries: 1 },
			'Alex edited the admins list on Viking World (1 entry)'
		],
		[
			'an allowlist edit with no count',
			'instances.players.permittedlist.txt.write',
			{},
			'Alex edited the allowlist on Viking World'
		],
		['stop', 'instances.stop', {}, 'Alex stopped Viking World'],
		['restart', 'instances.restart', {}, 'Alex restarted Viking World'],
		[
			'delete keeping worlds',
			'instances.delete',
			{ keep_worlds: true },
			'Alex deleted Viking World and kept its worlds'
		],
		[
			'delete with worlds',
			'instances.delete',
			{ keep_worlds: false },
			'Alex deleted Viking World and its worlds'
		],
		['delete without the flag', 'instances.delete', {}, 'Alex deleted Viking World'],
		[
			'clone',
			'instance.clone',
			{ destination_name: 'Viking World copy' },
			'Alex cloned Viking World as Viking World copy'
		],
		['password viewed', 'instances.password.read', {}, 'Alex viewed the password of Viking World'],
		[
			'user created',
			'users.create',
			{ username: 'bjorn', role: 'member' },
			'Alex created the user bjorn as member'
		],
		[
			'user changed',
			'users.update',
			{ username: 'bjorn', role: 'admin', disabled: false },
			'Alex changed bjorn to admin, enabled'
		],
		['user deleted', 'users.delete', { username: 'bjorn' }, 'Alex deleted the user bjorn'],
		[
			'password reset',
			'users.password.reset',
			{ username: 'bjorn' },
			'Alex reset the password of bjorn'
		],
		['device signed out', 'users.session.revoke', {}, 'Alex signed one of their devices out'],
		[
			'blocked sign-ins',
			'auth.login.blocked',
			{ username: 'bea' },
			'Alex blocked sign-ins to bea after repeated failures'
		],
		['deep checks', 'panel.settings', { operation: 'deep_checks' }, 'Alex ran the deep checks'],
		['cache prune', 'panel.settings', { operation: 'cache_prune' }, 'Alex pruned the unused cache'],
		[
			'game deletion',
			'panel.settings',
			{ operation: 'cache_prune', builds: ['100', '200'] },
			'Alex deleted cached game builds 100, 200'
		],
		[
			'create from scratch',
			'instances.create',
			{ name: 'Fresh', source: 'new' },
			'Alex created Fresh'
		],
		[
			'create from a template',
			'instances.create',
			{ name: 'Fresh', source: 'manifest' },
			'Alex created Fresh from a template'
		],
		['game update', 'instances.game.update', {}, 'Alex updated the game on Viking World'],
		[
			'game skip',
			'instances.game.skip',
			{ build_id: '22110001' },
			'Alex skipped game build 22110001 on Viking World'
		],
		[
			'game skips ended',
			'instances.game.allow',
			{},
			'Alex allowed every game build again on Viking World'
		],
		['backup create', 'instances.backups.create', {}, 'Alex created a backup on Viking World'],
		[
			'backup restore',
			'instances.backups.restore',
			{ backup_id: 'b-1' },
			'Alex restored a backup on Viking World'
		],
		[
			'backup delete',
			'instances.backups.delete',
			{ backup_id: 'b-1' },
			'Alex deleted a backup on Viking World'
		],
		[
			'setup save',
			'instances.setups.save',
			{ name: 'Working before update' },
			'Alex saved mod history version Working before update on Viking World'
		],
		[
			'setup restore',
			'instances.setups.restore',
			{ name: 'Working before update' },
			'Alex restored setup Working before update on Viking World'
		],
		[
			'setup rollback',
			'instances.setups.rollback',
			{ name: 'Working before update', world: true },
			'Alex rolled back to setup Working before update and its world on Viking World'
		],
		[
			'setup rollback with the game',
			'instances.setups.rollback',
			{ name: 'Old', world: true, game: true, mods_only: true },
			'Alex rolled back to setup Old and its game and world on Viking World'
		],
		[
			'setup rollback of the mods',
			'instances.setups.rollback',
			{ name: 'Old', configs: false, mods_only: true },
			'Alex rolled back only the mods to setup Old on Viking World'
		],
		[
			'setup rollback of the game alone',
			'instances.setups.rollback',
			{ name: 'Old', mods: false, configs: false, game: true, allow_new_world: true },
			'Alex rolled back only the settings and game to setup Old, accepting that a new world may start on Viking World'
		],
		[
			'setup delete',
			'instances.setups.delete',
			{ name: 'Working before update' },
			'Alex deleted setup Working before update on Viking World'
		],
		[
			'setup keep',
			'instances.setups.keep',
			{ name: 'Working before update', kept: true },
			'Alex marked setup Working before update on Viking World to be kept'
		],
		[
			'setup release',
			'instances.setups.keep',
			{ name: 'Working before update', kept: false },
			'Alex stopped keeping setup Working before update on Viking World'
		],
		[
			'world import',
			'instances.worlds.import',
			{ world: 'Midgard' },
			'Alex imported world Midgard on Viking World'
		],
		[
			'world restore',
			'instances.worlds.restore',
			{ world: 'Midgard' },
			'Alex restored world Midgard on Viking World'
		],
		[
			'world delete',
			'instances.worlds.delete',
			{ world: 'Midgard' },
			'Alex deleted world Midgard on Viking World'
		],
		['new world kept', 'instances.worlds.keep', {}, 'Alex kept the new world on Viking World'],
		[
			'resume',
			'instances.operation.resume',
			{},
			'Alex resumed an interrupted operation on Viking World'
		],
		[
			'abandon',
			'instances.operation.abandon',
			{},
			'Alex abandoned an interrupted operation on Viking World'
		],
		[
			'job cancel',
			'jobs.cancel',
			{ job_id: 'j-1', kind: 'game_update' },
			'Alex cancelled a game update job on Viking World'
		],
		[
			'mod version moved down',
			'instances.mods.install',
			{ full_name: 'ExampleMod', from: '2.4.0', to: '2.3.1', source: 'thunderstore' },
			'Alex changed ExampleMod from 2.4.0 to 2.3.1 on Viking World'
		],
		[
			'mod version moved up',
			'instances.mods.install',
			{ full_name: 'ExampleMod', from: '2.3.1', to: '2.4.0', source: 'thunderstore' },
			'Alex changed ExampleMod from 2.3.1 to 2.4.0 on Viking World'
		],
		[
			'first install of a mod',
			'instances.mods.install',
			{ full_name: 'ExampleMod', to: '2.3.1', source: 'thunderstore' },
			'Alex installed ExampleMod 2.3.1 on Viking World'
		],
		[
			'update of one mod',
			'instances.mods.update',
			{ packages: [{ full_name: 'ExampleMod', from: '1.0.0', to: '1.1.0' }] },
			'Alex updated ExampleMod from 1.0.0 to 1.1.0 on Viking World'
		],
		[
			'update of several mods',
			'instances.mods.update',
			{
				packages: [
					{ full_name: 'A', from: '1', to: '2' },
					{ full_name: 'B', from: '1', to: '2' }
				]
			},
			'Alex updated 2 mods on Viking World'
		],
		['update of no listed mods', 'instances.mods.update', {}, 'Alex updated mods on Viking World'],
		[
			'uninstall of one mod',
			'instances.mods.uninstall',
			{ full_names: ['ExampleMod'] },
			'Alex uninstalled ExampleMod on Viking World'
		],
		[
			'uninstall of several mods',
			'instances.mods.uninstall',
			{ full_names: ['A', 'B', 'C'] },
			'Alex uninstalled 3 mods on Viking World'
		],
		[
			'enable',
			'instances.mods.enable',
			{ full_name: 'ExampleMod' },
			'Alex enabled ExampleMod on Viking World'
		],
		[
			'disable',
			'instances.mods.disable',
			{ full_name: 'ExampleMod' },
			'Alex disabled ExampleMod on Viking World'
		],
		[
			'lock',
			'instances.mods.lock',
			{ full_name: 'ExampleMod', version: '2.3.1' },
			'Alex locked ExampleMod at 2.3.1 on Viking World'
		],
		[
			'unlock',
			'instances.mods.unlock',
			{ full_name: 'ExampleMod', version: '2.3.1' },
			'Alex unlocked ExampleMod on Viking World'
		],
		[
			'mod skip',
			'instances.mods.skip',
			{ full_name: 'ExampleMod', version: '2.3.1' },
			'Alex skipped ExampleMod 2.3.1 on Viking World'
		],
		[
			'mod skip ended',
			'instances.mods.allow',
			{ full_name: 'ExampleMod' },
			'Alex allowed ExampleMod updates again on Viking World'
		],
		[
			'every mod skip ended',
			'instances.mods.allow',
			{},
			'Alex allowed every mod update again on Viking World'
		],
		[
			'one setting',
			'instances.settings.update',
			{ changes: [{ field: 'mem_limit_mb', from: 4096, to: 8192 }] },
			'Alex changed mem_limit_mb from 4096 to 8192 on Viking World'
		],
		[
			'a secret setting',
			'instances.settings.update',
			{ changes: [{ field: 'password', secret: true }] },
			'Alex changed the password on Viking World'
		],
		[
			'two settings',
			'instances.settings.update',
			{
				changes: [
					{ field: 'public', from: false, to: true },
					{ field: 'world_name', from: 'Old', to: 'New' }
				]
			},
			'Alex changed public from false to true and world_name from Old to New on Viking World'
		],
		[
			'three settings',
			'instances.settings.update',
			{
				changes: [
					{ field: 'a', from: 1, to: 2 },
					{ field: 'b', from: 3, to: 4 },
					{ field: 'c', from: 5, to: 6 }
				]
			},
			'Alex changed a from 1 to 2, b from 3 to 4 and 1 more on Viking World'
		],
		[
			'a config value',
			'instances.configs.write',
			{
				file: 'example.cfg',
				bytes: 120,
				raw: false,
				changes: [{ field: 'Section.Key', from: '1', to: '2' }]
			},
			'Alex edited example.cfg on Viking World: Section.Key 1 → 2'
		],
		[
			'a secret config value',
			'instances.configs.write',
			{ file: 'example.cfg', changes: [{ field: 'Section.Token', secret: true }] },
			'Alex edited example.cfg on Viking World: Section.Token (value hidden)'
		],
		[
			'a config write with no listed changes',
			'instances.configs.write',
			{ file: 'example.cfg', bytes: 120, raw: true },
			'Alex edited example.cfg on Viking World'
		],
		[
			'a config file deleted',
			'instances.configs.delete',
			{ file: 'example.cfg', installed_mods: [] },
			'Alex deleted example.cfg on Viking World'
		],
		[
			'a command',
			'instances.commands.send',
			{ channel: 'rcon', command: 'save' },
			"Alex sent command 'save' on Viking World"
		],
		[
			'a new schedule',
			'schedules.create',
			{ kind: 'backup', cron: '0 4 * * *', enabled: true },
			'Alex created a backup schedule (0 4 * * *) on Viking World'
		],
		[
			'a new schedule that is off',
			'schedules.create',
			{ kind: 'game_update', cron: '0 5 * * 1', enabled: false },
			'Alex created a game update schedule (0 5 * * 1), disabled on Viking World'
		],
		[
			'a changed schedule',
			'schedules.update',
			{ kind: 'backup', changes: [{ field: 'cron', from: '0 4 * * *', to: '0 5 * * *' }] },
			'Alex changed the backup schedule on Viking World: cron from 0 4 * * * to 0 5 * * *'
		],
		[
			'a schedule whose steps changed',
			'schedules.update',
			{
				kind: 'chain',
				changes: [
					{
						field: 'steps',
						from: '{"steps":[{"type":"stop"}]}',
						to: '{"steps":[{"type":"wait","seconds":300},{"type":"stop"}]}'
					}
				]
			},
			'Alex changed the sequence schedule on Viking World: steps to "wait 5 minutes → stop"'
		],
		[
			'a removed schedule',
			'schedules.delete',
			{ kind: 'backup', cron: '0 4 * * *' },
			'Alex deleted the backup schedule (0 4 * * *) on Viking World'
		],
		[
			'a schedule run by hand',
			'schedules.run',
			{ kind: 'chain' },
			'Alex ran the sequence schedule now on Viking World'
		]
	];

	it.each(cases)('says %s', (_name, action, detail, expected) => {
		expect(summarise(entry({ action, detail: json(detail) }))).toBe(expected);
	});

	const more: [name: string, action: string, detail: unknown, expected: string][] = [
		[
			'own password',
			'users.password.change',
			{ target_user_id: 'u-1' },
			'Alex changed their password'
		],
		[
			'access given',
			'instances.grants.write',
			{ user_id: 'u-2', role: 'operator', perms: ['mods.manage'] },
			'Alex gave Kari operator access to Viking World with 1 extra capability'
		],
		[
			'access to a user not named',
			'instances.grants.write',
			{ user_id: 'u-9', role: 'viewer', perms: [] },
			'Alex gave a user viewer access to Viking World'
		],
		[
			'access removed',
			'instances.grants.delete',
			{ user_id: 'u-2' },
			'Alex removed the access of Kari to Viking World'
		],
		[
			'an invite',
			'invites.issue',
			{ invite_id: 'i-1', instance_ids: ['a', 'b'], grant_role: 'operator', grant_perms: [] },
			'Alex created an invite to 2 servers as operator'
		],
		[
			'an invite used',
			'invites.redeem',
			{ invite_id: 'i-1', target_user_id: 'u-1' },
			'Alex joined with an invite'
		],
		['an invite revoked', 'invites.revoke', { invite_id: 'i-1' }, 'Alex revoked an invite'],
		[
			'an adopted container',
			'instance.adopt',
			{ container_id: 'c' },
			'Alex adopted the existing container of Viking World'
		],
		[
			'a remote upload',
			'instances.backups.remote_copy',
			{ backup_id: 'b' },
			'Alex started uploading a backup on Viking World'
		],
		[
			'a remote retry',
			'instances.backups.remote_retry',
			{ copy_id: 'c' },
			'Alex retried a remote upload on Viking World'
		],
		[
			'a remote cancel',
			'instances.backups.remote_cancel',
			{ copy_id: 'c' },
			'Alex cancelled a remote upload on Viking World'
		],
		[
			'a backup warning',
			'instances.backups.acknowledge_world',
			{ backup_id: 'b' },
			'Alex acknowledged the warning on a backup on Viking World'
		],
		[
			'an error cleared',
			'instances.acknowledge',
			{ from: 'error', to: 'stopped' },
			'Alex cleared the error state of Viking World'
		],
		[
			'a world from a backup',
			'instances.worlds.import_backup',
			{ world: 'Builders', backup_id: 'b' },
			"Alex imported world Builders from a server's backup on Viking World"
		],
		[
			'zones reset',
			'instances.world_tools.run',
			{ tool: 'upgrade_world', action: 'zones_reset' },
			'Alex reset zones on Viking World'
		],
		[
			'an upgrade operation',
			'instances.world_tools.run',
			{ tool: 'upgrade_world', action: 'upgrade', operation: 'old_tar' },
			'Alex ran the Upgrade World operation old_tar on Viking World'
		],
		[
			'FreshWorld',
			'instances.world_tools.run',
			{ tool: 'fresh_world', action: 'run' },
			'Alex ran FreshWorld on Viking World'
		],
		[
			'a status change',
			'instances.status.update',
			{ changes: [{ field: 'status_notice', from: '', to: 'Back at 8' }] },
			'Alex changed the status page on Viking World: status_notice from (empty) to Back at 8'
		],
		[
			'a status page published',
			'instances.status.published',
			{},
			'Alex published the status page of Viking World'
		],
		[
			'a status page unpublished',
			'instances.status.unpublished',
			{},
			'Alex unpublished the status page of Viking World'
		],
		[
			'a remote destination',
			'remote_backups.destination.update',
			{ destination_id: 'd', kind: 'webdav', enabled: true },
			'Alex changed the remote backup destination, on'
		],
		[
			'a remote test',
			'remote_backups.destination.test',
			{ destination_id: 'd' },
			'Alex tested the remote backup destination'
		],
		[
			'an rclone connection',
			'remote_backups.connection.create',
			{ name: 'box', provider: 'drive' },
			'Alex set up the rclone connection box (drive)'
		],
		[
			'a shutdown cancelled',
			'shutdowns.delete',
			{ id: 's' },
			'Alex cancelled a scheduled host shutdown'
		],
		[
			"a server's rule deleted",
			'notifications.manage',
			{ operation: 'alert_rule_delete', alert_rule_id: 'r' },
			'Alex deleted a notification rule on Viking World'
		],
		[
			'a shared channel added',
			'panel.settings',
			{ operation: 'webhook_create', webhook_id: 'w' },
			'Alex added a shared notification channel'
		],
		[
			'a key rotation',
			'panel.settings',
			{ operation: 'key_rotate' },
			'Alex rotated the master key'
		],
		[
			'an export',
			'panel.settings',
			{ operation: 'export', mode: 'full' },
			'Alex exported the panel (full)'
		],
		[
			'a support bundle',
			'panel.settings',
			{ operation: 'support_bundle', file: 'x.zip' },
			'Alex downloaded a support bundle'
		]
	];

	it.each(more)('says %s', (_name, action, detail, expected) => {
		const names = new Map([['u-2', 'Kari']]);
		expect(summarise(entry({ action, detail: json(detail) }), names)).toBe(expected);
	});

	it('says when a host shutdown is scheduled for', () => {
		expect(
			summarise(
				entry({
					action: 'shutdowns.create',
					instance: null,
					instance_id: null,
					detail: json({ power_off_at: '2026-09-20T22:00:00Z' })
				})
			)
		).toMatch(/^Alex scheduled a host shutdown for \S.*20/);
	});

	it('reads a missing detail as an empty one for a known action', () => {
		expect(summarise(entry({ detail: null }))).toBe('Alex started Viking World');
	});

	const subjects: [name: string, overrides: Partial<AuditEntry>, expected: string][] = [
		['an actor who was deleted', { actor: null }, 'Deleted user started Viking World'],
		[
			'an action by the panel itself',
			{ actor: null, user_id: null },
			'The panel started Viking World'
		],
		['a server that is gone', { instance: null }, 'Alex started a deleted server'],
		['an entry about no server', { instance: null, instance_id: null }, 'Alex started a server']
	];

	it.each(subjects)('names %s', (_name, overrides, expected) => {
		expect(summarise(entry(overrides))).toBe(expected);
	});

	it('trails "on <server>" with the name it was recorded under, or a deleted one', () => {
		expect(summarise(entry({ action: 'instances.game.update', instance: null }))).toBe(
			'Alex updated the game on a deleted server'
		);
		expect(
			summarise(entry({ action: 'instances.game.update', instance: null, instance_id: null }))
		).toBe('Alex updated the game');
	});
});

describe('entries the summary cannot read', () => {
	const cases: [name: string, overrides: Partial<AuditEntry>, expected: string][] = [
		[
			'an action it does not know, with detail',
			{ action: 'widgets.frobnicate', detail: '{"a":1}' },
			'Alex: Widgets frobnicate: {"a":1}'
		],
		[
			'an action it does not know, without detail',
			{ action: 'widgets.frobnicate', detail: null },
			'Alex: Widgets frobnicate'
		],
		[
			'an action with underscores in its name',
			{ action: 'widgets.hot_swap', detail: null },
			'Alex: Widgets hot swap'
		],
		[
			'an action named like an object method',
			{ action: 'constructor', detail: '{}' },
			'Alex: Constructor: {}'
		],
		[
			'free text where JSON is recorded',
			{ action: 'instances.configs.write', detail: 'example.cfg, 12 bytes' },
			'Alex: Config file edited: example.cfg, 12 bytes'
		],
		[
			'a bare string',
			{ action: 'instances.start', detail: '"started"' },
			'Alex: Server started: "started"'
		],
		['a number', { action: 'instances.start', detail: '42' }, 'Alex: Server started: 42'],
		['an array', { action: 'instances.start', detail: '[1,2]' }, 'Alex: Server started: [1,2]'],
		[
			'the JSON literal null',
			{ action: 'instances.start', detail: 'null' },
			'Alex: Server started: null'
		],
		[
			'truncated JSON',
			{ action: 'instances.start', detail: '{"a":' },
			'Alex: Server started: {"a":'
		],
		[
			'an old-format entry of an existing action',
			{ action: 'users.password.change', detail: '{"target":"u-2"}' },
			'Alex: Password changed: {"target":"u-2"}'
		],
		[
			'a panel operation without a sentence',
			{ action: 'panel.settings', detail: '{"operation":"frobnicate"}' },
			'Alex: Panel settings: {"operation":"frobnicate"}'
		],
		[
			'a player list saved before its detail was JSON',
			{ action: 'instances.players.bannedlist.txt.write', detail: '3 entries' },
			'Alex: Banned list edited: 3 entries'
		]
	];

	it.each(cases)('falls back for %s', (_name, overrides, expected) => {
		expect(summarise(entry(overrides))).toBe(expected);
	});

	it('clips a long raw detail', () => {
		const long = 'x'.repeat(300);
		const said = summarise(entry({ action: 'widgets.frobnicate', detail: long }));
		expect(said).toBe(`Alex: Widgets frobnicate: ${'x'.repeat(120)}…`);
	});

	const malformed: [name: string, action: string, detail: unknown, expected: string][] = [
		[
			'changes that are not a list',
			'instances.settings.update',
			{ changes: 'nope' },
			'Alex changed settings on Viking World'
		],
		[
			'changes that are not objects',
			'instances.settings.update',
			{ changes: [1, null, 'x'] },
			'Alex changed settings on Viking World'
		],
		[
			'a package that is null',
			'instances.mods.update',
			{ packages: [null] },
			'Alex updated mods on Viking World'
		],
		['a mod with no name', 'instances.mods.enable', {}, 'Alex enabled a mod on Viking World'],
		[
			'a command with no text',
			'instances.commands.send',
			{ channel: 'rcon' },
			'Alex sent a command on Viking World'
		],
		[
			'a job cancel with no kind',
			'jobs.cancel',
			{ job_id: 'j-1' },
			'Alex cancelled a background job on Viking World'
		],
		[
			'schedule steps that are not objects',
			'schedules.update',
			{ kind: 'chain', changes: [{ field: 'steps', from: '', to: '{"steps":[null,1]}' }] },
			'Alex changed the sequence schedule on Viking World: steps to ""'
		],
		[
			'a field that is an object',
			'instances.settings.update',
			{ changes: [{ field: { a: 1 }, from: {}, to: [] }] },
			'Alex changed (unnamed) from {} to [] on Viking World'
		]
	];

	it.each(malformed)('does not throw on %s', (_name, action, detail, expected) => {
		expect(summarise(entry({ action, detail: json(detail) }))).toBe(expected);
	});
});

describe('the changes an entry recorded', () => {
	const cases: [name: string, detail: string | null, expected: unknown][] = [
		[
			'a settings diff',
			json({ changes: [{ field: 'mem_limit_mb', from: 4096, to: 8192 }] }),
			[{ field: 'mem_limit_mb', from: '4096', to: '8192', secret: false }]
		],
		[
			'a secret, whose values are not recorded',
			json({ changes: [{ field: 'password', secret: true }] }),
			[{ field: 'password', from: '', to: '', secret: true }]
		],
		[
			'a secret that carried values anyway',
			json({ changes: [{ field: 'password', from: 'a', to: 'b', secret: true }] }),
			[{ field: 'password', from: '', to: '', secret: true }]
		],
		[
			'a key that was added',
			json({ changes: [{ field: 'S.K', to: '1' }] }),
			[{ field: 'S.K', from: '(none)', to: '1', secret: false }]
		],
		[
			'a key that was removed',
			json({ changes: [{ field: 'S.K', from: '1' }] }),
			[{ field: 'S.K', from: '1', to: '(none)', secret: false }]
		],
		[
			'values that are empty, false or zero',
			json({
				changes: [
					{ field: 'a', from: '', to: 'x' },
					{ field: 'b', from: true, to: false },
					{ field: 'c', from: 1, to: 0 }
				]
			}),
			[
				{ field: 'a', from: '(empty)', to: 'x', secret: false },
				{ field: 'b', from: 'true', to: 'false', secret: false },
				{ field: 'c', from: '1', to: '0', secret: false }
			]
		],
		[
			'a modpack update',
			json({
				packages: [
					{ full_name: 'A', from: '1', to: '2' },
					{ full_name: 'B', to: '3' }
				]
			}),
			[
				{ field: 'A', from: '1', to: '2', secret: false },
				{ field: 'B', from: '(none)', to: '3', secret: false }
			]
		],
		[
			'a mod moved between versions',
			json({ full_name: 'ExampleMod', from: '2.4.0', to: '2.3.1', source: 'thunderstore' }),
			[{ field: 'ExampleMod', from: '2.4.0', to: '2.3.1', secret: false }]
		],
		[
			'a first install',
			json({ full_name: 'ExampleMod', to: '2.3.1' }),
			[{ field: 'ExampleMod', from: '(none)', to: '2.3.1', secret: false }]
		],
		['a lock, which changes no value', json({ full_name: 'ExampleMod', version: '1' }), []],
		['a detail with no changes', '{}', []],
		['free text', 'example.cfg, 12 bytes', []],
		['a bare string', '"text"', []],
		['an array', '[1]', []],
		['no detail', null, []],
		['an empty detail', '', []],
		['changes that are not a list', json({ changes: 'x' }), []]
	];

	it.each(cases)('reads %s', (_name, detail, expected) => {
		expect(changes(detail)).toEqual(expected);
	});
});

describe('action labels', () => {
	const cases: [action: string, expected: string][] = [
		['instances.mods.install', 'Mod installed'],
		['schedules.delete', 'Schedule deleted'],
		['schedules.run', 'Schedule run now'],
		['users.password.reset', 'Password reset'],
		['users.password.change', 'Password changed'],
		['users.session.revoke', 'Device signed out'],
		['auth.login.blocked', 'Sign-ins blocked'],
		['instance.adopt', 'Container adopted'],
		['instances.players.banned_players.write', 'Instances players banned players write'],
		['', '']
	];

	it.each(cases)('names %s', (action, expected) => {
		expect(label(action)).toBe(expected);
	});
});

describe('outcomes', () => {
	const cases: [AuditOutcome | null, string | null, string][] = [
		['requested', 'In progress', 'outline'],
		['succeeded', 'Completed', 'secondary'],
		['failed', 'Failed', 'destructive'],
		['cancelled', 'Cancelled', 'outline'],
		[null, null, 'outline']
	];

	it.each(cases)('labels %s', (outcome, text, variant) => {
		expect(outcomeLabel(outcome)).toBe(text);
		expect(outcomeVariant(outcome)).toBe(variant);
	});

	it('passes an outcome it does not know through as it is', () => {
		expect(outcomeLabel('paused' as AuditOutcome)).toBe('paused');
	});
});

describe('who and where', () => {
	it('names the actor, or what became of them', () => {
		expect(actorName({ actor: 'Alex', user_id: 'u-1' })).toBe('Alex');
		expect(actorName({ actor: null, user_id: 'u-1' })).toBe('deleted user');
		expect(actorName({ actor: null, user_id: null })).toBe('the panel');
	});

	it('names the server, or says it is gone, or names none', () => {
		expect(serverName({ instance: 'Viking World', instance_id: 'i' })).toBe('Viking World');
		expect(serverName({ instance: null, instance_id: 'i' })).toBe('deleted server');
		expect(serverName({ instance: null, instance_id: null })).toBeNull();
	});
});

describe('the local window for a range of days', () => {
	beforeEach(() => vi.stubEnv('TZ', 'UTC'));
	afterEach(() => vi.unstubAllEnvs());
	const cases: [name: string, from: string, to: string, expected: unknown][] = [
		[
			'both days, the end day included',
			'2026-09-01',
			'2026-09-30',
			{ since: '2026-09-01T00:00:00Z', until: '2026-10-01T00:00:00Z' }
		],
		[
			'a single day',
			'2026-09-15',
			'2026-09-15',
			{ since: '2026-09-15T00:00:00Z', until: '2026-09-16T00:00:00Z' }
		],
		[
			'the end of a year',
			'2026-12-31',
			'2026-12-31',
			{ since: '2026-12-31T00:00:00Z', until: '2027-01-01T00:00:00Z' }
		],
		[
			'a leap day',
			'2028-02-28',
			'2028-02-29',
			{ since: '2028-02-28T00:00:00Z', until: '2028-03-01T00:00:00Z' }
		],
		['only a start', '2026-09-01', '', { since: '2026-09-01T00:00:00Z', until: undefined }],
		['only an end', '', '2026-09-01', { since: undefined, until: '2026-09-02T00:00:00Z' }],
		['neither', '', '', { since: undefined, until: undefined }],
		['days that are not dates', 'soon', '2026-13-45', { since: undefined, until: undefined }],
		['a time instead of a day', '2026-09-01T10:00', '', { since: undefined, until: undefined }]
	];

	it.each(cases)('covers %s', (_name, from, to, expected) => {
		expect(dayRange(from, to)).toEqual(expected);
	});

	it('uses local midnight across a daylight saving change', () => {
		vi.stubEnv('TZ', 'Europe/Kyiv');
		expect(dayRange('2026-03-29', '2026-03-29')).toEqual({
			since: '2026-03-28T22:00:00Z',
			until: '2026-03-29T21:00:00Z'
		});
	});
});
