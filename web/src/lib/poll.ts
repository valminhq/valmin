import { socket } from '#lib/socket/index.svelte.js';
import { topics } from '#lib/socket/messages.js';

/**
 * Re-reads data that has no live feed: every ms while the tab is visible, at once when it
 * becomes visible again, and on every reconnect. Returns the teardown, so an effect can return
 * it directly.
 */
export function poll(read: () => void, ms: number): () => void {
	const visible = () => {
		if (!document.hidden) read();
	};
	const timer = setInterval(visible, ms);
	document.addEventListener('visibilitychange', visible);
	const unhook = socket.onConnected(read);
	return () => {
		clearInterval(timer);
		document.removeEventListener('visibilitychange', visible);
		unhook();
	};
}

/**
 * Reads data a server's maintenance messages change: now, on every maintenance message for
 * server id, and on every reconnect. Returns the teardown, so an effect can return it directly.
 */
export function watchMaintenance(id: string, read: () => void): () => void {
	const off = socket.subscribe(topics.state(id), (m) => {
		if (m.type === 'maintenance') read();
	});
	const unhook = socket.onConnected(read);
	read();
	return () => {
		off();
		unhook();
	};
}
