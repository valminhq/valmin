import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { socket } from '#lib/testing/socket.js';
import { poll } from './poll';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let hidden = false;

beforeEach(() => {
	vi.useFakeTimers();
	hidden = false;
	vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
	socket.reset();
});

describe('poll', () => {
	it('reads on each period while the tab is visible, and not while it is hidden', () => {
		const read = vi.fn();
		const stop = poll(read, 1_000);

		vi.advanceTimersByTime(1_000);
		expect(read).toHaveBeenCalledTimes(1);
		hidden = true;
		vi.advanceTimersByTime(3_000);
		expect(read).toHaveBeenCalledTimes(1);
		stop();
	});

	it('reads when the tab becomes visible again and on every reconnect', () => {
		const read = vi.fn();
		const stop = poll(read, 60_000);

		document.dispatchEvent(new Event('visibilitychange'));
		socket.reconnect();
		expect(read).toHaveBeenCalledTimes(2);
		stop();
	});

	it('reads nothing once stopped', () => {
		const read = vi.fn();
		poll(read, 1_000)();

		vi.advanceTimersByTime(5_000);
		document.dispatchEvent(new Event('visibilitychange'));
		socket.reconnect();
		expect(read).not.toHaveBeenCalled();
	});
});
