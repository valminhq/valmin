import { describe, expect, it } from 'vitest';
import {
	chainSteps,
	defaultCronForm,
	type ChainStep,
	type CronForm,
	type Schedule
} from '#lib/api/schedules.js';
import { schedule } from '#lib/testing/daemon.js';
import {
	clashNote,
	createBody,
	onlyIfChoices,
	runDescription,
	runMinutes,
	schedulePatch,
	stepDraft,
	stepValid,
	toSteps,
	typesFor,
	upcomingRuns,
	type ScheduleForm
} from './schedule-form';

/** The form as it reads the default backup schedule, with some fields changed. */
function described(change: Partial<ScheduleForm> = {}): ScheduleForm {
	return {
		cron: '00 04 * * *',
		steps: null,
		apply: null,
		updateMods: null,
		waitForModRelease: null,
		playerAware: true,
		waitForEmpty: true,
		maxDeferralSeconds: 7200,
		unknownPlayers: 'wait',
		...change
	};
}

describe('the schedule form', () => {
	it.each<[ChainStep, ChainStep, boolean]>([
		[{ type: 'command', command: '  say hi ' }, { type: 'command', command: 'say hi' }, true],
		[{ type: 'command', command: ' ' }, { type: 'command', command: '' }, false],
		[{ type: 'wait', seconds: 30 }, { type: 'wait', seconds: 30 }, true],
		[{ type: 'wait', seconds: 3601 }, { type: 'wait', seconds: 3601 }, false],
		[
			{ type: 'wait_for', condition: 'ready', seconds: 0 },
			{ type: 'wait_for', condition: 'ready', seconds: 0 },
			false
		],
		[{ type: 'restart', command: 'ignored' }, { type: 'restart' }, true],
		[{ type: 'test_update', update_mods: true }, { type: 'test_update', update_mods: true }, true],
		[{ type: 'test_update', update_mods: false }, { type: 'test_update' }, true],
		[{ type: 'stop', update_mods: true }, { type: 'stop' }, true],
		[
			{ type: 'stop', only_if: ['empty', 'mod_released_since_build'] },
			{ type: 'stop', only_if: ['empty', 'mod_released_since_build'] },
			true
		],
		[{ type: 'stop', only_if: [] }, { type: 'stop' }, true]
	])('writes the step %j as %j, valid: %s', (step, sent, valid) => {
		const d = stepDraft(step, 1);
		expect(toSteps([d])).toEqual([sent]);
		expect(stepValid(d)).toBe(valid);
	});

	it('starts a step of type alone with a minute wait for the server to be ready', () => {
		expect(stepDraft({ type: 'wait_for' }, 7)).toEqual({
			id: 7,
			type: 'wait_for',
			command: '',
			seconds: '60',
			condition: 'ready',
			updateMods: false,
			onlyIf: []
		});
	});

	const drafts = (...steps: ChainStep[]) => steps.map((s, i) => stepDraft(s, i));

	it('offers the update test’s result only after a test step', () => {
		const d = drafts({ type: 'stop' }, { type: 'test_update' }, { type: 'start' });
		const without = ['empty', 'mod_released_since_build'];
		expect(onlyIfChoices(d, 0)).toEqual({ offered: without, locked: null });
		expect(onlyIfChoices(d, 1), 'not on the test step itself').toEqual({
			offered: without,
			locked: null
		});
		expect(onlyIfChoices(d, 2)).toEqual({
			offered: ['empty', 'update_test_passed', 'mod_released_since_build'],
			locked: null
		});
	});

	it('locks the update test’s result on a game update after a test step, and only there', () => {
		expect(onlyIfChoices(drafts({ type: 'test_update' }, { type: 'game_update' }), 1).locked).toBe(
			'update_test_passed'
		);
		expect(onlyIfChoices(drafts({ type: 'game_update' }, { type: 'test_update' }), 0).locked).toBe(
			null
		);
	});

	it('sends the locked condition first and drops one the step no longer offers', () => {
		const d = drafts(
			{ type: 'stop', only_if: ['update_test_passed', 'empty'] },
			{ type: 'test_update' },
			{ type: 'game_update', only_if: ['empty'] },
			{ type: 'start', only_if: ['update_test_passed'] }
		);
		expect(toSteps(d).map((s) => s.only_if)).toEqual([
			['empty'],
			undefined,
			['update_test_passed', 'empty'],
			['update_test_passed']
		]);
	});

	it('sends a step’s conditions in one order however they were ticked', () => {
		const ticked = drafts({ type: 'stop', only_if: ['mod_released_since_build', 'empty'] });
		expect(toSteps(ticked)[0].only_if).toEqual(['empty', 'mod_released_since_build']);
	});

	it('offers a step held once per sequence only while no other step is of it', () => {
		const d = drafts({ type: 'test_update' }, { type: 'game_update' }, { type: 'stop' });
		const types = (i: number) => typesFor(chainSteps, d, i).map((o) => o.type);
		expect(types(2)).not.toContain('test_update');
		expect(types(2)).not.toContain('game_update');
		expect(types(2)).toContain('stop');
		expect(types(0)).toContain('test_update');
		expect(types(0)).not.toContain('game_update');
	});

	it.each<[Partial<CronForm>, number[]]>([
		[{ every: 'day', atTime: '04:30' }, [270]],
		[{ every: 'month', atTime: '23:59' }, [1439]],
		[{ every: 'custom' }, []],
		[{ every: 'hours', everyHours: '6', startAt: '02:15' }, [135, 495, 855, 1215]],
		[{ every: 'hours', everyHours: '12', startAt: '13:00' }, [60, 780]]
	])('runs %j at minutes %j', (form, minutes) => {
		expect(runMinutes({ ...defaultCronForm(), ...form })).toEqual(minutes);
	});

	it('says what each clock change does, skipped hours first', () => {
		expect(
			clashNote([
				{ kind: 'repeated', start: 120, end: 180 },
				{ kind: 'skipped', start: 120, end: 180 }
			])
		).toBe(
			'On the day the clocks go forward over 02:00–03:00, the run happens once, when the clocks jump. ' +
				'On the day the clocks go back over 02:00–03:00, the run happens once, the first time the clock reaches it.'
		);
	});

	it('lists held runs first, then each enabled schedule’s next run, earliest first', () => {
		const runs = upcomingRuns([
			schedule({ id: 'late', upcoming_runs: ['2026-12-02T05:00:00Z'] }),
			schedule({ id: 'paused', enabled: false, upcoming_runs: ['2026-12-01T00:00:00Z'] }),
			schedule({
				id: 'soon',
				upcoming_runs: ['2026-12-02T01:00:00Z', '2026-12-03T01:00:00Z']
			}),
			schedule({
				id: 'held',
				deferred_since: '2026-12-01T04:00:00Z',
				deferred_until: '2026-12-02T06:00:00Z',
				upcoming_runs: ['2026-12-03T04:00:00Z']
			}),
			schedule({ id: 'none' })
		]);
		expect(runs.map((r) => [r.s.id, r.at, r.held, r.later])).toEqual([
			['held', '2026-12-02T06:00:00Z', true, ['2026-12-03T04:00:00Z']],
			['soon', '2026-12-02T01:00:00Z', false, ['2026-12-03T01:00:00Z']],
			['late', '2026-12-02T05:00:00Z', false, []]
		]);
	});

	it('lists at most three runs after the next', () => {
		const runs = ['01', '02', '03', '04', '05'].map((d) => `2026-12-${d}T04:00:00Z`);
		expect(upcomingRuns([schedule({ upcoming_runs: runs })])[0].later).toEqual(runs.slice(1, 4));
	});

	it('adds a schedule with only the fields its kind reads', () => {
		expect(createBody('inst-a', 'backup', 'UTC', described())).toEqual({
			instance_id: 'inst-a',
			kind: 'backup',
			cron: '00 04 * * *',
			timezone: 'UTC',
			wait_for_empty: true,
			max_deferral_seconds: 7200,
			unknown_players: 'wait'
		});
		const steps = [{ type: 'start' as const }];
		expect(createBody('inst-a', 'chain', 'UTC', described({ steps, playerAware: false }))).toEqual({
			instance_id: 'inst-a',
			kind: 'chain',
			cron: '00 04 * * *',
			timezone: 'UTC',
			steps
		});
	});

	it.each<[string, Partial<ScheduleForm>, string | null, object]>([
		['nothing', {}, null, {}],
		['a new time', { cron: '30 5 * * *' }, null, { cron: '30 5 * * *' }],
		['a move to another zone', {}, 'Europe/Oslo', { cron: '00 04 * * *', timezone: 'Europe/Oslo' }],
		['no wait for players', { waitForEmpty: false }, null, { wait_for_empty: false }],
		['a longer wait', { maxDeferralSeconds: 900 }, null, { max_deferral_seconds: 900 }],
		[
			'running when the player count is unknown',
			{ unknownPlayers: 'run' },
			null,
			{ unknown_players: 'run' }
		],
		[
			'a longer wait that is not waited',
			{ waitForEmpty: false, maxDeferralSeconds: 900 },
			null,
			{ wait_for_empty: false }
		],
		[
			'a run that no longer stops the server',
			{ playerAware: false },
			null,
			{ wait_for_empty: false }
		]
	])('patches %s', (_, change, moveTo, patch) => {
		expect(schedulePatch(schedule(), described(change), moveTo)).toEqual(patch);
	});

	it('adds a game update with its mod choices and player policy', () => {
		const form = described({
			updateMods: true,
			waitForModRelease: false,
			maxDeferralSeconds: 3600
		});
		expect(createBody('inst-a', 'game_update', 'UTC', form)).toEqual({
			instance_id: 'inst-a',
			kind: 'game_update',
			cron: '00 04 * * *',
			timezone: 'UTC',
			update_mods: true,
			wait_for_mod_release: false,
			wait_for_empty: true,
			max_deferral_seconds: 3600,
			unknown_players: 'wait'
		});
	});

	it('patches a game update’s mod choices only when they change', () => {
		const base = schedule({ kind: 'game_update', update_mods: false, wait_for_mod_release: true });
		const form = described({ updateMods: false, waitForModRelease: true });
		expect(schedulePatch(base, form, null)).toEqual({});
		expect(schedulePatch(base, { ...form, updateMods: true }, null)).toEqual({ update_mods: true });
		expect(schedulePatch(base, { ...form, waitForModRelease: false }, null)).toEqual({
			wait_for_mod_release: false
		});
	});

	it('takes a step’s conditions as loaded for no change, and sends the steps when they change', () => {
		const steps: ChainStep[] = [
			{ type: 'test_update' },
			{ type: 'game_update', only_if: ['update_test_passed', 'empty'] }
		];
		const chain = schedule({ kind: 'chain', steps, wait_for_empty: false });
		const form = described({ steps, waitForEmpty: false });
		expect(schedulePatch(chain, form, null)).toEqual({});
		const changed: ChainStep[] = [steps[0], { ...steps[1], only_if: ['update_test_passed'] }];
		expect(schedulePatch(chain, { ...form, steps: changed }, null)).toEqual({ steps: changed });
	});

	it('leaves a time written without leading zeros unsent', () => {
		expect(schedulePatch(schedule({ cron: '0 4 * * *' }), described(), null)).toEqual({});
	});

	it('patches a chain’s steps and an update test’s apply only when they change', () => {
		const steps = [{ type: 'command' as const, command: 'save' }];
		const chain = schedule({ kind: 'chain', steps, wait_for_empty: false });
		const form = described({ steps, playerAware: false, waitForEmpty: false });
		expect(schedulePatch(chain, form, null)).toEqual({});
		expect(schedulePatch(chain, { ...form, steps: [{ type: 'start' }] }, null)).toEqual({
			steps: [{ type: 'start' }]
		});
		const test = schedule({ kind: 'update_test', apply: null, wait_for_empty: false });
		const applying = described({ apply: true, playerAware: false, waitForEmpty: false });
		expect(schedulePatch(test, applying, null)).toEqual({ apply: true });
		expect(schedulePatch(test, { ...applying, apply: false }, null)).toEqual({});
	});
});

describe('runDescription', () => {
	it('says a backup disconnects players and leaves the next run alone', () => {
		expect(
			runDescription(schedule({ kind: 'backup', wait_for_empty: false }), { unsaved: false })
		).toBe(
			'Back up this server. Connected players are disconnected. It runs now, and its next run stays as it is.'
		);
	});
	it('says a game update runs without waiting, and as saved while the form holds changes', () => {
		expect(
			runDescription(schedule({ kind: 'game_update', wait_for_empty: true }), { unsaved: true })
		).toBe(
			'Update the game. Connected players are disconnected. It runs now without waiting for players to leave, and its next run stays as it is. It runs as saved, without the changes in the form.'
		);
	});
	it('names a sequence by its steps and disconnects players only when a step stops the server', () => {
		const chain = (steps: Schedule['steps']) => schedule({ kind: 'chain', steps });
		expect(
			runDescription(chain([{ type: 'command', command: 'say hi' }]), { unsaved: false })
		).not.toContain('disconnected');
		expect(runDescription(chain([{ type: 'stop' }]), { unsaved: false })).toContain(
			'Connected players are disconnected.'
		);
	});
});
