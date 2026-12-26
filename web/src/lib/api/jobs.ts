import { api } from './client';
import { ApiError } from './errors';
import type { Job } from './types';
import { topics } from '#lib/socket/messages.js';
import type { Socket } from '#lib/socket/client.js';
import type { JobMessage, ServerMessage } from '#lib/socket/messages.js';

const TERMINAL = new Set(['succeeded', 'failed', 'cancelled']);
const POLL_MS = 30_000;

export function isTerminal(status: string): boolean {
	return TERMINAL.has(status);
}

/** The first of jobs that is of one of kinds and has not ended. */
export function unfinishedJob(jobs: readonly Job[], kinds: readonly string[]): Job | undefined {
	return jobs.find((job) => kinds.includes(job.kind) && !isTerminal(job.status));
}

/**
 * Reconciles one live event or fetched row against what is already known.
 *
 * Terminal status always wins over a late progress event (G3, `12 §7`). The row and
 * the socket are two views of the same job arriving in an order nobody controls, and the
 * only ordering rule that holds is that a job does not un-finish. Without it a `202` that
 * completes in 300 ms renders as "60%, downloading…" forever, because the fetch answered
 * after the last live message.
 */
export function merge(current: Job | null, incoming: Job): Job {
	if (current === null) return incoming;
	if (isTerminal(current.status) && !isTerminal(incoming.status)) return current;
	return incoming;
}

/** The job's row, which carries what a socket event does not, such as its error code. */
export const getJob = (id: string) => api.get<Job>(`/jobs/${encodeURIComponent(id)}`);

/** Asks a running job to stop at its next boundary; the job's own events report the outcome. */
export const cancelJob = (id: string) => api.post<void>(`/jobs/${encodeURIComponent(id)}/cancel`);

/** A failed job's own error, in the shape a refused request has; fallback stands in for a missing text. */
export function jobError(job: Job, fallback: string): ApiError {
	return new ApiError(0, {
		code: job.error_code ?? 'internal',
		message: job.error ?? fallback,
		request_id: ''
	});
}

function fromMessage(current: Job | null, message: JobMessage): Job {
	return {
		...current,
		job_id: message.id,
		kind: message.kind || (current?.kind ?? ''),
		status: message.status as Job['status'],
		progress: message.progress,
		message: message.message,
		cancellable: message.cancellable,
		scheduled: current?.scheduled ?? false,
		created_at: current?.created_at ?? ''
	};
}

/** What a live event says of a job, which is newer than a row asked for before it. */
const progressOf = ({ status, progress, message, cancellable }: Job) => ({
	status,
	progress,
	message,
	cancellable
});

/**
 * Follows a job to its outcome: subscribe, then fetch (G3, `14 §7.2`).
 *
 * That order is the whole point, and it is written once here rather than in each
 * component (`06 §4`). Fetching first leaves a window in which the job finishes before the
 * subscription exists, and the client waits for an event that has already been sent. A
 * *terminal* job is still subscribable precisely so this ordering is implementable
 * (`14 §2.2`).
 *
 * The end of a job is reported from its row, which says why a job failed where the live event
 * does not. The event stands in only when the row cannot be read or is behind it.
 */
export function watchJob(socket: Socket, jobId: string, onUpdate: (job: Job) => void): () => void {
	let current: Job | null = null;
	let active = true;
	/** How many live events were applied. */
	let events = 0;

	const apply = (incoming: Job) => {
		if (!active) return;
		const next = merge(current, incoming);
		if (next === current) return;
		current = next;
		onUpdate(next);
	};

	const unsubscribe = socket.subscribe(topics.job(jobId), (message: ServerMessage) => {
		// A log line says nothing about where the job is.
		if (message.type !== 'job' || !message.status) return;
		const seen = fromMessage(current, message);
		if (isTerminal(seen.status)) read(seen);
		else {
			events += 1;
			apply(seen);
		}
	});

	/** Applies the job's row, or ended, the event that ended the job, where the row does not say so. */
	const read = (ended?: Job) => {
		const before = events;
		getJob(jobId).then(
			(row) => {
				if (isTerminal(row.status)) apply(row);
				else if (ended) apply(ended);
				else if (current && !isTerminal(current.status) && events !== before)
					apply({ ...row, ...progressOf(current) });
				else apply(row);
			},
			() => {
				if (ended) apply(ended);
			}
		);
	};

	// Again on every reconnect, not only at the start. Subscriptions come back by themselves
	// but nothing replays what was published while the socket was down, and the message that
	// goes missing may be the terminal one — after which no further message is ever sent and
	// the screen holds the last progress it saw for as long as the operator looks at it. The
	// row is the checkpoint precisely for this (`12 §7`, ADR-041).
	const unhook = socket.onConnected(() => read());
	read();
	// A slow poll is the backstop for a terminal event that never arrives.
	const poll = setInterval(() => {
		if (current && isTerminal(current.status)) clearInterval(poll);
		else read();
	}, POLL_MS);

	return () => {
		active = false;
		clearInterval(poll);
		unsubscribe();
		unhook();
	};
}
