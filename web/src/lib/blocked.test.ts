import { describe, expect, it } from 'vitest';
import type { CommandCapabilities } from '#lib/api/instances.js';
import type { SetupPreview } from '#lib/api/setups.js';
import {
	backupBusy,
	codeApplyBlocked,
	importBlocked,
	modChangeBlocked,
	restoreBlocked,
	rollbackBlocked,
	rollbackDescription,
	worldToolBlocked
} from './blocked';

describe('importBlocked', () => {
	it.each([
		{ state: 'stopped', busy: false, want: null },
		{ state: 'stopped', busy: true, want: 'An import is running. Wait for it to finish.' },
		{ state: 'running', busy: false, want: 'This server is running. Stop it to import a world.' },
		{ state: 'starting', busy: false, want: /A world is imported into a stopped server\.$/ }
	] as const)('$state, busy $busy', ({ state, busy, want }) => {
		const got = importBlocked({ state, busy });
		if (want instanceof RegExp) expect(got).toMatch(want);
		else expect(got).toBe(want);
	});
});

describe('rollbackBlocked', () => {
	const ready = { ready: true } as SetupPreview;
	const unready = { ready: false } as SetupPreview;
	it.each([
		{
			name: 'a stopped server',
			busy: false,
			state: 'stopped',
			canStop: false,
			preview: ready,
			want: null
		},
		{
			name: 'a running server the member may stop',
			busy: false,
			state: 'running',
			canStop: true,
			preview: ready,
			want: null
		},
		{
			name: 'another task',
			busy: true,
			state: 'stopped',
			canStop: true,
			preview: ready,
			want: 'Wait for the current task to finish.'
		},
		{
			name: 'a server in error',
			busy: false,
			state: 'error',
			canStop: true,
			preview: ready,
			want: 'This server needs a check first; open its overview.'
		},
		{
			name: 'a starting server',
			busy: false,
			state: 'starting',
			canStop: true,
			preview: ready,
			want: 'Wait for this server to finish starting or stopping.'
		},
		{
			name: 'a running server the member cannot stop',
			busy: false,
			state: 'running',
			canStop: false,
			preview: ready,
			want: "You can't stop this server, so it can't be rolled back while it runs."
		},
		{
			name: 'no preview',
			busy: false,
			state: 'stopped',
			canStop: true,
			preview: null,
			want: 'Load a current preview before rolling back.'
		},
		{
			name: 'an unready preview',
			busy: false,
			state: 'stopped',
			canStop: true,
			preview: unready,
			want: 'Resolve the preview problems before rolling back.'
		}
	] as const)('$name', ({ name: _name, want, ...o }) => {
		expect(rollbackBlocked(o)).toBe(want);
	});
});

describe('rollbackDescription', () => {
	it('names the settings, the world and the stop only when they apply', () => {
		const plain = rollbackDescription({ modsOnly: true, world: null, running: false });
		expect(plain).toContain('World files are unchanged.');
		expect(plain).not.toContain('launch and backup settings');
		expect(plain).not.toContain('stopped first');

		const full = rollbackDescription({
			modsOnly: false,
			world: { at: 'noon', modsMatch: false },
			running: true
		});
		expect(full).toContain(', and its launch and backup settings,');
		expect(full).toContain('the backup taken noon');
		expect(full).toContain('That world was played with other mods.');
		expect(full).toContain('The server is stopped first.');

		const sameMods = rollbackDescription({
			modsOnly: true,
			world: { at: 'noon', modsMatch: true },
			running: false
		});
		expect(sameMods).not.toContain('other mods');
	});
});

