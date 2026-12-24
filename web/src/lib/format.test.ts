import { describe, expect, it } from 'vitest';
import {
	clockChanges,
	formatBytes,
	formatInstant,
	formatInstantOr,
	gameBuildLabel,
	inClockChange,
	plural,
	sameZone
} from './format';

describe('formatBytes', () => {
	it('scales to a readable unit', () => {
		expect(formatBytes(900)).toBe('900 B');
		expect(formatBytes(6.4 * 1024 * 1024)).toBe('6.4 MiB');
		expect(formatBytes(2 * 1024 ** 3)).toBe('2.0 GiB');
	});
});

describe('plural', () => {
	it.each([
		{ n: 0, want: '0 rules' },
		{ n: 1, want: '1 rule' },
		{ n: 2, want: '2 rules' }
	])('counts $n', ({ n, want }) => {
		expect(plural(n, 'rule')).toBe(want);
	});
});

describe('gameBuildLabel', () => {
	it.each([
		{ version: '1.0.32', want: 'Valheim 1.0.32 (build 27032955)' },
		{ version: null, want: 'build 27032955' }
	])('names a build of version $version', ({ version, want }) => {
		expect(gameBuildLabel(version, '27032955')).toBe(want);
	});
});

describe('formatInstant', () => {
	const at = '2026-12-31T21:05Z';
	it.each([
		{ hour_cycle: 'h23', date_order: 'dmy', want: '31/12/2026, 21:05' },
		{ hour_cycle: 'h23', date_order: 'ymd', want: '2026-12-31, 21:05' },
		{ hour_cycle: 'h12', date_order: 'mdy', want: '12/31/2026, 9:05 PM' }
	] as const)('reads $hour_cycle $date_order', ({ hour_cycle, date_order, want }) => {
		expect(formatInstant(at, { timeZone: 'UTC' }, { hour_cycle, date_order })).toBe(want);
	});

	it('reads the zone given in the options', () => {
		const format = { hour_cycle: 'h23', date_order: 'ymd' } as const;
		expect(formatInstant(at, { timeZone: 'Asia/Tokyo', timeStyle: 'short' }, format)).toBe('06:05');
	});

	it('shows only the fields a caller names, and adds seconds to the default', () => {
		const format = { hour_cycle: 'h23', date_order: 'dmy' } as const;
		const utc = { timeZone: 'UTC' };
		expect(formatInstant(at, { ...utc, hour: '2-digit', minute: '2-digit' }, format)).toBe('21:05');
		expect(formatInstant(at, { ...utc, month: 'short', day: 'numeric' }, format)).toBe('31 Dec');
		expect(formatInstant(at, { ...utc, second: '2-digit' }, format)).toBe('31/12/2026, 21:05:00');
	});
});

describe('formatInstantOr', () => {
	const format = { hour_cycle: 'h23', date_order: 'ymd' } as const;
	it.each([
		{ value: null, want: 'Never' },
		{ value: undefined, want: 'Never' },
		{ value: '', want: 'Never' },
		{ value: 'not a date', want: 'Never' },
		{ value: '2026-12-31T21:05Z', want: '2026-12-31, 21:05' }
	])('reads $value', ({ value, want }) => {
		expect(formatInstantOr(value, 'Never', { timeZone: 'UTC' }, format)).toBe(want);
	});
});

describe('clockChanges', () => {
	const from = Date.parse('2026-10-07T12:00:00Z');
	const window = (start: string, end: string) => {
		const m = (t: string) => Number(t.slice(0, 2)) * 60 + Number(t.slice(3));
		return { start: m(start), end: m(end) };
	};

	it.each([
		{
			zone: 'Europe/Berlin',
			want: [
				{ kind: 'repeated', ...window('02:00', '03:00') },
				{ kind: 'skipped', ...window('02:00', '03:00') }
			]
		},
		{
			zone: 'America/New_York',
			want: [
				{ kind: 'repeated', ...window('01:00', '02:00') },
				{ kind: 'skipped', ...window('02:00', '03:00') }
			]
		},
		// Half an hour of daylight saving, with the southern hemisphere's order.
		{
			zone: 'Australia/Lord_Howe',
			want: [
				{ kind: 'repeated', ...window('01:30', '02:00') },
				{ kind: 'skipped', ...window('02:00', '02:30') }
			]
		},
		{ zone: 'UTC', want: [] },
		{ zone: 'Atlantic/Reykjavik', want: [] },
		{ zone: 'Asia/Kolkata', want: [] }
	])('finds the windows of $zone', ({ zone, want }) => {
		expect(clockChanges(zone, from)).toEqual(want);
	});

	it.each([
		{
			at: 'just after a change, when the next one is over a year away',
			from: '2026-10-25T12:00:00Z'
		},
		{ at: 'when the same change falls twice in the scan', from: '2026-03-23T12:00:00Z' }
	])('finds each window of Europe/Berlin once $at', ({ from }) => {
		const found = clockChanges('Europe/Berlin', Date.parse(from));
		expect(found).toHaveLength(2);
		expect(found).toEqual(
			expect.arrayContaining([
				{ kind: 'repeated', ...window('02:00', '03:00') },
				{ kind: 'skipped', ...window('02:00', '03:00') }
			])
		);
	});

	it('wraps a window that crosses midnight', () => {
		const change = { kind: 'repeated' as const, start: 1410, end: 1470 };
		expect([1409, 1410, 0, 29, 30].map((m) => inClockChange(m, change))).toEqual([
			false,
			true,
			true,
			true,
			false
		]);
	});
});

describe('sameZone', () => {
	it('treats two names of one zone as the same', () => {
		expect(sameZone('Europe/Kyiv', 'Europe/Kiev')).toBe(true);
		expect(sameZone('Asia/Kolkata', 'Asia/Calcutta')).toBe(true);
	});

	it('tells apart zones whose clocks differ at any time in the next year', () => {
		expect(sameZone('Europe/Berlin', 'Europe/London')).toBe(false);
		expect(sameZone('America/New_York', 'America/Toronto')).toBe(true);
		// Both on UTC in winter; only London moves its clocks.
		expect(sameZone('Europe/London', 'Atlantic/Reykjavik')).toBe(false);
		// The same offsets and dates, but Havana changes at midnight and New York at 02:00.
		expect(sameZone('America/Havana', 'America/New_York')).toBe(false);
	});

	it('takes an unknown name as a different zone', () => {
		expect(sameZone('Europe/Kyiv', 'Mars/Olympus')).toBe(false);
	});
});
