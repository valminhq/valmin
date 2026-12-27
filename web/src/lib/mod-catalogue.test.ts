import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/errors.js';
import {
	catalogueStatus,
	conflictText,
	enabledAfterQueue,
	explainModError,
	installedUpdateTarget,
	keptText,
	leftVersionsText,
	listedMod,
	mainSource,
	modOffer,
	type InstalledFilter
} from './mod-catalogue';
import type { InstalledMod, ModSummary, QueuedMod, RegistryStatus } from '#lib/api/mods.js';
import { installedMod } from '#lib/testing/daemon.js';

const listing = { source: 'hexium', latest_version: '1.0.0' } as ModSummary;
const installed = installedMod({ version: '2.0.0' });

describe('mod offers', () => {
	it('identifies another registry instead of offering an update or claiming its bytes are installed', () => {
		expect(modOffer(listing, installed)).toBe('other-source');
		expect(modOffer({ ...listing, latest_version: '2.0.0' }, installed)).toBe('other-source');
	});
	it('offers only the update version confirmed by the backend', () => {
		const sameSource = { ...installed, source: 'hexium' as const, update_version: '3.0.0' };
		expect(modOffer(listing, sameSource)).toBe('installed');
		expect(modOffer({ ...listing, latest_version: '3.0.0' }, sameSource)).toBe('update');
	});
	it('still offers a skipped update by hand', () => {
		const skipping = { ...installed, source: 'hexium' as const, skipped_version: '3.0.0' };
		expect(modOffer({ ...listing, latest_version: '3.0.0' }, skipping)).toBe('update');
		expect(modOffer(listing, skipping)).toBe('installed');
	});
	it('offers an install when the package is absent', () => {
		expect(modOffer(listing, undefined)).toBe('install');
	});
});

const statuses: RegistryStatus[] = [
	{ source: 'thunderstore', enabled: true, synced_at: '2026-09-21T12:00:00Z' },
	{ source: 'hexium', enabled: true, synced_at: null }
];

describe('catalogue status', () => {
	it('distinguishes a partial catalogue from the selected healthy registry', () => {
		expect(catalogueStatus(statuses, null)).toBe(
			'Partial catalogue. Waiting for Hexium to download.'
		);
		expect(catalogueStatus(statuses, 'thunderstore')).toBeNull();
		expect(catalogueStatus(statuses, 'hexium')).toBe('Waiting for Hexium to download.');
	});
	it('explains a disabled registry without promising a download', () => {
		const disabled = statuses.map((row) =>
			row.source === 'hexium' ? { ...row, enabled: false } : row
		);
		expect(catalogueStatus(disabled, 'hexium')).toBe('Hexium is disabled.');
		expect(catalogueStatus(disabled, null)).toBeNull();
	});
});

describe('installed update targets', () => {
	it('carries the approved version, source, and deprecation warning without a detail fetch', () => {
		const mod = {
			...installed,
			full_name: 'Author-Mod',
			name: 'Mod',
			update_version: '3.0.0',
			is_deprecated: true
		};
		expect(installedUpdateTarget(mod)).toEqual({
			full_name: 'Author-Mod',
			namespace: 'Author',
			name: 'Mod',
			source: 'thunderstore',
			latest_version: '3.0.0',
			is_deprecated: true
		});
	});
	it('offers no target without an update and falls back to the full name for display', () => {
		expect(installedUpdateTarget(installed)).toBeNull();
		expect(
			installedUpdateTarget({
				...installed,
				full_name: 'Author-Mod',
				name: '',
				update_version: '3.0.0'
			})?.name
		).toBe('Author-Mod');
	});
});

const mod = installedMod;

describe('the installed mods list', () => {
	it.each<[string, InstalledMod[], string]>([
		['no mods', [], ''],
		['a single registry', [mod(), mod()], 'thunderstore'],
		[
			'the registry most chosen mods come from',
			[mod({ source: 'hexium' }), mod({ source: 'hexium' }), mod()],
			'hexium'
		],
		['the registry listed first on a tie', [mod({ source: 'hexium' }), mod()], 'thunderstore'],
		[
			'chosen mods only, not their dependencies',
			[mod(), ...Array(3).fill(mod({ source: 'hexium', installed_as: 'dependency' }))],
			'thunderstore'
		]
	])('names as the main source: %s', (_, list, source) => {
		expect(mainSource(list)).toBe(source);
	});

	it.each<[string, InstalledMod, InstalledFilter, string, boolean]>([
		['every mod', mod(), 'all', '', true],
		['a mod with an update', mod({ update_version: '2.0.0' }), 'updates', '', true],
		['a mod without one', mod(), 'updates', '', false],
		['a skipped update apart', mod({ skipped_version: '2.0.0' }), 'updates', '', false],
		['a skipped update', mod({ skipped_version: '2.0.0' }), 'skipped', '', true],
		['an update that is not skipped', mod({ update_version: '2.0.0' }), 'skipped', '', false],
		['a disabled mod', mod({ enabled: false }), 'disabled', '', true],
		['an enabled one', mod(), 'disabled', '', false],
		['a mod that failed to load', mod({ load_status: 'failed' }), 'problems', '', true],
		['a mod never seen loading', mod({ load_status: 'not_seen' }), 'problems', '', true],
		['a mod that crashed loading', mod({ load_status: 'crashed' }), 'problems', '', true],
		['a deprecated mod', mod({ is_deprecated: true }), 'problems', '', true],
		['a mod gone from the index', mod({ not_indexed: true }), 'problems', '', true],
		['a healthy mod', mod(), 'problems', '', false],
		['a mod with logged errors', mod({ log_error_count: 2 }), 'log_errors', '', true],
		['a mod without them', mod({ load_status: 'failed' }), 'log_errors', '', false],
		['logged errors apart from problems', mod({ log_error_count: 2 }), 'problems', '', false],
		['a match on the name, ignoring case', mod(), 'all', ' FARM ', true],
		['a match on the author', mod(), 'all', 'author', true],
		['no match', mod(), 'all', 'portal', false],
		['a match that fails the filter', mod(), 'disabled', 'farm', false]
	])('lists %s', (_, m, filter, query, listed) => {
		expect(listedMod(m, filter, query)).toBe(listed);
	});
});

