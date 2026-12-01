import { describe, expect, it } from 'vitest';
import type { ConfigFile, ConfigRevision } from '#lib/api/configs.js';
import { filterConfigs, groupConfigs, newerModVersion, revisionLabel } from '#lib/config-files.js';

const files: ConfigFile[] = [
	{
		file: 'Author.Sailing.cfg',
		plugin: 'Sailing Overhaul',
		size_bytes: 120,
		installed_mods: [],
		dir: 'BepInEx/config',
		portable: true,
		mod_replaced_edits: null
	},
	{
		file: 'com.example.wards.cfg',
		plugin: 'Wards',
		size_bytes: 80,
		installed_mods: [],
		dir: 'BepInEx/config',
		portable: true,
		mod_replaced_edits: null
	},
	{
		file: 'orphan.cfg',
		plugin: '',
		size_bytes: 10,
		installed_mods: [],
		dir: 'BepInEx/config',
		portable: true,
		mod_replaced_edits: null
	}
];

const all = files.map((f) => f.file);

describe('filterConfigs', () => {
	const cases: Array<[name: string, query: string, want: string[]]> = [
		['a blank query keeps every file', '', all],
		['whitespace alone is blank', '   ', all],
		['matches part of a filename', 'sailing.c', ['Author.Sailing.cfg']],
		['matches part of a plugin name', 'overhaul', ['Author.Sailing.cfg']],
		['ignores case in the query', 'WARDS', ['com.example.wards.cfg']],
		['ignores case in the file', 'author', ['Author.Sailing.cfg']],
		['trims the query', '  orphan  ', ['orphan.cfg']],
		['lists a file once when both fields match', 'ward', ['com.example.wards.cfg']],
		['returns nothing when nothing matches', 'zzz', []]
	];

	it.each(cases)('%s', (_name, query, want) => {
		expect(filterConfigs(files, query).map((f) => f.file)).toEqual(want);
	});

	it('keeps the order it was given', () => {
		const reversed = [...files].reverse();
		expect(filterConfigs(reversed, '.cfg').map((f) => f.file)).toEqual(all.toReversed());
	});
});

function rev(id: string, over: Partial<ConfigRevision>): ConfigRevision {
	return {
		id,
		created_at: '2026-11-01T10:00:00Z',
		source: 'edit',
		user: null,
		mod: null,
		from_version: null,
		to_version: null,
		replaced_edits: false,
		baseline: false,
		size_bytes: 10,
		...over
	};
}

describe('groupConfigs', () => {
	const at = (file: string): ConfigFile => ({ ...files[0], file });
	const shape = (entries: ReturnType<typeof groupConfigs>) =>
		entries.map((e) => (e.kind === 'file' ? e.file.file : `${e.folder} (${e.files.length})`));

	it('folds a folder of at least four files into one entry where its first file was', () => {
		const list = [
			at('a.cfg'),
			at('Quips/one.txt'),
			at('b.cfg'),
			at('Quips/two.txt'),
			at('Quips/three.txt'),
			at('Quips/four.txt')
		];
		expect(shape(groupConfigs(list))).toEqual(['a.cfg', 'Quips (4)', 'b.cfg']);
	});

	it('keeps files of a smaller folder, and top-level files, as entries of their own', () => {
		const list = [at('x/1.cfg'), at('x/2.cfg'), at('top.cfg')];
		expect(shape(groupConfigs(list))).toEqual(['x/1.cfg', 'x/2.cfg', 'top.cfg']);
	});

	it('groups by the whole folder path, not its first part', () => {
		const list = ['A/t/1', 'A/t/2', 'A/t/3', 'A/t/4', 'A/u/1'].map(at);
		expect(shape(groupConfigs(list))).toEqual(['A/t (4)', 'A/u/1']);
	});
});

describe('revisionLabel', () => {
	it('names what produced each version', () => {
		expect(revisionLabel(rev('a', { source: 'found' }))).toBe('As first found');
		expect(revisionLabel(rev('a', { source: 'edit', user: 'den' }))).toBe('Saved by den');
		expect(
			revisionLabel(
				rev('a', { source: 'mod', mod: 'Ns-Mod', from_version: '1.0', to_version: '2.0' })
			)
		).toBe('Ns-Mod 1.0 → 2.0');
		expect(revisionLabel(rev('a', { source: 'mod', mod: 'Ns-Mod', to_version: '1.0' }))).toBe(
			'Installed with Ns-Mod 1.0'
		);
	});
});

describe('newerModVersion', () => {
	const history = [
		rev('edit-after', {}),
		rev('mod', { source: 'mod', mod: 'Ns-Mod', to_version: '2.0' }),
		rev('edit-before', {})
	];
	it('names the mod version a chosen version predates', () => {
		expect(newerModVersion(history, 'edit-before')?.id).toBe('mod');
	});
	it('says nothing for a version at or after the newest mod version', () => {
		expect(newerModVersion(history, 'edit-after')).toBeNull();
		expect(newerModVersion(history, 'mod')).toBeNull();
		expect(newerModVersion(history, 'missing')).toBeNull();
	});
});