describe('worldToolBlocked', () => {
	const caps = {
		command_channel: 'rcon',
		world_tools: { upgrade_world: true, fresh_world: false },
		packages: { rcon: 'Org-Rcon', upgrade_world: 'Org-Upgrade', fresh_world: 'Org-Fresh' }
	} as CommandCapabilities;
	const base = { caps, busy: false, state: 'stopped', stopsFirst: false } as const;

	it('says what a server between states is doing before asking for a stop', () => {
		const got = worldToolBlocked('upgrade_world', { ...base, state: 'starting' });
		expect(got?.text).toMatch(/^\S.* Stop the server first:/);
	});

	it('waits for the capabilities', () => {
		expect(worldToolBlocked('upgrade_world', { ...base, caps: null })?.text).toBe(
			'Checking which mods this server has.'
		);
	});

	it('offers the missing mod, searched without its author', () => {
		expect(worldToolBlocked('fresh_world', base)).toEqual({
			text: 'Install Org-Fresh to use these actions.',
			install: { name: 'Org-Fresh', query: 'Fresh' }
		});
		expect(
			worldToolBlocked('upgrade_world', { ...base, caps: { ...caps, command_channel: 'none' } })
				?.install
		).toEqual({ name: 'Org-Rcon', query: 'Rcon' });
	});

	it.each([
		{ state: 'stopped', busy: false, stopsFirst: false, want: null },
		{ state: 'running', busy: false, stopsFirst: true, want: null },
		{ state: 'stopped', busy: true, stopsFirst: false, want: 'A world tool is running.' },
		{ state: 'running', busy: false, stopsFirst: false, want: 'Stop the server first' }
	] as const)('$state, busy $busy, stops first $stopsFirst', ({ want, ...o }) => {
		const got = worldToolBlocked('upgrade_world', { ...base, ...o });
		if (want === null) expect(got).toBeNull();
		else expect(got?.text).toMatch(new RegExp(`^${want}`));
	});
});

describe('backupBusy', () => {
	it.each([
		[
			{ running: true, state: 'stopped' },
			'A job is running on this server. Wait for it to finish.'
		],
		[{ running: false, state: 'running' }, null],
		[{ running: false, state: 'stopped' }, null],
		[{ running: false, state: 'starting' }, 'This server is starting.']
	] as const)('%j', (o, want) => {
		expect(backupBusy(o)).toBe(want);
	});
});

describe('restoreBlocked', () => {
	it.each([
		[{ busy: 'Busy.', state: 'stopped', stopsFirst: true }, 'Busy.'],
		[{ busy: null, state: 'stopped', stopsFirst: false }, null],
		[{ busy: null, state: 'running', stopsFirst: true }, null],
		[
			{ busy: null, state: 'running', stopsFirst: false },
			'Stop this server to restore a world into it.'
		]
	] as const)('%j', (o, want) => {
		expect(restoreBlocked(o)).toBe(want);
	});
});

describe('modChangeBlocked', () => {
	const idle = { running: false, tagging: false, toggling: false };
	it.each([
		[
			{ ...idle, running: true, state: 'stopped' },
			'A mod change is running. Wait for it to finish.'
		],
		[{ ...idle, tagging: true, state: 'stopped' }, 'A mod label is being saved.'],
		[{ ...idle, toggling: true, state: 'stopped' }, 'A mod is being turned on or off.'],
		[{ ...idle, state: null }, 'Loading this server.'],
		[
			{ ...idle, state: 'running' },
			'This server is running. Mod changes wait until it stops or restarts.'
		],
		[
			{ ...idle, state: 'starting' },
			'This server is starting. Mods change only on a stopped server.'
		],
		[{ ...idle, state: 'stopped' }, null]
	] as const)('%j', (o, want) => {
		expect(modChangeBlocked(o)).toBe(want);
	});
});

describe('codeApplyBlocked', () => {
	it.each([
		['Busy.', 'running', 'This server is running. Stop it to apply a code.'],
		['Busy.', 'starting', 'Busy.'],
		[null, 'running', null],
		[null, 'stopped', null]
	] as const)('%s on %s', (blocked, state, want) => {
		expect(codeApplyBlocked(blocked, state)).toBe(want);
	});
});
