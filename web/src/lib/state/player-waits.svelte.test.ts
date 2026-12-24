import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ServerMessage } from '#lib/socket/messages.js';
import { job } from '#lib/testing/daemon.js';
import { socket } from '#lib/testing/socket.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { flush } from '#lib/testing/interact.js';
import { followWait, playerWaits, releaseWaits } from './player-waits.svelte.js';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();
const failed: ServerMessage = {
	type: 'job',
	id: 'job-1',
	kind: 'sequence',
	status: 'failed',
	progress: 0,
	message: ''
};

beforeEach(() => {
	daemon.job(job({ kind: 'sequence' }));
});

describe('player waits', () => {
	it('ends a wait when its job fails, and reports why', async () => {
		const onfail = vi.fn();
		followWait('inst-a', 'job-1', onfail);
		expect(playerWaits['inst-a']).toBe('job-1');

		daemon.job(job({ kind: 'sequence', status: 'failed', error: 'step 2 of 2 (stop) failed' }));
		socket.push(failed);

		await vi.waitFor(() => expect(playerWaits['inst-a']).toBeUndefined());
		expect(onfail).toHaveBeenCalledOnce();
		expect(onfail.mock.calls[0][0].message).toBe('step 2 of 2 (stop) failed');
	});

	// The next account to sign in on this tab must not see, or be told about, the last one's waits.
	it('forgets every wait and stops following it on release', async () => {
		const onfail = vi.fn();
		followWait('inst-a', 'job-1', onfail);

		releaseWaits();

		expect(playerWaits).toEqual({});
		socket.push(failed);
		await flush();
		expect(onfail).not.toHaveBeenCalled();
	});
});
