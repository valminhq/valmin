import { fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { envelope } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { socket } from '#lib/testing/socket.js';
import PlayerHistory from './player-history.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const path = '/instances/inst-a/players/history';
const daemon = useDaemon();

beforeEach(() => {
	daemon.on('GET', '/instances/inst-a/stats', () => Response.json({ available: false }));
});

afterEach(() => vi.unstubAllGlobals());

function page(from: string, to: string, items: unknown[], next: string | null, players = 1) {
	return Response.json({
		items,
		next_cursor: next,
		total: null,
		range: {
			from,
			to,
			initial: {
				id: 'seed',
				observed_at: new Date(Date.parse(from) - 1000).toISOString(),
				players
			}
		}
	});
}

it('waits for every history page before displaying summaries, then navigates ranges', async () => {
	let finish: ((response: Response) => void) | undefined;
	const nextPage = new Promise<Response>((resolve) => (finish = resolve));
	daemon.on('GET', path, (request) => {
		const from = request.query.get('from')!;
		const to = request.query.get('to')!;
		if (request.query.has('cursor')) return nextPage;
		return page(from, to, [], 'page-2');
	});
	render(PlayerHistory, { instanceId: 'inst-a' });
	await vi.waitFor(() => expect(daemon.requests('GET', path)).toHaveLength(2));
	expect(screen.queryByText('Peak players')).toBeNull();
	const second = daemon.requests('GET', path)[1];
	finish?.(page(second.query.get('from')!, second.query.get('to')!, [], null));
	expect(await screen.findByText('Peak players')).toBeTruthy();
	expect(screen.getByText('100.0%', { exact: false })).toBeTruthy();
	expect(screen.getByText(/server log\. “Not observed” means/)).toBeTruthy();
	await fireEvent.click(screen.getByRole('button', { name: '7 days' }));
	await vi.waitFor(() => expect(daemon.requests('GET', path)).toHaveLength(4));
	expect(daemon.requests('GET', path)[2].query.get('cursor')).toBeNull();
	expect(screen.getByRole('button', { name: 'Previous period' })).toBeTruthy();
});

it('keeps the last complete chart visible when a refresh fails and retries explicitly', async () => {
	let fail = false;
	daemon.on('GET', path, (request) => {
		if (fail) return envelope(503, 'unavailable', 'History unavailable.');
		return page(request.query.get('from')!, request.query.get('to')!, [], null);
	});
	render(PlayerHistory, { instanceId: 'inst-a' });
	expect(await screen.findByText('Peak players')).toBeTruthy();
	fail = true;
	document.dispatchEvent(new Event('visibilitychange'));
	expect(await screen.findByRole('button', { name: 'Retry activity' })).toBeTruthy();
	expect(screen.getByText('Peak players')).toBeTruthy();
	fail = false;
	await fireEvent.click(screen.getByRole('button', { name: 'Retry activity' }));
	expect(await screen.findByText('Peak players')).toBeTruthy();
});

it('says nobody was online instead of zero tiles and a flat chart', async () => {
	daemon.on('GET', path, (request) =>
		page(request.query.get('from')!, request.query.get('to')!, [], null, 0)
	);
	render(PlayerHistory, { instanceId: 'inst-a' });
	expect(await screen.findByText(/Nobody was online in this period/)).toBeTruthy();
	expect(screen.queryByText('Peak players')).toBeNull();
	expect(screen.queryByRole('button', { name: /Player activity timeline/ })).toBeNull();
	expect(screen.queryByText(/“Not observed” means/)).toBeNull();
	expect(screen.queryByText('Now'), 'no live reading').toBeNull();
});

function live(players: number) {
	socket.push({
		type: 'stats',
		instance: 'inst-a',
		ts: new Date().toISOString(),
		cpu_pct: null,
		mem_bytes: 0,
		mem_limit: 0,
		mem_pct: null,
		players,
		last_saved_at: null,
		world_loaded: null,
		rx_bytes_per_second: null,
		tx_bytes_per_second: null
	});
}

it('reloads the live window when the player count changes, not on every sample', async () => {
	daemon.on('GET', path, (request) =>
		page(request.query.get('from')!, request.query.get('to')!, [], null)
	);
	render(PlayerHistory, { instanceId: 'inst-a' });
	expect(await screen.findByText('Peak players')).toBeTruthy();

	// The loaded window starts and ends at one player, so readings of one are no change.
	vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
	try {
		live(1);
		live(1);
		vi.advanceTimersByTime(2_500);
		expect(daemon.requests('GET', path)).toHaveLength(1);
		live(2);
		vi.advanceTimersByTime(2_000);
	} finally {
		vi.useRealTimers();
	}
	await vi.waitFor(() => expect(daemon.requests('GET', path)).toHaveLength(2));
});

it('compares the first live reading with the latest count in the window', async () => {
	daemon.on('GET', path, (request) => {
		const from = request.query.get('from')!;
		const to = request.query.get('to')!;
		const at = (offset: number) => new Date(Date.parse(from) + offset).toISOString();
		// Newest first, as the daemon pages them.
		const items = [
			{ id: 'newest', observed_at: at(120_000), players: 3 },
			{ id: 'oldest', observed_at: at(60_000), players: 0 }
		];
		return page(from, to, items, null);
	});
	render(PlayerHistory, { instanceId: 'inst-a' });
	expect(await screen.findByText('Peak players')).toBeTruthy();

	live(0);
	await vi.waitFor(() => expect(daemon.requests('GET', path)).toHaveLength(2), {
		timeout: 4000
	});
});

it('exposes gaps and interval details to keyboard and table readers', async () => {
	daemon.on('GET', path, (request) => {
		const from = request.query.get('from')!;
		const to = request.query.get('to')!;
		return Response.json({
			items: [
				{
					id: 'gap',
					observed_at: new Date(Date.parse(from) + 3_600_000).toISOString(),
					players: null
				}
			],
			next_cursor: null,
			range: { from, to, initial: { id: 'seed', observed_at: from, players: 1 } }
		});
	});
	render(PlayerHistory, { instanceId: 'inst-a' });
	const chart = await screen.findByRole('button', { name: /Player activity timeline/ });
	await fireEvent.keyDown(chart, { key: 'ArrowRight' });
	expect(screen.getByText(/1 player for 1 h 0 min/)).toBeTruthy();
	await fireEvent.keyDown(chart, { key: 'ArrowRight' });
	expect(screen.getByText(/not observed for/)).toBeTruthy();
	await fireEvent.click(screen.getByText(/View observations/));
	expect(screen.getByRole('table', { name: 'Observed player counts, newest first' })).toBeTruthy();
});
