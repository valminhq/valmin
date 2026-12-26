import type { InboxItem, InboxKind } from '#lib/api/inbox.js';
import { formatBytes, formatInstant, plural } from '#lib/format.js';
import { jobLabel } from '#lib/job-history.js';

/**
 * Short copy for a chip on a server card. The daemon sends facts; every word an operator
 * reads is written here.
 */
export const CONDITION_LABEL: Record<InboxKind, string> = {
	job_failed: 'job failed',
	low_disk: 'low disk',
	stale_backup: 'backups stale',
	unclean_stop: 'unclean stop',
	restart_required: 'restart required',
	update_available: 'update available',
	instance_error: 'error',
	crash_loop: 'crash loop',
	job_stuck: 'job stuck',
	backup_attention: 'backup needs a look',
	mods_failed: 'mods failed',
	mod_updates: 'mod updates',
	save_overdue: 'save overdue',
	world_not_loaded: 'world not loaded'
};

/** Each condition as a full sentence without its full stop. */
export const CONDITION_SENTENCE: Record<InboxKind, string> = {
	job_failed: 'A job failed and nothing has retried it',
	low_disk: 'The host is running out of disk space',
	stale_backup: 'Scheduled backups are not producing archives',
	unclean_stop: 'A server stopped before its world finished saving',
	restart_required: 'A change is waiting for a restart',
	update_available: 'A game update is available',
	instance_error: 'A server is in an error state',
	crash_loop: 'A server is crashing repeatedly',
	job_stuck: 'A job has been running unusually long',
	backup_attention: 'A backup’s world needs a look before it is relied on',
	mods_failed: 'Mods failed to load when the server last started',
	mod_updates: 'Newer versions of installed mods are available',
	save_overdue: 'A running server has not finished a world save for too long',
	world_not_loaded: 'The server started a new world instead of the saved one'
};

/**
 * Kinds a server card already states through its own badges: StateBadge renders the error
 * state and the pending restart. A chip for either would put one fact on the card twice,
 * which is what moving conditions onto the card was meant to stop.
 */
export const ALREADY_ON_CARD: readonly InboxKind[] = ['restart_required', 'instance_error'];

/** Kinds that are routine notices rather than problems, drawn without the warning colour. */
export const ROUTINE: readonly InboxKind[] = ['update_available', 'mod_updates'];

/** Kinds kept off the card: pending mod updates are routine, and the Mods page lists them. */
export const NOT_ON_CARD: readonly InboxKind[] = ['mod_updates'];

/** Critical before warning, then longest-standing first. */
function compare(a: InboxItem, b: InboxItem): number {
	if (a.severity !== b.severity) return a.severity === 'critical' ? -1 : 1;
	return Date.parse(a.since_at) - Date.parse(b.since_at);
}

/** The conditions worth a chip on one server's card, in the order they should be read. */
export function chipsFor(items: InboxItem[], instanceId: string): InboxItem[] {
	return items
		.filter(
			(item) =>
				item.instance_id === instanceId &&
				!ALREADY_ON_CARD.includes(item.kind) &&
				!NOT_ON_CARD.includes(item.kind)
		)
		.sort(compare);
}

/** Host-wide conditions, plus any whose server is not on the list to carry it. */
export function bandItems(items: InboxItem[], listedIds: string[]): InboxItem[] {
	return items
		.filter((item) => !item.instance_id || !listedIds.includes(item.instance_id))
		.sort(compare);
}

/** A byte count the daemon sent as text, or nothing when it is not a number. */
function bytesFromText(value: string | undefined): string {
	const n = Number(value);
	if (!Number.isFinite(n)) return '';
	return formatBytes(n);
}

/**
 * The kind's own numbers, where they are what an operator acts on. Free space is spelled
 * out because it is why a world stops saving with no error anywhere.
 */
export function conditionDetail(item: InboxItem): string {
	if (item.kind === 'low_disk') {
		return `${bytesFromText(item.detail?.Free)} free, below the ${bytesFromText(item.detail?.Alarm)} floor`;
	}
	if (item.kind === 'job_failed' || item.kind === 'job_stuck') {
		const job = item.detail?.Job ? jobLabel(item.detail.Job) : '';
		const why = item.detail?.Reason || item.detail?.Error;
		return [job, why, item.detail?.Running].filter(Boolean).join(' · ');
	}
	if (item.kind === 'crash_loop') {
		return `${item.detail?.Stops} stops in ${item.detail?.Window}`;
	}
	if (item.kind === 'backup_attention' || item.kind === 'instance_error') {
		return item.detail?.Reason ?? '';
	}
	if (item.kind === 'mods_failed') {
		return item.detail?.Mods ?? '';
	}
	if (item.kind === 'mod_updates') {
		return `${item.detail?.Count} updates: ${item.detail?.Mods}`;
	}
	if (item.kind === 'stale_backup') {
		return item.detail?.Last
			? `last archive ${formatInstant(item.detail.Last)}`
			: 'no archive on record';
	}
	if (item.kind === 'save_overdue') {
		return item.detail?.Last
			? `last save ${formatInstant(item.detail.Last)}`
			: 'no save since the server started';
	}
	if (item.kind === 'world_not_loaded') {
		return item.detail?.Since ? `new world since ${formatInstant(item.detail.Since)}` : '';
	}
	return '';
}

/** How long the condition has been open, as a compact age. */
export function conditionAge(item: InboxItem, now: number = Date.now()): string {
	const minutes = Math.max(0, Math.round((now - Date.parse(item.since_at)) / 60000));
	if (minutes < 60) return `${minutes}m`;
	const hours = Math.round(minutes / 60);
	return hours < 48 ? `${hours}h` : `${Math.round(hours / 24)}d`;
}

/** How long the condition has been open, in words, such as "for 28 hours". */
export function conditionAgeWords(item: InboxItem, now: number = Date.now()): string {
	const age = conditionAge(item, now);
	const n = Number.parseInt(age, 10);
	const unit = { m: 'minute', h: 'hour', d: 'day' }[age.slice(-1)] ?? '';
	return `for ${plural(n, unit)}`;
}
