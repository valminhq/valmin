import { afterEach, beforeEach, vi } from 'vitest';
import { instanceList } from '#lib/state/instances.svelte.js';
import { releaseWaits } from '#lib/state/player-waits.svelte.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon } from './daemon';
import { socket } from './socket';

/**
 * The daemon a test talks to, emptied and installed before each test, and the state tests share
 * put back after each one: who is signed in, the server list, player waits, the fake socket's
 * subscriptions, real timers and fetch. Call it once at the top of a test file.
 */
export function useDaemon(): FakeDaemon {
	const daemon = new FakeDaemon();
	beforeEach(() => {
		daemon.reset();
		daemon.install();
	});
	afterEach(() => {
		session.user = null;
		session.permissions = null;
		instanceList.release();
		releaseWaits();
		socket.reset();
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});
	return daemon;
}
