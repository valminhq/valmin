import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { actions } from '#lib/api/instances.js';
import { kindLabel, type Schedule } from '#lib/api/schedules.js';
import { hasUnsaved } from '#lib/state/dirty.svelte.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, instance, permissions, schedule as scheduleRow } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { choose, click, flush, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import SchedulesEditor from './schedules-editor.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

// The viewer's zone is pinned so no assertion depends on the machine running the suite.
// Asia/Kolkata keeps no daylight saving, so its offset holds on any date.
const zones = vi.hoisted(() => ({ viewer: 'Asia/Kolkata' }));
vi.mock('#lib/format.js', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/format.js')>()),
	viewerZone: () => zones.viewer
}));

const daemon = useDaemon();

const schedule = (overrides: Partial<Schedule> = {}) =>
	scheduleRow({
		cron: '30 3 * * *',
		next_run_at: '2026-09-25T03:30:00Z',
		created_by: 'u-1',
		created_by_username: 'kari',
		timezone: 'Europe/Oslo',
		wait_for_empty: false,
		...overrides
	});

async function open(
	held: string[],
	{ rows = [] as Schedule[], timezone = 'Europe/Oslo' as string | null } = {}
) {
	daemon.on('GET', '/schedules', () => Response.json({ items: rows, next_cursor: null, timezone }));
	daemon.on('POST', '/schedules', () => Response.json(schedule(), { status: 201 }));
	session.permissions = permissions('inst-a', held);
	render(SchedulesEditor, { instance: instance() });
	if (held.some((a) => a !== actions.view))
		await vi.waitFor(() => expect(screen.queryByText('Loading…')).toBeNull());
}

const created = () => daemon.requests('POST', '/schedules');
const add = () => screen.getByRole('button', { name: 'Add schedule' }) as HTMLButtonElement;

/** The Only if checkboxes of step n, and the conditions they name. */
const onlyIf = (n: number) => within(screen.getByRole('group', { name: `Step ${n} only if` }));
const onlyIfNames = (n: number) =>
	onlyIf(n)
		.queryAllByRole('checkbox')
		.map((box) => text(box.closest('label')).trim());
const checkbox = (n: number, name: string) =>
	onlyIf(n).getByRole('checkbox', { name }) as HTMLInputElement;

const upcoming = () =>
	within(screen.getByRole('heading', { name: 'Upcoming runs' }).closest('section') as HTMLElement)
		.queryAllByRole('listitem')
		.map(text);

beforeEach(() => {
	zones.viewer = 'Asia/Kolkata';
});

