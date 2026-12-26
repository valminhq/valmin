import { cleanup, render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { instance, job, permissions, savedSetup, installedMod } from '#lib/testing/daemon.js';
import { click, flush, text } from '#lib/testing/interact.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import {
	actions,
	type Finding,
	type InstanceState,
	type StartChanges
} from '#lib/api/instances.js';
import type { LastRollback, SavedSetup, SetupList } from '#lib/api/setups.js';
import { session } from '#lib/state/session.svelte.js';
import StartupDiagnosis from './startup-diagnosis.svelte';

const daemon = useDaemon();

afterEach(() => vi.unstubAllGlobals());

function answer(findings: Finding[], changes: StartChanges | null = null) {
	daemon.on('GET', '/instances/inst-a/diagnosis', () =>
		Response.json({ findings, checked_at: '2026-10-11T00:00:00Z', changes })
	);
}

/** The diagnosis that open rendered last. */
let view: ReturnType<typeof render>;

const failed: Finding = {
	code: 'plugin_failed',
	severity: 'error',
	title: 'Example-Thing did not load',
	detail: 'It is not active on this server.',
	fixes: [],
	target: 'mods',
	mod: 'Example-Thing'
};

function changed(overrides: Partial<StartChanges> = {}): StartChanges {
	return {
		jobs: [
			job({
				job_id: 'mods',
				kind: 'mod_install',
				status: 'succeeded',
				requested_by_name: 'sam',
				finished_at: '2026-10-10T10:00:00Z',
				changes: [
					{ action: 'update', full_name: 'Example-Thing', from_version: '1.0', to_version: '1.1' }
				]
			})
		],
		configs: [],
		more: 0,
		started_since: false,
		changed_after: false,
		undo: { setup_id: 'auto-1', name: 'Before updating Example-Thing', partial: false },
		...overrides
	};
}

/** Answers the preview of the version the changes are undone to. */
function answerPreview() {
	daemon.on('GET', '/instances/inst-a/setups/auto-1/preview', () =>
		Response.json({
			etag: 'e1',
			ready: true,
			stop_required: false,
			problems: [],
			skips: [],
			notices: [],
			current: { build: '100', launch: {}, mods: [], configs: [] },
			setup: {
				...savedSetup({ id: 'auto-1', mods: [installedMod({ full_name: 'Example-Thing' })] }),
				instance: {},
				configs: [],
				world_backups: []
			}
		})
	);
}

/** Shows the diagnosis of a server in state to someone holding held, and returns what its page is told. */
async function open(
	state: InstanceState,
	held: string[],
	changes: StartChanges | null,
	versions: SetupList | null = null
) {
	answer([failed], changes);
	session.permissions = permissions('inst-a', held);
	const onchange = vi.fn();
	view = render(StartupDiagnosis, { instance: instance({ state }), versions, onchange });
	await screen.findByText('Example-Thing did not load');
	return onchange;
}

describe('the start diagnosis', () => {
	it('renders each finding with its proof, its fixes, its cascade and a link to the fix', async () => {
		answer([
			{
				code: 'plugin_failed',
				severity: 'error',
				title: 'Example-Thing did not load',
				detail: 'It is not active on this server.',
				fixes: ['Update it.', 'Disable it.'],
				evidence: 'Error loading [Thing 1.0]',
				related: ['Downstream 2.0'],
				target: 'mods'
			}
		]);
		render(StartupDiagnosis, { instance: instance({ state: 'error' }) });

		expect(await screen.findByText('Example-Thing did not load')).toBeTruthy();
		expect(screen.getByText('Error loading [Thing 1.0]')).toBeTruthy();
		expect(screen.getAllByRole('listitem').map((li) => li.textContent?.trim())).toEqual([
			'Update it.',
			'Disable it.',
			'Downstream 2.0'
		]);
		expect(screen.getByText('1 more skipped because of this')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Open mods' }).getAttribute('href')).toBe(
			'/instances/inst-a/mods'
		);
	});

	it('opens the first finding and folds the others', async () => {
		const finding = (title: string): Finding => ({
			code: 'plugin_failed',
			severity: 'error',
			title,
			detail: 'It is not active on this server.',
			fixes: []
		});
		answer(['One', 'Two', 'Three'].map((name) => finding(`${name} did not load`)));
		render(StartupDiagnosis, { instance: instance({ state: 'running' }) });

		const first = await screen.findByText('One did not load');
		expect(first.closest('details')).toBeNull();
		const fold = screen.getByText('2 more start problems').closest('details');
		expect(fold?.open).toBe(false);
		for (const title of ['Two did not load', 'Three did not load'])
			expect(screen.getByText(title).closest('details')).toBe(fold);
	});

	it('renders nothing for a server with nothing to explain', async () => {
		answer([]);
		const { container } = render(StartupDiagnosis, { instance: instance({ state: 'running' }) });

		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(1)
		);
		expect(container.querySelector('section')).toBeNull();
	});
});

