import { cleanup, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { actions, type Instance } from '#lib/api/instances.js';
import { formatInstant } from '#lib/format.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, instance, permissions } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, text } from '#lib/testing/interact.js';
import WorldNotLoaded from './world-not-loaded.svelte';

const daemon = useDaemon();
const keepPath = '/instances/inst-a/worlds/keep';
const since = '2026-12-26T12:02:00Z';
const both = [actions.stop, actions.backupsRestore, actions.worldImport];

/** Shows the box for a server that lost its world, differing in over, to someone who may do allowed. */
function open(over: Partial<Instance> = {}, allowed: string[] = both) {
	cleanup();
	const onchange = vi.fn();
	session.permissions = permissions('inst-a', allowed);
	render(WorldNotLoaded, {
		instance: instance({ state: 'running', world_not_loaded_at: since, ...over }),
		onchange
	});
	return onchange;
}

const box = () => screen.queryByTestId('world-not-loaded');
const restore = () => screen.queryByRole('link', { name: 'Restore a backup' });
const keep = () => screen.queryByRole('button', { name: 'Keep this world' });

describe('the box about a world that was not loaded', () => {
	it('says what happened, and leads to the backups', () => {
		open();
		expect(text(box())).toContain('The server started a new world instead of the saved one');
		expect(restore()?.getAttribute('href')).toBe('/instances/inst-a/backups');
	});

	const stop = 'Stop the server so nobody plays in it.';
	const backup = 'the newest backup from before that.';
	it.each([
		['running', both, `${stop} Restore ${backup}`],
		['running', [actions.stop], `${stop} Ask an administrator to restore ${backup}`],
		[
			'running',
			[actions.backupsRestore],
			`Ask an administrator to stop the server and restore ${backup}`
		],
		['running', [], `Ask an administrator to stop the server and restore ${backup}`],
		['stopped', both, `Restore ${backup}`],
		['stopped', [], `Ask an administrator to restore ${backup}`],
		['restoring', both, `Restore ${backup}`]
	] as const)('on a %s server tells someone who may %j what they can do', (state, may, advice) => {
		open({ state }, [actions.view, ...may]);
		expect(text(box())).toContain(
			`New world since ${formatInstant(since)}. ${advice} Another start`
		);
	});

	it('stays away from a server that lost nothing, and from a copy made to test an update', () => {
		open({ world_not_loaded_at: null });
		expect(box()).toBeNull();
		open({ test_of: 'inst-b' });
		expect(box()).toBeNull();
	});

	it('offers each way on only to someone who may take it', () => {
		open({}, [actions.backupsRestore]);
		expect([!!restore(), !!keep()]).toEqual([true, false]);
		open({}, [actions.worldImport]);
		expect([!!restore(), !!keep()]).toEqual([false, true]);
		open({}, [actions.view]);
		expect(box()).toBeTruthy();
		expect([!!restore(), !!keep()]).toEqual([false, false]);
	});

	it('keeps the new world and tells the page', async () => {
		daemon.on('POST', keepPath, () => Response.json(instance()));
		const onchange = open();
		await click(keep()!);
		await vi.waitFor(() => expect(onchange).toHaveBeenCalledOnce());
		expect(daemon.requests('POST', keepPath)).toHaveLength(1);
	});

	it('shows why the world could not be kept, and lets one try again', async () => {
		daemon.on('POST', keepPath, () => envelope(500, 'internal', 'The database is locked.'));
		const onchange = open();
		await click(keep()!);
		await vi.waitFor(() => expect(text(box())).toContain('The database is locked.'));
		expect(onchange).not.toHaveBeenCalled();
		expect(keep()).toHaveProperty('disabled', false);
	});
});
