import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type Instance, type Orphan } from '#lib/api/instances.js';
import type { InboxItem } from '#lib/api/inbox.js';
import type { MyPermissions } from '#lib/api/types.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, instance } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, flush, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import Page from './+page.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

function grants(global: string[], onA: string[] = [actions.view]): MyPermissions {
	return {
		user_id: 'u-test',
		role: 'member',
		allowed_actions: global,
		instances: [{ instance_id: 'inst-a', allowed_actions: onA }]
	};
}

function condition(overrides: Partial<InboxItem> = {}): InboxItem {
	return {
		kind: 'low_disk',
		severity: 'warning',
		instance_id: 'inst-a',
		since_at: '2026-09-24T10:00:00Z',
		...overrides
	};
}

async function open(
	permissions: MyPermissions,
	{
		servers = [instance()],
		conditions = [] as InboxItem[],
		orphaned = [] as Orphan[]
	}: { servers?: Instance[]; conditions?: InboxItem[]; orphaned?: Orphan[] } = {}
) {
	daemon.on('GET', '/instances', () => Response.json({ items: servers, next_cursor: null }));
	daemon.on('GET', '/instances/inbox', () =>
		Response.json({ items: conditions, next_cursor: null })
	);
	daemon.on('GET', '/instances/orphans', () =>
		Response.json({ items: orphaned, next_cursor: null })
	);
	session.permissions = permissions;
	render(Page);
	await screen.findByRole('heading', { name: 'Servers' });
	await vi.waitFor(() => expect(daemon.requests('GET', '/instances/inbox')).toHaveLength(1));
}

/** The card of one server, found by its name link. */
const card = (name: string) => {
	const root = screen.getByRole('link', { name }).closest<HTMLElement>('li');
	if (!root) throw new Error(`no card for ${name}`);
	return root;
};

describe('the server list', () => {
	// What a member may do comes from the actions the daemon sent.
	it('offers a new server only to a holder of instance.create', async () => {
		await open(grants([]));
		await screen.findByRole('link', { name: 'inst-a' });
		expect(screen.queryByRole('link', { name: /New server/ })).toBeNull();
	});

	it('says there are no servers yet, and invites a holder of instance.create to make one', async () => {
		await open(grants([actions.create]), { servers: [] });
		expect(await screen.findByText('No servers yet')).toBeTruthy();
		const links = screen.getAllByRole('link').map((link) => link.getAttribute('href'));
		expect(
			links.filter((href) => href === '/instances/new'),
			'one way to each wizard'
		).toHaveLength(1);
		expect(links.filter((href) => href === '/instances/import')).toHaveLength(1);
	});

	it('says there are no servers yet without a way to create one for anyone else', async () => {
		await open(grants([]), { servers: [] });
		expect(await screen.findByText('No servers yet')).toBeTruthy();
		expect(screen.queryByRole('link', { name: /New/ })).toBeNull();
	});

	it('opens every server from its name, whatever its state and the member may do', async () => {
		await open(grants([]), { servers: [instance({ state: 'stopped' })] });
		const link = await screen.findByRole('link', { name: 'inst-a' });
		expect(link.getAttribute('href')).toBe('/instances/inst-a');
		expect(within(card('inst-a')).getAllByRole('link')).toEqual([link]);
	});

	it('says what an errored or unfinished server needs on its card', async () => {
		await open(grants([]), {
			servers: [
				instance({ state: 'error' }),
				instance({ id: 'inst-b', name: 'inst-b', state: 'created' })
			]
		});
		await screen.findByRole('link', { name: 'inst-a' });
		expect(text(card('inst-a'))).toContain(
			'This server needs a check. Open it to see what went wrong.'
		);
		expect(text(card('inst-b'))).toContain(
			'This server is not set up yet. Open it to finish setup.'
		);
	});

	it('links a holder of instance.create to the wizard', async () => {
		await open(grants([actions.create]));
		expect((await screen.findByRole('link', { name: /New server/ })).getAttribute('href')).toBe(
			'/instances/new'
		);
	});

	it('offers no delete on a server card, which lives in the server settings', async () => {
		await open(grants([], [actions.view, actions.remove]));
		await screen.findByRole('link', { name: 'inst-a' });
		expect(within(card('inst-a')).queryByRole('button', { name: 'Delete' })).toBeNull();
	});

	// The join code is on the card only while the daemon has one, and follows it live.
	it('shows a crossplay join code on the card, and follows it as it changes', async () => {
		await open(grants([]), {
			servers: [instance({ state: 'running', crossplay: true, crossplay_join_code: '111222' })]
		});

		await screen.findByRole('link', { name: 'inst-a' });
		expect(within(card('inst-a')).getByText('111222')).toBeTruthy();
		socket.push({ type: 'join_code', instance: 'inst-a', code: '333444', address_missing: false });
		await vi.waitFor(() => expect(within(card('inst-a')).getByText('333444')).toBeTruthy());
		socket.push({ type: 'join_code', instance: 'inst-a', code: null, address_missing: false });
		await vi.waitFor(() => expect(within(card('inst-a')).queryByText('333444')).toBeNull());
	});

	// The code stays the same while its address goes missing and comes back, so the warning has
	// to follow the message and not the code.
	it('warns about a code logged without an address, and drops the warning live', async () => {
		await open(grants([], [actions.view, actions.restart]), {
			servers: [instance({ state: 'running', crossplay: true, crossplay_join_code: '111222' })]
		});
		await screen.findByText('111222');
		expect(screen.queryByText(/may not work/)).toBeNull();

		const session = { type: 'join_code', instance: 'inst-a', code: '111222' } as const;
		socket.push({ ...session, address_missing: true });
		expect(await screen.findByText(/may not work/)).toBeTruthy();
		expect(screen.getByText('111222')).toBeTruthy();
		socket.push({ ...session, address_missing: false });
		await vi.waitFor(() => expect(screen.queryByText(/may not work/)).toBeNull());
	});
});

