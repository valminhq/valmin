import type { PlayerHistoryRange, PlayerObservation } from '#lib/api/players.js';

export interface PlayerInterval {
	from: number;
	to: number;
	players: number | null;
}

export interface PlayerActivity {
	intervals: PlayerInterval[];
	knownMs: number;
	activeMs: number;
	playerMs: number;
	peak: number | null;
	peakAt: number | null;
	average: number | null;
	coverage: number;
}

/** Counts hold until the next observation. A missing seed leaves the beginning unknown. */
export function playerActivity(
	range: PlayerHistoryRange,
	points: PlayerObservation[]
): PlayerActivity {
	const from = Date.parse(range.from);
	const to = Date.parse(range.to);
	const ordered = [...points].sort((a, b) => {
		const byTime = Date.parse(a.observed_at) - Date.parse(b.observed_at);
		return byTime || a.id.localeCompare(b.id);
	});
	const intervals: PlayerInterval[] = [];
	let start = from;
	let players = range.initial?.players ?? null;
	for (const point of ordered) {
		const at = Date.parse(point.observed_at);
		if (!Number.isFinite(at) || at < from || at >= to) continue;
		if (at > start) intervals.push({ from: start, to: at, players });
		start = at;
		players = point.players;
	}
	if (to > start) intervals.push({ from: start, to, players });

	let knownMs = 0;
	let activeMs = 0;
	let playerMs = 0;
	let peak: number | null = null;
	let peakAt: number | null = null;
	for (const interval of intervals) {
		if (interval.players === null) continue;
		const duration = interval.to - interval.from;
		knownMs += duration;
		playerMs += interval.players * duration;
		if (interval.players > 0) activeMs += duration;
		if (peak === null || interval.players > peak) {
			peak = interval.players;
			peakAt = interval.from;
		}
	}
	return {
		intervals,
		knownMs,
		activeMs,
		playerMs,
		peak,
		peakAt,
		average: knownMs > 0 ? playerMs / knownMs : null,
		coverage: to > from ? knownMs / (to - from) : 0
	};
}

/** A span of time in minutes, hours and days: "<1 min", "45 min", "2 h 5 min", "3 d 4 h". */
export function formatSpan(ms: number): string {
	if (ms > 0 && ms < 60_000) return '<1 min';
	const minutes = Math.round(ms / 60_000);
	if (minutes >= 24 * 60)
		return `${Math.floor(minutes / (24 * 60))} d ${Math.floor((minutes % (24 * 60)) / 60)} h`;
	if (minutes < 60) return `${minutes} min`;
	return `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

/** One interval as a sentence, its ends written by time: "<from> to <to>: 2 players for 5 min". */
export function intervalText(interval: PlayerInterval, time: (ms: number) => string): string {
	const count =
		interval.players === null
			? 'not observed'
			: `${interval.players} ${interval.players === 1 ? 'player' : 'players'}`;
	return `${time(interval.from)} to ${time(interval.to)}: ${count} for ${formatSpan(interval.to - interval.from)}`;
}
