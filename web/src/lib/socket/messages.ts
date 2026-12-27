// The wire protocol of `04 §4`, as a discriminated union. The hub is a transport
// (ADR-042) and so is this: nothing here interprets a console line or a job payload.

import type { InstanceState } from '#lib/api/instances.js';

export interface SubscribedMessage {
	type: 'subscribed';
	topic: string;
	seq: number;
}

export interface ConsoleMessage {
	type: 'console';
	instance: string;
	seq: number;
	ts: string;
	stream: 'stdout' | 'stderr';
	line: string;
}

export interface StatsMessage {
	type: 'stats';
	instance: string;
	ts: string;
	/** null on the first sample of a container, and for an idle *system* clock — never
	 * rendered as 0, or a dashboard opens at 0% for a server pegged at 300% (E10). */
	cpu_pct: number | null;
	mem_bytes: number;
	mem_limit: number;
	mem_pct: number | null;
	/** Players connected, null when the panel cannot tell. Render "unknown", never 0. */
	players: number | null;
	/** When the server last finished saving its world since it started, null when no save was seen. */
	last_saved_at: string | null;
	/** Whether the server loaded its saved world since it started, null when its log has not said. */
	world_loaded: boolean | null;
	/** Network traffic since the previous sample; null until there is one, and after a restart. */
	rx_bytes_per_second: number | null;
	tx_bytes_per_second: number | null;
}

export interface StateMessage {
	type: 'state';
	instance: string;
	state: InstanceState;
	restart_required: boolean;
	pending_restart: boolean;
}

/** The crossplay join code of the session an instance is running, null once it runs none
 * (Q25). Arrives on the state topic, and the null is a clear, not "not yet known". */
export interface JoinCodeMessage {
	type: 'join_code';
	instance: string;
	code: string | null;
	/** The session was logged without an address, so players may not be able to join. */
	address_missing: boolean;
}

/** A schedule of this instance started or stopped holding a due run. Re-read the schedules. */
export interface MaintenanceMessage {
	type: 'maintenance';
	instance: string;
}

/** The mod install queue of this instance submitted or finished work. Re-read its mods and queue. */
export interface ModsMessage {
	type: 'mods';
	instance: string;
}

export interface JobMessage {
	type: 'job';
	id: string;
	kind: string;
	status: string;
	progress: number;
	message: string;
	/** One line of the job's log. A message with one has no status, progress or message. */
	log?: string;
	/** True while the job can still be cancelled. */
	cancellable?: boolean;
}

/** A visible break, not a seamless lie (ADR-039). */
export interface GapMessage {
	type: 'gap';
	topic: string;
	dropped: number;
	from_seq: number;
}

/** The log reader restarted: clear the view, do not splice (`14 §4.2`). */
export interface StreamResetMessage {
	type: 'stream.reset';
	topic: string;
}

export interface PongMessage {
	type: 'pong';
}

/** Per-topic failure, code from `11 §2.5`'s registry. */
export interface ErrorMessage {
	type: 'error';
	topic?: string;
	code: string;
	message: string;
}

export type ServerMessage =
	| SubscribedMessage
	| ConsoleMessage
	| StatsMessage
	| StateMessage
	| JoinCodeMessage
	| MaintenanceMessage
	| ModsMessage
	| JobMessage
	| GapMessage
	| StreamResetMessage
	| PongMessage
	| ErrorMessage;

/**
 * The topic a message belongs to, or "" for one that belongs to the connection itself.
 *
 * Three of the message types carry their subject rather than their topic — a console
 * line names its instance, a job event its id — so the mapping lives here, once, next to
 * the types. A component that reassembled the topic string itself would be a second place
 * to get `instance.{id}.console` wrong.
 */
export function topicOf(message: ServerMessage): string {
	switch (message.type) {
		case 'console':
			return `instance.${message.instance}.console`;
		case 'stats':
			return `instance.${message.instance}.stats`;
		case 'state':
		case 'join_code':
		case 'maintenance':
		case 'mods':
			return `instance.${message.instance}.state`;
		case 'job':
			return `job.${message.id}`;
		case 'subscribed':
		case 'gap':
		case 'stream.reset':
			return message.topic;
		case 'error':
			return message.topic ?? '';
		case 'pong':
			return '';
		default:
			// A type this build does not know belongs to no topic.
			message satisfies never;
			return '';
	}
}

export const topics = {
	console: (instanceId: string) => `instance.${instanceId}.console`,
	stats: (instanceId: string) => `instance.${instanceId}.stats`,
	state: (instanceId: string) => `instance.${instanceId}.state`,
	job: (jobId: string) => `job.${jobId}`
};