describe('a refused mod change', () => {
	const refused = (details: Record<string, unknown>) =>
		new ApiError(409, { code: 'conflict', message: 'No.', request_id: 'r', details });

	it.each<[string, unknown, string | null]>([
		['not from the panel', new Error('boom'), null],
		['with nothing to add', refused({}), null],
		[
			'by mods that need it',
			refused({ required_by: ['A', 'B'], reason: 'ignored' }),
			'Still needed by A, B. Remove or disable those first.'
		],
		[
			'for several reasons, naming what needs it first',
			refused({ locked: 'L', disabled: ['D'], required_by: ['R'] }),
			'Still needed by R. Remove or disable those first.'
		],
		[
			'by a disabled mod before a lock',
			refused({ locked: 'L', disabled: ['D'] }),
			'D is disabled. Enable it first.'
		],
		['by one disabled mod', refused({ disabled: ['A'] }), 'A is disabled. Enable it first.'],
		[
			'by disabled mods',
			refused({ disabled: ['A', 'B'] }),
			'A, B are disabled. Enable them first.'
		],
		['by a lock', refused({ locked: 'A' }), 'A is locked. Unlock it to change its version.'],
		['with a reason', refused({ reason: 'Disk full.', missing: 'X' }), 'Disk full.'],
		['by a missing package', refused({ missing: 'Author-Gone' }), 'Not in the index: Author-Gone.'],
		['with empty lists', refused({ required_by: [], disabled: [], locked: '' }), null]
	])('is explained when refused %s', (_, err, said) => {
		expect(explainModError(err)).toBe(said);
	});
});

describe('change wording', () => {
	const conflict = {
		full_name: 'A-Mod',
		version: '2.0.0',
		dependency: 'B-Lib',
		requires: '1.5.0',
		have: '1.0.0',
		locked: false
	};
	it.each([
		[conflict, 'A-Mod 2.0.0 needs B-Lib 1.5.0 or newer, and this change leaves it at 1.0.0.'],
		[
			{ ...conflict, have: '', locked: true },
			'A-Mod 2.0.0 needs B-Lib 1.5.0 or newer, and this change removes it. B-Lib is locked.'
		]
	])('says why a change breaks a mod: %j', (c, want) => {
		expect(conflictText(c)).toBe(want);
	});

	it.each([
		[
			{ full_name: 'A', version: '1.0.0', pack_version: '2.0.0', reason: 'locked' as const },
			"stays at 1.0.0, not the modpack's 2.0.0: it is locked."
		],
		[
			{ full_name: 'A', version: '1.0.0', pack_version: '', reason: 'required' as const },
			'1.0.0 stays although the modpack no longer includes it: another mod still needs it.'
		]
	])('says why a pack member is kept: %j', (k, want) => {
		expect(keptText(k)).toBe(want);
	});
});

describe('enabledAfterQueue', () => {
	const mod = installedMod({ full_name: 'A' });
	const queued = (full_name: string, action: QueuedMod['action']) =>
		({ full_name, action }) as QueuedMod;
	it.each([
		['nothing queued keeps it as installed', [], true],
		['a queued disable turns it off', [queued('A', 'disable')], false],
		['another mod queued leaves it alone', [queued('B', 'disable')], true],
		['a queued removal is not a switch', [queued('A', 'uninstall')], true]
	])('%s', (_, queue, want) => {
		expect(enabledAfterQueue(mod, queue)).toBe(want);
	});
	it('a queued enable turns a disabled mod on', () => {
		expect(enabledAfterQueue({ ...mod, enabled: false }, [queued('A', 'enable')])).toBe(true);
	});
});

describe('leftVersionsText', () => {
	const left = (n: number) =>
		Array.from({ length: n }, (_, i) => ({ full_name: `Odin-Mod${i + 1}`, version: '1.0.0' }));

	it.each([
		[0, ''],
		[1, 'skip Odin-Mod1 1.0.0'],
		[3, 'skip Odin-Mod1 1.0.0, Odin-Mod2 1.0.0 and Odin-Mod3 1.0.0'],
		[4, 'skip the versions of 4 mods this moves away from']
	])('names up to three of %i versions', (n, want) => {
		const text = leftVersionsText(left(n));
		if (n === 0) expect(text).toBe('');
		else
			expect(text).toBe(`Update all and schedules will ${want}, but still install newer versions.`);
	});
});
