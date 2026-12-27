import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { actions, type InstanceState } from '#lib/api/instances.js';
import { instance, job } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { socket } from '#lib/testing/socket.js';
import { click } from '#lib/testing/interact.js';

import { playerWaits } from '#lib/state/player-waits.svelte.js';
import ServerControls from './server-controls.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();
const all = [actions.start, actions.stop, actions.restart];
const accepted = () => Response.json({ job_id: 'job-1' }, { status: 202 });
const playing = (players: number | null) => () =>
	Response.json({ available: true, players, ts: null, cpu_pct: null, mem_bytes: null });

afterEach(() => {
	for (const id of Object.keys(playerWaits)) delete playerWaits[id];
});

function show(state: InstanceState, allowed: string[] = all) {
	const onfailure = vi.fn();
	render(ServerControls, {
		props: { instance: instance({ id: 'inst-a', name: 'Live', state }), allowed, onfailure }
	});
	return onfailure;
}

/** Answers a plain start with the refusal of a world the game cannot read, and a confirmed one with a
 * job. */
function refuseStart(details: Record<string, unknown> = {}) {
	daemon.on('POST', '/instances/inst-a/start', (sent) =>
		sent.body
			? accepted()
			: Response.json(
					{
						error: {
							code: 'world_too_new',
							message: 'This world was saved by a newer Valheim.',
							request_id: 'req-test',
							details: {
								world_version: 42,
								reads_up_to: 37,
								game_version: '0.221.12',
								world_game_version: null,
								backup: { id: 'bk-1', created_at: '2026-09-20T12:00:00Z' },
								...details
							}
						}
					},
					{ status: 409 }
				)
	);
}
const starts = () => daemon.requests('POST', '/instances/inst-a/start');

