import { describe, expect, it, vi } from 'vitest';
import { isTerminal, merge, unfinishedJob, watchJob } from './jobs';
import type { Job } from './types';
import type { Socket } from '#lib/socket/client.js';
import type { ServerMessage } from '#lib/socket/messages.js';
import { flush } from '#lib/testing/interact.js';
import { job as jobRow } from '#lib/testing/daemon.js';

function job(status: Job['status'], progress = 0): Job {
	return jobRow({
		job_id: 'job-1',
		kind: 'provision',
		status,
		progress,
		message: '',
		instance_id: 'inst-a',
		created_at: '2026-08-31T00:00:00Z'
	});
}

describe('merge', () => {
	// The row and the socket are two views of the same job arriving in an order nobody
	// controls, and the only ordering rule that holds is that a job does not un-finish.
	it('lets a terminal status win over a late progress event', () => {
		expect(merge(job('succeeded'), job('running', 60)).status).toBe('succeeded');
		expect(merge(job('failed'), job('running', 60)).status).toBe('failed');
		expect(merge(job('cancelled'), job('running', 60)).status).toBe('cancelled');
	});

	it('takes the newer value while the job is still running', () => {
		expect(merge(job('running', 10), job('running', 60)).progress).toBe(60);
		expect(merge(null, job('running', 10)).progress).toBe(10);
		expect(merge(job('running', 60), job('succeeded', 100)).status).toBe('succeeded');
	});

	it('knows which statuses are terminal', () => {
		expect(['succeeded', 'failed', 'cancelled'].every(isTerminal)).toBe(true);
		expect(['queued', 'running'].some(isTerminal)).toBe(false);
	});
});

describe('unfinishedJob', () => {
	it('finds a queued or running job of the kinds asked for only', () => {
		const running = { ...job('running'), job_id: 'job-3' };
		const jobs = [job('succeeded'), { ...job('running'), kind: 'backup' }, running];
		expect(unfinishedJob(jobs, ['provision'])).toBe(running);
		expect(unfinishedJob([job('queued')], ['clone', 'provision'])?.status).toBe('queued');
		expect(unfinishedJob([job('cancelled'), job('failed')], ['provision'])).toBeUndefined();
	});
});

/** A socket whose subscribe is a plain callback registry — the transport is not under test.
 *  `reconnect` fires what the real client fires when a connection opens. */
function fakeSocket() {
	const handlers = new Map<string, (m: ServerMessage) => void>();
	const opened = new Set<() => void>();
	const socket = {
		subscribe(topic: string, handler: (m: ServerMessage) => void) {
			handlers.set(topic, handler);
			return () => handlers.delete(topic);
		},
		onConnected(fn: () => void) {
			opened.add(fn);
			return () => opened.delete(fn);
		}
	} as unknown as Socket;
	return { socket, handlers, reconnect: () => opened.forEach((fn) => fn()) };
}

