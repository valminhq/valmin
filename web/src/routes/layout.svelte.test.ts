import { render } from '@testing-library/svelte';
import { createRawSnippet, flushSync } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { User } from '#lib/api/types.js';
import { instanceList } from '#lib/state/instances.svelte.js';
import { followWait, playerWaits } from '#lib/state/player-waits.svelte.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, instance, job } from '#lib/testing/daemon.js';
import { socket } from '#lib/testing/socket.js';
import Layout from './+layout.svelte';

// A public status page: the shell renders no header and asks nothing, which leaves the socket
// effect under test on its own.
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/status/s1'), params: {}, route: { id: null } },
	navigating: { to: null },
	updated: { current: false, check: vi.fn() }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const children = createRawSnippet(() => ({ render: () => '<p>Page</p>' }));
const someone = { id: 'u-a', username: 'alice', role: 'member' } as User;
let daemon: FakeDaemon;

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	daemon.on('GET', '/instances', () => Response.json({ items: [instance({ id: 'inst-a' })] }));
	daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'sequence' })));
});

afterEach(() => {
	session.user = null;
	instanceList.release();
	socket.reset();
	vi.unstubAllGlobals();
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
});
