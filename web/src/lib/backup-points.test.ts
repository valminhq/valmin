import { describe, expect, it } from 'vitest';
import type { Backup } from '#lib/api/backups.js';
import {
	backupAge,
	missingRestore,
	pickTwo,
	playedOn,
	recoveryPoints,
	removalNote,
	worldCheckNote
} from '#lib/backup-points.js';
import { formatInstant } from '#lib/format.js';
import { backup } from '#lib/testing/daemon.js';

function archive(id: string, createdAt: string, consistent: boolean): Backup {
	return backup({
		id,
		instance_id: 'one',
		size_bytes: 1,
		sha256: '',
		world_name: 'World',
		consistent,
		created_at: createdAt,
		filename: `${id}.tar.gz`,
		world_bytes: null
	});
}

describe('worldCheckNote', () => {
	it.each([
		['passed', null, 'Checked'],
		['attention', 'safety copy', 'Needs a look'],
		['unchecked', 'safety copy', 'Not checked: safety copy'],
		['unchecked', null, 'Not checked']
	] as const)('reads %s because %s as %s', (world_check, world_unchecked, want) => {
		expect(worldCheckNote({ world_check, world_unchecked })).toBe(want);
	});
});

describe('playedOn', () => {
	it.each([
		['1.0.32', 42, 'Valheim 1.0.32 (world 42)'],
		['1.0.32', null, 'Valheim 1.0.32'],
		[null, 42, 'World version 42'],
		[null, null, '']
	] as const)('reads game %s and world %s as "%s"', (game_version, world_version, want) => {
		expect(playedOn({ game_version, world_version })).toBe(want);
	});
});

describe('recoveryPoints', () => {
	const cases: {
		name: string;
		list: Backup[];
		newest: string | null;
		newestConsistent: string | null;
	}[] = [
		{ name: 'an empty list has neither', list: [], newest: null, newestConsistent: null },
		{
			name: 'a consistent newest archive is both',
			list: [
				archive('a', '2026-09-20T12:00:00Z', true),
				archive('b', '2026-09-19T12:00:00Z', true)
			],
			newest: 'a',
			newestConsistent: 'a'
		},
		{
			name: 'a best-effort newest archive leaves the consistent one older',
			list: [
				archive('hot', '2026-09-20T12:00:00Z', false),
				archive('cold', '2026-09-19T12:00:00Z', true),
				archive('older', '2026-09-18T12:00:00Z', true)
			],
			newest: 'hot',
			newestConsistent: 'cold'
		},
		{
			name: 'no consistent archive leaves that side empty',
			list: [
				archive('a', '2026-09-20T12:00:00Z', false),
				archive('b', '2026-09-19T12:00:00Z', false)
			],
			newest: 'a',
			newestConsistent: null
		},
		{
			name: 'the order of the list does not decide the answer',
			list: [
				archive('old', '2026-09-18T12:00:00Z', true),
				archive('hot', '2026-09-20T12:00:00Z', false),
				archive('cold', '2026-09-19T12:00:00Z', true)
			],
			newest: 'hot',
			newestConsistent: 'cold'
		},
		{
			name: 'equal times keep the earlier entry',
			list: [
				archive('first', '2026-09-20T12:00:00Z', true),
				archive('second', '2026-09-20T12:00:00Z', true)
			],
			newest: 'first',
			newestConsistent: 'first'
		},
		{
			name: 'a backup a later one confirmed counts from that confirmation',
			list: [
				archive('newer', '2026-09-20T12:00:00Z', true),
				{
					...archive('kept', '2026-09-18T12:00:00Z', true),
					confirmed_at: '2026-09-21T12:00:00Z'
				}
			],
			newest: 'kept',
			newestConsistent: 'kept'
		}
	];

	for (const c of cases) {
		it(c.name, () => {
			const points = recoveryPoints(c.list);
			expect(points.newest?.id ?? null).toBe(c.newest);
			expect(points.newestConsistent?.id ?? null).toBe(c.newestConsistent);
		});
	}
});

describe('backupAge', () => {
	const now = Date.parse('2026-09-20T12:00:00Z');
	const cases: [name: string, createdAt: string, want: string][] = [
		['seconds old', '2026-09-20T11:59:30Z', 'just now'],
		['a moment in the future', '2026-09-20T12:00:30Z', 'just now'],
		['one minute', '2026-09-20T11:59:00Z', '1 minute ago'],
		['under an hour', '2026-09-20T11:15:00Z', '45 minutes ago'],
		['one hour', '2026-09-20T11:00:00Z', '1 hour ago'],
		['under a day', '2026-09-19T13:00:00Z', '23 hours ago'],
		['one day', '2026-09-19T12:00:00Z', '1 day ago'],
		['several days', '2026-09-13T12:00:00Z', '7 days ago']
	];

	for (const [name, createdAt, want] of cases) {
		it(name, () => expect(backupAge(createdAt, now)).toBe(want));
	}
});

describe('removalNote', () => {
	const at = '2026-09-01T10:00:00Z';
	it('says nothing when nothing is removed', () => {
		expect(removalNote([])).toBe('');
	});
	it('names the one backup removed', () => {
		expect(removalNote([{ id: 'a', created_at: at }])).toBe(
			`Retention then removes the backup from ${formatInstant(at)}.`
		);
	});
	it('counts several and names the newest, which comes first', () => {
		expect(
			removalNote([
				{ id: 'a', created_at: at },
				{ id: 'b', created_at: '2026-08-01T10:00:00Z' }
			])
		).toBe(`Retention then removes 2 backups, the newest from ${formatInstant(at)}.`);
	});
});

describe('pickTwo', () => {
	it.each([
		[[], { id: 'a', on: true }, ['a']],
		[['a'], { id: 'b', on: true }, ['a', 'b']],
		[['a', 'b'], { id: 'c', on: true }, ['b', 'c']],
		[['b', 'a'], { id: 'c', on: true }, ['a', 'c']],
		[['a', 'b'], { id: 'a', on: false }, ['b']],
		[['a'], { id: 'a', on: true }, ['a']]
	])('%j then %j gives %j', (picks, change, want) => {
		expect(pickTwo(picks, change)).toEqual(want);
	});
});

describe('missingRestore', () => {
	it('points to older pages while there are more', () => {
		expect(missingRestore(true)).toMatch(/Load more/);
		expect(missingRestore(false)).toMatch(/no longer kept/);
	});
});
