import { fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { actions, type Instance } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, instance, job, permissions } from '#lib/testing/daemon.js';
import { click, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a/clone') }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;

async function open(held: string[], row: Instance = instance()) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(row));
	daemon.on('GET', '/instances', () => Response.json({ items: [], next_cursor: null }));
	daemon.on('GET', '/me/permissions', () => Response.json(permissions('inst-a', held)));
	session.permissions = permissions('inst-a', held);
	render(Page);
	await vi.waitFor(() => expect(daemon.requests('GET', '/instances/inst-a')).toHaveLength(1));
}

const cloneButton = () => screen.getByRole('button', { name: 'Clone server' }) as HTMLButtonElement;

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	vi.mocked(goto).mockClear();
});

afterEach(() => {
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the clone screen', () => {
	it('is closed to a member without instance.clone', async () => {
		await open([actions.view]);
		expect(screen.getByText("You don't have permission to clone servers.")).toBeTruthy();
	});

	// A clone copies a world at rest, so a running source is stopped for it.
	it('stops a running source, clones it and opens the copy by its name', async () => {
		await open(
			[actions.view, actions.clone, actions.stop, actions.start],
			instance({ state: 'running' })
		);
		daemon.on('POST', '/instances/inst-a/clone', () =>
			Response.json(job({ kind: 'stop_and_clone', instance_id: 'inst-a' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'stop_and_clone', instance_id: 'inst-a' }))
		);
		daemon.on('GET', '/instances', () =>
			Response.json({
				items: [instance(), instance({ id: 'inst-b', name: 'inst-a copy' })],
				next_cursor: null
			})
		);

		expect(await screen.findByText('inst-a is stopped for the copy')).toBeTruthy();
		const stopAndClone = screen.getByRole('button', {
			name: 'Stop and clone'
		}) as HTMLButtonElement;
		expect(stopAndClone.disabled).toBe(false);
		await click(stopAndClone);

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/clone')[0]?.body).toEqual({
				name: 'inst-a copy',
				stop: true,
				start: true
			})
		);
		expect(await screen.findByText(/inst-a is stopped and copied at rest/)).toBeTruthy();
		socket.push('job.job-1', {
			type: 'job',
			id: 'job-1',
			kind: 'stop_and_clone',
			status: 'succeeded',
			progress: 100,
			message: 'All steps done'
		});
		await vi.waitFor(() => expect(goto).toHaveBeenCalledWith('/instances/inst-b'));
	});

	it('says what is copied, what is fresh, and what stays separate', async () => {
		await open([actions.view, actions.clone]);
		await screen.findByLabelText('New panel name');
		const page = text(document.body);
		expect(page).toContain(
			'The world, installed game build, mods, settings files, launch settings, and game password.'
		);
		expect(page).toContain('its own ports, identity, data directories, and stopped container');
		expect(page).toContain('Users, access grants, and the source backup catalogue are not copied.');
	});

	// The copy exists once the daemon's job says so, and the page then goes to it.
	it('clones under the name given and follows the job to the new server', async () => {
		await open([actions.view, actions.clone]);
		daemon.on('POST', '/instances/inst-a/clone', () =>
			Response.json(job({ instance_id: 'inst-b' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ instance_id: 'inst-b', message: 'Copying the world' }))
		);

		const name = (await screen.findByLabelText('New panel name')) as HTMLInputElement;
		expect(name.value, 'a name is suggested').toBe('inst-a copy');
		await fireEvent.input(name, { target: { value: '  friday-test  ' } });
		await click(cloneButton());

		expect(await screen.findByText(/Copying the world/)).toBeTruthy();
		expect(daemon.requests('POST', '/instances/inst-a/clone')[0].body).toEqual({
			name: 'friday-test'
		});
		expect(goto).not.toHaveBeenCalled();

		socket.push('job.job-1', {
			type: 'job',
			id: 'job-1',
			kind: 'clone',
			status: 'succeeded',
			progress: 100,
			message: 'Done'
		});
		await vi.waitFor(() => expect(goto).toHaveBeenCalledWith('/instances/inst-b'));
	});

	it('offers the copy when only the restart of the source failed', async () => {
		await open(
			[actions.view, actions.clone, actions.stop, actions.start],
			instance({ state: 'running' })
		);
		daemon.on('POST', '/instances/inst-a/clone', () =>
			Response.json(job({ kind: 'stop_and_clone', instance_id: 'inst-a' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(
				job({
					kind: 'stop_and_clone',
					instance_id: 'inst-a',
					status: 'failed',
					error: 'start failed'
				})
			)
		);
		daemon.on('GET', '/instances', () =>
			Response.json({
				items: [instance(), instance({ id: 'inst-b', name: 'inst-a copy' })],
				next_cursor: null
			})
		);

		await click(await screen.findByRole('button', { name: 'Stop and clone' }));
		const link = (await screen.findByText('Open inst-a copy')) as HTMLAnchorElement;
		expect(link.getAttribute('href')).toBe('/instances/inst-b');
		expect(goto).not.toHaveBeenCalled();
	});

	it('stays on the job when the clone fails', async () => {
		await open([actions.view, actions.clone]);
		daemon.on('POST', '/instances/inst-a/clone', () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ status: 'failed', instance_id: 'inst-b', error: 'No port range left.' }))
		);

		await screen.findByLabelText('New panel name');
		await click(cloneButton());
		expect(await screen.findByText('No port range left.')).toBeTruthy();
		// Leaving starts by re-reading the list and the grants, synchronously with the job's
		// end; neither having been asked for is the page staying put, not a race.
		expect(daemon.requests('GET', '/instances')).toHaveLength(0);
		expect(daemon.requests('GET', '/me/permissions')).toHaveLength(0);
		expect(goto).not.toHaveBeenCalled();
	});
});
