import { describe, expect, it } from 'vitest';
import {
	backupBusy,
	codeApplyBlocked,
	importBlocked,
	modChangeBlocked,
	restoreBlocked,
	worldToolBlocked
} from './blocked';
import { capabilities } from '#lib/testing/daemon.js';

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

describe('worldToolBlocked', () => {
	const caps = capabilities({
		world_tools: { upgrade_world: true, fresh_world: false },
		packages: {
			rcon: 'Org-Rcon',
			upgrade_world: 'Org-Upgrade',
			fresh_world: 'Org-Fresh',
			valmin_eye: 'Org-Eye'
		}
	});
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
