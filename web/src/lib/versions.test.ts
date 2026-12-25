import { describe, expect, it } from 'vitest';
import type { SavedSetup, SetupDetail, SetupMod, SetupPreview } from '#lib/api/setups.js';
import { launch, savedSetup } from '#lib/testing/daemon.js';
import {
	gameChange,
	gamesApart,
	gameName,
	keepNote,
	alreadyApplied,
	versionKeeps
} from './versions.js';

const mod = (version = '1.0.0'): SetupMod => ({
	full_name: 'Author-Sailing',
	source: 'thunderstore',
	version,
	side: 'unknown',
	enabled: true,
	locked: false,
	installed_as: 'explicit'
});

const world = {
	id: 'bk-1',
	world_name: 'MyWorld',
	created_at: '2026-12-21T12:00:00Z',
	consistent: true,
	available: true
};

const onOldGame: Partial<SavedSetup> = {
	game_build_id: '100',
	game_version: '1.0.21',
	game_files: 'held',
	mods: [mod()]
};

describe('naming games', () => {
	const old = { build: '100', version: '1.0.21' };
	it('uses the version, and the build while that is not known', () => {
		expect(gameName(old)).toBe('game 1.0.21');
		expect(gameName({ build: '100', version: null })).toBe('game build 100');
		expect(gameName({ build: '', version: null })).toBe('');
	});

	it.each([
		{ to: { build: '200', version: '1.0.32' }, want: 'game 1.0.21 → 1.0.32' },
		{ to: { build: '200', version: null }, want: 'game build 100 → build 200' },
		{ to: { build: '200', version: '1.0.21' }, want: 'game build 100 → build 200' },
		{ to: { build: '100', version: '1.0.21' }, want: '' },
		{ to: { build: '', version: null }, want: '' }
	])('tells two games apart by the shortest names that do: "$want"', ({ to, want }) => {
		expect(gameChange(old, to)).toBe(want);
		expect(gamesApart(old, to) === null).toBe(want === '');
	});
});

describe('versionKeeps', () => {
	const reader = { running: { build: '200', version: '1.0.32' }, canKeep: true };

	it('names the game, the mods and the world it keeps', () => {
		const { keeps, notes } = versionKeeps(
			savedSetup({ ...onOldGame, world_backup: world }),
			reader
		);
		expect(keeps).toMatch(/^Keeps: game 1\.0\.21 · mods · world from .*21.*2026$/);
		expect(notes).toEqual([]);
	});

	it('names the settings of a version without mods', () => {
		expect(versionKeeps(savedSetup({ game_version: '1.0.21' }), reader).keeps).toBe(
			'Keeps: game 1.0.21 · settings'
		);
	});

	it.each<{
		name: string;
		setup: Partial<SavedSetup>;
		reader: Parameters<typeof versionKeeps>[1];
		notes: string[];
	}>([
		{
			name: 'a game the next prune can delete',
			setup: { game_files: 'unheld' },
			reader,
			notes: [
				'Game 1.0.21 is still on this host, but Prune cache can delete it. Keep this version to hold it.'
			]
		},
		{
			name: 'the same to someone who cannot keep it',
			setup: { game_files: 'unheld' },
			reader: { ...reader, canKeep: false },
			notes: ['Game 1.0.21 is still on this host, but Prune cache can delete it.']
		},
		{
			name: 'a game that is gone',
			setup: { game_files: 'missing' },
			reader,
			notes: ['Game 1.0.21 is no longer on this host.']
		},
		{
			name: 'a game only the server itself has',
			setup: { game_files: 'missing' },
			reader: { ...reader, running: { build: '100', version: '1.0.21' } },
			notes: ['Valmin has no copy of game 1.0.21, which this server runs.']
		},
		{
			name: 'another build of the version the server runs by that version alone',
			setup: { game_files: 'missing' },
			reader: { ...reader, running: { build: '200', version: '1.0.21' } },
			notes: ['Game build 100 is no longer on this host.']
		},
		{
			name: 'every mod of a light version',
			setup: { game_files: null, light: true },
			reader,
			notes: ['Light: a rollback downloads the mods this version does not keep.']
		},
		{ name: 'nothing of an unknown game', setup: { game_files: null }, reader, notes: [] },
		{
			name: 'a world still to come',
			setup: { game_files: null, world_pending: true },
			reader,
			notes: ['The world is added at the next update, if the mods stay the same.']
		},
		{
			name: 'a world that is gone',
			setup: { game_files: null, world_backup: { ...world, available: false } },
			reader,
			notes: ['The world backup saved with it is unavailable.']
		}
	])('does not claim to keep $name', ({ setup, reader, notes }) => {
		expect(versionKeeps(savedSetup({ ...onOldGame, ...setup }), reader)).toEqual({
			keeps: 'Keeps: mods',
			notes
		});
	});
});

describe('keepNote', () => {
	it.each<{ setup: Partial<SavedSetup>; want: string }>([
		{
			setup: {},
			want: 'A version you keep stays until you stop keeping it or delete the server. Game 1.0.21 stays too, about 2 GB.'
		},
		{
			setup: { game_files: 'unheld' },
			want: 'A version you keep stays until you stop keeping it or delete the server. Game 1.0.21 stays too, about 2 GB.'
		},
		{
			setup: { game_files: 'missing' },
			want: 'A version you keep stays until you stop keeping it or delete the server.'
		},
		{
			setup: { kept: true },
			want: 'Kept, and game 1.0.21 with it. Stop keeping it before you delete it.'
		},
		{
			setup: { kept: true, game_files: 'missing' },
			want: 'Kept. Stop keeping it before you delete it.'
		},
		{
			setup: { kept: true, automatic: true },
			want: 'Kept, and game 1.0.21 with it. Stop keeping it before you delete it. Once you do, the next mod or game change can remove it.'
		}
	])('promises the game only while there is a copy: $want', ({ setup, want }) => {
		expect(keepNote(savedSetup({ ...onOldGame, ...setup }))).toBe(want);
	});
});

describe('alreadyApplied', () => {
	const config = { file: 'a.cfg', sha256: 'same', size_bytes: 1 };
	const saved: SetupDetail = {
		...savedSetup(onOldGame),
		mods: [mod()],
		instance: launch(),
		configs: [config]
	};
	const current: SetupPreview['current'] = {
		build: '200',
		game_version: '1.0.32',
		launch: launch(),
		mods: [mod()],
		configs: [config]
	};
	const applied = (over: Partial<SetupPreview['current']>, withSettings = true) =>
		alreadyApplied(
			{
				etag: '',
				ready: true,
				stop_required: false,
				problems: [],
				skips: [],
				current: { ...current, ...over },
				setup: saved
			},
			withSettings
		);

	it('holds when mods, config files and settings are the same, whatever the game and world name', () => {
		expect(applied({})).toBe(true);
		expect(applied({ build: '100', launch: launch({ world_name: 'Other' }) })).toBe(true);
	});

	it.each([
		{ what: 'a mod differs', over: { mods: [mod('2.0.0')] } },
		{ what: 'a config file differs', over: { configs: [{ ...config, sha256: 'other' }] } },
		{ what: 'a setting differs', over: { launch: launch({ server_name: 'Other' }) } }
	])('does not hold when $what', ({ over }) => {
		expect(applied(over)).toBe(false);
	});

	it('leaves the settings out for someone who cannot restore them', () => {
		expect(applied({ launch: launch({ server_name: 'Other' }) }, false)).toBe(true);
	});
});