// A server's conditions sit on its card, and what has no card sits in one band.
describe('the server list conditions', () => {
	it('puts a server’s conditions on its card and host conditions in the band', async () => {
		await open(grants([]), {
			conditions: [
				condition({ kind: 'low_disk', instance_id: 'inst-a' }),
				condition({ kind: 'stale_backup', instance_id: null, severity: 'critical' })
			]
		});

		await screen.findByRole('link', { name: 'inst-a' });
		const onCard = text(card('inst-a'));
		const outside = text(document.body).replace(onCard, '');
		expect(onCard).toMatch(/disk/i);
		expect(outside).toMatch(/backup/i);
		expect(onCard).not.toMatch(/backup/i);
	});

	it('explains a server’s conditions inside its card', async () => {
		await open(grants([]), {
			conditions: [condition({ kind: 'low_disk', instance_id: 'inst-a' })]
		});

		await screen.findByRole('link', { name: 'inst-a' });
		const server = card('inst-a');
		const toggle = await within(server).findByRole('button', { name: /What this means/ });
		expect(screen.queryByText(/running out of disk space/)).toBeNull();

		await click(toggle);
		expect(toggle.getAttribute('aria-expanded')).toBe('true');
		const explanation = within(server).getByText(/running out of disk space/);
		expect(explanation.closest(`#${toggle.getAttribute('aria-controls')}`)).not.toBeNull();

		await click(toggle);
		expect(screen.queryByText(/running out of disk space/)).toBeNull();
	});

	it('starts a returning condition closed after it cleared', async () => {
		let items = [condition({ kind: 'low_disk', instance_id: 'inst-a' })];
		await open(grants([]), { conditions: items });
		daemon.on('GET', '/instances/inbox', () => Response.json({ items, next_cursor: null }));
		await click(await screen.findByRole('button', { name: /What this means/ }));
		expect(screen.getByText(/running out of disk space/)).toBeTruthy();

		items = [];
		await click(screen.getByRole('button', { name: 'Refresh' }));
		await vi.waitFor(() => {
			expect(screen.queryByRole('button', { name: /What this means/ })).toBeNull();
			expect((screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement).disabled).toBe(
				false
			);
		});

		items = [condition({ kind: 'low_disk', instance_id: 'inst-a' })];
		await click(screen.getByRole('button', { name: 'Refresh' }));
		const toggle = await screen.findByRole('button', { name: /What this means/ });
		expect(toggle.getAttribute('aria-expanded')).toBe('false');
		expect(screen.queryByText(/running out of disk space/)).toBeNull();
	});

	// An attention summary that could not load must not read as a clear one.
	it('says the conditions could not be read, and offers a retry', async () => {
		daemon.on('GET', '/instances/inbox', () => envelope(500, 'internal', 'Broken.'));
		daemon.on('GET', '/instances', () => Response.json({ items: [instance()], next_cursor: null }));
		session.permissions = grants([]);
		render(Page);

		expect(
			await screen.findByText(
				'Conditions could not be read, so this list does not say what needs attention.'
			)
		).toBeTruthy();
		expect(screen.queryByText(/Conditions checked/)).toBeNull();
		daemon.on('GET', '/instances/inbox', () => Response.json({ items: [], next_cursor: null }));
		const retry = screen.getByRole('button', { name: 'Retry' });
		await vi.waitFor(() => expect(retry.hasAttribute('disabled')).toBe(false));
		await click(retry);
		expect(await screen.findByText(/Conditions checked/)).toBeTruthy();
	});
});

