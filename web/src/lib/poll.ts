import { socket } from '#lib/socket/index.svelte.js';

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
