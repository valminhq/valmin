import { describe, expect, it } from 'vitest';
import { actions } from '#lib/api/instances.js';
import {
	canCompare,
	canScheduleAny,
	loginWithReturn,
	returnPath,
	serverSections,
	shellRedirect,
	stopsFirstFor,
	switchServerPath,
	type ShellSession
} from './nav';

const at = (href: string) => new URL(href, 'https://panel.example');

describe('returnPath', () => {
	it('returns a same-origin path unchanged, query included', () => {
		expect(returnPath(at('/login?next=%2Finstances%2Fabc%2Fbackups'))).toBe(
			'/instances/abc/backups'
		);
		expect(returnPath(at('/login?next=%2Fadmin%2Faudit%3Fkind%3Dstart'))).toBe(
			'/admin/audit?kind=start'
		);
	});

	it('falls back to the server list when there is nothing to return to', () => {
		expect(returnPath(at('/login'))).toBe('/');
		expect(returnPath(at('/login?next='))).toBe('/');
	});

	it('refuses any destination that leaves this origin', () => {
		for (const next of [
			'https://evil.example/steal',
			'//evil.example/steal',
			'/\\evil.example',
			'http://panel.example/instances',
			'javascript:alert(1)',
			'instances/abc',
			'/\t/evil.example',
			'/.//evil.example/steal',
			'/a/..//evil.example/steal',
			'/./\\evil.example'
		]) {
			expect(returnPath(at(`/login?next=${encodeURIComponent(next)}`)), next).toBe('/');
		}
	});
});

describe('loginWithReturn', () => {
	it('carries the path being left, with its query', () => {
		expect(loginWithReturn('/login', at('/instances/abc/backups'))).toBe(
			'/login?next=%2Finstances%2Fabc%2Fbackups'
		);
		expect(loginWithReturn('/login', at('/admin/audit?kind=start'))).toBe(
			'/login?next=%2Fadmin%2Faudit%3Fkind%3Dstart'
		);
	});

	it('adds nothing when the destination is already the default', () => {
		expect(loginWithReturn('/login', at('/'))).toBe('/login');
	});
});

describe('serverSections', () => {
	it.each([
		{ held: [], tabs: ['Overview', 'Settings'] },
		{ held: [actions.configRead], tabs: ['Overview', 'Mod config', 'Settings'] },
		{ held: [actions.restart], tabs: ['Overview', 'Maintenance', 'Settings'] },
		{
			held: [
				actions.grantsManage,
				actions.playersManage,
				actions.configRead,
				actions.modsList,
				actions.backupsList,
				actions.backupsCreate,
				actions.setupsManage
			],
			tabs: [
				'Overview',
				'Mods',
				'Mod config',
				'Mod history',
				'Backups',
				'Players',
				'Maintenance',
				'Panel access',
				'Settings'
			]
		}
	])('lists the tabs the held actions reach, in order ($held)', ({ held, tabs }) => {
		expect(serverSections(held).map((section) => section.label)).toEqual(tabs);
	});

	it('shows Notifications after Players and Maintenance to a caller who manages the server’s notifications', () => {
		const tabs = (held: string[]) =>
			serverSections([actions.playersManage, ...held]).map((section) => section.label);
		expect(tabs([actions.notificationsManage])).toEqual([
			'Overview',
			'Players',
			'Notifications',
			'Settings'
		]);
		expect(tabs([])).not.toContain('Notifications');
	});

	it('shows Mod history only with its administrator action', () => {
		expect(serverSections([]).map((section) => section.segment)).not.toContain('setups');
		expect(serverSections([actions.setupsManage]).map((section) => section.segment)).toContain(
			'setups'
		);
	});

	it('shows Players to a stats reader without player list management', () => {
		expect(serverSections([actions.statsRead]).map((section) => section.segment)).toContain(
			'players'
		);
	});

	it('never lists Compare as a tab', () => {
		const held = [actions.settings, actions.modsList, actions.configEdit];
		expect(serverSections(held).map((section) => section.segment)).not.toContain('compare');
	});
});

describe('canCompare', () => {
	it.each([
		{ held: [actions.settings, actions.modsList, actions.configEdit], can: true },
		{ held: [actions.settings, actions.modsList, actions.configRead], can: false },
		{ held: [actions.modsList, actions.configEdit], can: false },
		{ held: [actions.settings, actions.configEdit], can: false },
		{ held: [actions.settings, actions.modsList], can: false },
		{ held: [], can: false }
	])('needs settings, mods and configuration edits ($held)', ({ held, can }) => {
		expect(canCompare(held)).toBe(can);
	});
});

