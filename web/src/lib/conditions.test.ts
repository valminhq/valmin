import { describe, expect, it } from 'vitest';
import type { InboxItem, InboxKind } from '#lib/api/inbox.js';
import {
	ALREADY_ON_CARD,
	bandItems,
	chipsFor,
	conditionAge,
	conditionAgeWords,
	conditionDetail
} from '#lib/conditions.js';
import { session } from '#lib/state/session.svelte.js';
import { user } from '#lib/testing/daemon.js';

function item(kind: InboxKind, over: Partial<InboxItem> = {}): InboxItem {
	return {
		kind,
		severity: 'warning',
		instance_id: 'one',
		since_at: '2026-09-20T12:00:00Z',
		...over
	};
}

describe('chipsFor', () => {
	it('takes only the named server conditions', () => {
		const items = [
			item('update_available', { instance_id: 'one' }),
			item('job_failed', { instance_id: 'two' }),
			item('low_disk', { instance_id: null })
		];
		expect(chipsFor(items, 'one').map((c) => c.kind)).toEqual(['update_available']);
	});

	it('drops the kinds the card already states through its state badge', () => {
		const items = ALREADY_ON_CARD.map((kind) => item(kind)).concat(item('update_available'));
		expect(chipsFor(items, 'one').map((c) => c.kind)).toEqual(['update_available']);
	});

	it('keeps pending mod updates off the card', () => {
		const items = [item('mod_updates'), item('mods_failed')];
		expect(chipsFor(items, 'one').map((c) => c.kind)).toEqual(['mods_failed']);
	});

	it('orders critical before warning, then longest-standing first', () => {
		const items = [
			item('update_available', { since_at: '2026-09-20T11:00:00Z' }),
			item('crash_loop', { severity: 'critical', since_at: '2026-09-20T11:30:00Z' }),
			item('job_failed', { since_at: '2026-09-20T09:00:00Z' }),
			item('unclean_stop', { severity: 'critical', since_at: '2026-09-20T10:00:00Z' })
		];
		expect(chipsFor(items, 'one').map((c) => c.kind)).toEqual([
			'unclean_stop',
			'crash_loop',
			'job_failed',
			'update_available'
		]);
	});

	it('does not reorder or consume the array it was given', () => {
		const items = [
			item('update_available'),
			item('crash_loop', { severity: 'critical', since_at: '2026-09-20T13:00:00Z' })
		];
		const before = items.map((c) => c.kind);
		chipsFor(items, 'one');
		expect(items.map((c) => c.kind)).toEqual(before);
	});
});

describe('bandItems', () => {
	it('carries the conditions that belong to no server', () => {
		const items = [item('low_disk', { instance_id: null }), item('update_available')];
		expect(bandItems(items, ['one']).map((c) => c.kind)).toEqual(['low_disk']);
	});

	// Without this a condition on a server the list has not rendered would be shown nowhere,
	// which for a critical one is worse than showing it twice.
	it('catches a condition whose server is not on the list', () => {
		const items = [item('crash_loop', { severity: 'critical', instance_id: 'missing' })];
		expect(bandItems(items, ['one']).map((c) => c.kind)).toEqual(['crash_loop']);
	});

	it('leaves nothing in the band once every server is listed', () => {
		const items = [item('update_available', { instance_id: 'two' })];
		expect(bandItems(items, ['one', 'two'])).toEqual([]);
	});
});

describe('conditionDetail without numbers', () => {
	it('says nothing rather than NaN when the daemon sent no number', () => {
		const lowDisk = item('low_disk', { detail: { Free: 'unknown' } });
		expect(conditionDetail(lowDisk)).toBe(' free, below the  floor');
	});
});

describe('conditionAgeWords', () => {
	it('says the age in words', () => {
		const now = Date.parse('2026-09-20T12:00:00Z');
		expect(conditionAgeWords(item('job_failed', { since_at: '2026-09-19T08:00:00Z' }), now)).toBe(
			'for 28 hours'
		);
		expect(conditionAgeWords(item('job_failed', { since_at: '2026-09-20T11:59:00Z' }), now)).toBe(
			'for 1 minute'
		);
	});
});

describe('conditionAge', () => {
	it('reads in the largest unit that still says something', () => {
		const now = Date.parse('2026-09-20T12:00:00Z');
		expect(conditionAge(item('job_failed', { since_at: '2026-09-20T11:45:00Z' }), now)).toBe('15m');
		expect(conditionAge(item('job_failed', { since_at: '2026-09-20T06:00:00Z' }), now)).toBe('6h');
		expect(conditionAge(item('job_failed', { since_at: '2026-09-17T12:00:00Z' }), now)).toBe('3d');
	});
});

describe('conditionDetail', () => {
	it("shows the last archive on the viewer's clock, not the daemon's UTC", () => {
		session.user = user({ timezone: 'Asia/Tokyo', hour_cycle: 'h23', date_order: 'ymd' });
		try {
			const stale = item('stale_backup', { detail: { Last: '2026-09-20T12:05:00Z' } });
			expect(conditionDetail(stale)).toBe('last archive 2026-09-20, 21:05');
		} finally {
			session.user = null;
		}
	});

	it('says since when a server plays a new world', () => {
		session.user = user({ timezone: 'UTC', hour_cycle: 'h23', date_order: 'ymd' });
		try {
			const lost = item('world_not_loaded', { detail: { Since: '2026-12-26T14:02:00Z' } });
			expect(conditionDetail(lost)).toBe('new world since 2026-12-26, 14:02');
		} finally {
			session.user = null;
		}
	});

	it('says when an overdue server last saved, or that it never did', () => {
		session.user = user({ timezone: 'UTC', hour_cycle: 'h23', date_order: 'ymd' });
		try {
			const saved = { Last: '2026-09-20T12:05:00Z', Started: '2026-09-20T08:00:00Z' };
			expect(conditionDetail(item('save_overdue', { detail: saved }))).toBe(
				'last save 2026-09-20, 12:05'
			);
			expect(conditionDetail(item('save_overdue', { detail: { Started: saved.Started } }))).toBe(
				'no save since the server started'
			);
		} finally {
			session.user = null;
		}
	});

	it('carries what the world check found on a flagged backup', () => {
		const flagged = item('backup_attention', { detail: { Reason: 'a chunk is missing' } });
		expect(conditionDetail(flagged)).toBe('a chunk is missing');
	});
});