describe('watchJob: subscribe, then fetch', () => {
	// Subscriptions come back on their own after a reconnect, but nothing replays
	// what was published while the socket was down — and for a job the message that goes
	// missing may be the terminal one, after which none is ever sent again. An operator
	// watching a backup then reads "archiving the world · 55%" for as long as they look at
	// it, on a job that failed minutes ago. The row is the checkpoint for exactly this.
	it('re-reads the row on every reconnect, not only at the start', async () => {
		const rows = [job('running', 55), job('failed', 55)];
		const fetched = vi.spyOn(globalThis, 'fetch').mockImplementation(() =>
			Promise.resolve(
				new Response(JSON.stringify(rows.shift() ?? job('failed', 55)), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
			)
		);
		const { socket, reconnect } = fakeSocket();
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (value) => seen.push(value));
		await flush();

		reconnect();
		await flush();
		stop();

		expect(
			fetched.mock.calls.length,
			'the row was read again when the socket came back'
		).toBeGreaterThan(1);
		expect(seen.at(-1)?.status, 'the outcome missed while the socket was down').toBe('failed');
		vi.restoreAllMocks();
	});

	it('stops re-reading once the watch is stopped', async () => {
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(job('running', 55)), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);
		const { socket, reconnect } = fakeSocket();
		const seen: Job[] = [];
		watchJob(socket, 'job-1', (value) => seen.push(value))();
		await flush();
		const before = seen.length;

		reconnect();
		await flush();

		expect(seen.length).toBe(before);
		vi.restoreAllMocks();
	});

	it('ignores a fetch that resolves after the watch is stopped', async () => {
		let resolveFetch!: (response: Response) => void;
		vi.spyOn(globalThis, 'fetch').mockImplementation(
			() => new Promise((resolve) => (resolveFetch = resolve))
		);
		const { socket } = fakeSocket();
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (value) => seen.push(value));

		stop();
		resolveFetch(
			new Response(JSON.stringify(job('succeeded', 100)), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);
		await flush();

		expect(seen).toEqual([]);
		vi.restoreAllMocks();
	});

	// The ordering is written once in the client rather than in each component because a
	// `202` whose job finishes in 300 ms is the
	// normal case for `start`, and fetching first leaves a window where the client waits
	// forever for an event that was sent before it was listening.
	it('renders a job that finished before the subscription as complete', async () => {
		const { socket } = fakeSocket();
		const fetched = job('succeeded', 100);
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(fetched), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);

		const seen: Job[] = [];
		watchJob(socket, 'job-1', (j) => seen.push(j));
		await vi.waitFor(() => expect(seen).toHaveLength(1));

		expect(seen[0].status).toBe('succeeded');
		vi.restoreAllMocks();
	});

	it('ignores a progress event that arrives after the job has finished', async () => {
		const { socket, handlers } = fakeSocket();
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify(job('succeeded', 100)), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);

		const seen: Job[] = [];
		watchJob(socket, 'job-1', (j) => seen.push(j));
		await vi.waitFor(() => expect(seen).toHaveLength(1));

		handlers.get('job.job-1')?.({
			type: 'job',
			id: 'job-1',
			kind: 'provision',
			status: 'running',
			progress: 60,
			message: 'Downloading'
		});

		expect(seen.at(-1)?.status).toBe('succeeded');
		vi.restoreAllMocks();
	});

	it('takes from a live event whether the job can be cancelled, and nothing from a log line', async () => {
		const { socket, handlers } = fakeSocket();
		vi.spyOn(globalThis, 'fetch').mockResolvedValue(
			new Response(JSON.stringify({ ...job('running', 10), cancellable: true }), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			})
		);
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (j) => seen.push(j));
		await vi.waitFor(() => expect(seen).toHaveLength(1));
		expect(seen[0].cancellable).toBe(true);

		const event = { type: 'job' as const, id: 'job-1', kind: 'provision' };
		handlers.get('job.job-1')?.({ ...event, status: '', progress: 0, message: '', log: 'a line' });
		expect(seen, 'a log line changes nothing').toHaveLength(1);

		const moved = { ...event, status: 'running', progress: 20, message: 'Stopping' };
		handlers.get('job.job-1')?.({ ...moved, cancellable: true });
		expect(seen.at(-1)?.cancellable).toBe(true);
		handlers.get('job.job-1')?.(moved);
		expect(seen.at(-1)?.cancellable).toBeFalsy();
		stop();
		vi.restoreAllMocks();
	});

	it('keeps what a live event said over a row asked for before it', async () => {
		const { socket, handlers } = fakeSocket();
		let answer!: (response: Response) => void;
		vi.spyOn(globalThis, 'fetch').mockImplementation(
			() => new Promise((resolve) => (answer = resolve))
		);
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (j) => seen.push(j));
		handlers.get('job.job-1')?.({
			type: 'job',
			id: 'job-1',
			kind: 'provision',
			status: 'running',
			progress: 60,
			message: 'Stopping'
		});
		const row = { ...job('running', 10), cancellable: true, requested_by_name: 'Odin' };
		answer(Response.json(row));
		await vi.waitFor(() => expect(seen.at(-1)?.requested_by_name).toBe('Odin'));
		expect(seen.at(-1)).toMatchObject({ progress: 60, message: 'Stopping' });
		expect(seen.at(-1)?.cancellable).toBeFalsy();
		stop();
		vi.restoreAllMocks();
	});

	it('keeps why a job failed when an older row answers last', async () => {
		const { socket, handlers } = fakeSocket();
		const answers: ((response: Response) => void)[] = [];
		vi.spyOn(globalThis, 'fetch').mockImplementation(
			() => new Promise((resolve) => answers.push(resolve))
		);
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (j) => seen.push(j));
		const event = { type: 'job' as const, id: 'job-1', kind: 'provision', message: 'Copying' };
		handlers.get('job.job-1')?.({ ...event, status: 'running', progress: 60 });
		handlers.get('job.job-1')?.({ ...event, status: 'failed', progress: 60 });
		answers[1](Response.json({ ...job('failed', 60), error: 'Disk full.' }));
		await vi.waitFor(() => expect(seen.at(-1)?.error).toBe('Disk full.'));
		answers[0](Response.json(job('running', 10)));
		await flush();
		expect(seen.at(-1)).toMatchObject({ status: 'failed', error: 'Disk full.' });
		stop();
		vi.restoreAllMocks();
	});

	it('follows live progress before the fetch settles', async () => {
		const { socket, handlers } = fakeSocket();
		vi.spyOn(globalThis, 'fetch').mockImplementation(
			() =>
				new Promise((resolve) =>
					setTimeout(
						() =>
							resolve(
								new Response(JSON.stringify(job('running', 10)), {
									status: 200,
									headers: { 'Content-Type': 'application/json' }
								})
							),
						5
					)
				)
		);

		const seen: Job[] = [];
		watchJob(socket, 'job-1', (j) => seen.push(j));
		handlers.get('job.job-1')?.({
			type: 'job',
			id: 'job-1',
			kind: 'provision',
			status: 'running',
			progress: 60,
			message: 'Downloading'
		});
		expect(seen.at(-1)?.progress).toBe(60);

		await vi.waitFor(() => expect(seen).toHaveLength(2));
		vi.restoreAllMocks();
	});
});

