import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { SavedSetup } from '#lib/api/setups.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import {
	launch,
	instance,
	job,
	permissions,
	installedMod,
	savedSetup
} from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { flush } from '#lib/testing/interact.js';
import LastModChange from './last-mod-change.svelte';

const mod = { full_name: 'Author-Plugin', source: 'thunderstore', enabled: true } as const;

function setup(overrides: Partial<SavedSetup>): SavedSetup {
	return savedSetup({
		id: 'auto-1',
		name: 'Before updating Author-Plugin',
		created_at: '2026-11-23T10:00:00Z',
		created_by: 'sam',
		game_build_id: '100',
		game_version: null,
		world_name: 'World',
		automatic: true,
		mods: [{ ...mod, version: '1.0.0', side: 'unknown', locked: false, installed_as: 'explicit' }],
		configs_digest: 'd',
		...overrides
	});
}

const installed = [installedMod({ ...mod, version: '2.0.0' })];

const daemon = useDaemon();

const server = instance({ id: 'inst-a', name: 'Live', state: 'stopped' });

/** Answers the preview of the version auto-1. */
function answerPreview() {
	daemon.on('GET', '/instances/inst-a/setups/auto-1/preview', () =>
		Response.json({
			etag: 'e1',
			ready: true,
			stop_required: false,
			problems: [],
			skips: [],
			notices: [],
			current: { build: '100', launch: launch(), mods: [], configs: [] },
			setup: {
				...setup({}),
				instance: launch({ server_name: 'Old name' }),
				configs: [],
				world_backups: []
			}
		})
	);
}

describe('LastModChange', () => {
	it('names the version the mods changed since, and links to compare it first', async () => {
		const current = setup({ id: 'manual', name: 'Mine', automatic: false }).mods.map((m) => ({
			...m,
			version: '2.0.0'
		}));
		daemon.on('GET', '/instances/inst-a/setups', () =>
			Response.json({
				items: [setup({ id: 'manual', name: 'Mine', automatic: false, mods: current }), setup({})]
			})
		);
		render(LastModChange, { instance: server, installed });
		const line = await screen.findByTestId('last-mod-change');
		expect(line.textContent).toContain('Mods changed since “Before updating Author-Plugin”');
		expect(line.textContent).toContain('Author-Plugin 1.0.0 → 2.0.0');
		expect(line.textContent).toContain('by sam');
		expect(screen.getByRole('link', { name: 'Compare first' }).getAttribute('href')).toBe(
			'/instances/inst-a/setups?setup=auto-1'
		);
	});

	it('names a newer manual setup holding other mods, which stood in for the automatic one', async () => {
		daemon.on('GET', '/instances/inst-a/setups', () =>
			Response.json({
				items: [setup({ id: 'manual', name: 'Mine', automatic: false }), setup({ id: 'older' })]
			})
		);
		render(LastModChange, { instance: server, installed });
		const line = await screen.findByTestId('last-mod-change');
		expect(line.textContent).toContain('Mods changed since “Mine”');
		expect(screen.getByRole('link', { name: 'Compare first' }).getAttribute('href')).toBe(
			'/instances/inst-a/setups?setup=manual'
		);
	});

	it('looks past a newer version whose mods are the installed ones', async () => {
		const same = setup({}).mods.map((m) => ({ ...m, version: '2.0.0' }));
		daemon.on('GET', '/instances/inst-a/setups', () =>
			Response.json({
				items: [
					setup({ id: 'game', name: 'Before updating the game', created_by: 'Odin', mods: same }),
					setup({}),
					setup({ id: 'older', created_by: 'lee' })
				]
			})
		);
		render(LastModChange, { instance: server, installed });
		const line = await screen.findByTestId('last-mod-change');
		expect(line.textContent).toContain('Author-Plugin 1.0.0 → 2.0.0');
		expect(line.textContent).toContain('by sam');
		expect(line.textContent).not.toContain('config files changed');
	});

	it('says when an undo past a newer version changes config files, and leaves the settings', async () => {
		session.permissions = permissions('inst-a', [actions.modsManage, actions.setupsManage]);
		const same = setup({}).mods.map((m) => ({ ...m, version: '2.0.0' }));
		const game = setup({ id: 'game', mods: same, configs_digest: 'edited' });
		const settings = () => screen.findByRole<HTMLInputElement>('checkbox', { name: 'Settings' });
		answerPreview();
		for (const { items, passed } of [
			{ items: [game, setup({})], passed: true },
			{ items: [setup({}), setup({ id: 'older', configs_digest: 'edited' })], passed: false }
		]) {
			daemon.on('GET', '/instances/inst-a/setups', () => Response.json({ items }));
			render(LastModChange, { instance: server, installed });
			const line = await screen.findByTestId('last-mod-change');
			expect(line.textContent.includes('config files changed')).toBe(passed);
			await fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
			expect((await settings()).checked).toBe(!passed);
			cleanup();
		}
	});

	it('shows nothing when the mods are as the setup holds them', async () => {
		daemon.on('GET', '/instances/inst-a/setups', () => Response.json({ items: [setup({})] }));
		render(LastModChange, {
			instance: server,
			installed: [installedMod({ ...mod, version: '1.0.0' })]
		});
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/setups')).toHaveLength(1)
		);
		await flush();
		expect(screen.queryByTestId('last-mod-change')).toBeNull();
	});

	it('keeps the versions read for the mods installed now when an older read lands late', async () => {
		let release: () => void = () => {};
		const held = new Promise<void>((resolve) => (release = resolve));
		let reads = 0;
		daemon.on('GET', '/instances/inst-a/setups', async () => {
			if (++reads === 1) {
				await held;
				return Response.json({ items: [setup({ created_by: 'late' })] });
			}
			return Response.json({ items: [setup({})] });
		});
		const view = render(LastModChange, { instance: server, installed });
		await vi.waitFor(() => expect(reads).toBe(1));
		await view.rerender({ instance: server, installed: [...installed] });
		const line = await screen.findByTestId('last-mod-change');
		expect(line.textContent).toContain('by sam');

		release();
		await flush();
		expect(screen.getByTestId('last-mod-change').textContent).not.toContain('by late');
	});

	it('rolls back to that version right here, then has the page read the mods again', async () => {
		session.permissions = permissions('inst-a', [actions.modsManage]);
		daemon.on('GET', '/instances/inst-a/setups', () => Response.json({ items: [setup({})] }));
		answerPreview();
		daemon.on('POST', '/instances/inst-a/setups/auto-1/rollback', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ kind: 'setup_rollback', status: 'succeeded', progress: 100 }))
		);
		const onchange = vi.fn();
		render(LastModChange, { instance: server, installed, onchange });

		await fireEvent.click(await screen.findByRole('button', { name: 'Undo' }));
		const panel = screen.getByTestId('undo-mod-change');
		await within(panel).findByTestId('rollback-preview');
		await fireEvent.click(within(panel).getByRole('button', { name: 'Roll back' }));
		await fireEvent.click(
			within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' })
		);

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups/auto-1/rollback')).toHaveLength(1)
		);
		const request = daemon.requests('POST', '/instances/inst-a/setups/auto-1/rollback')[0];
		expect(request.body).toEqual({ mods_only: true });
		expect(request.headers['If-Match']).toBe('e1');
		await vi.waitFor(() => expect(onchange).toHaveBeenCalled());
	});
});