describe('the schedules editor', () => {
	// ADR-132: a schedule is authorized by the action its run would exercise, so the kinds on
	// offer are the ones this member could run by hand.
	it('offers only the kinds whose action the member holds', async () => {
		await open([actions.backupsCreate]);

		await fireEvent.pointerDown(screen.getByLabelText('What to run'), {
			button: 0,
			pointerType: 'mouse'
		});
		const options = (await screen.findAllByRole('option')).map((o) => o.textContent?.trim());
		expect(options).toEqual(['Back up this server']);
	});

	it('is closed to a member who can run none of them', async () => {
		await open([actions.view]);
		expect(screen.getByText('Scheduling is not available to you.')).toBeTruthy();
		expect(daemon.requests('GET', '/schedules')).toHaveLength(0);
	});

	it('builds a chain from its steps and sends them in order', async () => {
		await open([actions.stop, actions.commandsSend]);
		await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
		expect(add().disabled).toBe(true);

		await click(screen.getByRole('button', { name: 'Add step' }));
		await fireEvent.input(screen.getByLabelText('Step 1 command'), { target: { value: 'save' } });
		await click(screen.getByRole('button', { name: 'Add step' }));
		await choose(screen.getByLabelText('Step 2 type'), 'Stop the server');
		expect(add().disabled).toBe(false);

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({
			instance_id: 'inst-a',
			kind: 'chain',
			steps: [{ type: 'command', command: 'save' }, { type: 'stop' }],
			wait_for_empty: false
		});
	});

	it('builds a wait for the server with its condition and longest wait', async () => {
		await open([actions.stop]);
		await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
		await click(screen.getByRole('button', { name: 'Add step' }));
		await choose(screen.getByLabelText('Step 1 type'), 'Wait for the server');
		await choose(screen.getByLabelText('Step 1 condition'), 'to have no players');
		await fireEvent.input(screen.getByLabelText(/Step 1 longest wait in seconds/), {
			target: { value: '600' }
		});
		await click(screen.getByRole('button', { name: 'Add step' }));
		await choose(screen.getByLabelText('Step 2 type'), 'Stop the server');

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({
			kind: 'chain',
			steps: [{ type: 'wait_for', condition: 'empty', seconds: 600 }, { type: 'stop' }]
		});
	});

	describe('tested updates in a sequence', () => {
		/** Adds a step at the end and makes it of type. */
		async function addStep(type: string) {
			await click(screen.getByRole('button', { name: 'Add step' }));
			const n = screen.getAllByLabelText(/^Step \d+ type$/).length;
			await choose(screen.getByLabelText(`Step ${n} type`), type);
		}

		it('sends the Only if conditions chosen on each step', async () => {
			await open([actions.stop, actions.gameUpdate]);
			await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
			await addStep('Stop the server');
			expect(onlyIfNames(1), 'no test step before it').toEqual([
				'no players are connected',
				'a mod has a release newer than the game build'
			]);
			await click(checkbox(1, 'no players are connected'));
			await addStep('Test the update on a copy');
			await click(screen.getByLabelText('Also update mods'));
			await addStep('Wait');
			expect(onlyIfNames(3)).toEqual([
				'no players are connected',
				'the update test passed',
				'a mod has a release newer than the game build'
			]);
			await click(checkbox(3, 'the update test passed'));
			await click(checkbox(3, 'a mod has a release newer than the game build'));

			await click(add());
			await vi.waitFor(() => expect(created()).toHaveLength(1));
			expect(created()[0].body).toMatchObject({
				kind: 'chain',
				steps: [
					{ type: 'stop', only_if: ['empty'] },
					{ type: 'test_update', update_mods: true },
					{ type: 'wait', seconds: 60, only_if: ['update_test_passed', 'mod_released_since_build'] }
				]
			});
		});

		it('locks the update test’s result on a game update after a test step', async () => {
			await open([actions.stop, actions.gameUpdate]);
			await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
			await addStep('Update the game');
			await addStep('Test the update on a copy');
			expect(onlyIfNames(1)).not.toContain('the update test passed');

			await click(screen.getByRole('button', { name: 'Move step 2 up' }));
			const locked = checkbox(2, 'the update test passed');
			expect(locked.checked).toBe(true);
			expect(locked.disabled).toBe(true);

			await click(add());
			await vi.waitFor(() => expect(created()).toHaveLength(1));
			expect(created()[0].body).toMatchObject({
				steps: [{ type: 'test_update' }, { type: 'game_update', only_if: ['update_test_passed'] }]
			});
		});

		it('offers a test step and a game update once per sequence', async () => {
			await open([actions.stop, actions.gameUpdate]);
			await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
			await addStep('Test the update on a copy');
			await addStep('Update the game');
			await click(screen.getByRole('button', { name: 'Add step' }));

			await fireEvent.pointerDown(screen.getByLabelText('Step 3 type'), {
				button: 0,
				pointerType: 'mouse'
			});
			const options = (await screen.findAllByRole('option')).map((o) => text(o).trim());
			expect(options).toContain('Stop the server');
			expect(options).not.toContain('Test the update on a copy');
			expect(options).not.toContain('Update the game');
		});

		it('fills a tested update with a warning from its recipe', async () => {
			await open([actions.stop, actions.gameUpdate, actions.commandsSend]);
			await click(screen.getByRole('button', { name: 'Tested update with warning' }));
			expect(created()).toHaveLength(0);
			expect(text(document.body)).toContain('Every day at 05:00 · 00 05 * * *');
			expect(checkbox(4, 'the update test passed').disabled).toBe(true);
			expect(checkbox(4, 'no players are connected').checked).toBe(true);

			await vi.waitFor(() => expect(add().disabled).toBe(false));
			await click(add());
			await vi.waitFor(() => expect(created()).toHaveLength(1));
			expect(created()[0].body).toEqual({
				instance_id: 'inst-a',
				kind: 'chain',
				cron: '00 05 * * *',
				timezone: 'Asia/Kolkata',
				steps: [
					{ type: 'test_update' },
					{
						type: 'command',
						command: 'say A server update is ready. It runs once everyone has left.',
						only_if: ['update_test_passed']
					},
					{ type: 'wait_for', condition: 'empty', seconds: 600, only_if: ['update_test_passed'] },
					{ type: 'game_update', only_if: ['update_test_passed', 'empty'] }
				],
				wait_for_empty: false,
				max_deferral_seconds: 7200,
				unknown_players: 'wait'
			});
		});

		it('refuses a test of the update placed after the update', async () => {
			await open([actions.stop, actions.gameUpdate, actions.commandsSend]);
			await click(screen.getByRole('button', { name: 'Tested update with warning' }));
			await vi.waitFor(() => expect(add().disabled).toBe(false));

			await click(screen.getByRole('button', { name: 'Move step 1 down' }));
			await click(screen.getByRole('button', { name: 'Move step 2 down' }));
			await click(screen.getByRole('button', { name: 'Move step 3 down' }));

			expect(add().disabled).toBe(true);
			expect(text(document.body)).toContain(
				'Move Test the update on a copy above Update the game.'
			);
		});

		it('offers the tested update recipe only to a member who may run each of its steps', async () => {
			await open([actions.stop, actions.gameUpdate]);
			const recipes = within(screen.getByRole('group', { name: 'Start from a common schedule' }))
				.getAllByRole('button')
				.map(text);
			expect(recipes).toEqual(['Test updates nightly and apply if clean']);
		});

		it('says a step’s conditions in the schedule list', async () => {
			await open([actions.stop, actions.gameUpdate], {
				rows: [
					schedule({
						kind: 'chain',
						steps: [
							{ type: 'test_update' },
							{ type: 'game_update', only_if: ['update_test_passed', 'empty'] }
						]
					})
				]
			});
			expect(text(await screen.findByTestId('chain-steps'))).toBe(
				'test the update on a copy → update the game, only if the update test passed and no players are connected'
			);
		});
	});

	it('keeps a chain with an empty command from being added', async () => {
		await open([actions.stop, actions.commandsSend]);
		await choose(screen.getByLabelText('What to run'), 'Run a sequence of steps');
		await click(screen.getByRole('button', { name: 'Add step' }));

		expect(add().disabled).toBe(true);
	});

	it('shows a chain as one line of steps', async () => {
		await open([actions.stop], {
			rows: [
				schedule({
					kind: 'chain',
					steps: [{ type: 'wait', seconds: 300 }, { type: 'stop' }, { type: 'start' }]
				})
			]
		});

		expect(text(await screen.findByTestId('chain-steps'))).toBe('wait 5 minutes → stop → start');
	});

	it('fills the form from a recipe and adds it only when asked', async () => {
		await open([actions.backupsCreate, actions.restart]);
		const recipes = within(screen.getByRole('group', { name: 'Start from a common schedule' }))
			.getAllByRole('button')
			.map(text);
		expect(recipes).toEqual(['Nightly restart with warning', 'Daily backup when empty']);

		await click(screen.getByRole('button', { name: 'Nightly restart with warning' }));
		expect(created()).toHaveLength(0);
		expect(text(document.body)).toContain('Every day at 04:00 · 00 04 * * *');
		await vi.waitFor(() => expect(add().disabled).toBe(false));
		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toEqual({
			instance_id: 'inst-a',
			kind: 'restart',
			cron: '00 04 * * *',
			timezone: 'Asia/Kolkata',
			wait_for_empty: true,
			max_deferral_seconds: 900,
			unknown_players: 'wait'
		});
	});

	// The builder writes an expression from its controls, and says what it means from the
	// controls rather than by reading the string back.
	it('builds a daily expression from the time chosen', async () => {
		await open([actions.backupsCreate]);
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '23:15' } });

		expect(text(document.body)).toContain('Every day at 23:15 · 15 23 * * *');
		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toEqual({
			instance_id: 'inst-a',
			kind: 'backup',
			cron: '15 23 * * *',
			timezone: 'Asia/Kolkata',
			wait_for_empty: false,
			max_deferral_seconds: 7200,
			unknown_players: 'wait'
		});
	});

	it('builds an expression on the days of the week chosen', async () => {
		await open([actions.backupsCreate]);
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		await choose(screen.getByLabelText('How often'), 'On days of the week');
		await click(screen.getByRole('button', { name: 'Sunday' }));
		expect(text(document.body)).toContain('Choose at least one day');
		expect(add().disabled).toBe(true);
		await click(screen.getByRole('button', { name: 'Wednesday' }));
		await click(screen.getByRole('button', { name: 'Monday' }));

		expect(text(document.body)).toContain('Every Monday and Wednesday at 04:00 · 00 04 * * 1,3');
		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({ cron: '00 04 * * 1,3' });
	});

	it('builds a monthly expression on the day of the month chosen', async () => {
		await open([actions.backupsCreate]);
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		await choose(screen.getByLabelText('How often'), 'Every month');
		await choose(screen.getByLabelText('Day of the month'), '22nd');

		expect(text(document.body)).toContain('Every month on the 22nd at 04:00 · 00 04 22 * *');
		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({ cron: '00 04 22 * *' });
	});

	it('starts an every-few-hours run at the time chosen', async () => {
		await open([actions.backupsCreate]);
		await choose(screen.getByLabelText('How often'), 'Every few hours');
		await choose(screen.getByLabelText('Hours between runs'), '6 hours');
		await fireEvent.input(screen.getByLabelText('Starting at'), { target: { value: '11:30' } });

		expect(text(document.body)).toContain(
			'Every 6 hours — 05:30, 11:30, 17:30, 23:30 · 30 5/6 * * *'
		);
	});

	// A step that does not divide 24 wraps unevenly: every 5 hours fires at 20:00 and again
	// four hours later at midnight.
	it('offers only hour steps that divide the day, and names the times they fire', async () => {
		await open([actions.backupsCreate]);
		await choose(screen.getByLabelText('How often'), 'Every few hours');

		await fireEvent.pointerDown(screen.getByLabelText('Hours between runs'), {
			button: 0,
			pointerType: 'mouse'
		});
		for (const option of await screen.findAllByRole('option')) {
			const n = Number(option.textContent?.trim().split(' ')[0]);
			expect(24 % n, `${n} hours`).toBe(0);
		}
		await fireEvent.pointerUp(screen.getByRole('option', { name: '6 hours' }), {
			button: 0,
			pointerType: 'mouse'
		});
		expect(text(document.body)).toContain(
			'Every 6 hours — 00:00, 06:00, 12:00, 18:00 · 0 */6 * * *'
		);
	});

	// The expression is the daemon's to validate; the SPA sends it as written and shows the
	// daemon's answer.
	it('sends a written expression as it is, and shows the daemon’s refusal', async () => {
		await open([actions.backupsCreate]);
		daemon.on('POST', '/schedules', () =>
			envelope(422, 'validation_failed', 'That schedule cannot be read.', [
				{ field: 'cron', code: 'invalid', message: 'Five fields are needed.' }
			])
		);
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		await choose(screen.getByLabelText('How often'), 'Cron expression');
		await fireEvent.input(screen.getByLabelText('Cron expression'), {
			target: { value: ' 7 7 7 ' }
		});

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({ cron: '7 7 7' });
		expect(await screen.findByText(/That schedule cannot be read\./)).toBeTruthy();
	});

	it('shows existing schedule times in the browser zone and names the schedule zone', async () => {
		await open([actions.backupsCreate], {
			rows: [schedule({ timezone: 'UTC', last_run_at: '2026-09-24T01:15:00Z' })]
		});

		// The plain time leads; the schedule's zone is named once, on the line that says when it runs.
		const line = text(await screen.findByText(/times shown in Asia\/Kolkata/));
		expect(text(screen.getByText(/^next /))).toMatch(/next [^·]*\b0?9:00\b/);
		expect(line).toMatch(/last [^·]*\b0?6:45\b[^·]*· times shown/);
		expect(line).not.toContain('UTC');
		expect(text(screen.getByTestId('schedule-words'))).toContain('(UTC)');
		expect(screen.queryByText('30 3 * * *')).toBeNull();
	});

	it('folds the add form once schedules exist, and folds it again after an edit', async () => {
		await open([actions.backupsCreate], { rows: [schedule()] });
		await screen.findByTestId('schedule-words');
		const summary = () => screen.getByText('Add a schedule', { selector: 'summary' });
		expect(summary().closest('details')!.open).toBe(false);

		await click(screen.getByRole('button', { name: /^Edit the / }));
		expect(await screen.findByRole('heading', { name: /^Edit “/ })).toBeTruthy();
		await click(screen.getByRole('button', { name: 'Cancel' }));
		await vi.waitFor(() => expect(document.activeElement).toBe(summary()));
		expect(summary().closest('details')!.open).toBe(false);
	});

	it('shows the add form unfolded when nothing is scheduled', async () => {
		await open([actions.backupsCreate]);
		await screen.findByText('Nothing is scheduled for this server.');
		expect(screen.getByRole('heading', { name: 'Add a schedule' }).closest('details')).toBeNull();
	});

	it('refuses to create a schedule while the server’s timezone is unknown', async () => {
		await open([actions.backupsCreate], { timezone: null });
		await choose(screen.getByLabelText('What to run'), 'Back up this server');

		expect(await screen.findByText(/Scheduler timezone is unavailable/)).toBeTruthy();
		expect(add().disabled).toBe(true);
	});

	it('pauses a schedule through the daemon', async () => {
		await open([actions.backupsCreate], { rows: [schedule()] });
		daemon.on('PATCH', '/schedules/sch-1', () => Response.json(schedule({ enabled: false })));

		await click(await screen.findByRole('switch', { name: 'Enable Back up this server schedule' }));
		await vi.waitFor(() => expect(daemon.requests('PATCH', '/schedules/sch-1')).toHaveLength(1));
		expect(daemon.requests('PATCH', '/schedules/sch-1')[0].body).toEqual({ enabled: false });
	});

	describe('schedules in another zone than the viewer\u2019s', () => {
		const rows = () => [
			schedule({ id: 'sch-1', cron: '0 4 * * *', timezone: 'UTC' }),
			schedule({ id: 'sch-2', kind: 'restart', cron: '30 5 * * 1', timezone: 'Asia/Kolkata' }),
			schedule({ id: 'sch-3', cron: '0 6 * * *', timezone: 'UTC' })
		];

		it('says each in words, with its zone when it is not the viewer\u2019s', async () => {
			await open([actions.backupsCreate, actions.restart], { rows: rows() });

			const words = (await screen.findAllByTestId('schedule-words')).map(text);
			expect(words).toEqual([
				'Every day at 04:00 (UTC)',
				'Every Monday at 05:30',
				'Every day at 06:00 (UTC)'
			]);
		});

		it('offers to move only those, after a confirmation, keeping their clock times', async () => {
			await open([actions.backupsCreate, actions.restart], { rows: rows() });
			for (const id of ['sch-1', 'sch-2', 'sch-3'])
				daemon.on('PATCH', `/schedules/${id}`, () => Response.json(schedule()));

			expect(await screen.findByText(/2 schedules run in another time zone/)).toBeTruthy();
			await click(screen.getByRole('button', { name: 'Move to Asia/Kolkata' }));
			expect(
				daemon.requests('PATCH', '/schedules/sch-1'),
				'nothing before the answer'
			).toHaveLength(0);

			const dialog = await screen.findByRole('dialog');
			await click(within(dialog).getByRole('button', { name: 'Move to Asia/Kolkata' }));

			await vi.waitFor(() => expect(daemon.requests('PATCH', '/schedules/sch-3')).toHaveLength(1));
			expect(daemon.requests('PATCH', '/schedules/sch-1')[0].body).toEqual({
				cron: '00 04 * * *',
				timezone: 'Asia/Kolkata'
			});
			expect(daemon.requests('PATCH', '/schedules/sch-2')).toHaveLength(0);
		});

		it('offers nothing when every schedule already runs in the viewer\u2019s zone', async () => {
			await open([actions.backupsCreate], {
				rows: [schedule({ cron: '0 4 * * *', timezone: 'Asia/Kolkata' })]
			});
			await screen.findByTestId('schedule-words');
			expect(screen.queryByText(/run in another time zone/)).toBeNull();
		});

		it('takes another name of the viewer’s zone as the viewer’s', async () => {
			await open([actions.backupsCreate], {
				rows: [schedule({ cron: '0 4 * * *', timezone: 'Asia/Calcutta' })]
			});
			expect(text(await screen.findByTestId('schedule-words'))).toBe('Every day at 04:00');
			expect(screen.queryByText(/run in another time zone/)).toBeNull();
			expect(text(document.body)).not.toContain('times shown in');
		});
	});

	describe('editing a schedule', () => {
		const patched = () => daemon.requests('PATCH', '/schedules/sch-1');
		const save = () => screen.getByRole('button', { name: 'Save changes' }) as HTMLButtonElement;

		async function editRow(row: Schedule, held: string[]) {
			await open(held, { rows: [row] });
			daemon.on('PATCH', '/schedules/sch-1', () => Response.json(row));
			await click(
				await screen.findByRole('button', { name: `Edit the ${kindLabel(row.kind)} schedule` })
			);
		}

		it('fills the form with the time and sends only what changed', async () => {
			await editRow(schedule({ cron: '30 03 * * *', timezone: 'Asia/Kolkata' }), [
				actions.backupsCreate
			]);
			expect(screen.getByRole('heading', { name: 'Edit “Back up this server”' })).toBeTruthy();
			expect(text(document.body)).toContain('Every day at 03:30 · 30 03 * * *');
			expect(save().disabled, 'nothing changed yet').toBe(true);

			await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '04:15' } });
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ cron: '15 04 * * *' });
			expect(created()).toHaveLength(0);
			await vi.waitFor(() =>
				expect(document.activeElement).toBe(
					screen.getByText('Add a schedule', { selector: 'summary' })
				)
			);
		});

		it('sends a changed apply choice alone', async () => {
			await editRow(
				schedule({
					kind: 'update_test',
					apply: true,
					cron: '30 03 * * *',
					timezone: 'Asia/Kolkata'
				}),
				[actions.gameUpdate]
			);
			expect(text(document.body)).toContain('applies the updates when every mod loads');
			await click(screen.getByLabelText('Apply when every mod loads and nobody is on'));
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ apply: false });
		});

		it('does not carry an edited apply choice into a new schedule', async () => {
			await editRow(schedule({ kind: 'update_test', apply: true }), [actions.gameUpdate]);
			await click(screen.getByRole('button', { name: 'Cancel' }));

			await choose(screen.getByLabelText('What to run'), 'Test updates on a copy');
			const apply = screen.getByLabelText('Apply when every mod loads and nobody is on');
			expect(apply.getAttribute('aria-checked')).toBe('false');
		});

		it('opens an expression the builder did not write as written', async () => {
			await editRow(schedule({ cron: '30 3 * * 1-5' }), [actions.backupsCreate]);
			expect((screen.getByLabelText('Cron expression') as HTMLInputElement).value).toBe(
				'30 3 * * 1-5'
			);
			expect(save().disabled).toBe(true);
		});

		// An old expression without leading zeros opens in the controls, and opening it is not an edit.
		it('opens an unpadded daily expression in the controls without counting as changed', async () => {
			await editRow(schedule({ cron: '30 3 * * *' }), [actions.backupsCreate]);
			expect(text(document.body)).toContain('Every day at 03:30');
			expect(save().disabled).toBe(true);
			expect(hasUnsaved()).toBe(false);
		});

		it('keeps the schedule’s own zone unless asked to move it', async () => {
			await editRow(schedule({ cron: '30 03 * * *', timezone: 'UTC' }), [actions.backupsCreate]);
			expect(text(document.body)).toContain(
				'The times above are in UTC, where this schedule runs.'
			);

			await click(screen.getByLabelText('Run it in Asia/Kolkata instead'));
			expect(text(document.body)).toContain('The times above are in Asia/Kolkata');
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ cron: '30 03 * * *', timezone: 'Asia/Kolkata' });
		});

		it('sends a chain’s steps alone when only they changed', async () => {
			const steps = [
				{ type: 'command' as const, command: 'save' },
				{ type: 'wait_for' as const, seconds: 600, condition: 'empty' as const },
				{ type: 'stop' as const }
			];
			await editRow(
				schedule({ kind: 'chain', cron: '00 04 * * *', timezone: 'Asia/Kolkata', steps }),
				[actions.stop, actions.commandsSend]
			);
			expect(save().disabled, 'the steps as loaded are no change').toBe(true);

			await fireEvent.input(screen.getByLabelText('Step 1 command'), {
				target: { value: 'say bye' }
			});
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({
				steps: [
					{ type: 'command', command: 'say bye' },
					{ type: 'wait_for', condition: 'empty', seconds: 600 },
					{ type: 'stop' }
				]
			});
		});

		it('takes a step’s conditions as loaded for no change, and sends a changed one in the steps', async () => {
			await editRow(
				schedule({
					kind: 'chain',
					cron: '00 04 * * *',
					timezone: 'Asia/Kolkata',
					steps: [{ type: 'test_update' }, { type: 'game_update', only_if: ['update_test_passed'] }]
				}),
				[actions.stop, actions.gameUpdate]
			);
			expect(save().disabled, 'the conditions as loaded are no change').toBe(true);

			await click(onlyIf(2).getByRole('checkbox', { name: 'no players are connected' }));
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({
				steps: [
					{ type: 'test_update' },
					{ type: 'game_update', only_if: ['update_test_passed', 'empty'] }
				]
			});
		});

		it('sends a game update’s changed mod choice alone', async () => {
			await editRow(
				schedule({
					kind: 'game_update',
					cron: '00 04 * * *',
					timezone: 'Asia/Kolkata',
					update_mods: true,
					wait_for_mod_release: true
				}),
				[actions.gameUpdate]
			);
			expect(text(document.body)).toContain('also updates mods · waits for a mod release');
			const mods = screen.getByLabelText('Also update mods');
			expect(mods.getAttribute('aria-checked'), 'filled from the schedule').toBe('true');
			expect(save().disabled).toBe(true);
			await click(mods);
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ update_mods: false });
		});

		it('caps a game update’s wait for players at an hour once waiting is turned on', async () => {
			await editRow(
				schedule({
					kind: 'game_update',
					cron: '00 04 * * *',
					timezone: 'Asia/Kolkata',
					wait_for_empty: false,
					max_deferral_seconds: 7200,
					update_mods: false,
					wait_for_mod_release: false
				}),
				[actions.gameUpdate]
			);
			expect(save().disabled, 'opening it is no change').toBe(true);
			await click(screen.getByLabelText('Wait until no players are connected'));
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ wait_for_empty: true, max_deferral_seconds: 3600 });
		});

		it('stops waiting for players once no step stops the server', async () => {
			await editRow(
				schedule({
					kind: 'chain',
					cron: '00 04 * * *',
					timezone: 'Asia/Kolkata',
					wait_for_empty: true,
					steps: [{ type: 'wait', seconds: 60 }, { type: 'stop' }]
				}),
				[actions.stop]
			);
			expect(screen.getByLabelText('Wait until no players are connected')).toBeTruthy();

			await click(screen.getByRole('button', { name: 'Remove step 2' }));
			expect(screen.queryByLabelText('Wait until no players are connected')).toBeNull();
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({
				steps: [{ type: 'wait', seconds: 60 }],
				wait_for_empty: false
			});
		});

		it('sends a changed waiting rule alone', async () => {
			await editRow(
				schedule({
					kind: 'restart',
					cron: '00 04 * * *',
					timezone: 'Asia/Kolkata',
					wait_for_empty: true
				}),
				[actions.restart]
			);
			await choose(screen.getByLabelText('Wait at most'), '4 hours');
			await click(save());

			await vi.waitFor(() => expect(patched()).toHaveLength(1));
			expect(patched()[0].body).toEqual({ max_deferral_seconds: 14400 });
		});

		it('keeps what is being typed when the list is read again', async () => {
			await editRow(schedule({ cron: '30 03 * * *', timezone: 'Asia/Kolkata' }), [
				actions.backupsCreate
			]);
			await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '04:15' } });

			socket.push({ type: 'maintenance', instance: 'inst-a' });
			await vi.waitFor(() => expect(daemon.requests('GET', '/schedules')).toHaveLength(2));
			expect(text(document.body)).toContain('Every day at 04:15');
			expect(save().disabled).toBe(false);
		});

		it('returns the form to adding once the edited schedule is deleted', async () => {
			await editRow(schedule(), [actions.backupsCreate]);
			daemon.on('DELETE', '/schedules/sch-1', () => new Response(null, { status: 204 }));
			daemon.on('GET', '/schedules', () =>
				Response.json({ items: [], next_cursor: null, timezone: 'Europe/Oslo' })
			);

			await click(screen.getByRole('button', { name: /^Delete the .* schedule$/ }));
			await click(
				within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete schedule' })
			);
			await vi.waitFor(() =>
				expect(screen.getByRole('heading', { name: 'Add a schedule' })).toBeTruthy()
			);
		});

		it('asks before another schedule replaces unsaved changes', async () => {
			const rows = [
				schedule({ cron: '30 03 * * *', timezone: 'Asia/Kolkata' }),
				schedule({ id: 'sch-2', kind: 'restart', cron: '00 05 * * *', timezone: 'Asia/Kolkata' })
			];
			await open([actions.backupsCreate, actions.restart], { rows });
			await click(
				await screen.findByRole('button', { name: 'Edit the Back up this server schedule' })
			);
			await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '04:15' } });
			const editRestart = () =>
				click(screen.getByRole('button', { name: 'Edit the Restart this server schedule' }));

			await editRestart();
			let dialog = await screen.findByRole('dialog');
			expect(text(dialog)).toContain('Editing “Restart this server” replaces them.');
			await click(within(dialog).getByRole('button', { name: 'Cancel' }));
			await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
			expect(text(document.body)).toContain('Every day at 04:15');

			await editRestart();
			dialog = await screen.findByRole('dialog');
			await click(within(dialog).getByRole('button', { name: 'Discard changes' }));
			await vi.waitFor(() =>
				expect(screen.getByRole('heading', { name: 'Edit “Restart this server”' })).toBeTruthy()
			);
			expect(text(document.body)).toContain('Every day at 05:00');
		});

		it('is not offered for a chain with a step the member cannot run', async () => {
			const row = schedule({ kind: 'chain', steps: [{ type: 'command', command: 'save' }] });
			await open([actions.stop], { rows: [row] });
			await screen.findByTestId('chain-steps');
			expect(
				screen.queryByRole('button', { name: 'Edit the Run a sequence of steps schedule' })
			).toBeNull();
		});

		it('warns that a run now of the schedule being edited runs it as saved', async () => {
			await editRow(schedule({ cron: '30 03 * * *', wait_for_empty: true }), [
				actions.backupsCreate
			]);
			await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '04:15' } });
			await click(screen.getByRole('button', { name: 'Run now: Back up this server' }));
			expect(text(await screen.findByRole('dialog'))).toContain(
				'It runs now without waiting for players to leave, and its next run stays as it is. It runs as saved, without the changes in the form.'
			);
		});
	});

	it('runs a schedule now once the dialog saying what it does is confirmed', async () => {
		await open([actions.backupsCreate], { rows: [schedule()] });
		const ran = () => daemon.requests('POST', '/schedules/sch-1/run');
		daemon.on('POST', '/schedules/sch-1/run', () =>
			Response.json({ job_id: 'job-1', kind: 'backup', status: 'queued' }, { status: 202 })
		);

		await click(await screen.findByRole('button', { name: 'Run now: Back up this server' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain(
			'Back up this server. Connected players are disconnected. It runs now, and its next run stays as it is.'
		);
		expect(text(dialog), 'nothing is being edited').not.toContain('as saved');
		expect(ran(), 'not before confirming').toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Run now' }));
		await vi.waitFor(() => expect(ran()).toHaveLength(1));
		expect(await screen.findByText(/Started “Back up this server”/)).toBeTruthy();
	});

	it('offers no run now while a run waits for players', async () => {
		const row = schedule({
			kind: 'restart',
			wait_for_empty: true,
			deferred_since: '2026-09-25T03:30:00Z',
			deferred_until: '2026-09-25T05:30:00Z'
		});
		await open([actions.restart], { rows: [row] });
		await screen.findByText('waiting for players');
		expect(screen.queryByRole('button', { name: 'Run now: Restart this server' })).toBeNull();
	});

	it('deletes a schedule once the dialog naming it is confirmed', async () => {
		await open([actions.backupsCreate], { rows: [schedule()] });
		daemon.on('DELETE', '/schedules/sch-1', () => new Response(null, { status: 204 }));

		await click(
			await screen.findByRole('button', { name: 'Delete the Back up this server schedule' })
		);
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('Back up this server (30 3 * * *) stops running on its own.');
		expect(daemon.requests('DELETE', '/schedules/sch-1'), 'not before confirming').toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Delete schedule' }));
		await vi.waitFor(() => expect(daemon.requests('DELETE', '/schedules/sch-1')).toHaveLength(1));
	});

	it('warns when a run lands in an hour a clock change skips or repeats', async () => {
		zones.viewer = 'Europe/Berlin';
		await open([actions.backupsCreate]);
		const note = () => screen.queryByTestId('clock-change');

		expect(note(), 'not at 04:00').toBeNull();
		await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '02:30' } });
		expect(text(note() as HTMLElement)).toBe(
			'Europe/Berlin changes its clocks at this time. ' +
				'On the day the clocks go forward over 02:00–03:00, the run happens once, when the clocks jump. ' +
				'On the day the clocks go back over 02:00–03:00, the run happens once, the first time the clock reaches it. ' +
				'Choose another time to avoid it.'
		);

		await choose(screen.getByLabelText('How often'), 'Every few hours');
		await fireEvent.input(screen.getByLabelText('Starting at'), { target: { value: '08:15' } });
		expect(note(), 'every 6 hours from 08:15 includes 02:15').not.toBeNull();
		await fireEvent.input(screen.getByLabelText('Starting at'), { target: { value: '09:00' } });
		expect(note(), 'every 6 hours from 09:00 misses 02:00–03:00').toBeNull();
	});

	it('does not warn in a zone that keeps its clocks', async () => {
		await open([actions.backupsCreate]);
		await fireEvent.input(screen.getByLabelText('Time of day'), { target: { value: '02:30' } });
		expect(screen.queryByTestId('clock-change')).toBeNull();
	});

	it('offers the player policy only for kinds that stop the server', async () => {
		await open([actions.backupsCreate, actions.restart, actions.gameUpdate]);

		await choose(screen.getByLabelText('What to run'), 'Test updates on a copy');
		expect(screen.queryByLabelText('Wait until no players are connected')).toBeNull();
		await choose(screen.getByLabelText('What to run'), 'Restart this server');
		expect(screen.getByLabelText('Wait until no players are connected')).toBeTruthy();
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		expect(screen.getByLabelText('Wait until no players are connected')).toBeTruthy();
		expect(screen.queryByLabelText('Wait at most'), 'hidden until waiting is on').toBeNull();
	});

	it('sends the player policy with a restart schedule', async () => {
		await open([actions.restart]);
		await choose(screen.getByLabelText('What to run'), 'Restart this server');
		await click(screen.getByLabelText('Wait until no players are connected'));
		await choose(screen.getByLabelText('Wait at most'), '4 hours');
		await choose(
			screen.getByLabelText('If the player count is unknown'),
			'Run, as if the server is empty'
		);

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toEqual({
			instance_id: 'inst-a',
			kind: 'restart',
			cron: '00 04 * * *',
			timezone: 'Asia/Kolkata',
			wait_for_empty: true,
			max_deferral_seconds: 14400,
			unknown_players: 'run'
		});
	});

	it('sends whether an update test schedule applies what it tested', async () => {
		await open([actions.gameUpdate]);
		await choose(screen.getByLabelText('What to run'), 'Test updates on a copy');
		expect(screen.queryByLabelText('Wait until no players are connected')).toBeNull();
		await click(screen.getByLabelText('Apply when every mod loads and nobody is on'));

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toEqual({
			instance_id: 'inst-a',
			kind: 'update_test',
			cron: '00 04 * * *',
			timezone: 'Asia/Kolkata',
			apply: true,
			wait_for_mod_release: false
		});
	});

	it('sends whether an update test waits for a mod release, with no mod update choice', async () => {
		await open([actions.gameUpdate]);
		await choose(screen.getByLabelText('What to run'), 'Test updates on a copy');
		expect(screen.queryByLabelText('Also update mods')).toBeNull();
		await click(screen.getByLabelText('Wait for a mod release'));

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({ kind: 'update_test', wait_for_mod_release: true });
	});

	it('starts a game update waiting up to an hour for players, and sends its mod choices', async () => {
		await open([actions.gameUpdate]);
		await choose(screen.getByLabelText('What to run'), 'Update the game');
		const wait = screen.getByLabelText('Wait until no players are connected');
		expect(wait.getAttribute('aria-checked'), 'on for a new game update').toBe('true');
		expect(text(screen.getByLabelText('Wait at most')).trim()).toBe('1 hour');

		await fireEvent.pointerDown(screen.getByLabelText('Wait at most'), {
			button: 0,
			pointerType: 'mouse'
		});
		const options = (await screen.findAllByRole('option')).map((o) => text(o).trim());
		expect(options).toEqual(['15 minutes', '30 minutes', '1 hour']);
		await fireEvent.pointerUp(screen.getByRole('option', { name: '30 minutes' }), {
			button: 0,
			pointerType: 'mouse'
		});
		await click(screen.getByLabelText('Also update mods'));
		await click(screen.getByLabelText('Wait for a mod release'));

		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toEqual({
			instance_id: 'inst-a',
			kind: 'game_update',
			cron: '00 04 * * *',
			timezone: 'Asia/Kolkata',
			update_mods: true,
			wait_for_mod_release: true,
			wait_for_empty: true,
			max_deferral_seconds: 1800,
			unknown_players: 'wait'
		});
	});

	it('starts a restart chosen after a game update without waiting for players', async () => {
		await open([actions.restart, actions.gameUpdate]);
		await choose(screen.getByLabelText('What to run'), 'Update the game');
		await choose(screen.getByLabelText('What to run'), 'Restart this server');
		expect(
			screen.getByLabelText('Wait until no players are connected').getAttribute('aria-checked')
		).toBe('false');
		expect(screen.queryByLabelText('Also update mods')).toBeNull();
		expect(screen.queryByLabelText('Wait for a mod release')).toBeNull();
	});

	it('offers no apply choice for other kinds', async () => {
		await open([actions.gameUpdate]);
		await choose(screen.getByLabelText('What to run'), 'Update the game');
		expect(screen.queryByLabelText('Apply when every mod loads and nobody is on')).toBeNull();
	});

	it('shows a held run and the latest time it starts', async () => {
		const row = schedule({
			kind: 'restart',
			timezone: 'UTC',
			wait_for_empty: true,
			deferred_since: '2026-09-25T03:30:00Z',
			deferred_until: '2026-09-25T05:30:00Z'
		});
		await open([actions.restart], { rows: [row], timezone: 'UTC' });

		expect(await screen.findByText('waiting for players')).toBeTruthy();
		expect(text(document.body)).toContain('waits up to 2 hours for players to leave');
		const line = text(screen.getByText(/Waiting since/));
		expect(line).toMatch(/Waiting since [^.]*\b0?9:00\b/);
		expect(line).toMatch(/or at [^.]*\b0?11:00\b[^.]* at the latest/);
	});

	it('reads the schedules again when a hold starts or ends', async () => {
		await open([actions.restart]);
		socket.push({ type: 'maintenance', instance: 'inst-a' });
		await vi.waitFor(() => expect(daemon.requests('GET', '/schedules')).toHaveLength(2));
	});

	it('keeps the newest list when an older read lands late', async () => {
		const a = schedule({ id: 'a', kind: 'restart', timezone: 'UTC' });
		const b = schedule({ id: 'b', kind: 'restart', timezone: 'UTC', cron: '0 5 * * *' });
		await open([actions.restart], { rows: [a], timezone: 'UTC' });
		let release: () => void = () => {};
		const held = new Promise<void>((resolve) => (release = resolve));
		let reads = 0;
		daemon.on('GET', '/schedules', async () => {
			if (++reads === 1) {
				await held;
				return Response.json({ items: [], next_cursor: null, timezone: 'UTC' });
			}
			return Response.json({ items: [a, b], next_cursor: null, timezone: 'UTC' });
		});

		socket.push({ type: 'maintenance', instance: 'inst-a' });
		await vi.waitFor(() => expect(reads).toBe(1));
		socket.push({ type: 'maintenance', instance: 'inst-a' });
		await vi.waitFor(() => expect(screen.getAllByText(/^next /)).toHaveLength(2));

		release();
		await flush();
		expect(screen.getAllByText(/^next /)).toHaveLength(2);
	});

	// Each schedule's next run is on its own row, so the list adds something only when a run is
	// held for players.
	it('leaves Upcoming runs out while no run is held, however many schedules there are', async () => {
		const rows = [
			schedule({ id: 'a', timezone: 'UTC', upcoming_runs: ['2026-09-26T04:00:00Z'] }),
			schedule({
				id: 'b',
				kind: 'restart',
				timezone: 'UTC',
				upcoming_runs: ['2026-09-25T03:00:00Z']
			})
		];
		await open([actions.backupsCreate, actions.restart], { rows, timezone: 'UTC' });
		await screen.findAllByText(/^next /);
		expect(screen.queryByRole('heading', { name: 'Upcoming runs' })).toBeNull();
	});

	it('lists a held run first and leaves paused schedules out', async () => {
		const runs = [1, 2, 3, 4, 5].map((d) => `2026-10-0${d}T04:00:00Z`);
		const rows = [
			schedule({ id: 'a', timezone: 'UTC', upcoming_runs: runs }),
			schedule({
				id: 'b',
				kind: 'restart',
				timezone: 'UTC',
				wait_for_empty: true,
				deferred_since: '2026-09-25T03:30:00Z',
				deferred_until: '2026-09-25T05:30:00Z',
				upcoming_runs: runs.map((r) => r.replace('04:00', '03:00'))
			}),
			schedule({ id: 'c', kind: 'game_update', timezone: 'UTC', enabled: false })
		];
		await open([actions.backupsCreate, actions.restart, actions.gameUpdate], {
			rows,
			timezone: 'UTC'
		});

		await screen.findByRole('heading', { name: 'Upcoming runs' });
		const items = upcoming();
		expect(items).toHaveLength(2);
		expect(items[0]).toMatch(
			/Restart this server ?Waiting for players to leave\. Runs at [^.]*\b0?11:00\b[^.]*Asia\/Kolkata at the latest\./
		);
		expect(items[1]).toMatch(/^Back up this server.*Then /);
	});

	it('leaves Upcoming runs out for one schedule unless its run is held', async () => {
		const one = schedule({ timezone: 'UTC', upcoming_runs: ['2026-09-26T04:00:00Z'] });
		await open([actions.backupsCreate], { rows: [one], timezone: 'UTC' });
		await screen.findByText(/^next /);
		expect(screen.queryByRole('heading', { name: 'Upcoming runs' })).toBeNull();
	});

	it('shows Upcoming runs for one schedule whose run waits for players', async () => {
		const held = schedule({
			kind: 'restart',
			timezone: 'UTC',
			wait_for_empty: true,
			deferred_since: '2026-09-25T03:30:00Z',
			deferred_until: '2026-09-25T05:30:00Z',
			upcoming_runs: ['2026-09-26T03:00:00Z']
		});
		await open([actions.restart], { rows: [held], timezone: 'UTC' });
		await screen.findByRole('heading', { name: 'Upcoming runs' });
		expect(upcoming()[0]).toMatch(/Waiting for players to leave/);
	});

	it('creates daily and weekly schedules in the browser zone', async () => {
		await open([actions.backupsCreate], { timezone: 'UTC' });
		await choose(screen.getByLabelText('What to run'), 'Back up this server');
		await fireEvent.input(screen.getByLabelText('Time of day'), {
			target: { value: '23:15' }
		});
		await click(add());
		await vi.waitFor(() => expect(created()).toHaveLength(1));
		expect(created()[0].body).toMatchObject({ cron: '15 23 * * *', timezone: 'Asia/Kolkata' });
	});
});
