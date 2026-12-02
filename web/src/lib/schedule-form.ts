import {
	buildCron,
	defaultCronForm,
	describeSteps,
	firstHourOf,
	kindLabel,
	kindPlayerAware,
	maxWaitSeconds,
	readCron,
	stopsServer,
	type ChainStep,
	type ChainStepType,
	type CreateSchedule,
	type CronForm,
	type PatchSchedule,
	type Schedule,
	type ScheduleKind,
	type WaitCondition
} from '#lib/api/schedules.js';
import type { ClockChange } from '#lib/format.js';

/** A chain step as being written. Wait seconds stay text so the input can be empty; id only
 * tells steps apart in the list. */
export interface StepDraft {
	id: number;
	type: ChainStepType;
	command: string;
	seconds: string;
	condition: WaitCondition;
}

/** A step as the form holds it; a step of type alone gets the form's starting values. */
export function stepDraft(step: ChainStep, id: number): StepDraft {
	return {
		id,
		type: step.type,
		command: step.command ?? '',
		seconds: String(step.seconds ?? 60),
		condition: step.condition ?? 'ready'
	};
}

/** The step as it is sent: only the fields its type reads. */
export function toStep(d: StepDraft): ChainStep {
	if (d.type === 'command') return { type: d.type, command: d.command.trim() };
	if (d.type === 'wait') return { type: d.type, seconds: Number(d.seconds) };
	if (d.type === 'wait_for') {
		return { type: d.type, condition: d.condition, seconds: Number(d.seconds) };
	}
	return { type: d.type };
}

/** Whether the step can be sent: a command is not blank, a wait is 1 to maxWaitSeconds. */
export function stepValid(d: StepDraft): boolean {
	if (d.type === 'command') return d.command.trim() !== '';
	if (d.type === 'wait' || d.type === 'wait_for') {
		const n = Number(d.seconds);
		return Number.isInteger(n) && n >= 1 && n <= maxWaitSeconds;
	}
	return true;
}

/** The local times of day, in minutes, the builder's expression runs at. None for a written
 * expression: only the daemon knows what that one means. */
export function runMinutes(f: CronForm): number[] {
	if (f.every === 'custom') return [];
	const minutesOf = (hhmm: string) => Number(hhmm.slice(0, 2)) * 60 + Number(hhmm.slice(3, 5));
	if (f.every !== 'hours') return [minutesOf(f.atTime)];
	const n = Number(f.everyHours);
	const first = firstHourOf(f) * 60 + Number(f.startAt.slice(3, 5));
	return Array.from({ length: 24 / n }, (_, i) => first + i * n * 60);
}

function clock(minute: number): string {
	const m = minute % 1440;
	return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
}

/** What clock changes landing on a run do to it, one sentence per change, skipped hours first. */
export function clashNote(clashes: readonly ClockChange[]): string {
	return [...clashes]
		.sort((a, b) => Number(b.kind === 'skipped') - Number(a.kind === 'skipped'))
		.map((c) =>
			c.kind === 'skipped'
				? `On the day the clocks go forward over ${clock(c.start)}–${clock(c.end)}, the run happens once, when the clocks jump.`
				: `On the day the clocks go back over ${clock(c.start)}–${clock(c.end)}, the run happens once, the first time the clock reaches it.`
		)
		.join(' ');
}

/** The next run of each enabled schedule, so a frequent one cannot crowd the others out: held
 * runs first, then earliest first, each with the few runs after it. Pausing a schedule releases
 * its hold, so a held run always belongs to an enabled one. */
export function upcomingRuns(list: readonly Schedule[]) {
	return list
		.filter((s) => s.enabled)
		.flatMap((s) => {
			const held = s.deferred_since && s.deferred_until ? s.deferred_until : null;
			const at = held ?? s.upcoming_runs[0];
			if (!at) return [];
			const later = held ? s.upcoming_runs : s.upcoming_runs.slice(1);
			return [{ s, at, held: held !== null, later: later.slice(0, 3) }];
		})
		.sort((a, b) => Number(b.held) - Number(a.held) || Date.parse(a.at) - Date.parse(b.at));
}

/** A schedule as the form describes it. steps and apply are null for kinds without them. */
export interface ScheduleForm {
	cron: string;
	steps: ChainStep[] | null;
	apply: boolean | null;
	/** Whether the run stops the server, so it may wait for players to leave. */
	playerAware: boolean;
	waitForEmpty: boolean;
	maxDeferralSeconds: number;
	unknownPlayers: Schedule['unknown_players'];
}

/** The new schedule of kind on a server, in zone. */
export function createBody(
	instanceId: string,
	kind: ScheduleKind,
	zone: string,
	f: ScheduleForm
): CreateSchedule {
	return {
		instance_id: instanceId,
		kind,
		cron: f.cron,
		timezone: zone,
		...(f.steps !== null && { steps: f.steps }),
		...(f.apply !== null && { apply: f.apply }),
		...(f.playerAware && {
			wait_for_empty: f.waitForEmpty,
			max_deferral_seconds: f.maxDeferralSeconds,
			unknown_players: f.unknownPlayers
		})
	};
}

/**
 * The fields an edit of base changes; moveTo, when set, moves it to that zone. A field left as it
 * was is not sent: a resent time or zone would reschedule the run and end a wait for players. A
 * schedule that no longer stops the server stops waiting for players, which the daemon requires.
 */
export function schedulePatch(
	base: Schedule,
	f: ScheduleForm,
	moveTo: string | null
): PatchSchedule {
	const body: PatchSchedule = {};
	const baseCron = buildCron({ ...defaultCronForm(), ...readCron(base.cron) });
	if (f.cron !== baseCron || moveTo !== null) body.cron = f.cron;
	if (moveTo !== null) body.timezone = moveTo;
	const baseSteps = (base.steps ?? []).map((s) => toStep(stepDraft(s, 0)));
	if (f.steps !== null && JSON.stringify(f.steps) !== JSON.stringify(baseSteps)) {
		body.steps = f.steps;
	}
	if (f.apply !== null && f.apply !== (base.apply ?? false)) body.apply = f.apply;
	if (!f.playerAware) {
		if (base.wait_for_empty) body.wait_for_empty = false;
		return body;
	}
	if (f.waitForEmpty !== base.wait_for_empty) body.wait_for_empty = f.waitForEmpty;
	if (f.waitForEmpty && f.maxDeferralSeconds !== base.max_deferral_seconds) {
		body.max_deferral_seconds = f.maxDeferralSeconds;
	}
	if (f.waitForEmpty && f.unknownPlayers !== base.unknown_players) {
		body.unknown_players = f.unknownPlayers;
	}
	return body;
}

/** What running s now does, for its confirmation, as saved. unsaved is whether the form holds
 * changes to s that the run leaves out. */
export function runDescription(s: Schedule, o: { unsaved: boolean }): string {
	const label = kindLabel(s.kind);
	const what = s.steps ? `${label}: ${describeSteps(s.steps)}.` : `${label}.`;
	const stops = s.steps ? stopsServer(s.steps) : kindPlayerAware(s.kind);
	return [
		what,
		stops && 'Connected players are disconnected.',
		`It runs now${s.wait_for_empty ? ' without waiting for players to leave' : ''}, and its next run stays as it is.`,
		o.unsaved && 'It runs as saved, without the changes in the form.'
	]
		.filter(Boolean)
		.join(' ');
}
