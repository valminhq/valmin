import { describe, expect, it, vi } from 'vitest';
import type { AlertRule, Webhook } from '#lib/api/notifications.js';
import { eventOf } from '#lib/notification-events.js';
import {
	blankDraft,
	fromRule,
	ruleBody,
	ruleDetails,
	ruleProblem,
	type RuleDraft
} from './rule-draft';

vi.mock('#lib/format.js', async (original) => ({
	...(await original<typeof import('#lib/format.js')>()),
	viewerZone: () => 'Europe/Berlin'
}));

function rule(overrides: Partial<AlertRule> = {}): AlertRule {
	return {
		id: 'r1',
		instance_id: null,
		condition_kind: 'crash_loop',
		params: {},
		quiet_start_minutes: null,
		quiet_end_minutes: null,
		quiet_timezone: null,
		enabled: true,
		webhook_ids: ['w1'],
		created_at: '2026-09-01T00:00:00Z',
		updated_at: '2026-09-01T00:00:00Z',
		...overrides
	};
}

/** A crash-loop draft with some fields edited. */
function draft(change: Partial<RuleDraft> = {}): RuleDraft {
	return { ...fromRule(rule()), ...change };
}

describe('an alert rule draft', () => {
	it('posts to the only channel of a new rule, and to none when there are several', () => {
		const channel = { id: 'w1' } as Webhook;
		expect(blankDraft([channel]).channels).toEqual(['w1']);
		expect(blankDraft([channel, { ...channel, id: 'w2' }]).channels).toEqual([]);
	});

	it('round-trips a stored rule', () => {
		const stored = rule({
			params: { crash_count: 5, crash_window_seconds: 600, template: 'Down: {server}' },
			quiet_start_minutes: 22 * 60,
			quiet_end_minutes: 7 * 60,
			quiet_timezone: 'UTC'
		});
		expect(ruleBody(fromRule(stored), eventOf('crash_loop'))).toEqual({
			condition_kind: 'crash_loop',
			webhook_ids: ['w1'],
			params: { crash_count: 5, crash_window_seconds: 600, template: 'Down: {server}' },
			quiet_start_minutes: 22 * 60,
			quiet_end_minutes: 7 * 60,
			quiet_timezone: 'UTC'
		});
	});

	it('reads a stored rule without a template as the default without its hidden lines', () => {
		const e = eventOf('crash_loop');
		const line = e.template.split('\n').find((l) => l.includes('{')) ?? '';
		const field = /\{(\w+)\}/.exec(line)?.[1] ?? '';
		expect(field).not.toBe('');
		const hidden = fromRule(rule({ params: { hidden_fields: [field] } })).template;
		expect(hidden).not.toContain(`{${field}}`);
		expect(fromRule(rule()).template).toBe(e.template);
	});

	it('checks the stuck-job minutes of a stuck-job rule only', () => {
		expect(ruleProblem(draft({ stuckMinutes: -1 }), eventOf('job_stuck'))).toBe(
			'Check the numbers.'
		);
		expect(ruleProblem(draft({ stuckMinutes: -1 }), eventOf('crash_loop'))).toBe('');
	});

	it('reads missing quiet hours as off, in the viewer zone', () => {
		expect(fromRule(rule()).quiet).toEqual({
			on: false,
			start: '22:00',
			end: '07:00',
			zone: 'Europe/Berlin'
		});
	});

	it('sends quiet hours that are off as none, whatever times the form holds', () => {
		const body = ruleBody(draft(), eventOf('crash_loop'));
		expect([body.quiet_start_minutes, body.quiet_end_minutes, body.quiet_timezone]).toEqual([
			0,
			0,
			''
		]);
	});

	it('stores the default message as no template', () => {
		const e = eventOf('crash_loop');
		expect(ruleBody(draft({ template: ` ${e.template} ` }), e).params).toEqual({});
	});

	it.each<[string, Partial<RuleDraft>, AlertRule['params']]>([
		[
			'crash_loop',
			{ crashCount: 4, crashWindowMinutes: 2.5, stuckMinutes: 9 },
			{ crash_count: 4, crash_window_seconds: 150 }
		],
		['job_stuck', { stuckMinutes: 90, crashCount: 4 }, { stuck_after_seconds: 5400 }],
		['stale_backup', { staleFactor: 3, stuckMinutes: 9 }, { stale_factor: 3, timezone: 'UTC' }],
		['server_stopped', { staleFactor: 3, crashCount: 4 }, { timezone: 'UTC' }],
		['save_overdue', { staleFactor: 3, crashCount: 4 }, { timezone: 'UTC' }]
	])('sends only the thresholds of %s', (kind, change, params) => {
		const e = eventOf(kind as AlertRule['condition_kind']);
		expect(
			ruleBody(draft({ ...change, template: e.template, timezone: ' UTC ' }), e).params
		).toEqual(params);
	});

	it.each<[string, Partial<RuleDraft>, string]>([
		['nothing wrong', {}, ''],
		['no channel', { channels: [] }, 'Choose at least one channel to post to.'],
		[
			'quiet hours ending where they start',
			{ quiet: { on: true, start: '22:00', end: '22:00', zone: 'UTC' } },
			'Quiet hours need a start, a different end and a timezone.'
		],
		['a fractional count', { crashCount: 1.5 }, 'Check the numbers.'],
		['a negative window', { crashWindowMinutes: -1 }, 'Check the numbers.'],
		[
			'a message too long',
			{ template: 'x'.repeat(1001) },
			'The message can be at most 1000 characters.'
		]
	])('finds problems: %s', (_, change, problem) => {
		expect(ruleProblem(draft(change), eventOf('crash_loop'))).toBe(problem);
	});

	it.each<[number | null, string]>([
		[null, ''],
		[0, ''],
		[1, 'Check the numbers.'],
		[1.5, '']
	])('takes a stale factor of %s as %j', (staleFactor, problem) => {
		expect(ruleProblem(draft({ staleFactor }), eventOf('stale_backup'))).toBe(problem);
	});

	it.each<[string, Partial<AlertRule>, string[]]>([
		['defaults', {}, ['3 stops in 30 min']],
		[
			'quiet hours in the viewer zone and message times elsewhere',
			{
				params: { crash_count: 5, timezone: 'UTC' },
				quiet_start_minutes: 60,
				quiet_end_minutes: 120,
				quiet_timezone: 'Europe/Berlin'
			},
			['5 stops in 30 min', 'quiet 01:00–02:00', 'times in UTC']
		],
		[
			'quiet hours in another zone',
			{
				condition_kind: 'job_stuck',
				quiet_start_minutes: 0,
				quiet_end_minutes: 30,
				quiet_timezone: 'UTC'
			},
			['after 60 min', 'quiet 00:00–00:30 UTC']
		]
	])('describes a stored rule: %s', (_, overrides, details) => {
		expect(ruleDetails(rule(overrides))).toEqual(details);
	});
});
