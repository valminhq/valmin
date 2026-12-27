import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type InstanceState } from '#lib/api/instances.js';
import type {
	LastRollback,
	SavedSetup,
	SetupDetail,
	SetupGame,
	SetupPreview
} from '#lib/api/setups.js';
import type { Job } from '#lib/api/types.js';
import { session } from '#lib/state/session.svelte.js';
import { backup, envelope, instance, job, permissions, launch } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, flush } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import Page from './+page.svelte';

const app = vi.hoisted(() => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a/setups') }
}));

vi.mock('$app/state', () => app);
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const saved: SetupDetail = {
	id: 'setup-1',
	name: 'Working before update',
	created_at: '2026-09-28T12:00:00Z',
	created_by: 'sam',
	game_build_id: '100',
	game_version: '1.0.21',
	game_files: 'held',
	world_name: 'OldWorld',
	world_backup: {
		id: 'bk-1',
		world_name: 'OldWorld',
		created_at: '2026-09-28T11:00:00Z',
		consistent: true
	},
	world_backups_count: 1,
	world_backups_newest_at: '2026-09-28T11:00:00Z',
	world_backups: [
		{
			id: 'bk-1',
			world_name: 'OldWorld',
			created_at: '2026-09-28T11:00:00Z',
			consistent: true,
			available: true,
			trigger: 'manual',
			linked: true
		}
	],
	instance: launch({ world_name: 'OldWorld', backup_keep_cold: 5 }),
	mods: [
		{
			full_name: 'Author-Plugin',
			source: 'thunderstore',
			version: '1.0.0',
			side: 'client_required',
			enabled: false,
			locked: true,
			installed_as: 'explicit'
		}
	],
	configs: [{ file: 'plugin.cfg', content: 'enabled = false\n', sha256: 'saved', size_bytes: 16 }],
	config_tree: true,
	configs_truncated: false,
	automatic: false,
	light: false,
	world_pending: false,
	kept: false,
	configs_digest: 'digest-1'
};

function preview(overrides: Partial<SetupPreview> = {}): SetupPreview {
	return {
		etag: '"preview-fingerprint"',
		ready: true,
		stop_required: false,
		problems: [],
		skips: [],
		notices: [],
		current: {
			build: '200',
			game_version: null,
			launch: launch(),
			mods: [
				{
					full_name: 'Author-Plugin',
					source: 'hexium',
					version: '2.0.0',
					side: 'server_only',
					enabled: true,
					locked: false,
					installed_as: 'explicit'
				}
			],
			configs: [
				{ file: 'plugin.cfg', content: 'enabled = true\n', sha256: 'current', size_bytes: 15 }
			]
		},
		setup: saved,
		...overrides
	};
}

/** The list the daemon answers with, of a server on build 200. */
const listed = (
	items: SavedSetup[],
	game: Partial<SetupGame> = {},
	lastRollback: LastRollback | null = null
) =>
	Response.json({
		items,
		current_game: { build: '200', game_version: '1.0.32', game_files: 'held', ...game },
		setup_before_update: null,
		last_rollback: lastRollback
	});

const daemon = useDaemon();

function serve({
	state = 'stopped',
	result = preview()
}: { state?: InstanceState; result?: SetupPreview } = {}) {
	daemon.on('GET', '/instances/inst-a', () =>
		Response.json(instance({ id: 'inst-a', name: 'Live', state }))
	);
	daemon.on('GET', '/instances/inst-a/setups', () => listed([saved]));
	daemon.on('GET', '/instances/inst-a/backups', () =>
		Response.json({
			items: [
				backup(),
				backup({ id: 'bk-hot', consistent: false }),
				backup({ id: 'bk-other-mods', mods_match_current: false })
			],
			next_cursor: null
		})
	);
	daemon.on('GET', '/instances/inst-a/setups/setup-1/preview', () => Response.json(result));
}

/** The card under the title text. */
function card(title: string): HTMLElement {
	return screen.getByText(title).closest('[data-slot="card"]') as HTMLElement;
}

async function open() {
	render(Page);
	await screen.findByRole('heading', { name: 'Versions' });
}

beforeEach(() => {
	session.permissions = permissions('inst-a', [actions.setupsManage, actions.configRaw]);
});