describe('watchJob: the terminal event', () => {
	it('re-reads the row when a live event is terminal, so the failure carries its reason', async () => {
		const rows = [job('running', 40), { ...job('failed', 40), error: 'Disk full' }];
		vi.spyOn(globalThis, 'fetch').mockImplementation(() =>
			Promise.resolve(
				new Response(JSON.stringify(rows.shift()), {
					status: 200,
					headers: { 'Content-Type': 'application/json' }
				})
			)
		);
		const { socket, handlers } = fakeSocket();
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (value) => seen.push(value));
		await flush();

		handlers.get('job.job-1')?.({
			type: 'job',
			id: 'job-1',
			kind: 'provision',
			status: 'failed',
			progress: 40,
			message: ''
		} as ServerMessage);
		await flush();
		stop();

		expect(seen.filter((value) => value.status === 'failed').map((value) => value.error)).toEqual([
			'Disk full'
		]);
		vi.restoreAllMocks();
	});

	it.each([
		['cannot be read', () => Promise.reject(new TypeError('offline'))],
		['is behind the event', () => Promise.resolve(Response.json(job('running', 40)))]
	])('ends the job from the event when the row %s', async (_name, row) => {
		vi.spyOn(globalThis, 'fetch').mockImplementation(row);
		const { socket, handlers } = fakeSocket();
		const seen: Job[] = [];
		const stop = watchJob(socket, 'job-1', (value) => seen.push(value));
		await flush();

		handlers.get('job.job-1')?.({
			type: 'job',
			id: 'job-1',
			kind: 'provision',
			status: 'failed',
			progress: 40,
			message: ''
		});
		await flush();
		stop();

		expect(seen.at(-1)?.status).toBe('failed');
		vi.restoreAllMocks();
	});
});