describe('refreshing the server list', () => {
	it('re-reads the list and the conditions, and waits while it does', async () => {
		await open(grants([]));
		await screen.findByText(/Conditions checked/);

		let answer!: () => void;
		const answered = new Promise<void>((resolve) => (answer = resolve));
		daemon.on('GET', '/instances/inbox', async () => {
			await answered;
			return Response.json({ items: [condition()], next_cursor: null });
		});
		const refresh = screen.getByRole('button', { name: 'Refresh' });
		await vi.waitFor(() => expect(refresh.hasAttribute('disabled')).toBe(false));
		await click(refresh);

		expect(refresh.hasAttribute('disabled')).toBe(true);
		await vi.waitFor(() => expect(daemon.requests('GET', '/instances/inbox')).toHaveLength(2));
		expect(daemon.requests('GET', '/instances')).toHaveLength(2);
		answer();
		await vi.waitFor(() => expect(refresh.hasAttribute('disabled')).toBe(false));
		expect(text(card('inst-a'))).toMatch(/low disk/);
	});
});

describe('the conditions while the page stays open', () => {
	let visibility: DocumentVisibilityState = 'visible';
	const reads = () => daemon.requests('GET', '/instances/inbox').length;
	const show = (state: DocumentVisibilityState) => {
		visibility = state;
		document.dispatchEvent(new Event('visibilitychange'));
	};

	beforeEach(() => {
		visibility = 'visible';
		Object.defineProperty(document, 'visibilityState', {
			configurable: true,
			get: () => visibility
		});
		vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] });
	});

	afterEach(() => {
		vi.useRealTimers();
		Reflect.deleteProperty(document, 'visibilityState');
	});

	it('are re-read every minute while the page is visible', async () => {
		await open(grants([]));
		daemon.on('GET', '/instances/inbox', () =>
			Response.json({ items: [condition()], next_cursor: null })
		);

		await vi.advanceTimersByTimeAsync(60_000);
		await vi.waitFor(() => expect(text(card('inst-a'))).toMatch(/low disk/));
		expect(reads()).toBe(2);
		expect(daemon.requests('GET', '/instances')).toHaveLength(1);
	});

	it('pause while hidden, and are re-read on return once the last check has aged', async () => {
		await open(grants([]));

		show('hidden');
		await vi.advanceTimersByTimeAsync(90_000);
		expect(reads()).toBe(1);

		show('visible');
		await vi.waitFor(() => expect(reads()).toBe(2));
	});

	it('are not re-read on return while the last check is recent', async () => {
		await open(grants([]));

		show('hidden');
		await vi.advanceTimersByTimeAsync(30_000);
		show('visible');
		await vi.advanceTimersByTimeAsync(0);
		expect(reads()).toBe(1);

		await vi.advanceTimersByTimeAsync(30_000);
		await vi.waitFor(() => expect(reads()).toBe(2));
	});

	// A failed read must not leave the page reading as all-clear.
	it('report a failed periodic read rather than a clear list', async () => {
		await open(grants([]));
		await screen.findByText(/Conditions checked/);
		daemon.on('GET', '/instances/inbox', () => envelope(500, 'internal', 'Broken.'));

		await vi.advanceTimersByTimeAsync(60_000);
		expect(
			await screen.findByText(
				'Conditions could not be read, so this list does not say what needs attention.'
			)
		).toBeTruthy();
		expect(screen.queryByText(/Conditions checked/)).toBeNull();
	});
});

