import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { tick } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type Instance, type UpdateTest } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, instance, job, permissions, updateStatus } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, text } from '#lib/testing/interact.js';
import UpdateTestCard from './update-test-card.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

const admin = [actions.view, actions.clone, actions.gameUpdate, actions.modsManage];

function report(overrides: Partial<UpdateTest> = {}): UpdateTest {
	return {
		copy_id: 'copy-1',
		copy_name: 'inst-a update test',
		copy_state: 'running',
		copy_port: 2461,
		copy_mem_limit_mb: 4096,
		copy_cpu_limit: 2,
		branch: 'public',
		source_build_id: '21981590',
		copy_build_id: '22110001',
		game_newer: true,
		applicable: true,
		apply_blocker: null,
		result: 'passed',
		problems: [],
		new_world: false,
		mod_changes: [{ full_name: 'Author-Mod', from: '1.0.0', to: '1.1.0', source: 'thunderstore' }],
		failed: [],
		not_seen: [],
		crashed: [],
		plugin_load: {
			observed_at: '2026-09-24T09:00:00Z',
			declared: 3,
			loaded: 3,
			failed: 0,
			complete: true
		},
		modded: true,
		made_by_schedule: false,
		...overrides
	};
}

/** Renders the card for a server, with the daemon answering the copy it is shown. */
async function open(
	held: string[],
	copy: UpdateTest | null,
	row: Instance = instance({ modded: true })
) {
	daemon.on('GET', '/instances/inst-a/update-test', () => Response.json({ test: copy }));
	session.permissions = permissions('inst-a', held);
	render(UpdateTestCard, { instance: row });
	await vi.waitFor(() =>
		expect(daemon.requests('GET', '/instances/inst-a/update-test')).toHaveLength(1)
	);
}

beforeEach(() => {
	daemon.on('GET', '/instances/inst-a/update-status', () => Response.json(updateStatus()));
	daemon.on('GET', '/instances/inst-a/jobs', () => Response.json({ items: [], next_cursor: null }));
});

/** Opens the choices of a new test and answers the button that starts it. */
async function choose() {
	await click(await screen.findByRole('button', { name: 'Test on a copy' }));
	return screen.getByRole<HTMLButtonElement>('button', { name: 'Start the test' });
}

