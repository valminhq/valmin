import type { AlertRule, CreateAlertRule, RuleKind, Webhook } from '#lib/api/notifications.js';
import { sameZone, viewerZone } from '#lib/format.js';
import {
	DEFAULT_STYLE,
	styleOf,
	styleParams,
	type MessageStyle,
	type NotifyEvent
} from '#lib/message.js';
import {
	DEFAULT_CRASH_COUNT,
	DEFAULT_CRASH_WINDOW_MINUTES,
	DEFAULT_STALE_FACTOR,
	DEFAULT_STUCK_MINUTES,
	MAX_TEMPLATE
} from '#lib/notification-defaults.js';
import { TIMED, clock, eventOf, minutesOf, withoutFields } from '#lib/notification-events.js';

/** A rule's quiet hours as the form holds them: HH:MM clock times in a zone. */
export interface Quiet {
	on: boolean;
	start: string;
	end: string;
	zone: string;
}

/** A rule as the form holds it. Thresholds as typed: null is an empty field, the default. */
export interface RuleDraft {
	kind: RuleKind | null;
	channels: string[];
	template: string;
	style: MessageStyle;
	quiet: Quiet;
	crashCount: number | null;
	crashWindowMinutes: number | null;
	stuckMinutes: number | null;
	staleFactor: number | null;
	timezone: string;
}

const noQuiet = (): Quiet => ({ on: false, start: '22:00', end: '07:00', zone: viewerZone() });

/** A new rule with no event chosen. A scope with a single channel posts to it. */
export function blankDraft(channels: readonly Webhook[]): RuleDraft {
	return {
		kind: null,
		channels: channels?.length === 1 ? [channels[0].id] : [],
		template: '',
		style: DEFAULT_STYLE,
		quiet: noQuiet(),
		crashCount: null,
		crashWindowMinutes: null,
		stuckMinutes: null,
		staleFactor: null,
		timezone: ''
	};
}

/** A stored rule as the form holds it. A rule that hid fields before templates could gets the
 * default template without their lines. */
export function fromRule(rule: AlertRule): RuleDraft {
	const p = rule.params;
	const minutes = (seconds?: number) => (seconds === undefined ? null : seconds / 60);
	const { quiet_start_minutes: from, quiet_end_minutes: until, quiet_timezone: zone } = rule;
	return {
		kind: rule.condition_kind,
		channels: [...rule.webhook_ids],
		template:
			p.template || withoutFields(eventOf(rule.condition_kind).template, p.hidden_fields ?? []),
		style: styleOf(p),
		quiet:
			from === null || until === null || !zone
				? noQuiet()
				: { on: true, start: clock(from), end: clock(until), zone },
		crashCount: p.crash_count ?? null,
		crashWindowMinutes: minutes(p.crash_window_seconds),
		stuckMinutes: minutes(p.stuck_after_seconds),
		staleFactor: p.stale_factor ?? null,
		timezone: p.timezone ?? ''
	};
}

/** The rule as it is sent for event e. Only e's own thresholds travel, and the default message
 * is stored as no template, so a better default reaches the rule too. */
export function ruleBody(d: RuleDraft, e: NotifyEvent): CreateAlertRule {
	const seconds = (minutes: number | null) =>
		minutes === null ? undefined : Math.round(minutes * 60);
	const params: AlertRule['params'] = {};
	if (e.kind === 'crash_loop') {
		if (d.crashCount !== null) params.crash_count = d.crashCount;
		if (d.crashWindowMinutes !== null) params.crash_window_seconds = seconds(d.crashWindowMinutes);
	} else if (e.kind === 'job_stuck') {
		if (d.stuckMinutes !== null) params.stuck_after_seconds = seconds(d.stuckMinutes);
	} else if (e.kind === 'stale_backup') {
		if (d.staleFactor !== null) params.stale_factor = d.staleFactor;
	}
	if (TIMED.includes(e.kind) && d.timezone.trim()) params.timezone = d.timezone.trim();
	const template = d.template.trim();
	if (template && template !== e.template) params.template = template;
	return {
		condition_kind: e.kind,
		webhook_ids: d.channels,
		params: { ...params, ...styleParams(d.style) },
		quiet_start_minutes: d.quiet.on ? minutesOf(d.quiet.start) : 0,
		quiet_end_minutes: d.quiet.on ? minutesOf(d.quiet.end) : 0,
		quiet_timezone: d.quiet.on ? d.quiet.zone.trim() : ''
	};
}

// Mirrors the daemon: counts and durations are 0 or more, a stale factor 0 or above 1, and a
// window whose start equals its end is empty.
export const badCount = (n: number | null) => n !== null && !(Number.isInteger(n) && n >= 0);
export const badMinutes = (m: number | null) => m !== null && !(m >= 0);
export const badFactor = (f: number | null) => f !== null && f !== 0 && !(f > 1);
export const badQuiet = (q: Quiet) =>
	q.on && (q.start === '' || q.end === '' || q.zone.trim() === '' || q.start === q.end);

/** Why the rule cannot be saved yet for event e, or ''. */
export function ruleProblem(d: RuleDraft, e: NotifyEvent): string {
	if (d.channels.length === 0) return 'Choose at least one channel to post to.';
	if (d.template.length > MAX_TEMPLATE)
		return `The message can be at most ${MAX_TEMPLATE} characters.`;
	if (badQuiet(d.quiet)) return 'Quiet hours need a start, a different end and a timezone.';
	if (
		(e.kind === 'crash_loop' && (badCount(d.crashCount) || badMinutes(d.crashWindowMinutes))) ||
		(e.kind === 'job_stuck' && badMinutes(d.stuckMinutes)) ||
		(e.kind === 'stale_backup' && badFactor(d.staleFactor))
	)
		return 'Check the numbers.';
	return '';
}

/** A stored rule's own settings as short phrases. Quiet hours are read in the viewer's zone
 * unless another is named; the message zone is always named, since without one it is UTC. */
export function ruleDetails(r: AlertRule): string[] {
	const p = r.params;
	const out: string[] = [];
	if (r.condition_kind === 'crash_loop')
		out.push(
			`${p.crash_count || DEFAULT_CRASH_COUNT} stops in ${(p.crash_window_seconds ?? 0) / 60 || DEFAULT_CRASH_WINDOW_MINUTES} min`
		);
	if (r.condition_kind === 'job_stuck')
		out.push(`after ${(p.stuck_after_seconds ?? 0) / 60 || DEFAULT_STUCK_MINUTES} min`);
	if (r.condition_kind === 'stale_backup')
		out.push(`${p.stale_factor || DEFAULT_STALE_FACTOR}× the interval`);
	if (r.quiet_start_minutes !== null && r.quiet_end_minutes !== null && r.quiet_timezone) {
		const zone = sameZone(r.quiet_timezone, viewerZone()) ? '' : ` ${r.quiet_timezone}`;
		out.push(`quiet ${clock(r.quiet_start_minutes)}–${clock(r.quiet_end_minutes)}${zone}`);
	}
	if (p.timezone) out.push(`times in ${p.timezone}`);
	return out;
}
