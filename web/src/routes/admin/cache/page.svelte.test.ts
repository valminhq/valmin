import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { CacheEntry, CacheInventory, Leftover } from '#lib/api/admin.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, job, permissions } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, text } from '#lib/testing/interact.js';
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
			prunable_at: null,
			game_version: '1.0.32',
			held_for: [],
			versions: [],
			deletable_at: null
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
			prunable_at: '2026-11-24T10:00:00Z',
			game_version: null,
			held_for: [],
			versions: [],
			deletable_at: null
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

/** An old game build nothing keeps, with fields overridden. */
function game(overrides: Partial<CacheEntry> = {}): CacheEntry {
	return {
		...inventory.items[0],
		game_version: '1.0.21',
		reclaimable_bytes: GiB,
		in_use: false,
		prunable: true,
		servers: [],
		prunable_at: '2026-11-24T10:00:00Z',
		deletable_at: '2026-11-24T10:00:00Z',
		...overrides
	};
}

const daemon = useDaemon();

beforeEach(() => {
	daemon.on('GET', '/admin/cache', () => Response.json(inventory));
	daemon.on('GET', '/admin/leftovers', () => Response.json({ items: [] }));
	daemon.on('POST', '/admin/cache/prune', () =>
		Response.json(job({ kind: 'cache_prune' }), { status: 202 })
	);
	daemon.on('GET', '/jobs/job-1', () =>
		Response.json(job({ kind: 'cache_prune', status: 'succeeded', message: 'freed 2.0 MiB' }))
	);
});

