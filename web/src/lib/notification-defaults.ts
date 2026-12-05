import type { RuleKind } from '#lib/api/notifications.js';
import type { NotifyEvent } from '#lib/message.js';
import notifications from './api/contract/notifications.json';

/** What the daemon sends for one rule kind. Written by its tests from the tables the notifier
 * sends from (`make contract`), so the preview and the stored defaults match what goes out. */
interface DaemonEvent {
	template: string;
	headline: string;
	accent: string;
	condition: boolean;
	host_wide: boolean;
}

const daemon: Record<RuleKind, DaemonEvent> = notifications.rule_kinds;

/** An event the panel describes, without what the daemon decides: its default message, colour
 * and headline. */
export type DescribedEvent<K extends RuleKind, G extends string> = Omit<
	NotifyEvent<K, G>,
	'template' | 'accent' | 'headline'
>;

/** An event with the daemon's default message, colour and headline for its kind. */
export function withDaemon<K extends RuleKind, G extends string>(
	event: DescribedEvent<K, G>
): NotifyEvent<K, G> {
	const sent = daemon[event.kind];
	return {
		...event,
		template: sent.template,
		accent: sent.accent,
		headline: sent.headline
	};
}

/** Whether a kind never concerns one server, so its rules cover every server. False for a kind
 * this build does not know, such as a stored rule from a newer panel. */
export const isHostWide = (kind: RuleKind) => daemon[kind]?.host_wide ?? false;

/** Whether a kind is a condition, sent when it opens and edited when it clears, rather than a
 * one-off event. False for a kind this build does not know. */
export const isCondition = (kind: RuleKind) => daemon[kind]?.condition ?? false;

/** What an empty threshold means. */
export const DEFAULT_CRASH_COUNT = notifications.defaults.crash_count;
export const DEFAULT_CRASH_WINDOW_MINUTES = notifications.defaults.crash_window_seconds / 60;
export const DEFAULT_STUCK_MINUTES = notifications.defaults.stuck_after_seconds / 60;
export const DEFAULT_STALE_FACTOR = notifications.defaults.stale_factor;

/** The longest template the daemon stores, in characters. */
export const MAX_TEMPLATE = notifications.max_template;
