import { ApiError } from '#lib/api/errors.js';
import { isTerminal, watchJob } from '#lib/api/jobs.js';
import { socket } from '#lib/socket/index.svelte.js';
import { topics, type ServerMessage } from '#lib/socket/messages.js';

/** The sequence job each server is waiting in for its players to leave, by server id, while it
 * still runs. Every control for a server reads it, so all of them show the same wait. */
export const playerWaits = $state<Record<string, string>>({});

/** Stops following each wait still open, by job id, so a sign-out can drop them all. */
const releases: Record<string, () => void> = {};

/**
 * Records that the server instanceId waits for its players in jobId, until the job ends or the
 * server stops running, whichever comes first. onfail is told the job's error if it fails, which
 * can be after the wait, when the stop, restart or backup it waited for runs.
 * ponytail: held per tab only, so a reload forgets the wait; derive it from the server's running
 * sequence job if that ever matters.
 */
export function followWait(
	instanceId: string,
	jobId: string,
	onfail?: (error: ApiError) => void
): void {
	playerWaits[instanceId] = jobId;
	let offState = () => {};
	let offJob = () => {};
	let waiting = true;
	const stopWaiting = () => {
		waiting = false;
		offState();
		if (playerWaits[instanceId] === jobId) delete playerWaits[instanceId];
	};
	offState = socket.subscribe(topics.state(instanceId), (m: ServerMessage) => {
		if (waiting && m.type === 'state' && m.state !== 'running') stopWaiting();
	});
	const release = () => {
		waiting = false;
		offState();
		offJob();
	};
	releases[jobId] = release;
	offJob = watchJob(socket, jobId, (job) => {
		if (!isTerminal(job.status)) return;
		if (waiting) stopWaiting();
		offJob();
		delete releases[jobId];
		if (job.status === 'failed') {
			onfail?.(
				new ApiError(0, {
					code: job.error_code ?? 'internal',
					message: job.error ?? 'The sequence that waited for players failed.',
					request_id: ''
				})
			);
		}
	});
}

/** Forgets every wait and stops following its job and server: the account that started them
 * has signed out. */
export function releaseWaits(): void {
	for (const [jobId, release] of Object.entries(releases)) {
		release();
		delete releases[jobId];
	}
	for (const id of Object.keys(playerWaits)) delete playerWaits[id];
}
