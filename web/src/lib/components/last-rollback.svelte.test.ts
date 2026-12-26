import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { actions } from '#lib/api/instances.js';
import type { LastRollback, RollbackUndo } from '#lib/api/setups.js';
import { session } from '#lib/state/session.svelte.js';
import { permissions } from '#lib/testing/daemon.js';
import { text } from '#lib/testing/interact.js';
import LastRollbackBox from './last-rollback.svelte';

const undo: RollbackUndo = {
	setup_id: 'before',
	mods: true,
	configs: false,
	settings: false,
	game: false,
	world: false,
	world_backup_id: null
};
const last: LastRollback = {
	setup_id: 'good',
	name: 'Known good',
	finished_at: '2026-12-21T10:00:00Z',
	start_failed: false,
	undo,
	lost: [],
	game: { build: '100', game_version: '1.0.21', game_files: 'held' }
};
const administrator = [
	actions.modsManage,
	actions.setupsManage,
	actions.gameUpdate,
	actions.backupsRestore
];

/** Shows the box of a last rollback that differs in over to someone who may do allowed. */
function open(
	over: Partial<LastRollback> = {},
	allowed: string[] = administrator,
	onopen?: () => void
) {
	cleanup();
	session.permissions = permissions('inst-a', allowed);
	render(LastRollbackBox, { instanceId: 'inst-a', last: { ...last, ...over }, onopen });
}

const box = () => text(screen.getByTestId('last-rollback'));
const links = () =>
	screen.queryAllByRole('link').map((link) => [text(link), link.getAttribute('href')]);

describe('the last rollback', () => {
	it('leads to undoing it and to the game it left alone, each with only those parts', () => {
		open();
		expect(box()).toContain('Rolled back to “Known good”');
		expect(box()).not.toContain('did not start');
		expect(links()).toEqual([
			['Undo this', '/instances/inst-a/setups?setup=before&parts=mods'],
			['Also go back to game 1.0.21', '/instances/inst-a/setups?setup=good&parts=game']
		]);
		open({ start_failed: true });
		expect(box()).toContain(', but the server did not start.');
	});

	it('opens the form on the page that shows it', async () => {
		const onopen = vi.fn();
		open(
			{ undo: { ...undo, game: true, world: true, world_backup_id: 'bk' } },
			administrator,
			onopen
		);
		expect(box()).not.toContain('cannot bring back');
		const link = screen.getByRole('link', { name: 'Undo this' });
		expect(await fireEvent.click(link), 'the browser does not follow it').toBe(false);
		expect(onopen).toHaveBeenCalledWith('before', {
			mods: true,
			configs: false,
			settings: false,
			game: true,
			worldBackupId: 'bk'
		});
	});

	it('says what cannot be brought back', () => {
		open({ undo: null, lost: ['mods', 'configs'], game: null });
		expect(box()).toContain('This cannot be undone');
		expect(links()).toEqual([]);
		open({ lost: ['world'] });
		expect(box()).toContain(
			'Valmin cannot bring back the world from before, so undoing this leaves it as it is.'
		);
		open({ lost: ['game', 'world'] });
		expect(box()).toContain('cannot bring back the game and the world from before');
		expect(box()).toContain('leaves them as they are.');
		expect(box()).not.toContain('This cannot be undone');
	});

	it('offers someone who manages mods only what they may do, and says who can do the rest', () => {
		open({}, [actions.modsManage]);
		expect(links().map(([label]) => label)).toEqual(['Undo this']);
		expect(box()).toContain('Ask an administrator to go back to game 1.0.21.');
		for (const part of [
			{ settings: true },
			{ game: true },
			{ world: true, world_backup_id: 'bk' }
		]) {
			const only = { ...undo, mods: false, ...part };
			open({ undo: only }, [actions.modsManage]);
			expect(links()).toEqual([]);
			expect(box()).toContain('Only an administrator can undo this.');
			open({ undo: only });
			expect(links()).toHaveLength(2);
		}
	});
});
