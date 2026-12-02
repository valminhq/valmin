import { instances, type Instance } from '#lib/api/instances.js';
import { latestCall } from '#lib/latest.js';
import { socket } from '#lib/socket/index.svelte.js';
import { topics, type ServerMessage } from '#lib/socket/messages.js';
import { withLive } from '#lib/state/instances.svelte.js';

/**
 * One server's row for a page that shows it: read once, kept current by its state messages,
 * read again on reconnect when the first read failed, and on demand after a job.
 */
export class LiveInstance {
	instance = $state<Instance | null>(null);
	failure = $state<unknown>(null);
	loading = $state(true);
	private readonly latest = latestCall();

	/** Follows server id and reads it. Returns the teardown, so an effect can return it. */
	open(id: string): () => void {
		const off = socket.subscribe(topics.state(id), (m: ServerMessage) => {
			if (this.instance) this.instance = withLive(this.instance, m);
		});
		const unhook = socket.onConnected(() => void (!this.instance && this.load(id)));
		void this.load(id);
		return () => {
			off();
			unhook();
		};
	}

	/** Reads server id. Only the newest of overlapping reads lands. */
	async load(id: string): Promise<void> {
		const current = this.latest();
		try {
			const row = await instances.get(id);
			if (!current()) return;
			this.instance = row;
			this.failure = null;
		} catch (err) {
			if (current()) this.failure = err;
		} finally {
			if (current()) this.loading = false;
		}
	}
}
