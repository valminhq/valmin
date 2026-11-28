import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CacheInventory, Leftover } from '#lib/api/admin.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, envelope, job, permissions } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import Page from './+page.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const GiB = 1024 ** 3;

const inventory: CacheInventory = {
	items: [
		{
			kind: 'game_build',
			name: '21981590',
			registry: null,
			size_bytes: GiB,
			reclaimable_bytes: 0,
			in_use: true,
			prunable: false,
			servers: [{ id: 'inst-a', name: 'Viking World' }],
			setups: 0,
			prunable_at: null
		},
		{
			kind: 'mod_archive',
			name: 'Old-Mod-1.0.0',
			registry: 'thunderstore',
			size_bytes: 2 * 1024 ** 2,
			reclaimable_bytes: 2 * 1024 ** 2,
			in_use: false,
			prunable: true,
			servers: [],
			setups: 0,
			prunable_at: '2026-11-24T10:00:00Z'
		}
	],
	next_cursor: null,
	total: null,
	summary: [
		{ kind: 'mod_archive', count: 1, size_bytes: 2 * 1024 ** 2, reclaimable_bytes: 2 * 1024 ** 2 },
		{ kind: 'game_build', count: 1, size_bytes: GiB, reclaimable_bytes: 0 },
		{ kind: 'setup_blob', count: 0, size_bytes: 0, reclaimable_bytes: 0 },
		{ kind: 'partial_download', count: 0, size_bytes: 0, reclaimable_bytes: 0 }
	],
	grace_seconds: 3600
};

const leftover: Leftover = {
	instance_id: 'gone',
	name: 'Old friends',
	deleted_at: '2026-11-20T10:00:00Z',
	worlds: ['Dvalin'],
	worlds_bytes: 3 * 1024 ** 2,
	backups: 2,
	backups_bytes: 5 * 1024 ** 2,
	size_bytes: 8 * 1024 ** 2
};

let daemon: FakeDaemon;

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	daemon.on('GET', '/admin/cache', () => Response.json(inventory));
	daemon.on('GET', '/admin/leftovers', () => Response.json({ items: [] }));
	daemon.on('POST', '/admin/cache/prune', () =>
		Response.json(job({ kind: 'cache_prune' }), { status: 202 })
	);
	daemon.on('GET', '/jobs/job-1', () =>
		Response.json(job({ kind: 'cache_prune', status: 'succeeded', message: 'freed 2.0 MiB' }))
	);
});

afterEach(() => {
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the cache screen', () => {
	it('shows nothing and asks nothing without panel.settings', () => {
		session.permissions = permissions('', [], [actions.create]);
		render(Page);
		expect(screen.queryByRole('button', { name: /Prune cache/ })).toBeNull();
		expect(daemon.requests('GET', '/admin/cache')).toEqual([]);
	});

	it('lists unused items first and everything on request', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		render(Page);

		expect(await screen.findByText(/Pruning now frees 2\.0 MiB/)).toBeTruthy();
		expect(screen.getByText('Old-Mod-1.0.0')).toBeTruthy();
		expect(screen.getByText(/Unused, frees 2\.0 MiB/)).toBeTruthy();
		expect(screen.queryByText(/Used by Viking World/)).toBeNull();

		await click(screen.getByRole('switch', { name: 'Only unused items' }));
		expect(await screen.findByText(/Used by Viking World/)).toBeTruthy();
	});

	it('prunes as a job after a confirmation and reads the cache again', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		render(Page);

		await click(await screen.findByRole('button', { name: /Prune cache/ }));
		expect(daemon.requests('POST', '/admin/cache/prune')).toEqual([]);
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Prune cache' })
		);

		expect(await screen.findByText(/freed 2\.0 MiB/i)).toBeTruthy();
		expect(daemon.requests('POST', '/admin/cache/prune')).toHaveLength(1);
		await vi.waitFor(() => expect(daemon.requests('GET', '/admin/cache').length).toBe(2));
	});

	it('lists what deleted servers left when the cache inventory fails', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		daemon.on('GET', '/admin/cache', () => envelope(500, 'internal', 'Something went wrong.'));
		daemon.on('GET', '/admin/leftovers', () => Response.json({ items: [leftover] }));
		render(Page);

		expect(await screen.findByText('Old friends')).toBeTruthy();
		expect(screen.queryByRole('button', { name: /Prune cache/ })).toBeNull();
	});

	it('names only what a leftover has in the delete dialog', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		const bare = { ...leftover, worlds: [], worlds_bytes: 0, backups: 0, backups_bytes: 0 };
		daemon.on('GET', '/admin/leftovers', () => Response.json({ items: [bare] }));
		render(Page);

		await click(await screen.findByRole('button', { name: 'Delete what Old friends left' }));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('This removes its data directory from disk');
		expect(dialog.textContent).not.toContain('0 backup');
	});

	it('deletes what a deleted server left only after its name is typed back', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		let items = [leftover];
		daemon.on('GET', '/admin/leftovers', () => Response.json({ items }));
		daemon.on('DELETE', '/admin/leftovers/gone', () => {
			items = [];
			return new Response(null, { status: 204 });
		});
		render(Page);

		expect(await screen.findByText('Old friends')).toBeTruthy();
		expect(screen.getByText('Dvalin')).toBeTruthy();
		await click(screen.getByRole('button', { name: 'Delete what Old friends left' }));
		const dialog = await screen.findByRole('dialog');
		const confirm = within(dialog).getByRole('button', { name: 'Delete' });
		await click(confirm);
		expect(daemon.requests('DELETE', '/admin/leftovers/gone')).toEqual([]);

		await fireEvent.input(within(dialog).getByLabelText(/Type Old friends to confirm/), {
			target: { value: 'Old friends' }
		});
		await click(confirm);
		await vi.waitFor(() =>
			expect(daemon.requests('DELETE', '/admin/leftovers/gone')).toHaveLength(1)
		);
		await vi.waitFor(() => expect(screen.queryByText('Old friends')).toBeNull());
	});
});