describe('canScheduleAny', () => {
	it.each([
		{ held: [actions.backupsCreate], can: true },
		{ held: [actions.restart], can: true },
		{ held: [actions.gameUpdate], can: true },
		{ held: [actions.stop], can: true },
		{ held: [actions.start, actions.settings], can: false },
		{ held: [], can: false }
	])('holds the action of some schedule kind ($held)', ({ held, can }) => {
		expect(canScheduleAny(held)).toBe(can);
	});
});

describe('stopsFirstFor', () => {
	it.each([
		{ state: 'running', held: [actions.stop], stops: true },
		{ state: 'running', held: [actions.start], stops: false },
		{ state: 'stopped', held: [actions.stop], stops: false },
		{ state: 'starting', held: [actions.stop], stops: false },
		{ state: undefined, held: [actions.stop], stops: false }
	] as const)('stops a $state server first when holding $held', ({ state, held, stops }) => {
		expect(stopsFirstFor(state, held)).toBe(stops);
	});
});

describe('switchServerPath', () => {
	const everything = [
		actions.backupsList,
		actions.backupsCreate,
		actions.modsList,
		actions.configRead,
		actions.configEdit,
		actions.playersManage,
		actions.grantsManage,
		actions.settings
	];
	const readOnly = [actions.view];

	it.each([
		{ name: 'overview', from: '/instances/a', held: readOnly, to: '/instances/b' },
		{ name: 'overview, trailing slash', from: '/instances/a/', held: readOnly, to: '/instances/b' },
		{ name: 'backups', from: '/instances/a/backups', held: everything, to: '/instances/b/backups' },
		{
			name: 'a section the target does not offer',
			from: '/instances/a/backups',
			held: readOnly,
			to: '/instances/b'
		},
		{
			name: 'a nested file page keeps only its section',
			from: '/instances/a/configs/plugin.cfg',
			held: everything,
			to: '/instances/b/configs'
		},
		{
			name: 'a nested file page the target cannot read',
			from: '/instances/a/configs/plugin.cfg',
			held: [actions.modsList],
			to: '/instances/b'
		},
		{
			name: 'the section that is always offered',
			from: '/instances/a/settings',
			held: readOnly,
			to: '/instances/b/settings'
		},
		{
			name: 'compare, permitted on the target',
			from: '/instances/a/compare',
			held: everything,
			to: '/instances/b/compare'
		},
		{
			name: 'compare, not permitted on the target',
			from: '/instances/a/compare',
			held: [actions.settings, actions.modsList],
			to: '/instances/b'
		},
		{
			name: 'a page that is not a section',
			from: '/instances/a/clone',
			held: everything,
			to: '/instances/b'
		},
		{
			name: 'a page of another server',
			from: '/instances/c/backups',
			held: everything,
			to: '/instances/b'
		},
		{
			name: 'a page outside any server',
			from: '/admin/users',
			held: everything,
			to: '/instances/b'
		}
	])('$name', ({ from, held, to }) => {
		expect(switchServerPath(from, 'a', 'b', held)).toBe(to);
	});

	it('does not treat a server id that prefixes another as the same server', () => {
		expect(switchServerPath('/instances/ab/backups', 'a', 'b', everything)).toBe('/instances/b');
	});
});

describe('shellRedirect', () => {
	const out = { loading: false, setupRequired: false, user: null };
	const signedIn = { ...out, user: { password_change_required: false } };
	const mustChange = { ...out, user: { password_change_required: true } };

	it.each<[string, string, ShellSession, ReturnType<typeof shellRedirect>]>([
		['the status page, signed out', '/status/abc', out, null],
		['the status page, signed in', '/status/abc', signedIn, null],
		['any page while the session loads', '/instances/abc', { ...out, loading: true }, null],
		['a page before setup', '/instances/abc', { ...out, setupRequired: true }, 'setup'],
		['the login page before setup', '/login', { ...out, setupRequired: true }, 'setup'],
		['the setup page before setup', '/setup', { ...out, setupRequired: true }, null],
		['a private page, signed out', '/admin/users', out, 'login'],
		['the list, signed out', '/', out, 'login'],
		['the login page, signed out', '/login', out, null],
		['an invite, signed out', '/redeem/code', out, null],
		['a private page, signed in', '/admin/users', signedIn, null],
		['the login page, signed in', '/login', signedIn, 'return'],
		['an invite, signed in', '/redeem/code', signedIn, 'return'],
		['a page while the password must change', '/admin/users', mustChange, 'password'],
		['the password page while it must change', '/account/password', mustChange, null],
		['the login page while the password must change', '/login', mustChange, 'return']
	])('%s', (_, pathname, session, where) => {
		expect(shellRedirect(pathname, session)).toBe(where);
	});
});