describe('the cache screen', () => {
	it('lists unused items first and everything on request', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		render(Page);

		expect(await screen.findByText(/Pruning now frees 2\.0 MiB/)).toBeTruthy();
		expect(screen.getByText('Old-Mod-1.0.0')).toBeTruthy();
		expect(screen.getByText(/Unused, frees 2\.0 MiB/)).toBeTruthy();
		expect(screen.queryByText(/Used by Viking World/)).toBeNull();

		await click(screen.getByRole('switch', { name: 'Only unused items' }));
		expect(await screen.findByText(/Used by Viking World/)).toBeTruthy();
		expect(screen.getByText('Valheim 1.0.32 (build 21981590)')).toBeTruthy();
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
		await vi.waitFor(() => expect(daemon.requests('GET', '/admin/cache').length).toBe(3));
	});

	it('says which server an older game is kept for, also beside the one that runs it', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		const world = { id: 'inst-a', name: 'Viking World' };
		const asgard = { id: 'inst-b', name: 'Asgard' };
		daemon.on('GET', '/admin/cache', () =>
			Response.json({
				...inventory,
				items: [
					game({ name: '1', in_use: true, prunable: false, held_for: [world, asgard] }),
					game({
						name: '2',
						in_use: true,
						prunable: false,
						servers: [world],
						held_for: [asgard],
						deletable_at: null
					})
				]
			})
		);
		render(Page);
		await click(await screen.findByRole('switch', { name: 'Only unused items' }));
		expect(screen.getByText('Kept as an older game of Viking World, Asgard')).toBeTruthy();
		expect(screen.getByText('Used by Viking World; kept as an older game of Asgard')).toBeTruthy();
	});

	it('names the kept version a game is kept for, unless its server runs that game', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		const world = { id: 'inst-a', name: 'Viking World' };
		const version = { id: 's1', name: 'Working setup', server: world };
		const other = { ...version, id: 's2', name: 'Another', kept: false };
		daemon.on('GET', '/admin/cache', () =>
			Response.json({
				...inventory,
				items: [
					game({
						name: '1',
						in_use: true,
						prunable: false,
						held_for: [world],
						versions: [{ ...version, kept: true }, other]
					}),
					game({
						name: '2',
						in_use: true,
						prunable: false,
						servers: [world],
						versions: [{ ...version, kept: true }]
					})
				]
			})
		);
		render(Page);
		await click(await screen.findByRole('switch', { name: 'Only unused items' }));
		expect(
			screen.getByText('Kept with “Working setup” (Viking World), which is marked Kept')
		).toBeTruthy();
		expect(screen.getByText('Used by Viking World')).toBeTruthy();
	});

	it('names each old game a prune deletes for good, and the versions that lose it', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		const server = { id: 'inst-a', name: 'Viking World' };
		const versions = ['Working setup', 'Two', 'Three', 'Four', 'Five'].map((name) => ({
			id: name,
			name,
			server,
			kept: false
		}));
		const kept = game({ name: '21981591', game_version: '1.0.32', in_use: true, prunable: false });
		const show = (items: CacheEntry[]) =>
			daemon.on('GET', '/admin/cache', () => Response.json({ ...inventory, items }));
		const dialog = async () => {
			await click(await screen.findByRole('button', { name: /Prune cache/ }));
			return text(await screen.findByRole('dialog'));
		};

		show([game({ versions }), game({ name: '20000000', game_version: null }), kept]);
		render(Page);
		const lost = await dialog();
		expect(lost).toContain('These game versions go too.');
		expect(lost).toContain(
			'Valheim 1.0.21 (build 21981590), which these saved versions were made on: ' +
				'“Working setup” (Viking World), “Two” (Viking World), “Three” (Viking World), 2 more'
		);
		expect(lost).toContain('build 20000000');
		expect(lost).not.toContain('1.0.32');
		cleanup();

		show([inventory.items[1], kept]);
		render(Page);
		expect(await dialog()).not.toContain('These game versions go too.');
	});

	it('names what a prune deletes now, not when the page was opened', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		const recent = game({ prunable: false, reclaimable_bytes: 0 });
		let items: CacheEntry[] = [inventory.items[1], recent];
		daemon.on('GET', '/admin/cache', () => Response.json({ ...inventory, items }));
		render(Page);
		const button = await screen.findByRole('button', { name: /Prune cache/ });

		items = [inventory.items[1], game()];
		await click(button);
		expect(text(await screen.findByRole('dialog'))).toContain('Valheim 1.0.21 (build 21981590)');
	});

	it('opens no confirmation when nothing can go any more or the cache cannot be read', async () => {
		session.permissions = permissions('', [], [actions.panelSettings]);
		render(Page);
		const button = await screen.findByRole('button', { name: /Prune cache/ });

		daemon.on('GET', '/admin/cache', () => envelope(500, 'internal', 'Something went wrong.'));
		await click(button);
		expect(await screen.findByText('Something went wrong.')).toBeTruthy();
		expect(screen.queryByRole('dialog')).toBeNull();

		daemon.on('GET', '/admin/cache', () =>
			Response.json({
				...inventory,
				items: [inventory.items[0]],
				summary: inventory.summary.map((s) => ({ ...s, reclaimable_bytes: 0 }))
			})
		);
		await click(button);
		expect(await screen.findByText(/Nothing to free/)).toBeTruthy();
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it('deletes one older game after saying who needs it', async () => {
		const midgard = { id: 'inst-a', name: 'Midgard' };
		const old = game({ name: '100', in_use: true, prunable: false, prunable_at: null });
		const serve = (more: Partial<CacheEntry>) =>
			daemon.on('GET', '/admin/cache', () =>
				Response.json({ ...inventory, items: [...inventory.items, { ...old, ...more }] })
			);
		serve({});
		render(Page);
		const remove = await screen.findByRole('button', { name: 'Delete Valheim 1.0.21 (build 100)' });
		expect(screen.getAllByText(/build 100/), 'listed on its own card only').toHaveLength(1);
		serve({
			held_for: [midgard],
			versions: [{ id: 'v', name: 'Before updating', server: midgard, kept: false }]
		});
		await click(remove);
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('This frees 1.0 GiB.');
		expect(text(dialog)).toContain('an older one cannot be downloaded again.');
		expect(text(dialog)).toContain('Kept as an older game of Midgard.');
		expect(text(dialog)).toContain('lose their game: “Before updating” (Midgard).');
		expect(daemon.requests('POST', '/admin/cache/prune')).toHaveLength(0);
		await click(within(dialog).getByRole('button', { name: 'Delete' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/admin/cache/prune').map((r) => r.body)).toEqual([
				{ builds: ['100'] }
			])
		);
	});

	it.each([
		{
			now: 'run by a server',
			change: { deletable_at: null, servers: [{ id: 'a', name: 'Midgard' }] }
		},
		{ now: 'just used', change: { deletable_at: new Date(Date.now() + 60_000).toISOString() } }
	])('opens no delete confirmation for a game that is $now', async ({ change }) => {
		const serve = (more: Partial<CacheEntry>) =>
			daemon.on('GET', '/admin/cache', () =>
				Response.json({ ...inventory, items: [game({ name: '100', ...more })] })
			);
		serve({});
		render(Page);
		const remove = () =>
			screen.queryByRole<HTMLButtonElement>('button', {
				name: 'Delete Valheim 1.0.21 (build 100)'
			});
		await vi.waitFor(() => expect(remove()?.disabled).toBe(false));
		serve(change);
		await click(remove()!);
		await vi.waitFor(() => expect(remove()?.disabled).not.toBe(false));
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it('says that nothing else is unused beside an older game', async () => {
		daemon.on('GET', '/admin/cache', () =>
			Response.json({ ...inventory, items: [game({ name: '100' })] })
		);
		render(Page);
		expect(await screen.findByText('Nothing needs it, so Prune cache deletes it')).toBeTruthy();
		expect(screen.getByText('Every other cached item is used.')).toBeTruthy();
		await click(screen.getByRole('switch', { name: 'Only unused items' }));
		expect(await screen.findByText('Nothing else is cached.')).toBeTruthy();
	});

	it('holds the delete of a game used within the last hour', async () => {
		daemon.on('GET', '/admin/cache', () =>
			Response.json({
				...inventory,
				items: [
					game({ name: '100', deletable_at: new Date(Date.now() + 60_000).toISOString() }),
					game({ name: '200' })
				]
			})
		);
		render(Page);
		const remove = (build: string) =>
			screen.findByRole<HTMLButtonElement>('button', {
				name: `Delete Valheim 1.0.21 (build ${build})`
			});
		expect((await remove('100')).disabled).toBe(true);
		expect((await remove('200')).disabled).toBe(false);
		expect(screen.getAllByText(/Recently used, can be deleted after/)).toHaveLength(1);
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
