import { render } from '@testing-library/svelte';
import { createRawSnippet, flushSync } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import type { User } from '#lib/api/types.js';
import { instanceList } from '#lib/state/instances.svelte.js';
import { followWait, playerWaits } from '#lib/state/player-waits.svelte.js';
import { session } from '#lib/state/session.svelte.js';
import { instance, job } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import Layout from './+layout.svelte';

// A public status page: the shell renders no header and asks nothing, which leaves the socket
// effect under test on its own.
const page = vi.hoisted(() => ({
	url: new URL('http://localhost/status/s1'),
	params: {},
	route: { id: null }
}));
vi.mock('$app/state', () => ({
	page,
	navigating: { to: null },
	updated: { current: false, check: vi.fn() }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const children = createRawSnippet(() => ({ render: () => '<p>Page</p>' }));
const someone = { id: 'u-a', username: 'alice', role: 'member' } as User;
const daemon = useDaemon();

beforeEach(() => {
	page.url = new URL('http://localhost/status/s1');
	vi.mocked(goto).mockClear();
	daemon.on('GET', '/instances', () => Response.json({ items: [instance({ id: 'inst-a' })] }));
	daemon.job(job({ kind: 'sequence' }));
});

describe('the root layout', () => {
	// An expired session (a 4401 close or an unauthenticated reply) ends here too, not only
	// the header's Sign out; the next account must not be served this one's list.
	it("drops the account's server list and player waits when its session ends", async () => {
		session.user = someone;
		render(Layout, { children });
		await instanceList.ensure();
		followWait('inst-a', 'job-1');

		session.signedOut();
		flushSync();

		expect(instanceList.items).toEqual([]);
		expect(playerWaits).toEqual({});
		await instanceList.ensure();
		expect(daemon.requests('GET', '/instances')).toHaveLength(2);
	});

	it('keeps a list read that started before anyone was known to be signed in', async () => {
		const read = instanceList.ensure();
		render(Layout, { children });
		flushSync();
		await read;

		expect(instanceList.items.map((i) => i.id)).toEqual(['inst-a']);
	});

	it('sends a signed-out visitor to sign in, carrying the page asked for', async () => {
		page.url = new URL('http://localhost/admin/users?tab=all');
		render(Layout, { children });

		await vi.waitFor(() =>
			expect(goto).toHaveBeenCalledWith('/login?next=%2Fadmin%2Fusers%3Ftab%3Dall')
		);
	});

	it('sends an account whose password must change to the password form', async () => {
		daemon.on('GET', '/auth/me', () =>
			Response.json({ ...someone, password_change_required: true })
		);
		page.url = new URL('http://localhost/admin/users');
		render(Layout, { children });

		await vi.waitFor(() =>
			expect(goto).toHaveBeenCalledWith('/account/password', { replaceState: true })
		);
	});
});
