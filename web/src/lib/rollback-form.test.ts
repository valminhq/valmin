import { describe, expect, it } from 'vitest';
import type { LinkedWorldBackup, RollbackChoice, SetupMod, SetupPreview } from '#lib/api/setups.js';
import { launch, savedSetup } from '#lib/testing/daemon.js';
import {
	changesNothing,
	confirmationLines,
	differences,
	isEmpty,
	linkedChoice,
	restorable,
	rollbackBlocked,
	rollbackQuery,
	savedWorld,
	settingsSummary,
	undoChoice,
	worldGroupLabels,
	worldGroups
} from './rollback-form.js';

const mod = (version = '1.0.0', over: Partial<SetupMod> = {}): SetupMod => ({
	full_name: 'Author-Sailing',
	source: 'thunderstore',
	version,
	side: 'unknown',
	enabled: true,
	locked: false,
	installed_as: 'explicit',
	...over
});
const config = { file: 'a.cfg', sha256: 'same', size_bytes: 1 };
const choice: RollbackChoice = {
	mods: true,
	configs: true,
	settings: true,
	game: false,
	worldBackupId: '',
	start: false
};

/** The preview of a version that the server matches, apart from current. */
const preview = (current: Partial<SetupPreview['current']> = {}): SetupPreview => ({
	etag: '',
	ready: true,
	stop_required: false,
	problems: [],
	skips: [],
	notices: [],
	current: {
		build: '100',
		game_version: '1.0.21',
		launch: launch(),
		mods: [mod()],
		configs: [config],
		...current
	},
	setup: {
		...savedSetup({ game_build_id: '100', game_version: '1.0.21', mods: [mod()] }),
		instance: launch(),
		mods: [mod()],
		configs: [config]
	}
});

describe('differences', () => {
	it('finds none on a server that has the version, whatever its world is called', () => {
		const found = differences(preview({ launch: launch({ world_name: 'Other' }) }));
		expect(found).toEqual({ mods: '', configs: 0, settings: [], game: null });
		expect(changesNothing(found, choice)).toBe(true);
	});

	it.each([
		{ part: 'mods', current: { mods: [mod('2.0.0')] }, want: 'Author-Sailing 2.0.0 → 1.0.0' },
		{
			part: 'mods',
			current: { mods: [mod('1.0.0', { locked: true })] },
			want: 'Locks or tags of 1 mod'
		},
		{ part: 'configs', current: { configs: [{ ...config, sha256: 'other' }] }, want: 1 },
		{ part: 'game', current: { build: '200', game_version: '1.0.32' }, want: ['1.0.32', '1.0.21'] }
	] as const)('$part: $want', ({ part, current, want }) => {
		const found = differences(preview({ ...current } as Partial<SetupPreview['current']>));
		expect(found[part]).toEqual(want);
		const none = { ...choice, mods: false, configs: false, settings: false };
		expect(changesNothing(found, { ...none, [part]: true })).toBe(false);
		expect(changesNothing(found, { ...none, settings: true })).toBe(true);
	});

	it('names the settings that differ, and counts them past three', () => {
		const other = { server_name: 'Other', crossplay: true, public: true, mem_limit_mb: 1 };
		const { settings } = differences(preview({ launch: launch(other) }));
		expect(settingsSummary(settings.slice(0, 1))).toBe('Server name');
		expect(settingsSummary(settings)).toBe('Server name, List publicly, Crossplay and 1 more');
	});
});

describe('the choice', () => {
	it('is empty only when nothing goes back', () => {
		const none = { ...choice, mods: false, configs: false, settings: false };
		expect(isEmpty({ ...none, start: true })).toBe(true);
		for (const one of [{ mods: true }, { configs: true }, { settings: true }, { game: true }])
			expect(isEmpty({ ...none, ...one })).toBe(false);
		expect(isEmpty({ ...none, worldBackupId: 'bk' })).toBe(false);
	});

	it('offers the world saved with the version first, if it can be restored', () => {
		const world = {
			id: 'bk',
			world_name: 'W',
			created_at: '2026-12-21T10:00:00Z',
			consistent: true
		};
		const saved = { ...world, id: 'saved', linked: true };
		expect(savedWorld([world, saved])).toBe('saved');
		expect(savedWorld([world])).toBe('');
		for (const why of [{ available: false }, { fits_game: false }]) {
			expect(restorable({ ...saved, ...why })).toBe(false);
			expect(savedWorld([world, { ...saved, ...why }])).toBe('');
		}
	});
});

