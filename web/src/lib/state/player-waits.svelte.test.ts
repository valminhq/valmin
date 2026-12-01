import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ServerMessage } from '#lib/socket/messages.js';
import { FakeDaemon, job } from '#lib/testing/daemon.js';
import { socket } from '#lib/testing/socket.js';
import { followWait, playerWaits, releaseWaits } from './player-waits.svelte.js';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;
const failed: ServerMessage = {
	type: 'job',
	id: 'job-1',
	kind: 'sequence',
	status: 'failed',
	progress: 0,
	message: ''
};

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'sequence' })));
});

afterEach(() => {
	releaseWaits();
	socket.reset();
	vi.unstubAllGlobals();
});

describe('player waits', () => {
	it('ends a wait when its job fails, and reports the failure', () => {
		const onfail = vi.fn();
		followWait('inst-a', 'job-1', onfail);
		expect(playerWaits['inst-a']).toBe('job-1');

		socket.push('job.job-1', failed);

		expect(playerWaits['inst-a']).toBeUndefined();
		expect(onfail).toHaveBeenCalledOnce();
	});

	// The next account to sign in on this tab must not see, or be told about, the last one's waits.
	it('forgets every wait and stops following it on release', () => {
		const onfail = vi.fn();
		followWait('inst-a', 'job-1', onfail);

		releaseWaits();

		expect(playerWaits).toEqual({});
		socket.push('job.job-1', failed);
		expect(onfail).not.toHaveBeenCalled();
	});
});