describe('Saved setups', () => {
	it('does not load setup data without the right to manage setups or mods', async () => {
		session.permissions = permissions('inst-a', [actions.view]);
		render(Page);
		expect(screen.getByText("You don't have permission to see the mod history.")).toBeTruthy();
		expect(daemon.requests('GET', '/instances/inst-a/setups')).toHaveLength(0);
	});

	it('says what changed after each setup', async () => {
		serve();
		const older = {
			...saved,
			id: 'setup-0',
			name: 'Older',
			mods: [{ ...saved.mods[0], version: '0.9.0' }],
			configs_digest: 'digest-0'
		};
		daemon.on('GET', '/instances/inst-a/setups', () => listed([saved, older]));
		daemon.on('GET', '/instances/inst-a/mods', () =>
			Response.json({ mods: [{ ...saved.mods[0], version: '2.0.0' }], plugin_load: null })
		);
		await open();
		const toggles = screen.getAllByRole('button', { name: /^Roll back or compare: / });
		expect(screen.queryByTestId('setup-then'), 'closed rows stay one line').toBeNull();
		await fireEvent.click(toggles[0]);
		await screen.findByTestId('rollback-preview');
		expect(screen.queryByTestId('setup-then'), 'its rollback says it').toBeNull();
		await fireEvent.click(toggles[1]);
		await vi.waitFor(() =>
			expect(screen.getByTestId('setup-then').textContent?.trim()).toBe(
				'Then: Author-Plugin 0.9.0 → 1.0.0, config files changed'
			)
		);
	});

	it('compares the selected setup with another one', async () => {
		serve();
		const older: SetupDetail = {
			...saved,
			id: 'setup-0',
			name: 'Older',
			mods: [{ ...saved.mods[0], version: '0.9.0' }]
		};
		daemon.on('GET', '/instances/inst-a/setups', () => listed([saved, older]));
		daemon.on('GET', '/instances/inst-a/setups/setup-0', () => Response.json(older));
		await open();
		await fireEvent.click(screen.getAllByRole('button', { name: /^Roll back or compare: / })[0]);
		await screen.findByTestId('rollback-preview');
		expect(screen.queryByLabelText('Compare with')).toBeNull();
		await fireEvent.click(screen.getByRole('button', { name: 'Compare with another version' }));
		await fireEvent.change(screen.getByLabelText('Compare with'), { target: { value: 'setup-0' } });
		await screen.findByRole('columnheader', { name: /^Older/ });
		expect(screen.getByRole('columnheader', { name: 'This version' })).toBeTruthy();
		expect(screen.getByText('0.9.0')).toBeTruthy();
	});

	it('opens the setup a link names', async () => {
		app.page.url = new URL('http://localhost/instances/inst-a/setups?setup=setup-1');
		try {
			serve();
			await open();
			await screen.findByTestId('rollback-preview');
			expect(daemon.requests('GET', '/instances/inst-a/setups/setup-1/preview')).toHaveLength(1);
		} finally {
			app.page.url = new URL('http://localhost/instances/inst-a/setups');
		}
	});

	it('saves a named setup with only a consistent selected world backup', async () => {
		serve();
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		const selector = screen.getByLabelText(
			'World backup to save with this version'
		) as HTMLSelectElement;
		await vi.waitFor(() => expect(selector.options).toHaveLength(3));
		expect([...selector.options].map((option) => option.value)).toEqual(['next', '', 'bk-1']);
		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Working before update');
		await fireEvent.change(selector, { target: { value: 'bk-1' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/setups')[0].body).toEqual({
			name: 'Working before update',
			world_backup_id: 'bk-1'
		});
	});

	// Save version has no confirmation in front of it, so a second click must not save twice.
	it('holds Save version until the daemon answers', async () => {
		serve();
		let answer = () => {};
		const answered = new Promise<void>((resolve) => (answer = resolve));
		daemon.on('POST', '/instances/inst-a/setups', async () => {
			await answered;
			return Response.json(job());
		});
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		const save = screen.getByRole('button', { name: 'Save version' }) as HTMLButtonElement;

		await fireEvent.click(save);
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(save.disabled).toBe(true);
		answer();
	});

	it('backs up the world now and links it when chosen', async () => {
		session.permissions = permissions('inst-a', [actions.setupsManage, actions.backupsCreate]);
		serve();
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		const selector = screen.getByLabelText(
			'World backup to save with this version'
		) as HTMLSelectElement;
		await vi.waitFor(() => expect(selector.options).toHaveLength(4));
		await fireEvent.change(selector, { target: { value: 'now' } });
		await fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/setups')[0].body).toEqual({
			name: 'Working before update',
			back_up_world: true
		});
	});

	it('saves a light setup when package files are not kept', async () => {
		serve();
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		const saveCard = screen.getByTestId('save-version');
		await fireEvent.click(within(saveCard).getByRole('switch', { name: /Keep package files/ }));
		expect(
			within(saveCard).getByText(/It fails for a version the registry has removed/)
		).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/setups')[0].body).toEqual({
			name: 'Working before update',
			link_next_world_backup: true,
			light: true
		});
	});

	it('saves while running, waiting for the next update to link a world backup', async () => {
		session.permissions = permissions('inst-a', [actions.setupsManage, actions.backupsCreate]);
		serve({ state: 'running' });
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		const selector = screen.getByLabelText(
			'World backup to save with this version'
		) as HTMLSelectElement;
		await vi.waitFor(() => expect(selector.options).toHaveLength(3));
		expect([...selector.options].map((option) => option.value)).not.toContain('now');
		await fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/setups')[0].body).toEqual({
			name: 'Working before update',
			link_next_world_backup: true
		});
	});

	it('says a setup waits for the next update to link a world backup', async () => {
		serve();
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed([{ ...saved, world_backup: null, world_pending: true }])
		);
		await open();
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		expect(card('Versions').textContent).toContain(
			'The world is added at the next update, if the mods stay the same.'
		);
	});

	it('says once what every version shares instead of badging each', async () => {
		serve();
		daemon.on('GET', '/instances/inst-a/setups', () =>
			Response.json({
				items: [
					{ ...saved, id: 'a', name: 'A', automatic: true, configs_truncated: true },
					{ ...saved, id: 'b', name: 'B', automatic: true, configs_truncated: true }
				]
			})
		);
		await open();
		expect(screen.queryByText('Automatic')).toBeNull();
		expect(screen.queryByText('Some configs left out')).toBeNull();
		expect(card('Versions').textContent).toContain('Every version here skipped config files');
	});

	it('says who saved each setup', async () => {
		serve();
		await open();
		expect(card('Versions').textContent).toContain('by sam');
	});

	it('marks automatic setups, setups saved before full capture, and left-out files', async () => {
		serve();
		daemon.on('GET', '/instances/inst-a/setups', () =>
			Response.json({
				items: [
					{ ...saved, id: 'auto', name: 'Before rolling back', automatic: true, light: true },
					{ ...saved, id: 'old', name: 'Old', config_tree: false, configs_truncated: true }
				]
			})
		);
		await open();
		expect(screen.getByText('Automatic')).toBeTruthy();
		expect(screen.getByText('Light')).toBeTruthy();
		expect(screen.getByText('Top-level .cfg only')).toBeTruthy();
		const old = screen.getByText('Old').closest('li')!;
		expect(within(old).getByText('Some configs left out')).toBeTruthy();
		expect(
			screen.getAllByText(/skipped config files larger than 1 MiB/),
			'the limits are explained once, above the list'
		).toHaveLength(1);
	});

	// A server started from elsewhere after the page opened is stopped by the rollback too, and
	// the page must say so before it is confirmed.
	it('says players are disconnected once the server starts after the page opened', async () => {
		session.permissions = permissions('inst-a', [
			actions.setupsManage,
			actions.start,
			actions.stop,
			actions.backupsRestore
		]);
		serve({ state: 'stopped', result: preview({ stop_required: true }) });
		await open();

		socket.push({
			type: 'state',
			instance: 'inst-a',
			state: 'running',
			restart_required: false,
			pending_restart: false
		});
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');

		expect(screen.getByText(/Players are disconnected\./)).toBeTruthy();
	});

	it('opens the setup and world backup a link names', async () => {
		session.permissions = permissions('inst-a', [actions.setupsManage, actions.backupsRestore]);
		app.page.url = new URL('http://localhost/instances/inst-a/setups?setup=setup-1&world=bk-1');
		try {
			serve();
			await open();
			await screen.findByTestId('rollback-preview');
			expect(screen.getByRole<HTMLInputElement>('checkbox', { name: 'World' }).checked).toBe(true);
		} finally {
			app.page.url = new URL('http://localhost/instances/inst-a/setups');
		}
	});

	it('opens the undo of the last rollback with its parts, and a version opened by hand with the defaults', async () => {
		serve();
		const before = { ...saved, id: 'before', name: 'Before rolling back' };
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed(
				[before, saved],
				{},
				{
					setup_id: saved.id,
					name: saved.name,
					finished_at: '2026-12-21T10:00:00Z',
					start_failed: false,
					undo: {
						setup_id: 'before',
						mods: false,
						configs: true,
						settings: false,
						game: false,
						world: false,
						world_backup_id: null
					},
					lost: [],
					game: null
				}
			)
		);
		const previews = '/instances/inst-a/setups/before/preview';
		daemon.on('GET', previews, () => Response.json(preview({ setup: before })));
		await open();
		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		const ticked = async () => {
			await screen.findByTestId('rollback-preview');
			return screen
				.getAllByRole<HTMLInputElement>('checkbox')
				.filter((box) => box.checked)
				.map((box) => box.closest('label, [role=group]')?.textContent?.trim().split(/\s/)[0]);
		};
		const row = screen.getByRole('button', { name: /^Roll back or compare: Before/ });
		await click(row);
		expect(await ticked()).toEqual(['Mods', 'Configs', 'Settings']);
		expect(scroll).not.toHaveBeenCalled();

		await click(screen.getByRole('link', { name: 'Undo this' }));
		await vi.waitFor(async () => expect(await ticked()).toEqual(['Configs']));
		expect(scroll).toHaveBeenCalledOnce();
		await click(screen.getByRole('link', { name: 'Undo this' }));
		await vi.waitFor(() =>
			expect(scroll, 'also for the version already open').toHaveBeenCalledTimes(2)
		);
		await vi.waitFor(async () => expect(await ticked()).toEqual(['Configs']));
		expect(Object.fromEntries(daemon.requests('GET', previews).at(-1)!.query)).toEqual({
			mods: 'false',
			mods_only: 'true'
		});

		await click(row);
		expect(screen.queryByTestId('rollback-preview')).toBeNull();
		await click(row);
		expect(await ticked()).toEqual(['Mods', 'Configs', 'Settings']);
	});

	it('marks on a closed row only the game and the world that are special to it', async () => {
		serve();
		const { world_backup: _, ...plain } = saved;
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed([
				{ ...plain, id: 'now', name: 'Same game', game_build_id: '200', game_version: '1.0.32' },
				{ ...saved, id: 'old', name: 'Old game' },
				{
					...saved,
					id: 'gone',
					name: 'Lost game',
					game_files: 'missing',
					world_backup: { ...saved.world_backup!, available: false }
				},
				{ ...plain, id: 'twin', name: 'Twin game', game_version: '1.0.32' }
			])
		);
		await open();
		const row = (name: string) =>
			screen.getByRole('button', { name: new RegExp(`^Roll back or compare: ${name}`) });
		const marks = (name: string) =>
			[...row(name).querySelectorAll('[data-slot="badge"]')].map((badge) => badge.textContent);
		expect(marks('Same game')).toEqual([]);
		expect(marks('Old game')).toEqual(['Game 1.0.21', 'World']);
		expect(marks('Lost game')).toEqual([]);
		expect(marks('Twin game'), 'same version, other build').toEqual(['Game build 100']);
	});

	it('says what a version keeps, and what it does not', async () => {
		serve();
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed([saved, { ...saved, id: 'gone', name: 'Lost game', game_files: 'missing' }])
		);
		await open();
		const [first, second] = screen.getAllByRole('button', { name: /^Roll back or compare: / });
		await fireEvent.click(first);
		expect(screen.getByTestId('setup-keeps').textContent).toMatch(
			/^Keeps: game 1\.0\.21 · mods · world from /
		);
		await fireEvent.click(second);
		expect(screen.getByTestId('setup-keeps').textContent).toMatch(/^Keeps: mods · world from /);
		expect(screen.getByText('Game 1.0.21 is no longer on this host.')).toBeTruthy();
	});

	it('tells only someone who may keep a version to do so', async () => {
		for (const [held, told] of [
			[actions.setupsManage, true],
			[actions.modsManage, false]
		] as const) {
			session.permissions = permissions('inst-a', [held]);
			serve();
			daemon.on('GET', '/instances/inst-a/setups', () =>
				listed([{ ...saved, game_files: 'unheld' }])
			);
			await open();
			await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
			const note = screen.getByText(/Prune cache can delete it/);
			expect(note.textContent.includes('Keep this version to hold it.')).toBe(told);
			cleanup();
		}
	});

	it('reads the versions again once a server that was changing settles', async () => {
		serve({ state: 'updating' });
		await open();
		const push = (state: InstanceState) =>
			socket.push({
				type: 'state',
				instance: 'inst-a',
				state,
				restart_required: false,
				pending_restart: false
			});
		const reads = () => daemon.requests('GET', '/instances/inst-a/setups');
		daemon.on('GET', '/instances/inst-a', () =>
			Response.json(instance({ id: 'inst-a', name: 'Live', state: 'stopped' }))
		);
		expect(reads()).toHaveLength(1);
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed([{ ...saved, id: 'new', name: 'Before updating to game 1.0.32' }, saved])
		);
		push('stopped');
		expect(
			await screen.findByRole('button', { name: /Before updating to game 1\.0\.32/ })
		).toBeTruthy();
		push('stopped');
		await flush();
		expect(reads()).toHaveLength(2);
	});

	it('keeps rollback unavailable while the server is starting', async () => {
		serve({ state: 'starting' });
		await open();
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		expect(screen.getByRole('button', { name: 'Roll back' }).hasAttribute('disabled')).toBe(true);
		expect(
			screen.getAllByText('Wait for this server to finish starting or stopping.')
		).toHaveLength(2);
	});

	it('says a server in error needs a check before setups can be saved or rolled back', async () => {
		serve({ state: 'error' });
		await open();
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		expect(screen.getByText('This server needs a check first; open its overview.')).toBeTruthy();
		expect(screen.getByTestId('rollback-check')).toBeTruthy();
	});

	it('deletes the selected setup through a job after confirmation', async () => {
		serve();
		daemon.on('DELETE', '/instances/inst-a/setups/setup-1', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await open();
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		await fireEvent.click(screen.getByRole('button', { name: 'Delete this version' }));
		const dialog = screen.getByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText(/Type Live to confirm/), {
			target: { value: 'Live' }
		});
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Delete version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('DELETE', '/instances/inst-a/setups/setup-1')).toHaveLength(1)
		);
		expect(daemon.requests('DELETE', '/instances/inst-a/backups/bk-1')).toHaveLength(0);
	});

	it('keeps a version and its game, and offers to delete it only once released', async () => {
		serve();
		let kept = false;
		daemon.on('GET', '/instances/inst-a/setups', () =>
			listed([{ ...saved, automatic: true, kept }])
		);
		daemon.on('PATCH', '/instances/inst-a/setups/setup-1', () => {
			kept = !kept;
			return new Response(null, { status: 204 });
		});
		render(Page);
		await fireEvent.click(await screen.findByRole('button', { name: /Working before update/ }));
		expect(screen.getByText(/it stays with game 1\.0\.21, about 2 GB, until/)).toBeTruthy();
		expect(screen.queryByText('Kept')).toBeNull();
		const remove = () =>
			screen.getByRole<HTMLButtonElement>('button', { name: 'Delete this version' });
		expect(remove().disabled).toBe(false);

		await fireEvent.click(screen.getByRole('button', { name: 'Keep this version' }));
		expect(await screen.findByText('Kept')).toBeTruthy();
		expect(screen.getByText(/the next mod or game change can remove it/)).toBeTruthy();
		expect(remove().disabled).toBe(true);
		const release = screen.getByRole<HTMLButtonElement>('button', {
			name: 'Stop keeping this version'
		});
		await vi.waitFor(() => expect(release.disabled).toBe(false));
		await fireEvent.click(release);
		await screen.findByRole('button', { name: 'Keep this version' });
		await vi.waitFor(() => expect(remove().disabled).toBe(false));
		expect(daemon.requests('PATCH', '/instances/inst-a/setups/setup-1').map((r) => r.body)).toEqual(
			[{ kept: true }, { kept: false }]
		);
	});

	it('closes a version that was gone when it was to be kept', async () => {
		serve();
		daemon.on('PATCH', '/instances/inst-a/setups/setup-1', () => {
			daemon.on('GET', '/instances/inst-a/setups', () => listed([]));
			return envelope(404, 'not_found', 'Not found.');
		});
		render(Page);
		await fireEvent.click(await screen.findByRole('button', { name: /Working before update/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Keep this version' }));
		expect(await screen.findByText('Not found.')).toBeTruthy();
		expect(await screen.findByText('No versions saved for this server yet.')).toBeTruthy();
	});

	it('leaves a version as it was when keeping it fails', async () => {
		serve();
		daemon.on('PATCH', '/instances/inst-a/setups/setup-1', () =>
			envelope(500, 'internal', 'Something went wrong.')
		);
		render(Page);
		await fireEvent.click(await screen.findByRole('button', { name: /Working before update/ }));
		await fireEvent.click(screen.getByRole('button', { name: 'Keep this version' }));
		expect(await screen.findByText('Something went wrong.')).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Keep this version' })).toBeTruthy();
	});

	it('keeps the game with a new version only when asked', async () => {
		serve();
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ status: 'succeeded' })));
		render(Page);
		const save = await screen.findByRole('button', { name: 'Save version' });
		await fireEvent.click(save);
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		await vi.waitFor(() => expect((save as HTMLButtonElement).disabled).toBe(false));

		await fireEvent.click(screen.getByRole('switch', { name: 'Keep the game too (about 2 GB)' }));
		await fireEvent.click(save);
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(2)
		);
		const [plain, kept] = daemon
			.requests('POST', '/instances/inst-a/setups')
			.map((r) => r.body as { kept?: boolean });
		expect(plain.kept).toBeUndefined();
		expect(kept.kept).toBe(true);
	});

	it('offers to keep no game with a new version when Valmin has no copy of it', async () => {
		serve();
		daemon.on(
			'PATCH',
			'/instances/inst-a/setups/setup-1',
			() => new Response(null, { status: 204 })
		);
		daemon.on('POST', '/instances/inst-a/setups', () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ status: 'succeeded' })));
		render(Page);
		const keep = await screen.findByRole<HTMLButtonElement>('switch', {
			name: 'Keep the game too (about 2 GB)'
		});
		await fireEvent.click(keep);
		daemon.on('GET', '/instances/inst-a/setups', () => listed([saved], { game_files: 'missing' }));
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await fireEvent.click(screen.getByRole('button', { name: 'Keep this version' }));
		await vi.waitFor(() => expect(keep.disabled).toBe(true));
		expect(
			screen.getByText(/Valmin has no copy of game 1\.0\.32, which this server runs/)
		).toBeTruthy();
		await fireEvent.click(screen.getByRole('button', { name: 'Save version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/setups')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/setups')[0].body).not.toHaveProperty('kept');
	});

	// The reload after a job keeps the page in place instead of flashing it back to "Loading…".
	it('keeps the page on screen while the list is re-read after a delete', async () => {
		serve();
		daemon.on('DELETE', '/instances/inst-a/setups/setup-1', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ status: 'succeeded' })));
		await open();
		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		await fireEvent.click(screen.getByRole('button', { name: 'Delete this version' }));
		const dialog = screen.getByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText(/Type Live to confirm/), {
			target: { value: 'Live' }
		});
		daemon.on('GET', '/instances/inst-a/setups', () => new Promise<Response>(() => {}));
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Delete version' }));
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/setups')).toHaveLength(2)
		);

		expect(screen.queryByText('Loading…')).toBeNull();
		expect(screen.getByRole('heading', { name: 'Versions' })).toBeTruthy();
	});

	/** Serves a rollback of the server that runs, whose row is what the returned function was last given. */
	function rollingBack() {
		let row = job({ kind: 'setup_rollback', message: 'copying the game', cancellable: true });
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({ items: [job({ job_id: 'job-2', kind: 'stop' }), row], next_cursor: null })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(row));
		return (next: typeof row) => (row = next);
	}

	it('finds a running rollback again after a reload, and lets it be cancelled', async () => {
		session.permissions = permissions('inst-a', [actions.modsManage]);
		serve();
		const becomes = rollingBack();
		daemon.on('POST', '/jobs/job-1/cancel', () => new Response(null, { status: 204 }));
		await open();
		const found = await screen.findByTestId('found-rollback');
		expect(found.textContent).toContain('Rolling back this server');
		await within(found).findByText(/copying the game/i);

		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		const again = screen.getByRole('button', { name: 'Roll back' });
		expect(again.hasAttribute('disabled')).toBe(true);

		await fireEvent.click(within(found).getByRole('button', { name: 'Cancel' }));
		await vi.waitFor(() => expect(daemon.requests('POST', '/jobs/job-1/cancel')).toHaveLength(1));
		const ended = { kind: 'setup_rollback', status: 'cancelled' as const };
		becomes(job({ ...ended, message: 'cancelled; nothing was changed' }));
		socket.push({ type: 'job', id: 'job-1', ...ended, progress: 100, message: '' });
		await within(found).findByText(/nothing was changed/i);
		expect(found.textContent).toContain('Last rollback');
		await vi.waitFor(() => expect(again.hasAttribute('disabled')).toBe(false));
	});

	it('shows a running rollback without Cancel to someone who may not roll back', async () => {
		serve();
		rollingBack();
		await open();
		const found = await screen.findByTestId('found-rollback');
		await within(found).findByText(/copying the game/i);
		expect(within(found).queryByRole('button', { name: 'Cancel' })).toBeNull();
	});

	it('shows a rollback it started itself only in the version it goes back to', async () => {
		session.permissions = permissions('inst-a', [actions.modsManage]);
		serve();
		const rollback = (id: string, status: Job['status']) =>
			job({ job_id: id, kind: 'setup_rollback', status, cancellable: status === 'running' });
		let rows = [rollback('job-1', 'running')];
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({ items: rows, next_cursor: null })
		);
		for (const id of ['job-1', 'job-3']) {
			daemon.on('GET', `/jobs/${id}`, () => Response.json(rows.find((row) => row.job_id === id)));
		}
		daemon.on('POST', '/instances/inst-a/setups/setup-1/rollback', () => {
			rows = [rollback('job-3', 'running'), ...rows];
			return Response.json(rows[0]);
		});
		const ends = (id: string) => {
			rows = rows.map((row) => (row.job_id === id ? rollback(id, 'succeeded') : row));
			const ended = { kind: 'setup_rollback', status: 'succeeded', progress: 100, message: '' };
			socket.push({ type: 'job', id, ...ended });
		};
		/** Changes the server's state, after which the page reads everything again. */
		const readsAgain = async () => {
			const reads = () => daemon.requests('GET', '/instances/inst-a/jobs').length;
			const before = reads();
			for (const state of ['stopping', 'stopped'] as const) {
				const flags = { restart_required: false, pending_restart: false };
				socket.push({ type: 'state', instance: 'inst-a', state, ...flags });
			}
			await vi.waitFor(() => expect(reads()).toBeGreaterThan(before));
			await flush();
		};

		await open();
		await screen.findByTestId('found-rollback');
		ends('job-1');
		await screen.findByText('Last rollback');

		await fireEvent.click(screen.getByRole('button', { name: /^Roll back or compare: / }));
		await screen.findByTestId('rollback-preview');
		const again = screen.getByRole('button', { name: 'Roll back' });
		await fireEvent.click(again);
		await fireEvent.click(
			within(screen.getByRole('dialog')).getByRole('button', { name: 'Roll back' })
		);
		await within(screen.getByTestId('setup-rollback')).findByRole('button', { name: 'Cancel' });
		await readsAgain();
		expect(screen.queryByTestId('found-rollback')).toBeNull();
		expect(screen.getAllByRole('button', { name: 'Cancel' })).toHaveLength(1);

		ends('job-3');
		await vi.waitFor(() => expect(again.hasAttribute('disabled')).toBe(false));
		expect(screen.queryByTestId('found-rollback')).toBeNull();
	});
});
