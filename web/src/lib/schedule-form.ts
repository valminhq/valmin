import {
	buildCron,
	checkableConditions,
	defaultCronForm,
	describeSteps,
	firstHourOf,
	kindLabel,
	kindPlayerAware,
	maxWaitSeconds,
	oncePerChain,
	readCron,
	stopsServer,
	type ChainStep,
	type ChainStepType,
	type CreateSchedule,
	type CronForm,
	type OnlyIfCondition,
	type PatchSchedule,
	type Schedule,
	type ScheduleKind,
	type WaitCondition
} from '#lib/api/schedules.js';
import type { ClockChange } from '#lib/format.js';

/** A chain step as being written. Wait seconds stay text so the input can be empty; id only
 * tells steps apart in the list. onlyIf may hold a condition the step no longer offers, which
 * toSteps leaves out. */
export interface StepDraft {
	id: number;
	type: ChainStepType;
	command: string;
	seconds: string;
	condition: WaitCondition;
	updateMods: boolean;
	onlyIf: OnlyIfCondition[];
}

/** A step as the form holds it; a step of type alone gets the form's starting values. */
export function stepDraft(step: ChainStep, id: number): StepDraft {
	return {
		id,
		type: step.type,
		command: step.command ?? '',
		seconds: String(step.seconds ?? 60),
		condition: step.condition ?? 'ready',
		updateMods: step.update_mods ?? false,
		onlyIf: [...(step.only_if ?? [])]
	};
}

/** The step's own fields as they are sent: only those its type reads. */
function stepFields(d: StepDraft): ChainStep {
	if (d.type === 'command') return { type: d.type, command: d.command.trim() };
	if (d.type === 'wait') return { type: d.type, seconds: Number(d.seconds) };
	if (d.type === 'wait_for') {
		return { type: d.type, condition: d.condition, seconds: Number(d.seconds) };
	}
	if (d.type === 'test_update' && d.updateMods) return { type: d.type, update_mods: true };
	return { type: d.type };
}

/**
 * The Only if conditions step i offers, and the one it must keep: the update test's result is
 * offered only after a test step, and a game update after one runs only if the test passed.
 */
export function onlyIfChoices(
	draft: readonly StepDraft[],
	i: number
): { offered: OnlyIfCondition[]; locked: OnlyIfCondition | null } {
	const tested = draft.slice(0, i).some((d) => d.type === 'test_update');
	return {
		offered: checkableConditions
			.map((c) => c.value)
			.filter((v) => tested || v !== 'update_test_passed'),
		locked: tested && draft[i].type === 'game_update' ? 'update_test_passed' : null
	};
}

/** The steps as they are sent, each with the Only if conditions it offers: the locked one first,
 * then the rest in the conditions table's order. */
export function toSteps(draft: readonly StepDraft[]): ChainStep[] {
	return draft.map((d, i) => {
		const { offered, locked } = onlyIfChoices(draft, i);
		const kept = offered.filter((c) => c !== locked && d.onlyIf.includes(c));
		const onlyIf = locked ? [locked, ...kept] : kept;
		return { ...stepFields(d), ...(onlyIf.length > 0 && { only_if: onlyIf }) };
	});
}

/** The step types step i may take: one a sequence holds once is offered only while no other
 * step is of it. */
export function typesFor<T extends { type: ChainStepType }>(
	offered: readonly T[],
	draft: readonly StepDraft[],
	i: number
): T[] {
	return offered.filter(
		(o) => !oncePerChain.includes(o.type) || !draft.some((d, j) => j !== i && d.type === o.type)
	);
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

/** A schedule as the form describes it. steps, apply, updateMods and waitForModRelease are null
 * for kinds without them. */
export interface ScheduleForm {
	cron: string;
	steps: ChainStep[] | null;
	apply: boolean | null;
	updateMods: boolean | null;
	waitForModRelease: boolean | null;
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
		...(f.updateMods !== null && { update_mods: f.updateMods }),
		...(f.waitForModRelease !== null && { wait_for_mod_release: f.waitForModRelease }),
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
	const baseSteps = toSteps((base.steps ?? []).map((s, i) => stepDraft(s, i)));
	if (f.steps !== null && JSON.stringify(f.steps) !== JSON.stringify(baseSteps)) {
		body.steps = f.steps;
	}
	if (f.apply !== null && f.apply !== (base.apply ?? false)) body.apply = f.apply;
	if (f.updateMods !== null && f.updateMods !== (base.update_mods ?? false)) {
		body.update_mods = f.updateMods;
	}
	if (
		f.waitForModRelease !== null &&
		f.waitForModRelease !== (base.wait_for_mod_release ?? false)
	) {
		body.wait_for_mod_release = f.waitForModRelease;
	}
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