describe('the server controls', () => {
	it('lets an administrator start a world the game cannot read, once confirmed', async () => {
		refuseStart();
		const onfailure = show('stopped', [...all, actions.gameUpdate, actions.backupsRestore]);

		await click(screen.getByRole('button', { name: 'Start' }));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('world version 42');
		expect(within(dialog).getByRole('link', { name: /^Restore the backup from/ })).toBeTruthy();
		expect(onfailure).not.toHaveBeenCalledWith(expect.anything());
		expect(starts()).toHaveLength(1);

		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'Live' }
		});
		await click(within(dialog).getByRole('button', { name: 'Start anyway' }));
		await vi.waitFor(() => expect(starts()).toHaveLength(2));
		expect(starts()[1].body).toEqual({ allow_new_world: true, back_up_first: true });
	});

	it.each(['failed', 'succeeded'] as const)(
		'shows the backup before a confirmed start, and its outcome when it %s',
		async (status) => {
			refuseStart();
			daemon.on('GET', '/jobs/job-1', () =>
				Response.json(job({ kind: 'chain', status: 'running' }))
			);
			const onfailure = show('stopped', [...all, actions.gameUpdate]);
			await click(screen.getByRole('button', { name: 'Start' }));
			const dialog = await screen.findByRole('dialog');
			await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
				target: { value: 'Live' }
			});
			await click(within(dialog).getByRole('button', { name: 'Start anyway' }));

			await screen.findByText('Backing up, then starting…');
			expect(screen.queryByRole('button', { name: 'Start' })).toBeNull();

			const error = status === 'failed' ? 'step 1 of 2 (backup) failed: disk full' : undefined;
			daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'chain', status, error })));
			socket.push({ type: 'job', id: 'job-1', kind: 'chain', status, progress: 0, message: '' });

			await vi.waitFor(() => expect(screen.queryByText('Backing up, then starting…')).toBeNull());
			const reported = onfailure.mock.calls.map(([err]) => err).filter((err) => err !== null);
			expect(reported).toEqual(error ? [expect.objectContaining({ message: error })] : []);
		}
	);

	it('sends anyone else to an administrator', async () => {
		refuseStart({ backup: null });
		show('stopped');

		await click(screen.getByRole('button', { name: 'Start' }));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Ask an administrator to start it anyway.');
		expect(within(dialog).queryByRole('button', { name: 'Start anyway' })).toBeNull();
		expect(within(dialog).queryByRole('link')).toBeNull();
	});

	it('reports any other failure to start, and one it cannot read', async () => {
		refuseStart({ world_version: undefined });
		const onfailure = show('stopped', [...all, actions.gameUpdate]);

		await click(screen.getByRole('button', { name: 'Start' }));
		await vi.waitFor(() =>
			expect(onfailure).toHaveBeenLastCalledWith(expect.objectContaining({ code: 'world_too_new' }))
		);
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it('renders nothing for a viewer', () => {
		show('running', []);
		expect(screen.queryByRole('group', { name: 'Controls for Live' })).toBeNull();
	});

	it('offers only Start on a stopped server, and starts without asking', async () => {
		daemon.on('POST', '/instances/inst-a/start', accepted);
		show('stopped');
		expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull();

		await click(screen.getByRole('button', { name: 'Start' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/start')).toHaveLength(1)
		);
	});

	it('asks before stopping a running server', async () => {
		daemon.on('POST', '/instances/inst-a/stop', accepted);
		show('running');
		expect(screen.queryByRole('button', { name: 'Start' })).toBeNull();

		await click(screen.getByRole('button', { name: 'Stop' }));
		expect(daemon.requests('POST', '/instances/inst-a/stop')).toHaveLength(0);

		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Stop Live?');
		await click(within(dialog).getByRole('button', { name: 'Stop' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/stop')).toHaveLength(1)
		);
	});

	it('offers to wait while players are connected, and the wait can be cancelled', async () => {
		daemon.on('GET', '/instances/inst-a/stats', playing(2));
		daemon.on('POST', '/instances/inst-a/restart', accepted);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'chain', status: 'running' })));
		daemon.on('POST', '/jobs/job-1/cancel', () => new Response(null, { status: 204 }));
		show('running', [...all, actions.statsRead]);

		await click(screen.getByRole('button', { name: 'Restart' }));
		const dialog = await screen.findByRole('dialog');
		const wait = within(dialog).getByRole('switch', {
			name: 'Wait until no players are connected'
		});
		await vi.waitFor(() => expect(wait.getAttribute('aria-checked')).toBe('true'));
		expect(dialog.textContent).toContain('once every player has left, or after 5 minutes');
		await click(within(dialog).getByRole('button', { name: 'Restart' }));

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/restart')[0]?.body).toEqual({
				wait_minutes: 5
			})
		);
		await screen.findByText('Waiting for players to leave…');
		expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull();
		await click(screen.getByRole('button', { name: 'Cancel' }));
		await vi.waitFor(() => expect(daemon.requests('POST', '/jobs/job-1/cancel')).toHaveLength(1));
	});

	// The stop or restart runs only after the wait, so its failure reaches the owner then.
	it('reports a step that fails after the wait', async () => {
		daemon.on('GET', '/instances/inst-a/stats', playing(1));
		daemon.on('POST', '/instances/inst-a/restart', accepted);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'chain', status: 'failed', error: 'step 3 of 3 (restart) failed' }))
		);
		const onfailure = show('running', [...all, actions.statsRead]);

		await click(screen.getByRole('button', { name: 'Restart' }));
		const dialog = await screen.findByRole('dialog');
		const wait = within(dialog).getByRole('switch', {
			name: 'Wait until no players are connected'
		});
		await vi.waitFor(() => expect(wait.getAttribute('aria-checked')).toBe('true'));
		await click(within(dialog).getByRole('button', { name: 'Restart' }));

		await vi.waitFor(() =>
			expect(onfailure).toHaveBeenLastCalledWith(
				expect.objectContaining({ message: 'step 3 of 3 (restart) failed' })
			)
		);
		expect(screen.queryByText('Waiting for players to leave…')).toBeNull();
	});

	it.each([
		['nobody is playing', 0],
		['the count is unknown', null]
	])('restarts at once by default when %s', async (_name, players) => {
		daemon.on('GET', '/instances/inst-a/stats', playing(players));
		daemon.on('POST', '/instances/inst-a/restart', accepted);
		show('running', [...all, actions.statsRead]);

		await click(screen.getByRole('button', { name: 'Restart' }));
		const dialog = await screen.findByRole('dialog');
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/stats')).toHaveLength(1)
		);
		const wait = within(dialog).getByRole('switch', {
			name: 'Wait until no players are connected'
		});
		expect(wait.getAttribute('aria-checked')).toBe('false');
		await click(within(dialog).getByRole('button', { name: 'Restart' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/restart')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/restart')[0].body).toBeUndefined();
		expect(screen.queryByText('Waiting for players to leave…')).toBeNull();
	});

	it('reports a refused request to its owner', async () => {
		daemon.on('POST', '/instances/inst-a/start', () =>
			Response.json({ error: { code: 'conflict', message: 'busy' } }, { status: 409 })
		);
		const onfailure = show('stopped');
		await click(screen.getByRole('button', { name: 'Start' }));
		await vi.waitFor(() => expect(onfailure).toHaveBeenCalledTimes(2));
		expect(onfailure.mock.calls[0][0]).toBeNull();
		expect(onfailure.mock.calls[1][0]).toBeTruthy();
	});
});