describe('rollbackBlocked', () => {
	const ready = {
		busy: false,
		state: 'stopped',
		canStop: false,
		checked: true,
		empty: false,
		world: null,
		ready: true
	} as const;
	it.each([
		{ name: 'a stopped server', over: {}, want: null },
		{ name: 'a running server', over: { state: 'running', canStop: true }, want: null },
		{ name: 'another task', over: { busy: true }, want: 'Wait for the current task to finish.' },
		{ name: 'an error', over: { state: 'error' }, want: 'This server needs a check first.' },
		{
			name: 'a starting server',
			over: { state: 'starting' },
			want: 'Wait for this server to finish starting or stopping.'
		},
		{
			name: 'a server the member cannot stop',
			over: { state: 'running' },
			want: "You can't stop this server, so it can't be rolled back while it runs."
		},
		{
			name: 'no backup yet',
			over: { world: 'backup', empty: true },
			want: 'Choose a world backup.'
		},
		{
			name: 'nothing ticked',
			over: { empty: true, checked: false },
			want: 'Tick at least one part to go back.'
		},
		{
			name: 'an answer on its way',
			over: { checked: false, ready: false },
			want: 'Checking this version against the server…'
		},
		{
			name: 'a question about the world',
			over: { world: 'question', ready: false },
			want: 'Choose what happens to the world.'
		},
		{ name: 'a problem', over: { ready: false }, want: 'Solve the problems shown in red first.' }
	] as const)('$name', ({ over, want }) => {
		expect(rollbackBlocked({ ...ready, ...over })).toBe(want);
	});
});

describe('confirmationLines', () => {
	it('says only what goes back, and what is lost with it', () => {
		const found = differences(
			preview({ build: '200', game_version: '1.0.32', configs: [{ ...config, sha256: 'x' }] })
		);
		const backup = {
			id: 'bk',
			world_name: 'W',
			created_at: '2026-12-21T10:00:00Z',
			consistent: true
		};
		expect(confirmationLines(found, choice, { backup: null, mayBeNew: false })).toEqual([
			'Mods: the same files are written again',
			'Configs: 1 file changed'
		]);
		const all = confirmationLines(
			found,
			{ ...choice, mods: false, configs: false, game: true, worldBackupId: 'bk' },
			{ backup, mayBeNew: false }
		);
		expect(all[0]).toBe('Game: 1.0.32 → 1.0.21');
		expect(all[1]).toMatch(/^World: the backup from .*\. Everything played since then is lost\.$/);
		expect(all).toHaveLength(2);
		expect(confirmationLines(found, choice, { backup: null, mayBeNew: true }).at(-1)).toBe(
			'World: the server may start a new, empty one.'
		);
	});
});

describe('the address of a rollback', () => {
	const read = (setupId: string, wanted: Partial<RollbackChoice>) => {
		const query = new URLSearchParams(rollbackQuery(setupId, wanted));
		return { setupId: query.get('setup'), choice: linkedChoice(query) };
	};
	const undo = {
		setup_id: 's 1',
		mods: true,
		configs: false,
		settings: false,
		game: true,
		world: true,
		world_backup_id: 'bk&1'
	};

	it('keeps every choice', () => {
		for (const wanted of [
			undoChoice(undo),
			{ mods: false, configs: false, settings: false, game: true },
			{ mods: false, configs: false, settings: false, game: false, worldBackupId: 'bk' }
		])
			expect(read('s 1', wanted)).toEqual({ setupId: 's 1', choice: wanted });
	});

	it('leaves the parts it does not name to the form', () => {
		expect(read('s1', { worldBackupId: 'bk' }).choice).toEqual({ worldBackupId: 'bk' });
		expect(read('s1', {}).choice).toEqual({});
		expect(linkedChoice(new URLSearchParams('parts=game,other'))).toEqual({
			mods: false,
			configs: false,
			settings: false,
			game: true
		});
	});
});

describe('worldGroups', () => {
	const backup = (id: string, over: Partial<LinkedWorldBackup> = {}): LinkedWorldBackup => ({
		id,
		world_name: 'World',
		created_at: '2026-12-21T10:00:00Z',
		consistent: true,
		...over
	});

	it('lists the backups that suit the version best first, and those it cannot restore last', () => {
		const groups = worldGroups([
			backup('gone', { linked: true, available: false }),
			backup('unread', { mods_match: true, fits_game: false }),
			backup('unknown'),
			backup('other', { mods_match: false }),
			backup('new', { mods_match: true }),
			backup('old', { mods_match: true, fits_game: true }),
			backup('saved', { linked: true, mods_match: true })
		]);
		expect(groups.map((group) => [group.label, group.backups.map((b) => b.id)])).toEqual([
			[worldGroupLabels.linked, ['saved']],
			[worldGroupLabels.same, ['new', 'old']],
			[worldGroupLabels.other, ['other']],
			[worldGroupLabels.unknown, ['unknown']],
			[worldGroupLabels.none, ['gone', 'unread']]
		]);
	});

	it('leaves out headings without a backup', () => {
		expect(worldGroups([])).toEqual([]);
		expect(worldGroups([backup('a')])).toHaveLength(1);
	});
});
