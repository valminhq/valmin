import { describe, expect, it } from 'vitest';
import type {
	ConfigFile,
	ConfigRevision,
	ConfigSchema,
	ConfigSetting,
	ConfigValue
} from '#lib/api/configs.js';
import type { TemplateCode } from '#lib/api/manifest.js';
import {
	carried,
	codeSummary,
	defaultsOf,
	differingFields,
	filterConfigs,
	filterSections,
	groupConfigs,
	newerModVersion,
	pickCompare,
	revisionLabel,
	valuesOf,
	valueText
} from '#lib/config-files.js';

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
	const cases: [name: string, query: string, want: string[]][] = [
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

describe('pickCompare', () => {
	const baseline = rev('base', { baseline: true, source: 'found' });
	const edit = rev('e1', {});
	const modUpdate = rev('m1', { source: 'mod', replaced_edits: true });

	it.each<[string, ConfigRevision[], string, boolean, string]>([
		['keeps a choice of nothing', [edit, baseline], 'off', false, 'off'],
		['keeps a version still in the history', [edit, baseline], 'e1', false, 'e1'],
		['keeps the defaults of a file with settings', [edit, baseline], 'defaults', false, 'defaults'],
		['drops the defaults of a text file', [edit, baseline], 'defaults', true, 'base'],
		['takes the version a mod update replaced', [modUpdate, edit, baseline], '', false, 'e1'],
		[
			'takes the baseline after a mod update that replaced no edits',
			[rev('m2', { source: 'mod' }), edit, baseline],
			'',
			false,
			'base'
		],
		[
			'takes the baseline for a choice gone from the history',
			[edit, baseline],
			'gone',
			false,
			'base'
		],
		['compares against nothing without a baseline', [edit], '', false, 'off'],
		['compares against nothing without history', [], '', false, 'off'],
		['compares against nothing after a lone mod update', [modUpdate], '', false, 'off']
	])('%s', (_, items, current, textFile, want) => {
		expect(pickCompare(items, current, textFile)).toBe(want);
	});
});

function setting(key: string, over: Partial<ConfigSetting> = {}): ConfigSetting {
	return {
		key,
		type: 'Int32',
		description: '',
		default: 1,
		current: 2,
		range: null,
		options: null,
		widget: 'number',
		step: 1,
		secret: false,
		...over
	};
}

const schema: ConfigSchema = {
	file: 'a.cfg',
	plugin: 'A',
	sections: [
		{
			name: 'General',
			settings: [setting('Speed'), setting('Token', { current: null, secret: true })]
		},
		{ name: '', settings: [setting('Loose', { type: '', default: '' })] },
		{
			name: 'Combat',
			settings: [setting('Damage', { description: 'How Hard Hits Land', current: 5 })]
		}
	]
};

describe('a settings file as form values', () => {
	it('keys each declared default like the form, leaving out undeclared ones', () => {
		expect(defaultsOf(schema)).toEqual({
			'General.Speed': 1,
			'General.Token': 1,
			'Combat.Damage': 1
		});
		expect(defaultsOf(null)).toEqual({});
	});

	it('keys each value like the form, leaving out withheld ones', () => {
		expect(valuesOf(schema)).toEqual({ 'General.Speed': 2, Loose: 2, 'Combat.Damage': 5 });
	});

	it('lists the fields a reference changes, as text, only where the file has them', () => {
		const file: Record<string, ConfigValue> = { a: 1, b: true, c: 'x' };
		expect(differingFields({ a: '1', b: false, c: 'y', gone: 3 }, file)).toEqual(['b', 'c']);
	});

	it.each<[string, string, string[]]>([
		['nothing typed', ' ', ['General: Speed, Token', ': Loose', 'Combat: Damage']],
		['a key, ignoring case', 'speed', ['General: Speed']],
		['a description', 'hits LAND', ['Combat: Damage']],
		['a section name', 'combat', ['Combat: Damage']],
		['nothing matching', 'zzz', []]
	])('filters sections by %s', (_, query, want) => {
		const shown = filterSections(schema.sections, query).map(
			(s) => `${s.name}: ${s.settings.map((x) => x.key).join(', ')}`
		);
		expect(shown).toEqual(want);
	});
});

describe('carried', () => {
	const setting = { key: 'k', value: 'v', secret: false, suspicious: false };
	const file = { file: 'a.cfg', excluded: false, secrets_included: false, settings: [] };
	it.each([
		{ name: 'a plain setting', excluded: false, secret: false, included: false, want: true },
		{
			name: 'a setting of a left-out file',
			excluded: true,
			secret: false,
			included: false,
			want: false
		},
		{ name: 'a secret by default', excluded: false, secret: true, included: false, want: false },
		{ name: 'a secret its file opts in', excluded: false, secret: true, included: true, want: true }
	])('$name', ({ excluded, secret, included, want }) => {
		expect(carried({ ...file, excluded, secrets_included: included }, { ...setting, secret })).toBe(
			want
		);
	});
});

describe('codeSummary', () => {
	const code: TemplateCode = {
		code: 'valmin1:abc',
		mods: 1,
		settings: 2,
		secrets_left_out: 0,
		disabled_left_out: 0,
		configs: []
	};
	it('counts what the code holds', () => {
		expect(codeSummary(code)).toBe('11 characters · 1 mod · 2 changed settings');
	});
	it('adds only what is left out', () => {
		expect(
			codeSummary({
				...code,
				secrets_left_out: 1,
				disabled_left_out: 2,
				configs: [
					{ file: 'a.cfg', excluded: true, secrets_included: false, settings: [] },
					{ file: 'b.cfg', excluded: false, secrets_included: false, settings: [] }
				]
			})
		).toBe(
			'11 characters · 1 mod · 2 changed settings · 1 config file left out · 1 secret-looking setting left out · 2 disabled mods left out'
		);
	});
});

describe('valueText', () => {
	it.each([
		[true, 'on'],
		[false, 'off'],
		['', 'empty'],
		[0, '0'],
		['fast', 'fast']
	] as const)('shows %j as %s', (value, shown) => {
		expect(valueText(value)).toBe(shown);
	});
});