describe('what changed before the start', () => {
	it('lists each change with who made it, newest first, and the version to go back to', async () => {
		const changes = changed();
		changes.jobs.unshift(
			job({
				job_id: 'game',
				kind: 'game_update',
				status: 'succeeded',
				scheduled: true,
				finished_at: '2026-10-10T12:00:00Z'
			})
		);
		changes.configs = [{ file: 'thing.cfg', saved_at: '2026-10-10T11:00:00Z', saved_by: 'Odin' }];
		changes.more = 2;
		await open('stopped', [actions.view, actions.modsManage], changes);

		const box = within(screen.getByTestId('start-changes'));
		expect(box.getByText('Changed before this start')).toBeTruthy();
		const lines = box.getAllByRole('listitem').map((li) => text(li).trim());
		expect(lines[0]).toMatch(/^Game update Schedule, /);
		expect(lines[1]).toMatch(/^Edited thing.cfg Odin, /);
		expect(lines[2]).toMatch(/^Updated Example-Thing 1.0 to 1.1 sam, /);
		expect(box.getByText('And 2 earlier.')).toBeTruthy();
		expect(text(screen.getByTestId('start-changes'))).toContain(
			'Before updating Example-Thing”: mods and config files, and the game only if you tick it.'
		);
		expect(box.getByRole('link', { name: 'Compare first' }).getAttribute('href')).toBe(
			'/instances/inst-a/setups?setup=auto-1'
		);
	});

	it('counts the packages of a large update after the first three', async () => {
		const changes = changed();
		changes.jobs[0].changes = ['A', 'B', 'C', 'D', 'E'].map((n) => ({
			action: 'disable',
			full_name: n
		}));
		await open('stopped', [actions.view], changes);
		expect(text(screen.getByRole('listitem'))).toContain(
			'Disabled A, Disabled B, Disabled C and 2 more'
		);
	});

	it('has a parked server checked in the way back, and holds everything else until then', async () => {
		await open('error', [actions.view, actions.modsManage, actions.start], changed());
		answerPreview();
		await click(screen.getByRole('button', { name: /^Undo/ }));
		expect(await screen.findByRole('button', { name: 'Check this server' })).toBeTruthy();
		await screen.findByTestId('rollback-preview');
		expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Roll back' }).disabled).toBe(
			true
		);
		expect(
			screen.getByRole<HTMLButtonElement>('button', { name: 'Disable this mod' }).disabled
		).toBe(true);
	});

	it.each([
		{ name: 'the check leaves nothing to explain', next: () => answer([]) },
		{
			name: 'something changed',
			next: () => answer([failed], changed({ changed_after: true }))
		}
	])('stays while its way back is open, though $name', async ({ next }) => {
		await open('error', [actions.view, actions.modsManage, actions.start], changed());
		answerPreview();
		const undo = screen.getByRole('button', { name: /^Undo/ });
		await click(undo);
		await screen.findByTestId('rollback-preview');
		next();
		await view.rerender({ instance: instance({ state: 'stopped' }) });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(2)
		);
		await flush();
		await flush();
		expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Roll back' }).disabled).toBe(
			false
		);
		await click(undo);
		await vi.waitFor(() => expect(screen.queryByRole('button', { name: /^Undo/ })).toBeNull());
	});

	it('says when undoing keeps the changes older than the version', async () => {
		const may = [actions.view, actions.modsManage];
		await open('stopped', may, changed());
		expect(screen.queryByText(/Changes made before that version stay/)).toBeNull();
		cleanup();
		const undo = { setup_id: 'auto-1', name: 'Before updating Example-Thing', partial: true };
		await open('stopped', may, changed({ undo }));
		expect(screen.getByText(/Changes made before that version stay/)).toBeTruthy();
	});

	describe('after a game update alone', () => {
		const game = job({ job_id: 'game', kind: 'game_update', status: 'succeeded' });
		const administrator = [
			actions.view,
			actions.modsManage,
			actions.setupsManage,
			actions.gameUpdate
		];
		const list = (over: Partial<SetupList> = {}, files: SavedSetup['game_files'] = 'held') => ({
			items: [
				savedSetup({
					id: 'auto-1',
					game_build_id: '100',
					game_version: '1.0.21',
					game_files: files
				})
			],
			current_game: { build: '200', game_version: '1.0.32', game_files: 'held' as const },
			setup_before_update: null,
			last_rollback: null,
			...over
		});
		const last_rollback: LastRollback = {
			setup_id: 'auto-1',
			name: 'Before',
			finished_at: '2026-10-10T10:00:00Z',
			start_failed: true,
			undo: {
				setup_id: 'later',
				mods: false,
				configs: false,
				settings: false,
				game: true,
				world: false,
				world_backup_id: null
			},
			lost: [],
			game: null
		};
		const box = () => text(screen.getByTestId('start-changes'));
		const undo = () => screen.queryByRole('button', { name: /^(Undo|Go back)/ });

		it('goes back to the game and nothing else', async () => {
			await open('stopped', administrator, changed({ jobs: [game] }), list());
			answerPreview();
			await click(screen.getByRole('button', { name: 'Go back to game 1.0.21' }));
			await screen.findByTestId('setup-rollback');
			await vi.waitFor(() => {
				const asked = daemon.requests('GET', '/instances/inst-a/setups/auto-1/preview').at(-1);
				expect(Object.fromEntries(asked!.query)).toEqual({
					mods: 'false',
					configs: 'false',
					mods_only: 'true',
					game: 'true'
				});
			});
			expect(box()).not.toContain('mods and config files');
		});

		it('says why it offers no way back', async () => {
			await open('stopped', [actions.view, actions.modsManage], changed({ jobs: [game] }), list());
			expect(box()).toContain('Ask an administrator to go back to game 1.0.21.');
			expect(undo()).toBeNull();
			cleanup();
			await open('stopped', administrator, changed({ jobs: [game] }), list({}, 'missing'));
			expect(box()).toContain('Valmin has no copy of the game from before.');
			expect(undo()).toBeNull();
			cleanup();
			await open('stopped', administrator, changed({ jobs: [game] }), null);
			expect(screen.getByRole('link', { name: 'Open mod history' })).toBeTruthy();
			expect(undo()).toBeNull();
			cleanup();
			await open('stopped', administrator, changed({ jobs: [game], undo: null }), list());
			expect(box()).toContain('No saved version undoes these changes');
		});

		it('says that a reinstall changed no game', async () => {
			const current_game = { build: '100', game_version: '1.0.21', game_files: 'held' as const };
			await open('stopped', administrator, changed({ jobs: [game] }), list({ current_game }));
			expect(box()).toContain('The update put the same game back');
			expect(undo()).toBeNull();
		});

		it('stays open while its own rollback changes the game', async () => {
			await open('stopped', administrator, changed({ jobs: [game] }), list());
			answerPreview();
			daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
			const end = Promise.withResolvers<Response>();
			daemon.on('GET', '/jobs/job-1', () => end.promise);
			await click(undo()!);
			await screen.findByTestId('rollback-preview');
			await flush();
			await click(screen.getByRole('button', { name: 'Roll back' }));
			await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' }));

			const current_game = { build: '100', game_version: '1.0.21', game_files: 'held' as const };
			for (const versions of [list({ current_game, last_rollback }), null]) {
				await view.rerender({ versions });
				await flush();
				expect(screen.getByTestId('setup-rollback')).toBeTruthy();
				expect(undo()?.textContent).toContain('Go back to game 1.0.21');
			}

			answer([{ ...failed, title: 'Another-Mod did not load' }], changed());
			await view.rerender({ versions: list({ current_game, last_rollback }) });
			end.resolve(Response.json(job({ kind: 'setup_rollback', status: 'failed', error: 'x' })));
			expect(await screen.findByText('Another-Mod did not load')).toBeTruthy();
			await vi.waitFor(() => expect(screen.queryByTestId('setup-rollback')).toBeNull());
			expect(undo(), 'the last rollback has its own').toBeNull();

			answer([]);
			await view.rerender({ instance: instance({ state: 'running' }) });
			await vi.waitFor(() =>
				expect(screen.queryByText('Another-Mod did not load'), 'later answers count').toBeNull()
			);
		});

		it('closes once its own rollback is recorded, also one without a way on', async () => {
			const nothing = { ...last_rollback, undo: null };
			await open('stopped', administrator, changed(), list({ last_rollback: nothing }));
			answerPreview();
			await click(undo()!);
			await screen.findByTestId('rollback-preview');
			await view.rerender({ versions: list({ last_rollback: { ...nothing } }) });
			expect(screen.getByTestId('setup-rollback'), 'the same one as before').toBeTruthy();
			const newer = { ...nothing, finished_at: '2026-10-10T12:00:00Z' };
			await view.rerender({ versions: list({ last_rollback: newer }) });
			expect(screen.queryByTestId('setup-rollback')).toBeNull();
			expect(undo()?.textContent).toContain('Undo these changes');
		});

		it('undoes other changes that came with it as before', async () => {
			const others: Partial<StartChanges>[] = [
				{ jobs: [game, ...changed().jobs] },
				{
					jobs: [game],
					configs: [{ file: 'a.cfg', saved_at: '2026-10-10T11:00:00Z', saved_by: 'Odin' }]
				},
				{ jobs: [game], more: 1 }
			];
			for (const other of others) {
				await open('stopped', administrator, changed(other), list());
				expect(screen.getByRole('button', { name: 'Undo these changes' })).toBeTruthy();
				expect(box()).toContain('and the game only if you tick it');
				cleanup();
			}
		});

		it('leaves the way back from a rollback to the rollback', async () => {
			await open('stopped', administrator, changed(), list({ last_rollback }));
			expect(undo()).toBeNull();
			expect(box()).not.toContain('No saved version');
			cleanup();
			const nothing = { ...last_rollback, undo: null };
			await open('stopped', administrator, changed(), list({ last_rollback: nothing }));
			expect(undo(), 'it has no way back of its own').toBeTruthy();
		});
	});

	it('undoes the changes and reads the explanation again', async () => {
		const onchange = await open('stopped', [actions.view, actions.modsManage], changed());
		answerPreview();
		daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'setup_rollback', status: 'succeeded', progress: 100 }))
		);
		await click(screen.getByRole('button', { name: 'Undo these changes' }));
		await screen.findByTestId('rollback-preview');
		answer([failed], changed({ changed_after: true }));
		await click(screen.getByRole('button', { name: 'Roll back' }));
		await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' }));

		await screen.findByText(/Something changed after this start\.\s+Start the server/);
		expect(onchange).toHaveBeenCalled();
		expect(screen.queryByRole('button', { name: /^Undo/ })).toBeNull();
	});

	it('keeps a rollback and its error while the server changes state under it', async () => {
		answer([failed], changed());
		session.permissions = permissions('inst-a', [
			actions.view,
			actions.modsManage,
			actions.setupsManage,
			actions.stop
		]);
		const view = render(StartupDiagnosis, { instance: instance({ state: 'running' }) });
		await screen.findByText('Example-Thing did not load');
		answerPreview();
		daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
		const end = Promise.withResolvers<Response>();
		daemon.on('GET', '/jobs/job-1', () => end.promise);
		await click(screen.getByRole('button', { name: 'Undo these changes' }));
		await screen.findByTestId('rollback-preview');
		await click(screen.getByRole('button', { name: 'Roll back' }));
		await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' }));
		expect(
			daemon.requests('POST', '/instances/inst-a/setups/auto-1/rollback')[0].body
		).toMatchObject({ mods_only: true });

		answer([]);
		await view.rerender({ instance: instance({ state: 'stopping' }) });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(2)
		);
		expect(screen.getByTestId('setup-rollback')).toBeTruthy();

		answer([{ ...failed, title: 'Another-Mod did not load' }], changed());
		end.resolve(
			Response.json(job({ kind: 'setup_rollback', status: 'failed', error: 'The disk is full.' }))
		);
		expect(await screen.findByText('Another-Mod did not load')).toBeTruthy();
		expect(screen.getByText('The disk is full.')).toBeTruthy();
		await view.rerender({ instance: instance({ state: 'stopped' }) });
		await vi.waitFor(() =>
			expect(
				screen.getByRole<HTMLButtonElement>('button', { name: 'Undo these changes' }).disabled
			).toBe(false)
		);
	});

	it('explains the new start when the rollback worked and its start failed', async () => {
		await open('stopped', [actions.view, actions.modsManage, actions.start], changed());
		answerPreview();
		const failedStart = 'The version is restored, but the server did not start.';
		daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'setup_rollback', status: 'failed', error: failedStart }))
		);
		await click(screen.getByRole('button', { name: /^Undo/ }));
		await screen.findByTestId('rollback-preview');
		await flush();
		const other = { ...failed, title: 'Another-Mod did not load' };
		answer([other], changed({ undo: null }));
		await click(screen.getByRole('button', { name: 'Roll back' }));
		await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' }));

		expect(await screen.findByText(other.title)).toBeTruthy();
		expect(screen.queryByTestId('setup-rollback')).toBeNull();

		answer([failed], changed());
		await view.rerender({ instance: instance({ state: 'error' }) });
		expect(await screen.findByText(failed.title), 'later answers count again').toBeTruthy();
		await click(screen.getByRole('button', { name: /^Undo/ }));
		answer([]);
		const read = daemon.requests('GET', '/instances/inst-a/diagnosis').length;
		await view.rerender({ instance: instance({ state: 'stopped' }) });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(read + 1)
		);
		await flush();
		await flush();
		expect(screen.getByTestId('setup-rollback'), 'the next form is held open again').toBeTruthy();
	});

	it('keeps the form open after a cancelled rollback', async () => {
		await open('stopped', [actions.view, actions.modsManage], changed());
		answerPreview();
		daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'setup_rollback', status: 'cancelled' }))
		);
		await click(screen.getByRole('button', { name: /^Undo/ }));
		await screen.findByTestId('rollback-preview');
		await flush();
		answer([]);
		await click(screen.getByRole('button', { name: 'Roll back' }));
		await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' }));
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(2)
		);
		await flush();
		await flush();
		expect(screen.getByTestId('setup-rollback')).toBeTruthy();
	});

	it('says when the server had already started with the last changes', async () => {
		await open('running', [actions.view], changed({ started_since: true }));
		expect(screen.getByText('Last changes')).toBeTruthy();
		expect(screen.queryByText('Changed before this start')).toBeNull();
		expect(screen.getByText(/None of these came right before this start/)).toBeTruthy();
	});

	it('links to the mod history when no version was saved, for those who may see it', async () => {
		await open('stopped', [actions.view, actions.modsManage], changed({ undo: null }));
		expect(screen.getByRole('link', { name: 'Open mod history' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: /^Undo/ })).toBeNull();
	});

	it('offers no way back to someone who may not change mods', async () => {
		await open('stopped', [actions.view], changed({ undo: null }));
		expect(screen.queryByRole('link', { name: 'Open mod history' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Disable this mod' })).toBeNull();
	});
});

describe('disabling the mod at fault', () => {
	const may = [actions.view, actions.modsManage];

	it('disables it on a stopped server and reads the explanation again', async () => {
		const onchange = await open('stopped', may, null);
		daemon.on('PATCH', '/instances/inst-a/mods/Example-Thing', () =>
			Response.json(job({ kind: 'mod_toggle' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'mod_toggle', status: 'succeeded', progress: 100 }))
		);
		await click(screen.getByRole('button', { name: 'Disable this mod' }));

		await vi.waitFor(() => expect(onchange).toHaveBeenCalled());
		expect(daemon.requests('PATCH', '/instances/inst-a/mods/Example-Thing')[0].body).toEqual({
			enabled: false
		});
		expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(2);
	});

	it('queues it on a running server and says when it applies', async () => {
		await open('running', may, null);
		daemon.on('POST', '/instances/inst-a/mods/queue', () => Response.json({}, { status: 201 }));
		await click(screen.getByRole('button', { name: 'Disable this mod' }));

		await screen.findByText('Example-Thing is disabled when this server next stops or restarts.');
		expect(daemon.requests('POST', '/instances/inst-a/mods/queue')[0].body).toEqual({
			action: 'disable',
			full_name: 'Example-Thing'
		});
	});

	it('reads later explanations when the right to change mods goes while it runs', async () => {
		answer([failed]);
		session.permissions = permissions('inst-a', may);
		daemon.on('PATCH', '/instances/inst-a/mods/Example-Thing', () =>
			Response.json(job({ kind: 'mod_toggle' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'mod_toggle' })));
		const view = render(StartupDiagnosis, { instance: instance({ state: 'stopped' }) });
		await screen.findByText('Example-Thing did not load');
		await click(screen.getByRole('button', { name: 'Disable this mod' }));
		await screen.findByRole('progressbar');

		session.permissions = permissions('inst-a', [actions.view]);
		answer([{ ...failed, title: 'Another-Mod did not load' }]);
		await view.rerender({ instance: instance({ state: 'error' }) });
		expect(await screen.findByText('Another-Mod did not load')).toBeTruthy();
	});

	it('names the mod that still needs it when it is refused', async () => {
		await open('stopped', may, null);
		daemon.on('PATCH', '/instances/inst-a/mods/Example-Thing', () =>
			Response.json(
				{
					error: {
						code: 'mod_conflict',
						message: 'Conflict.',
						request_id: 'r',
						details: { required_by: ['Other-Mod'] }
					}
				},
				{ status: 409 }
			)
		);
		await click(screen.getByRole('button', { name: 'Disable this mod' }));
		expect(await screen.findByText(/Still needed by Other-Mod/)).toBeTruthy();
	});
});
