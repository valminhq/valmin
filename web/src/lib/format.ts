import type { User } from '#lib/api/types.js';
import { session } from '#lib/state/session.svelte.js';

/** A byte count in binary units, one decimal above bytes: "512 B", "3.4 MiB". */
export function formatBytes(n: number): string {
	const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
	let v = n;
	let u = 0;
	while (v >= 1024 && u < units.length - 1) {
		v /= 1024;
		u += 1;
	}
	return `${v.toFixed(u === 0 ? 0 : 1)} ${units[u]}`;
}

/** text with its first letter in upper case. */
export const upperFirst = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** A count and its noun, with an s when the count is not one: "1 rule", "2 rules". */
export function plural(n: number, word: string): string {
	return `${n} ${word}${n === 1 ? '' : 's'}`;
}

/** A game build by the version players see, or by its number while the version is not known:
 * "Valheim 1.0.32 (build 27032955)", "build 27032955". */
export function gameBuildLabel(version: string | null, build: string): string {
	return version ? `Valheim ${version} (build ${build})` : `build ${build}`;
}

const MINUTE = 60_000;
/** Milliseconds in a day. */
export const DAY = 86_400_000;

/** The zone the browser reports. Privacy modes report a stand-in such as Atlantic/Reykjavik. */
export function browserZone(): string {
	return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

/** The viewer's timezone: the one chosen on their account, or else the browser's. */
export function viewerZone(): string {
	return session.user?.timezone || browserZone();
}

const dateOrderLocale = { mdy: 'en-US', dmy: 'en-GB', ymd: 'en-SE' } as const;

/** A numeric date, which keeps the account's date order, and a time without seconds. */
const minuteFields: Intl.DateTimeFormatOptions = {
	year: 'numeric',
	month: 'numeric',
	day: 'numeric',
	hour: 'numeric',
	minute: '2-digit'
};

/**
 * An instant as the viewer reads it: in their zone, hour cycle and date order, each the one
 * chosen on their account or else the browser's. It is a numeric date and a time to the minute
 * unless options name a style or any date or time field down to the minute, which then decide
 * what is shown. A timeZone among them replaces the viewer's. format replaces the account's
 * hour cycle and date order.
 */
export function formatInstant(
	value: string | number | Date,
	options: Intl.DateTimeFormatOptions = {},
	format: Pick<User, 'hour_cycle' | 'date_order'> | null = session.user
): string {
	const order = format?.date_order;
	const hourCycle =
		format?.hour_cycle ||
		new Intl.DateTimeFormat(undefined, { hour: 'numeric' }).resolvedOptions().hourCycle;
	const chosen = ['dateStyle', 'timeStyle', ...Object.keys(minuteFields)].some(
		(field) => field in options
	);
	return new Date(value).toLocaleString(order ? dateOrderLocale[order] : undefined, {
		timeZone: viewerZone(),
		hourCycle,
		...(chosen ? {} : minuteFields),
		...options
	});
}

/** An instant as formatInstant reads it, or missing when there is none or it is not a date. */
export function formatInstantOr(
	value: string | null | undefined,
	missing: string,
	options: Intl.DateTimeFormatOptions = {},
	format: Pick<User, 'hour_cycle' | 'date_order'> | null = session.user
): string {
	if (!value || Number.isNaN(Date.parse(value))) return missing;
	return formatInstant(value, options, format);
}

/** An instant as a date and time on the clock of timeZone. */
export function inZone(iso: string, timeZone: string): string {
	return formatInstant(iso, { timeZone });
}

/**
 * A local time window, in minutes after midnight, that a clock change skips (the clocks go
 * forward over it) or repeats (they go back over it). end may pass 1440 when it wraps.
 */
export interface ClockChange {
	kind: 'skipped' | 'repeated';
	start: number;
	end: number;
}

/** The UTC offset of timeZone at instant ms, in minutes. */
function offsetMinutes(format: Intl.DateTimeFormat, ms: number): number {
	const name = format.formatToParts(ms).find((p) => p.type === 'timeZoneName')?.value ?? 'GMT';
	const m = /^GMT([+-])(\d{2}):(\d{2})$/.exec(name);
	return m ? (m[1] === '-' ? -1 : 1) * (Number(m[2]) * 60 + Number(m[3])) : 0;
}

const alike = new Map<string, boolean>();

/**
 * Each change of the offset of format's zone over the 371 days after from: the minute since the
 * epoch it takes effect, and the offsets before and after. The scan runs 371 days because a
 * weekday rule such as the last Sunday of October can fall that long after its previous date.
 */
function* offsetChanges(
	format: Intl.DateTimeFormat,
	from: number
): Generator<{ minute: number; before: number; after: number }> {
	let before = offsetMinutes(format, from);
	for (let day = 1; day <= 371; day++) {
		const after = offsetMinutes(format, from + day * DAY);
		if (after === before) continue;
		// The change lies within this day: narrow it to the minute.
		let lo = Math.floor((from + (day - 1) * DAY) / MINUTE);
		let hi = Math.floor((from + day * DAY) / MINUTE);
		while (hi - lo > 1) {
			const mid = Math.floor((lo + hi) / 2);
			if (offsetMinutes(format, mid * MINUTE) === before) lo = mid;
			else hi = mid;
		}
		yield { minute: hi, before, after };
		before = after;
	}
}

/** The minutes at which the offset of format's zone changes over the year after from. */
function changeMinutes(format: Intl.DateTimeFormat, from: number): number[] {
	return Array.from(offsetChanges(format, from), (change) => change.minute);
}

/**
 * Whether zones a and b keep the same clock over the next year: the same offset now and
 * changes at the same minutes. That holds for one zone under two names, such as Europe/Kyiv
 * and Europe/Kiev, and for two zones whose rules agree. An unknown name matches nothing but
 * itself.
 */
export function sameZone(a: string, b: string): boolean {
	if (a === b) return true;
	const key = `${a} ${b}`;
	let same = alike.get(key);
	if (same === undefined) {
		// ponytail: looks one year ahead; a rule change after that shows once it comes closer.
		try {
			const fa = new Intl.DateTimeFormat('en-US', { timeZone: a, timeZoneName: 'longOffset' });
			const fb = new Intl.DateTimeFormat('en-US', { timeZone: b, timeZoneName: 'longOffset' });
			const from = Date.now();
			same =
				offsetMinutes(fa, from) === offsetMinutes(fb, from) &&
				changeMinutes(fa, from).join() === changeMinutes(fb, from).join();
		} catch {
			same = false;
		}
		alike.set(key, same);
	}
	return same;
}

/**
 * The windows the clock changes of timeZone skip or repeat over the year after from, each
 * once. The daemon's cron never runs a time inside a skipped window and runs one inside a
 * repeated window twice. Empty for a zone without daylight saving.
 */
export function clockChanges(timeZone: string, from = Date.now()): ClockChange[] {
	const format = new Intl.DateTimeFormat('en-US', { timeZone, timeZoneName: 'longOffset' });
	const changes: ClockChange[] = [];
	for (const { minute, before, after } of offsetChanges(format, from)) {
		// The local time the clock read, on the old offset, as it changed.
		const at = (((minute + before) % 1440) + 1440) % 1440;
		const shift = after - before;
		changes.push(
			shift > 0
				? { kind: 'skipped', start: at, end: at + shift }
				: { kind: 'repeated', start: at + shift, end: at }
		);
	}
	return changes
		.map((c) => (c.start < 0 ? { ...c, start: c.start + 1440, end: c.end + 1440 } : c))
		.filter(
			(c, i, all) =>
				all.findIndex((o) => o.kind === c.kind && o.start === c.start && o.end === c.end) === i
		);
}

/** Whether minute, a local time of day, falls inside change's window. */
export function inClockChange(minute: number, change: ClockChange): boolean {
	return (((minute - change.start) % 1440) + 1440) % 1440 < change.end - change.start;
}
