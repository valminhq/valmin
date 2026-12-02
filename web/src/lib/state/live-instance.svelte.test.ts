import { describe, expect, it, vi } from 'vitest';
import { envelope, instance } from '#lib/testing/daemon.js';
import { flush } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { LiveInstance } from './live-instance.svelte.js';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

describe('LiveInstance', () => {
	it('reads the server and follows its state messages until closed', async () => {
		daemon.on('GET', '/instances/inst-a', () =>
			Response.json(instance({ id: 'inst-a', state: 'stopped' }))
		);
		const live = new LiveInstance();
		const close = live.open('inst-a');
		await vi.waitFor(() => expect(live.loading).toBe(false));
		expect(live.instance?.state).toBe('stopped');

		socket.push({
			type: 'state',
			instance: 'inst-a',
			state: 'running',
			restart_required: false,
			pending_restart: false
		});
		expect(live.instance?.state).toBe('running');

		close();
		socket.push({
			type: 'state',
			instance: 'inst-a',
			state: 'stopping',
			restart_required: false,
			pending_restart: false
		});
		expect(live.instance?.state).toBe('running');
	});

	it('keeps the newest of overlapping reads', async () => {
		let release: () => void = () => {};
		const held = new Promise<void>((resolve) => (release = resolve));
		let reads = 0;
		daemon.on('GET', '/instances/inst-a', async () => {
			if (++reads === 1) {
				await held;
				return Response.json(instance({ id: 'inst-a', name: 'Late' }));
			}
			return Response.json(instance({ id: 'inst-a', name: 'Fresh' }));
		});
		const live = new LiveInstance();
		void live.load('inst-a');
		await live.load('inst-a');
		release();
		await flush();
		expect(live.instance?.name).toBe('Fresh');
	});

	it('reads again on reconnect only while the first read has failed', async () => {
		daemon.on('GET', '/instances/inst-a', () => envelope(503, 'unavailable', 'Down.'));
		const live = new LiveInstance();
		const close = live.open('inst-a');
		await vi.waitFor(() => expect(live.failure).not.toBeNull());

		daemon.on('GET', '/instances/inst-a', () => Response.json(instance({ id: 'inst-a' })));
		socket.reconnect();
		await vi.waitFor(() => expect(live.instance).not.toBeNull());
		expect(live.failure).toBeNull();

		socket.reconnect();
		expect(daemon.requests('GET', '/instances/inst-a')).toHaveLength(2);
		close();
	});
});
