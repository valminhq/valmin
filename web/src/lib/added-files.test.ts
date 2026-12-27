import { describe, expect, it } from 'vitest';
import type { AddedFilesGroup } from '#lib/api/instances.js';
import { addedGroupLabel, addedSummary } from './added-files.js';

const group = (overrides: Partial<AddedFilesGroup>): AddedFilesGroup => ({
	kind: 'mod',
	name: 'Arena',
	file_count: 1,
	files: ['BepInEx/plugins/Arena.dll'],
	...overrides
});

describe('addedSummary', () => {
	it.each([
		[[], ''],
		[[group({})], '1 mod you added (Arena)'],
		[
			['A', 'B', 'C', 'D', 'E'].map((name) => group({ name })),
			'5 mods you added (A, B, C and 2 more)'
		],
		[
			[
				group({ kind: 'loader', name: '' }),
				group({}),
				group({ kind: 'mod_files', name: 'Ns-One' }),
				group({ kind: 'mod_files', name: 'Ns-Two' }),
				group({ kind: 'other', name: 'notes', file_count: 3 }),
				group({ kind: 'other', name: 'start.sh' })
			],
			'the mod loader you added, 1 mod you added (Arena), files of 2 installed mods and 4 other files'
		]
	])('sums up %#', (groups, want) => {
		expect(addedSummary(groups)).toBe(want);
	});
});

describe('addedGroupLabel', () => {
	it.each([
		[group({ kind: 'loader', name: '', file_count: 12 }), 'Mod loader, 12 files'],
		[group({}), 'Arena, 1 file'],
		[group({ kind: 'mod_files', name: 'Ns-One', file_count: 2 }), 'Files of Ns-One, 2 files'],
		[group({ kind: 'other', name: 'start.sh' }), 'start.sh, 1 file'],
		[group({ kind: 'other', name: '', file_count: 9 }), 'Everything else, 9 files']
	])('names %#', (given, want) => {
		expect(addedGroupLabel(given)).toBe(want);
	});
});