describe('searching the server list', () => {
	const numbered = (count: number) =>
		Array.from({ length: count }, (_, i) => instance({ id: `inst-${i}`, name: `Server ${i}` }));

	it('offers no search or state filter at six servers', async () => {
		await open(grants([]), { servers: numbered(6) });
		await screen.findByRole('link', { name: 'Server 0' });
		expect(screen.queryByLabelText('Search by name')).toBeNull();
		expect(screen.queryByLabelText('State')).toBeNull();
		expect(screen.queryByText(/of 6 servers/)).toBeNull();
	});

	it('searches by name and filters by state above six servers', async () => {
		await open(grants([]), {
			servers: [
				...numbered(5),
				instance({ id: 'inst-keep', name: 'Broken Keep', state: 'error' }),
				instance({ id: 'inst-hall', name: 'Busy Hall', state: 'running' })
			],
			conditions: [condition({ instance_id: 'inst-1' })]
		});
		await screen.findByRole('link', { name: 'Server 0' });
		expect(screen.getByText('7 of 7 servers')).toBeTruthy();

		const search = screen.getByLabelText('Search by name');
		await fireEvent.input(search, { target: { value: 'KEEP' } });
		expect(screen.getByText('1 of 7 servers')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Broken Keep' })).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Server 0' })).toBeNull();

		await fireEvent.input(search, { target: { value: '' } });
		const state = screen.getByLabelText('State');
		await fireEvent.change(state, { target: { value: 'attention' } });
		expect(screen.getByText('2 of 7 servers')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Server 1' })).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Broken Keep' })).toBeTruthy();

		await fireEvent.change(state, { target: { value: 'running' } });
		await fireEvent.input(search, { target: { value: 'server' } });
		expect(screen.getByText('0 of 7 servers')).toBeTruthy();
		expect(screen.getByText('No servers match')).toBeTruthy();

		await click(screen.getByRole('button', { name: 'Clear filters' }));
		expect(screen.getByText('7 of 7 servers')).toBeTruthy();
		expect((search as HTMLInputElement).value).toBe('');
		expect((state as HTMLSelectElement).value).toBe('all');
	});
});

// An orphan has no instance row, so the list is the only place it can appear — and
// only for a holder of instance.adopt, who is the only one who can act on it.
describe('the unclaimed containers', () => {
	const orphan: Orphan = {
		container_id: 'c0ffee',
		name: 'valmin-old-server',
		instance_id: 'old-server',
		base_port: 2470,
		running: false
	};

	it('are not looked for without instance.adopt', async () => {
		await open(grants([actions.create]), { orphaned: [orphan] });
		expect(daemon.requests('GET', '/instances/orphans')).toHaveLength(0);
		expect(screen.queryByText(/not claimed by any server/)).toBeNull();
	});

	it('are listed with a way to recover each one', async () => {
		await open(grants([actions.adopt]), { orphaned: [orphan] });

		expect(await screen.findByText(/1 container is not claimed by any server/)).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Review and recover' }).getAttribute('href')).toBe(
			'/instances/adopt/c0ffee'
		);
	});

	// A stopped container holds no port, so a new server can take its range and block its recovery.
	it('say which server holds the same ports', async () => {
		await open(grants([actions.adopt]), {
			orphaned: [orphan],
			servers: [instance({ name: 'Shots demo', base_port: 2470 })]
		});

		expect(await screen.findByText(/same ports as Shots demo/)).toBeTruthy();
	});

	// No orphans and no answer are different facts.
	it('say the scan failed rather than that there are none', async () => {
		daemon.on('GET', '/instances/orphans', () => envelope(500, 'internal', 'Broken.'));
		daemon.on('GET', '/instances', () => Response.json({ items: [], next_cursor: null }));
		daemon.on('GET', '/instances/inbox', () => Response.json({ items: [], next_cursor: null }));
		session.permissions = grants([actions.adopt]);
		render(Page);

		expect(
			await screen.findByText(
				'Unclaimed containers could not be scanned, so this list does not say whether any exist.'
			)
		).toBeTruthy();
	});
});

describe('a newer Valmin', () => {
	const release = (newer: { version: string; url: string } | null) =>
		daemon.on('GET', '/release', () => Response.json({ running: '1.12.1', newer }));
	const page = 'https://github.com/valminhq/valmin/releases/tag/v1.13.0';

	it('is announced to an administrator, with what changed and how to upgrade', async () => {
		release({ version: '1.13.0', url: page });
		await open(grants([actions.panelSettings]));

		const line = (await screen.findByText('Valmin 1.13.0 is available')).closest('p');
		expect(text(line)).toContain('Valmin 1.13.0 is available, you run 1.12.1.');
		const href = (name: string) => screen.getByRole('link', { name }).getAttribute('href');
		expect(href('Release notes')).toBe(page);
		expect(href('How to upgrade')).toContain('operations.md#update-the-panel-or-game');
	});

	it('is not looked for by a user who cannot upgrade', async () => {
		release({ version: '1.13.0', url: page });
		await open(grants([actions.create]));
		expect(daemon.requests('GET', '/release')).toHaveLength(0);
	});

	it.each([
		['the panel is up to date', () => release(null)],
		['the check fails', () => daemon.on('GET', '/release', () => envelope(500, 'internal', 'No.'))]
	])('shows nothing when %s', async (_, answer) => {
		answer();
		await open(grants([actions.panelSettings]));
		await vi.waitFor(() => expect(daemon.requests('GET', '/release')).toHaveLength(1));
		await flush();
		expect(screen.queryByText(/is available/)).toBeNull();
		expect(screen.queryByText('No.')).toBeNull();
	});
});
