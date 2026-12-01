import { render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type InstanceState } from '#lib/api/instances.js';
import { FakeDaemon, instance, job } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import { playerWaits } from '#lib/state/player-waits.svelte.js';
import ServerControls from './server-controls.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;
const all = [actions.start, actions.stop, actions.restart];
const accepted = () => Response.json({ job_id: 'job-1' }, { status: 202 });
const playing = (players: number | null) => () =>
	Response.json({ available: true, players, ts: null, cpu_pct: null, mem_bytes: null });

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
});

afterEach(() => {
	for (const id of Object.keys(playerWaits)) delete playerWaits[id];
	socket.reset();
	vi.unstubAllGlobals();
});

function show(state: InstanceState, allowed: string[] = all) {
	const onfailure = vi.fn();
	render(ServerControls, {
		props: { instance: instance({ id: 'inst-a', name: 'Live', state }), allowed, onfailure }
	});
	return onfailure;
}

describe('the server controls', () => {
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
