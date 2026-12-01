import { describe, expect, it, vi } from 'vitest';
import { instance } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { instanceList } from './instances.svelte.js';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

describe('the instance list', () => {
	// The next account to sign in on this tab is served its own list, not the last one's.
	it('reads the list again after a release', async () => {
		daemon.on('GET', '/instances', () =>
			Response.json({ items: [instance({ id: 'inst-a', name: 'Mine' })] })
		);
		await instanceList.ensure();
		expect(instanceList.items.map((i) => i.name)).toEqual(['Mine']);

		instanceList.release();
		expect(instanceList.items).toEqual([]);
		daemon.on('GET', '/instances', () =>
			Response.json({ items: [instance({ id: 'inst-b', name: 'Theirs' })] })
		);
		await instanceList.ensure();

		expect(daemon.requests('GET', '/instances')).toHaveLength(2);
		expect(instanceList.items.map((i) => i.name)).toEqual(['Theirs']);
	});
});