describe('the update test card', () => {
	it('names a mod the update makes crash, with its error', async () => {
		await open(
			admin,
			report({
				result: 'failed',
				problems: ['1 newly crashed while loading: Boom'],
				crashed: [
					{ name: 'Boom', version: '2.0', load_error: 'BoomException: x', before: 'loaded' },
					{ name: 'Old', version: '1.0', load_error: 'IOException: y', before: 'crashed' }
				]
			})
		);

		const result = within(await screen.findByTestId('boot-result'));
		const alert = result.getByRole('alert');
		expect(text(alert)).toContain('1 mod crashed while loading on the copy');
		expect(text(alert)).toContain(
			'Boom 2.0 BoomException: x It did not crash this way when inst-a last started.'
		);
		expect(text(alert)).not.toContain('Old');
		expect(result.getByText(/as on inst-a now:\s+Old\./)).toBeTruthy();
		expect(result.queryByText(/none failed/)).toBeNull();
	});

	it('does not claim a crash is new when there is no earlier start to compare', async () => {
		await open(
			admin,
			report({
				result: 'needs_look',
				problems: ['1 crashed while loading'],
				crashed: [{ name: 'Boom', version: '2.0', load_error: 'x', before: 'unknown' }]
			})
		);

		const result = within(await screen.findByTestId('boot-result'));
		expect(result.getByText('This test needs a look')).toBeTruthy();
		expect(result.getByText(/crashed while loading on the copy/)).toBeTruthy();
		expect(result.queryByText(/It did not crash this way/)).toBeNull();
	});

	it('passes a test whose only crash is on the server too', async () => {
		await open(
			admin,
			report({
				crashed: [{ name: 'Old', version: '1.0', load_error: 'y', before: 'crashed' }]
			})
		);

		const result = within(await screen.findByTestId('boot-result'));
		expect(result.queryByRole('alert')).toBeNull();
		expect(result.getByText(/none failed/)).toBeTruthy();
		expect(result.getByText(/Crashed while loading, as on/)).toBeTruthy();
	});

	it('offers a test of both the game build and the mods on a modded server', async () => {
		daemon.on('POST', '/instances/inst-a/update-test', () =>
			Response.json(job({ kind: 'update_test' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'update_test' })));
		await open(admin, null);

		expect(await screen.findByRole('button', { name: 'Test on a copy' })).toBeTruthy();
		expect(screen.queryByRole('checkbox'), 'its choices are folded away').toBeNull();
		await click(await choose());

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/update-test')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/update-test')[0].body).toEqual({
			game: true,
			mods: true
		});
	});

	it('keeps the choices open when the test is refused', async () => {
		const answer = Promise.withResolvers<Response>();
		daemon.on('POST', '/instances/inst-a/update-test', () => answer.promise);
		await open(admin, null);
		const start = await choose();
		await click(screen.getByLabelText('New game build'));
		await click(start);
		await click(start);
		expect(daemon.requests('POST', '/instances/inst-a/update-test')).toHaveLength(1);
		expect(start.disabled, 'so that it keeps the focus').toBe(false);
		answer.resolve(envelope(409, 'invalid_state', 'There is nothing to test.'));
		expect(await screen.findByText('There is nothing to test.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Start the test' })).toBe(start);
		expect(start.getAttribute('aria-disabled')).toBe('false');
		expect(screen.getByLabelText<HTMLInputElement>('New game build').checked).toBe(false);
	});

	it('does not offer the game build when the server already has the newest one', async () => {
		daemon.on('GET', '/instances/inst-a/update-status', () =>
			Response.json(updateStatus({ update_available: false }))
		);
		await open(admin, null);

		await choose();
		const game = (await screen.findByLabelText(/New game build/)) as HTMLInputElement;
		await vi.waitFor(() => expect(game.checked).toBe(false));
		expect(screen.getByText(/already has the newest public build/)).toBeTruthy();
	});

	it('leaves a skipped game build out of the test', async () => {
		daemon.on('GET', '/instances/inst-a/update-status', () =>
			Response.json(updateStatus({ update_available: false, update_skipped: true }))
		);
		daemon.on('POST', '/instances/inst-a/update-test', () =>
			Response.json(job({ kind: 'update_test' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'update_test' })));
		await open(admin, null);

		await choose();
		expect(await screen.findByText('This server skips it.')).toBeTruthy();
		expect(screen.queryByText(/already has the newest/)).toBeNull();
		await click(screen.getByRole('button', { name: 'Start the test' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/update-test')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/update-test')[0].body).toEqual({
			game: false,
			mods: true
		});
	});

	it('tests only the mods when the new build cannot read the world', async () => {
		daemon.on('GET', '/instances/inst-a/update-status', () =>
			Response.json(updateStatus({ update_available: true, world_fits_branch: false }))
		);
		daemon.on('POST', '/instances/inst-a/update-test', () =>
			Response.json(job({ kind: 'update_test' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'update_test' })));
		await open(admin, null);

		await choose();
		const game = (await screen.findByLabelText(/New game build/)) as HTMLInputElement;
		await vi.waitFor(() => expect(game.disabled).toBe(true));
		expect(game.checked).toBe(false);
		expect(screen.getByText("It cannot read this server's world.")).toBeTruthy();

		await click(screen.getByRole('button', { name: 'Start the test' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/update-test')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/update-test')[0].body).toEqual({
			game: false,
			mods: true
		});
	});

	it('offers a server without mods a test of the game build alone', async () => {
		daemon.on('POST', '/instances/inst-a/update-test', () =>
			Response.json(job({ kind: 'update_test' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'update_test' })));
		await open(admin, null, instance({ modded: false }));

		const start = await choose();
		expect(screen.queryByLabelText('Pending mod updates')).toBeNull();
		await click(start);
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/update-test')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/update-test')[0].body).toEqual({
			game: true,
			mods: false
		});
	});

	it('shows the copy a schedule made of a vanilla server, with no mods to check', async () => {
		const vanilla = { mod_changes: [], plugin_load: null, modded: false, made_by_schedule: true };
		await open(admin, report(vanilla), instance({ modded: false }));

		const result = await screen.findByTestId('boot-result');
		expect(text(result).trim()).toBe('No mods to check: the copy started and reported ready.');
		expect(text(document.getElementById('update-test'))).toContain(
			'Made by a schedule. A scheduled game update replaces it on its next run, or, after a failed test, once a newer game build or mod release is out or you skip an update. A scheduled update test waits until you apply or discard it.'
		);
	});

	it('says nothing about a copy without mods whose test has not passed', async () => {
		await open(
			admin,
			report({
				plugin_load: null,
				modded: false,
				applicable: false,
				apply_blocker: 'it is starting',
				result: null
			}),
			instance({ modded: false })
		);
		expect(text(await screen.findByTestId('boot-result')).trim()).toBe('');
	});

	it.each([
		['running', 'Join the copy and check its world before you apply the update.'],
		['stopped', 'Start the copy, join it and check its world before you apply the update.']
	] as const)('lists what an unproven test leaves open on a %s copy', async (state, advice) => {
		await open(
			admin,
			report({
				copy_state: state,
				result: 'needs_look',
				problems: ['the copy had not reported that it was ready when it was checked']
			})
		);

		const result = await screen.findByTestId('boot-result');
		expect(text(result)).toContain('This test needs a look');
		expect(within(result).getAllByRole('listitem').map(text)).toEqual([
			'the copy had not reported that it was ready when it was checked'
		]);
		expect(text(result)).toContain(advice);
	});

	it.each([
		['a copy that started a new world', true],
		['any other failed test', false]
	])('warns of a new world only on %s', async (_name, new_world) => {
		await open(admin, report({ result: 'failed', problems: ['x'], new_world }));
		const result = text(await screen.findByTestId('boot-result'));
		expect(result.includes('The copy started a new world')).toBe(new_world);
	});

	it('claims nothing about a copy without mods that is not proven', async () => {
		await open(
			admin,
			report({ plugin_load: null, modded: false, result: 'needs_look', problems: ['x'] }),
			instance({ modded: false })
		);
		expect(text(await screen.findByTestId('boot-result'))).not.toContain('No mods to check');
	});

	it('says nothing about a schedule on a copy made by hand', async () => {
		await open(admin, report());
		await screen.findByText('inst-a update test');
		expect(screen.queryByText(/Made by a schedule/)).toBeNull();
	});

	it('shows and asks for nothing without the permissions the test needs', async () => {
		session.permissions = permissions('inst-a', [actions.view, actions.gameUpdate]);
		render(UpdateTestCard, { instance: instance({ modded: true }) });

		await tick();
		expect(screen.queryByRole('heading', { name: 'Test on a copy' })).toBeNull();
		expect(daemon.requests('GET', '/instances/inst-a/update-test')).toHaveLength(0);
	});

	// The report is the product: what changed, and which mods did not load.
	it('reports the builds, the mod changes and a mod that failed to load', async () => {
		await open(
			admin,
			report({
				failed: [{ full_name: 'Author-Mod', load_error: 'Could not load [Mod 1.1.0]' }],
				plugin_load: {
					observed_at: '2026-09-24T09:00:00Z',
					declared: 3,
					loaded: 3,
					failed: 1,
					complete: true
				}
			})
		);

		expect(await screen.findByText('inst-a update test')).toBeTruthy();
		const card = document.getElementById('update-test')!;
		expect(text(card)).toContain('21981590 becomes 22110001');
		expect(text(card)).toContain('1 mod update on the copy');
		expect(text(card)).toContain('1.0.0 to 1.1.0');
		expect(text(screen.getByTestId('boot-result'))).toContain('1 mod failed to load on the copy');
		expect(text(screen.getByTestId('boot-result'))).toContain('Could not load [Mod 1.1.0]');
	});

	it('says all mods loaded when none failed', async () => {
		await open(admin, report());
		expect(await screen.findByText(/3 mods loaded on the copy and none failed/)).toBeTruthy();
	});

	it('does not call a copy with no loader log a success', async () => {
		await open(admin, report({ plugin_load: null }));
		expect(await screen.findByText(/has not written a mod loader log/)).toBeTruthy();
		expect(screen.queryByText(/none failed/)).toBeNull();
	});

	it('does not call a copy whose loader had not finished a success', async () => {
		await open(
			admin,
			report({
				plugin_load: {
					observed_at: '2026-09-24T09:00:00Z',
					declared: 3,
					loaded: 1,
					failed: 0,
					complete: false
				}
			})
		);
		expect(await screen.findByText(/loader on the copy had not finished/)).toBeTruthy();
		expect(screen.queryByText(/none failed/)).toBeNull();
	});

	it('says the loader had not finished beside the mods that failed so far', async () => {
		await open(
			admin,
			report({
				failed: [{ full_name: 'Author-Mod', load_error: 'Could not load [Mod 1.1.0]' }],
				plugin_load: {
					observed_at: '2026-09-24T09:00:00Z',
					declared: 3,
					loaded: 1,
					failed: 1,
					complete: false
				}
			})
		);
		const result = await screen.findByTestId('boot-result');
		expect(text(result)).toContain('1 mod failed to load on the copy');
		expect(text(result)).toContain('loader on the copy had not finished');
	});

	it('applies only after the confirmation that names what happens', async () => {
		daemon.on('POST', '/instances/inst-a/update-test/apply', () =>
			Response.json(job({ kind: 'update_apply' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'update_apply' })));
		await open(
			admin,
			report({ copy_state: 'stopped' }),
			instance({ modded: true, state: 'running' })
		);

		await click(await screen.findByRole('button', { name: 'Apply to inst-a' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('The server is stopped, with its world saved.');
		expect(text(dialog)).toContain('The server is started again.');
		expect(text(dialog)).toContain(
			"The world, mods and settings are saved, then the copy's changes are installed: the game build and 1 mod update."
		);
		expect(text(dialog)).toContain('The copy is deleted.');
		expect(daemon.requests('POST', '/instances/inst-a/update-test/apply')).toHaveLength(0);

		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a' }
		});
		await click(within(dialog).getByRole('button', { name: 'Apply' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/update-test/apply')).toHaveLength(1)
		);
	});

	it.each([
		{ held: false, game: true, warned: true },
		{ held: true, game: true, warned: false },
		{ held: false, game: false, warned: false }
	])('warns of losing the only copy of the game: $warned', async ({ held, game, warned }) => {
		const previews = () => daemon.requests('GET', '/instances/inst-a/update-preview');
		daemon.on('GET', '/instances/inst-a/update-preview', () =>
			Response.json({ kept: [], removed: [], removed_known: held })
		);
		await open(admin, report({ copy_state: 'stopped', game_newer: game }));
		await click(await screen.findByRole('button', { name: 'Apply to inst-a' }));
		const dialog = await screen.findByRole('dialog');
		await vi.waitFor(() => expect(previews()).toHaveLength(game ? 1 : 0));
		if (warned) {
			await within(dialog).findByTestId('last-copy');
			return;
		}
		await tick();
		expect(within(dialog).queryByTestId('last-copy')).toBeNull();
	});

	it('repeats what speaks against the test before it is applied', async () => {
		await open(
			admin,
			report({ copy_state: 'stopped', result: 'failed', problems: ['1 failed: Broken'] })
		);

		await click(await screen.findByRole('button', { name: 'Apply to inst-a' }));
		expect(text(await screen.findByRole('dialog'))).toContain(
			'The test did not pass: 1 failed: Broken.'
		);
	});

	it('does not say the server is stopped when the apply has nothing to install', async () => {
		await open(
			admin,
			report({
				copy_state: 'stopped',
				copy_build_id: '21981590',
				game_newer: false,
				mod_changes: []
			}),
			instance({ modded: true, state: 'running' })
		);

		await click(await screen.findByRole('button', { name: 'Apply to inst-a' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).not.toContain('The server is stopped');
		expect(text(dialog)).not.toContain('game build');
		expect(text(dialog)).toContain('The copy is deleted.');
	});

	it('discards the copy with its world, once it is stopped', async () => {
		daemon.on('DELETE', '/instances/copy-1', () =>
			Response.json(job({ kind: 'delete' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'delete' })));
		await open(admin, report({ copy_state: 'stopped' }));

		await click(await screen.findByRole('button', { name: 'Discard the copy' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a update test' }
		});
		await click(within(dialog).getByRole('button', { name: 'Discard' }));

		await vi.waitFor(() => expect(daemon.requests('DELETE', '/instances/copy-1')).toHaveLength(1));
		expect(daemon.requests('DELETE', '/instances/copy-1')[0].query.get('keep_worlds')).toBe(
			'false'
		);
	});

	it('asks for the running copy to be stopped before it can be discarded', async () => {
		await open(admin, report({ copy_state: 'running' }));

		expect(await screen.findByRole('button', { name: 'Stop the copy' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Discard the copy' })).toBeNull();
	});

	// A test that failed or was cancelled may have left the copy with part of the update.
	it('holds apply back until the copy is ready and its test ran to the end', async () => {
		await open(
			admin,
			report({
				copy_state: 'stopped',
				applicable: false,
				apply_blocker: 'the copy is not ready: its test did not run to the end'
			}),
			instance({ modded: true })
		);

		const apply = (await screen.findByRole('button', {
			name: 'Apply to inst-a'
		})) as HTMLButtonElement;
		expect(apply.disabled).toBe(true);
		expect(screen.getByText(/its test did not run to the end/)).toBeTruthy();
	});

	it('keeps the choices made when the server changes state', async () => {
		daemon.on('GET', '/instances/inst-a/update-test', () => Response.json({ test: null }));
		session.permissions = permissions('inst-a', admin);
		const view = render(UpdateTestCard, { instance: instance({ modded: true }) });
		await choose();
		const game = (await screen.findByLabelText(/New game build/)) as HTMLInputElement;
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/update-test')).toHaveLength(1)
		);

		await click(game);
		expect(game.checked).toBe(false);
		await view.rerender({ instance: instance({ modded: true, state: 'running' }) });
		await tick();

		expect(game.checked).toBe(false);
		expect(daemon.requests('GET', '/instances/inst-a/update-test')).toHaveLength(1);
	});

	it('asks for the changelog of the registry the copy took the mod from', async () => {
		daemon.on('GET', '/instances/inst-a/mods/Author-Mod/changelog', () =>
			Response.json({ version: '1.1.0', text: 'fixes', truncated: false, registry_url: '' })
		);
		await open(
			admin,
			report({
				mod_changes: [{ full_name: 'Author-Mod', from: '1.0.0', to: '1.1.0', source: 'hexium' }]
			})
		);

		await click(await screen.findByText('Changelog'));

		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/mods/Author-Mod/changelog')).toHaveLength(1)
		);
		expect(
			daemon.requests('GET', '/instances/inst-a/mods/Author-Mod/changelog')[0].query.get('source')
		).toBe('hexium');
	});

	it('follows a test that is still running after a reload', async () => {
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({
				items: [job({ job_id: 'job-7', kind: 'update_test', status: 'running' })],
				next_cursor: null
			})
		);
		daemon.on('GET', '/jobs/job-7', () =>
			Response.json(job({ job_id: 'job-7', kind: 'update_test', message: 'copying the server' }))
		);
		await open(admin, null);

		expect(await screen.findByText(/copying the server/i)).toBeTruthy();
	});

	it('tells a test copy where it came from instead of offering its own test', async () => {
		daemon.on('GET', '/instances/copy-1/update-test', () => Response.json({ test: null }));
		session.permissions = permissions('copy-1', admin);
		render(UpdateTestCard, {
			instance: instance({ id: 'copy-1', modded: true, test_of: 'inst-a' })
		});

		expect(await screen.findByText('This is a copy made to test an update')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Test on a copy' })).toBeNull();
		expect(daemon.requests('GET', '/instances/copy-1/update-test')).toHaveLength(0);
	});
});
