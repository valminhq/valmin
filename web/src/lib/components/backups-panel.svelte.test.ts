import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Backup, BackupRemoval } from '#lib/api/backups.js';
import { worldTooNew } from '#lib/blocked.js';
import { actions, type Instance, type WorldOnDisk } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { click, flush, text } from '#lib/testing/interact.js';
import { backup, envelope, instance, job, permissions } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import BackupsPanel from './backups-panel.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));
const nav = vi.hoisted(() => ({
	url: new URL('http://localhost/instances/inst-a/backups'),
	goto: vi.fn()
}));
vi.mock('$app/state', () => ({
	page: {
		get url() {
			return nav.url;
		},
		state: {}
	}
}));
vi.mock('$app/navigation', () => ({ goto: nav.goto }));

const list = '/instances/inst-a/backups';
const daemon = useDaemon();

function world(overrides: Partial<WorldOnDisk> = {}): WorldOnDisk {
	return {
		name: 'MyWorld',
		dir: 'worlds_local',
		layout: 'directory',
		bytes: 40 * 1024 * 1024,
		db_bytes: 1024,
		fwl_bytes: 64,
		modified_at: '2026-09-20T12:00:00Z',
		loaded: true,
		complete: true,
		game_backup: false,
		...overrides
	};
}

/** Renders the panel for a member holding `held`, once the catalogue's first read settles. */
async function open(
	held: string[],
	{
		archives = [backup()],
		row = instance(),
		worlds = [world()],
		removals = {}
	}: {
		archives?: Backup[];
		row?: Instance;
		worlds?: WorldOnDisk[];
		removals?: { consistent?: BackupRemoval[]; bestEffort?: BackupRemoval[] };
	} = {}
) {
	daemon.on('GET', list, () =>
		Response.json({
			items: archives,
			next_cursor: null,
			removed_by_next_consistent: removals.consistent ?? [],
			removed_by_next_best_effort: removals.bestEffort ?? []
		})
	);
	daemon.on('GET', '/instances/inst-a/worlds', () =>
		Response.json({ items: worlds, next_cursor: null })
	);
	session.permissions = permissions('inst-a', held);
	const view = render(BackupsPanel, { instance: row });
	if (held.includes(actions.backupsList))
		await screen.findAllByText(archives.length ? 'Size' : 'Nothing has been backed up yet');
	return view;
}

/** Answers the rollback preview of setup-1, which can restore the archive `older`. */
function mockPreview() {
	daemon.on('GET', '/instances/inst-a/setups/setup-1/preview', () =>
		Response.json({
			etag: 'e1',
			ready: true,
			stop_required: false,
			problems: [],
			skips: [],
			notices: [],
			current: { build: '100', launch: {}, mods: [], configs: [] },
			setup: {
				id: 'setup-1',
				name: 'Before updating Ns-A',
				mods: [],
				instance: {},
				configs: [],
				world_backups: [
					{ id: 'older', world_name: 'World', created_at: '2026-09-20T12:00:00Z', consistent: true }
				]
			}
		})
	);
}

/** Waits for the rollback under the archive's row and asserts it chose that archive's world. */
async function expectRollbackWithWorld(archiveId: string) {
	const panel = await screen.findByTestId('restore-with-mods');
	await within(panel).findByTestId('rollback-preview');
	const chosen = within(panel)
		.getAllByRole<HTMLInputElement>('radio')
		.find((radio) => radio.checked);
	expect(chosen?.value).toBe(archiveId);
	return panel;
}

/** Opens Restore on the row at index and takes the dialog's offer to roll back with its mods. */
async function rollBackFromRestore(index = 0) {
	await click(screen.getAllByRole('button', { name: /^Restore the backup from/ })[index]);
	const warning = within(await screen.findByRole('dialog')).getByTestId('restore-mods-warning');
	await click(within(warning).getByRole('button', { name: /^Roll back to .* instead$/ }));
	await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
}

const button = (name: string | RegExp) => screen.getByRole('button', { name });
const disabled = (el: HTMLElement) => (el as HTMLButtonElement).disabled;
/** Every row's icon action whose accessible name matches, top row first, such as /^Download /. */
const rowActions = (name: RegExp) =>
	[...screen.queryAllByRole('button'), ...screen.queryAllByRole('link')].filter((el) =>
		name.test(el.getAttribute('aria-label') ?? '')
	);
/** The top row's icon action whose accessible name matches, or null. */
const rowAction = (name: RegExp): HTMLElement | null => rowActions(name)[0] ?? null;

/** Presses the open confirmation's confirm button, which asks for no typed name. */
async function confirmPlain(confirmLabel: string) {
	const dialog = await screen.findByRole('dialog');
	expect(within(dialog).queryByLabelText(/to confirm/), 'no name to type').toBeNull();
	await click(within(dialog).getByRole('button', { name: confirmLabel }));
}

/** Types `name` into the open confirmation and presses its confirm button. */
async function confirmTyping(name: string, confirmLabel: string) {
	const dialog = await screen.findByRole('dialog');
	const confirm = within(dialog).getByRole('button', { name: confirmLabel });
	expect(disabled(confirm), 'nothing confirms before the name is typed').toBe(true);
	await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
		target: { value: name }
	});
	await click(confirm);
}

describe('the backups panel', () => {
	// Four capabilities, each gating its own control, and retention is instance.settings
	// rather than any of them (ADR-121, ADR-126).
	it('carries the world import panel for a holder of world.import', async () => {
		await open([actions.backupsList, actions.worldImport]);
		expect(screen.getByText('Import a world')).toBeTruthy();
		expect(screen.getByLabelText('World folder')).toBeTruthy();
	});

	// Every state message re-reads the list, and replies can land out of order.
	it('shows the newest read of the list, not a late older one', async () => {
		const { rerender } = await open([actions.backupsList, actions.backupsRestore], {
			archives: [backup({ id: 'a' })]
		});
		let releaseOlder = () => {};
		const older = new Promise<void>((resolve) => (releaseOlder = resolve));
		let reads = 0;
		daemon.on('GET', list, async () => {
			const archives = ++reads === 1 ? [backup({ id: 'a' }), backup({ id: 'pruned' })] : [];
			if (reads === 1) await older;
			return Response.json({
				items: archives,
				next_cursor: null,
				removed_by_next_consistent: [],
				removed_by_next_best_effort: []
			});
		});

		await rerender({ instance: instance() });
		await vi.waitFor(() => expect(reads).toBe(1));
		await rerender({ instance: instance() });
		await screen.findByText('Nothing has been backed up yet');
		releaseOlder();
		await flush();

		expect(screen.getByText('Nothing has been backed up yet')).toBeTruthy();
		expect(screen.queryByRole('button', { name: /^Restore the backup from/ })).toBeNull();
	});

	it('stays loading while a newer read of the list is still out', async () => {
		const answers: (() => void)[] = [];
		daemon.on('GET', list, async () => {
			await new Promise<void>((resolve) => answers.push(resolve));
			return Response.json({
				items: [backup()],
				next_cursor: null,
				removed_by_next_consistent: [],
				removed_by_next_best_effort: []
			});
		});
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [world()], next_cursor: null })
		);
		session.permissions = permissions('inst-a', [actions.backupsList]);
		const { rerender } = render(BackupsPanel, { instance: instance() });
		await vi.waitFor(() => expect(answers).toHaveLength(1));
		await rerender({ instance: instance() });
		await vi.waitFor(() => expect(answers).toHaveLength(2));

		answers[0]();
		await flush();
		expect(screen.queryByText('Nothing has been backed up yet')).toBeNull();

		answers[1]();
		expect(await screen.findAllByText('Size')).toBeTruthy();
	});

	// A page asked for before the list was read again no longer follows the list on screen.
	it('drops an older page that lands after the list was read again', async () => {
		let answerOlder = () => {};
		const older = new Promise<void>((resolve) => (answerOlder = resolve));
		let firstPages = 0;
		daemon.on('GET', list, async (r) => {
			if (r.query.get('cursor') === 'page-2') {
				await older;
				return Response.json({
					items: [backup({ id: 'old', world_name: 'Stale' })],
					next_cursor: null,
					removed_by_next_consistent: [],
					removed_by_next_best_effort: []
				});
			}
			firstPages++;
			return Response.json({
				items: [backup({ id: `new-${firstPages}`, world_name: `First${firstPages}` })],
				next_cursor: firstPages === 1 ? 'page-2' : 'page-2b',
				removed_by_next_consistent: [],
				removed_by_next_best_effort: []
			});
		});
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [world()], next_cursor: null })
		);
		session.permissions = permissions('inst-a', [actions.backupsList]);
		const { rerender } = render(BackupsPanel, { instance: instance() });
		await screen.findByText('First1');

		await click(screen.getByRole('button', { name: 'Load older backups' }));
		await rerender({ instance: instance() });
		await screen.findByText('First2');
		answerOlder();
		await flush();

		expect(screen.queryByText('Stale')).toBeNull();
		expect(screen.getByRole('button', { name: 'Load older backups' })).toBeTruthy();
	});

	it('shows a list-only member the catalogue and no control', async () => {
		await open([actions.backupsList]);

		expect(screen.getByText('Consistent')).toBeTruthy();
		for (const name of ['Stop and back up', 'Back up without stopping', /^Restore/]) {
			expect(screen.queryByRole('button', { name }), String(name)).toBeNull();
		}
		expect(rowAction(/^Delete /)).toBeNull();
		expect(rowAction(/^Download /)).toBeNull();
		expect(screen.queryByText('Backup settings')).toBeNull();
	});

	// A screen reader lists buttons by name; one "Restore" per row says nothing about which.
	it('names each row’s actions after its row', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.worldImport], {
			archives: [
				backup({ id: 'a', created_at: '2026-09-20T12:00:00Z' }),
				backup({ id: 'b', created_at: '2026-09-19T12:00:00Z' })
			],
			worlds: [
				world(),
				world({ name: 'MyWorld_backup_auto-1', loaded: false, game_backup: true }),
				world({ name: 'MyWorld_backup_auto-2', loaded: false, game_backup: true })
			]
		});
		await screen.findByText('Game backups');

		const names = (pattern: RegExp) =>
			screen.getAllByRole('button', { name: pattern }).map((b) => b.getAttribute('aria-label'));
		for (const pattern of [/^Restore the backup from/, /^Restore \(/]) {
			const found = names(pattern);
			expect(found, String(pattern)).toHaveLength(2);
			expect(new Set(found).size, String(pattern)).toBe(2);
		}
	});

	it('tells a member who cannot list backups so, and shows no catalogue', async () => {
		await open([actions.view]);

		expect(screen.getByText('Backups are not available to you.')).toBeTruthy();
		expect(screen.queryByText('Newest backup')).toBeNull();
		expect(screen.queryByText('Worlds on disk')).toBeNull();
	});

	it('gives each capability its own control', async () => {
		await open([
			actions.backupsList,
			actions.backupsCreate,
			actions.backupsDownload,
			actions.backupsRestore,
			actions.settings
		]);

		expect(button('Stop and back up')).toBeTruthy();
		expect(rowAction(/^Download /)!.getAttribute('href')).toBe(
			'/api/v1/instances/inst-a/backups/bk-1/download'
		);
		expect(button(/^Restore the backup from/)).toBeTruthy();
		expect(rowAction(/^Delete /)).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe(
			'/instances/inst-a/settings#backups'
		);
	});

	it('marks a backup a saved setup keeps and does not offer to delete it', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [backup({ kept_for_setup: true, linked_setups: [{ id: 's1', name: 'Working' }] })]
		});
		const kept = screen.getByRole('link', { name: 'Kept with a version' });
		expect(kept.getAttribute('href')).toBe('/instances/inst-a/setups?setup=s1');
		const del = rowAction(/^Delete /)!;
		expect(disabled(del)).toBe(true);
		const note = document.getElementById(del.getAttribute('aria-describedby') ?? '');
		expect(note?.textContent).toContain('can be deleted once no version in Mod history keeps it');
	});

	it('keeps a backup, and offers to delete it only once it is no longer kept', async () => {
		const archives = [backup()];
		await open([actions.backupsList, actions.backupsRestore], { archives });
		daemon.on('PATCH', '/instances/inst-a/backups/bk-1', ({ body }) => {
			archives[0] = backup(body as Partial<Backup>);
			return new Response(null, { status: 204 });
		});
		expect(screen.queryByText('Kept')).toBeNull();

		await click(rowAction(/^Keep the backup from/)!);
		expect(await screen.findByText('Kept')).toBeTruthy();
		const del = rowAction(/^Delete /)!;
		expect(disabled(del)).toBe(true);
		const note = document.getElementById(del.getAttribute('aria-describedby') ?? '');
		expect(note?.textContent).toContain('until you stop keeping it');

		await click(rowAction(/^Stop keeping the backup from/)!);
		await vi.waitFor(() => expect(screen.queryByText('Kept')).toBeNull());
		expect(disabled(rowAction(/^Delete /)!)).toBe(false);
		expect(
			daemon.requests('PATCH', '/instances/inst-a/backups/bk-1').map((request) => request.body)
		).toEqual([{ kept: true }, { kept: false }]);
	});

	it('keeps a backup on an older page without losing its row', async () => {
		daemon.on('GET', list, ({ query }) =>
			Response.json(
				query.get('cursor')
					? { items: [backup({ id: 'old', world_name: 'OldWorld' })], next_cursor: null }
					: {
							items: [backup({ id: 'new' })],
							next_cursor: 'older',
							removed_by_next_consistent: [],
							removed_by_next_best_effort: []
						}
			)
		);
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [], next_cursor: null })
		);
		daemon.on('PATCH', '/instances/inst-a/backups/old', () => new Response(null, { status: 204 }));
		session.permissions = permissions('inst-a', [actions.backupsList, actions.backupsRestore]);
		render(BackupsPanel, { instance: instance() });
		await click(await screen.findByRole('button', { name: 'Load older backups' }));
		await screen.findByText('OldWorld');

		await click(screen.getAllByRole('button', { name: /^Keep the backup from/ })[1]);
		expect(await screen.findByText('Kept')).toBeTruthy();
		expect(screen.getByText('OldWorld')).toBeTruthy();
	});

	it('leaves keeping a backup to whoever may restore', async () => {
		await open([actions.backupsList], { archives: [backup({ kept: true })] });
		expect(screen.getByText('Kept')).toBeTruthy();
		expect(rowAction(/^(Keep|Stop keeping) /)).toBeNull();
	});

	it('offers Upload now only once an off-host destination is set up and enabled', async () => {
		const summary = { destination_id: null, enabled: false, pending: 0, failed: 0 };
		daemon.on('GET', '/instances/inst-a/remote-copies', () =>
			Response.json({ items: [], next_cursor: null, summary })
		);
		const view = await open([actions.backupsList, actions.backupsCreate]);
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/remote-copies')).toHaveLength(1)
		);
		expect(rowAction(/^Upload .* now$/)).toBeNull();
		view.unmount();

		summary.destination_id = 'dest-1' as never;
		const disabledView = await open([actions.backupsList, actions.backupsCreate]);
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/remote-copies')).toHaveLength(2)
		);
		expect(rowAction(/^Upload .* now$/), 'not while remote storage is disabled').toBeNull();
		disabledView.unmount();

		summary.enabled = true as never;
		await open([actions.backupsList, actions.backupsCreate]);
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/remote-copies')).toHaveLength(3)
		);
		await vi.waitFor(() => expect(rowAction(/^Upload .* now$/)).toBeTruthy());
	});

	// The two controls are not two speeds of one thing: a quiesced archive
	// stops the server, which is what makes it trustworthy; a hot copy may not restore.
	it('sends the mode the operator chose, and says what each costs', async () => {
		await open([actions.backupsList, actions.backupsCreate]);
		daemon.on('POST', list, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		expect(
			screen.queryByText(/half-written save/),
			'a stopped server copies a still world'
		).toBeNull();

		await click(button('Stop and back up'));
		await vi.waitFor(() => expect(daemon.requests('POST', list)).toHaveLength(1));
		expect(daemon.requests('POST', list)[0].query.get('mode')).toBe('quiesced');
	});

	// Restart and Stop ask first; this takes a running server offline just the same.
	it('asks before stopping a running server for a backup', async () => {
		await open([actions.backupsList, actions.backupsCreate], {
			row: instance({ state: 'running', backup_keep_cold: 2 }),
			removals: { consistent: [{ id: 'b-old', created_at: '2026-09-18T23:05:00Z' }] }
		});
		daemon.on('POST', list, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(button('Stop and back up'));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('Connected players are disconnected');
		expect(text(dialog)).toContain('Retention then removes the backup from');
		expect(daemon.requests('POST', list), 'nothing sent before the answer').toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Stop and back up' }));
		await vi.waitFor(() => expect(daemon.requests('POST', list)).toHaveLength(1));
		expect(daemon.requests('POST', list)[0].query.get('mode')).toBe('quiesced');
	});

	// Players are waited for as Stop waits for them, on by default while any are connected.
	it('waits for connected players before stopping for a backup', async () => {
		await open([actions.backupsList, actions.backupsCreate, actions.statsRead], {
			row: instance({ state: 'running' })
		});
		daemon.on('GET', '/instances/inst-a/stats', () =>
			Response.json({ available: true, players: 3 })
		);
		daemon.on('POST', list, () => Response.json(job({ kind: 'chain' }), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'chain' })));

		await click(button('Stop and back up'));
		const dialog = await screen.findByRole('dialog');
		const wait = within(dialog).getByRole('switch', {
			name: 'Wait until no players are connected'
		});
		await vi.waitFor(() => expect(wait.getAttribute('aria-checked')).toBe('true'));
		expect(text(dialog)).toContain('The server stops once every player has left');

		await click(within(dialog).getByRole('button', { name: 'Stop and back up' }));
		await vi.waitFor(() => expect(daemon.requests('POST', list)).toHaveLength(1));
		expect(daemon.requests('POST', list)[0].query.get('mode')).toBe('quiesced');
		expect(daemon.requests('POST', list)[0].body).toEqual({ wait_minutes: 5 });
	});

	// What the next backup deletes is said before it is taken, for each kind on its own.
	it('names what each kind of backup would remove, and says nothing when it removes none', async () => {
		await open([actions.backupsList, actions.backupsCreate], {
			row: instance({ state: 'running' }),
			removals: {
				consistent: [
					{ id: 'b-1', created_at: '2026-09-18T23:05:00Z' },
					{ id: 'b-2', created_at: '2026-09-17T23:05:00Z' }
				]
			}
		});

		expect(screen.getByText(/Retention then removes 2 backups, the newest from/)).toBeTruthy();
		expect(screen.getAllByText(/Retention then removes/)).toHaveLength(1);
	});

	// A server that is not running has no live world to copy, so the daemon stores the copy as a
	// consistent one and prunes it with those.
	it('uses the consistent removals for a best-effort copy of a stopped server', async () => {
		await open([actions.backupsList, actions.backupsCreate], {
			row: instance({ state: 'stopped' }),
			removals: {
				consistent: [{ id: 'b-1', created_at: '2026-09-18T23:05:00Z' }],
				bestEffort: []
			}
		});

		// Both buttons remove the same backup, so it is said once.
		expect(screen.getAllByText(/Retention then removes the backup from/)).toHaveLength(1);
	});

	it('sends hot for the best-effort copy', async () => {
		await open([actions.backupsList, actions.backupsCreate]);
		daemon.on('POST', list, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(button('Back up without stopping'));
		await vi.waitFor(() => expect(daemon.requests('POST', list)).toHaveLength(1));
		expect(daemon.requests('POST', list)[0].query.get('mode')).toBe('hot');
	});

	// B12 at the point of choosing: a row that says nothing about consistency reads as
	// trustworthy, and a hot copy is not.
	it('labels every archive by the kind of copy it is', async () => {
		await open([actions.backupsList], {
			archives: [
				backup({ id: 'hot', consistent: false }),
				backup({ id: 'cold', consistent: true, created_at: '2026-09-19T12:00:00Z' })
			]
		});

		const rows = screen.getAllByRole('listitem').filter((li) => li.textContent?.includes('Size'));
		expect(rows[0].textContent).toContain('Best-effort');
		expect(rows[0].innerHTML, 'a copy that may not restore stands out').toContain('amber');
		expect(rows[1].textContent).toContain('Consistent');
		expect(rows[1].innerHTML).not.toContain('amber');
	});

	it('says there is nothing to recover from when the catalogue is empty', async () => {
		await open([actions.backupsList], { archives: [] });
		expect(screen.getByText('Nothing has been backed up yet')).toBeTruthy();
		expect(screen.queryByTestId('recovery-points')).toBeNull();
		expect(screen.queryByText('No backups are available for this server.')).toBeNull();
	});

	describe('recovery points', () => {
		beforeEach(() => {
			vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] });
			vi.setSystemTime(new Date('2026-09-20T15:00:00Z'));
		});
		afterEach(() => vi.useRealTimers());

		it('advances the age while the page stays open', async () => {
			await open([actions.backupsList], {
				archives: [backup({ id: 'new', created_at: '2026-09-20T12:00:00Z', consistent: false })]
			});
			const points = screen.getByTestId('recovery-points');
			expect(points.textContent).toContain('3 hours ago');

			vi.advanceTimersByTime(2 * 60 * 60 * 1000);
			await vi.waitFor(() => expect(points.textContent).toContain('5 hours ago'));
		});

		// The consistent one it recommends may be the one whose world needs a look.
		it('says what the world check found on each recovery point', async () => {
			await open([actions.backupsList], {
				archives: [
					backup({ id: 'hot', consistent: false }),
					backup({
						id: 'cold',
						created_at: '2026-09-19T12:00:00Z',
						world_attention: [{ code: 'chunk_missing', message: 'a chunk' }]
					})
				]
			});

			const points = screen.getByTestId('recovery-points');
			expect(points.textContent).toContain('copied while running · Checked');
			expect(points.textContent).toContain('Consistent · Needs a look');
		});

		// The first row says the same, so a summary would repeat it.
		it('shows no summary when the newest backup is consistent', async () => {
			await open([actions.backupsList], {
				archives: [
					backup({ id: 'new', created_at: '2026-09-20T12:00:00Z' }),
					backup({ id: 'old', created_at: '2026-09-19T12:00:00Z' })
				]
			});

			expect(screen.queryByTestId('recovery-points')).toBeNull();
			expect(screen.queryByText('Newest backup')).toBeNull();
		});

		it('names the freshest backup when it is not the first row', async () => {
			await open([actions.backupsList], {
				archives: [
					backup({ id: 'pre', created_at: '2026-09-20T13:00:00Z' }),
					backup({
						id: 'held',
						created_at: '2026-09-20T10:00:00Z',
						confirmed_at: '2026-09-20T14:00:00Z'
					})
				]
			});

			expect(screen.getByTestId('recovery-points').textContent).toContain('World unchanged as of');
		});

		it('names the older consistent backup when the newest one is best-effort', async () => {
			await open([actions.backupsList], {
				archives: [
					backup({ id: 'hot', consistent: false, created_at: '2026-09-20T14:00:00Z' }),
					backup({ id: 'cold', consistent: true, created_at: '2026-09-19T15:00:00Z' })
				]
			});

			const points = screen.getByTestId('recovery-points');
			expect(within(points).getByText('Newest backup').parentElement?.textContent).toContain(
				'1 hour ago'
			);
			expect(
				within(points).getByText('Newest consistent backup').parentElement?.textContent
			).toContain('1 day ago');
			expect(screen.queryByTestId('no-consistent-backup')).toBeNull();
		});

		it('warns when no backup is consistent', async () => {
			await open([actions.backupsList], {
				archives: [backup({ id: 'hot', consistent: false })]
			});

			const warning = screen.getByTestId('no-consistent-backup');
			expect(warning.textContent).toContain('Newest consistent backup');
			expect(warning.textContent).toContain('None');
			expect(warning.className).toContain('amber');
		});

		// A consistent backup on a page not yet loaded is not the same as there being none.
		it('does not claim there is none while older backups are still unloaded', async () => {
			daemon.on('GET', list, () =>
				Response.json({
					items: [backup({ id: 'hot', consistent: false })],
					next_cursor: 'page-2'
				})
			);
			daemon.on('GET', '/instances/inst-a/worlds', () =>
				Response.json({ items: [world()], next_cursor: null })
			);
			session.permissions = permissions('inst-a', [actions.backupsList]);
			render(BackupsPanel, { instance: instance() });

			const warning = await screen.findByTestId('no-consistent-backup');
			expect(warning.textContent).toContain('None among the backups loaded so far');
		});
	});

	// The daemon decides which archives the next prune removes, over the whole catalogue;
	// the screen marks exactly those.
	it('marks the archives the daemon says the next prune removes, and only those', async () => {
		await open([actions.backupsList], {
			archives: [backup({ id: 'kept' }), backup({ id: 'doomed', prunes_next: true })]
		});

		expect(screen.getAllByText('Pending deletion')).toHaveLength(1);
		const rows = screen.getAllByRole('listitem').filter((li) => li.textContent?.includes('Size'));
		expect(rows[1].textContent).toContain('Pending deletion');
	});

	// The world check flags rather than refuses: the operator reads what it found, checks the
	// log, and accepts the archive if the change was intended.
	it('says what the world check found and acknowledges it on request', async () => {
		const flagged = backup({
			id: 'flagged',
			world_attention: [
				{ code: 'world_shrunk', message: 'the world is 4.0 MiB, under half of the 17.2 MiB' }
			]
		});
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [flagged, backup({ id: 'good' })]
		});
		daemon.on(
			'POST',
			'/instances/inst-a/backups/flagged/acknowledge',
			() => new Response(null, { status: 204 })
		);

		expect(screen.getAllByText('Needs a look')).toHaveLength(1);
		expect(screen.getByText(/under half of the 17\.2 MiB/)).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Open the console' }).getAttribute('href')).toContain(
			'#console'
		);

		await click(button('Acknowledge'));
		await vi.waitFor(() => expect(daemon.requests('GET', list)).toHaveLength(2));
		expect(daemon.requests('POST', '/instances/inst-a/backups/flagged/acknowledge')).toHaveLength(
			1
		);
	});

	it('says on each row whether the world was checked, and why not', async () => {
		await open([actions.backupsList], {
			archives: [
				backup({ id: 'passed' }),
				backup({ id: 'copy', world_check: 'unchecked', world_unchecked: 'safety copy' }),
				backup({ id: 'flagged', world_attention: [{ code: 'chunk_missing', message: 'a chunk' }] })
			]
		});

		expect(screen.getAllByTestId('world-check').map((el) => el.textContent)).toEqual([
			'Checked',
			'Not checked: safety copy'
		]);
		expect(screen.getAllByText('Needs a look')).toHaveLength(1);
	});

	it('says which game a backup was played on, on the rows that know', async () => {
		await open([actions.backupsList], {
			archives: [
				backup({ id: 'known', game_version: '1.0.32', world_version: 42 }),
				backup({ id: 'unknown' })
			]
		});

		expect(screen.getAllByTestId('played-on').map((el) => el.textContent)).toEqual([
			'Valheim 1.0.32 (world 42)'
		]);
	});

	it('holds back a restore of a world the installed game cannot read', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=newer');
		try {
			await open([actions.backupsList, actions.backupsRestore], {
				archives: [
					backup({ id: 'newer', fits_game: false }),
					backup({ id: 'fits', fits_game: true, created_at: '2026-09-19T12:00:00Z' }),
					backup({ id: 'unknown', created_at: '2026-09-18T12:00:00Z' })
				]
			});

			const restores = await screen.findAllByRole<HTMLButtonElement>('button', {
				name: /^Restore the backup/
			});
			expect(restores.map((b) => b.disabled)).toEqual([true, false, false]);
			const reason = document.getElementById(restores[0].getAttribute('aria-describedby') ?? '');
			expect(reason?.textContent).toBe(worldTooNew);
			// The link to it says the same instead of opening the restore.
			expect(screen.getByRole('status').textContent).toBe(worldTooNew);
			expect(screen.queryByRole('dialog')).toBeNull();
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	it('leaves acknowledging to whoever may restore', async () => {
		await open([actions.backupsList], {
			archives: [backup({ world_attention: [{ code: 'chunk_missing', message: 'a chunk' }] })]
		});

		expect(screen.getByText('Needs a look')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Acknowledge' })).toBeNull();
	});

	// A job's Undo links here with the backup it took first, which opens that restore.
	it('opens the restore of the backup a link names, and says when it is gone', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=older');
		try {
			await open([actions.backupsList, actions.backupsRestore], {
				archives: [
					backup({ id: 'newest' }),
					backup({ id: 'older', created_at: '2026-09-19T12:00:00Z' })
				]
			});
			const dialog = await screen.findByRole('dialog');
			expect(dialog.textContent).toContain('Restore the backup from');
			expect(nav.goto).toHaveBeenCalled();
			expect(String(nav.goto.mock.calls[0][0])).not.toContain('restore=');
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	it('says why it opens no restore of a linked backup the game cannot read', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=newer');
		try {
			await open([actions.backupsList, actions.backupsRestore], {
				archives: [backup({ id: 'newer', fits_game: false })]
			});
			expect((await screen.findByRole('status')).textContent).toBe(worldTooNew);
			expect(screen.queryByRole('dialog')).toBeNull();
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	// A shallow navigation leaves page.url as it was, so the link is still there when the
	// catalogue is read again after a state change or a finished job.
	it('opens a linked restore once, not again when the list is read again', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=older');
		try {
			const { rerender } = await open([actions.backupsList, actions.backupsRestore], {
				archives: [backup({ id: 'older' })]
			});
			const dialog = await screen.findByRole('dialog');
			await click(within(dialog).getByRole('button', { name: 'Cancel' }));
			await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

			await rerender({ instance: instance() });
			await vi.waitFor(() => expect(daemon.requests('GET', list)).toHaveLength(2));
			await screen.findAllByText('Size');

			expect(screen.queryByRole('dialog')).toBeNull();

			// Following the same Undo link again is a new navigation, and opens it again.
			nav.url = new URL('http://localhost/instances/inst-a/backups?restore=older');
			await rerender({ instance: instance() });
			expect(await screen.findByRole('dialog')).toBeTruthy();
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	it('opens nothing from a link while the row could not restore either', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=older');
		try {
			await open([actions.backupsList, actions.backupsRestore], {
				archives: [backup({ id: 'older' })],
				row: instance({ state: 'running' })
			});
			await vi.waitFor(() => expect(nav.goto).toHaveBeenCalled());
			expect(screen.queryByRole('dialog')).toBeNull();
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	/** Serves one archive a page, the cursor of page n being `p<n>`, and renders the panel at a link to
	 * restore `wanted`. before runs ahead of each page's answer and may answer it instead. */
	function openLink(
		wanted: string,
		ids: string[],
		before: (page: number) => Promise<Response | void> | Response | void = () => {}
	) {
		nav.url = new URL(`http://localhost/instances/inst-a/backups?restore=${wanted}`);
		daemon.on('GET', list, async ({ query }) => {
			const page = Number(query.get('cursor')?.slice(1) ?? 0);
			const answer = await before(page);
			if (answer) return answer;
			return Response.json({
				items: [backup({ id: ids[page], world_name: `World-${ids[page]}` })],
				next_cursor: page + 1 < ids.length ? `p${page + 1}` : null,
				removed_by_next_consistent: [],
				removed_by_next_best_effort: []
			});
		});
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [world()], next_cursor: null })
		);
		session.permissions = permissions('inst-a', [actions.backupsList, actions.backupsRestore]);
		return render(BackupsPanel, { instance: instance() });
	}
	const cursors = () => daemon.requests('GET', list).map((r) => r.query.get('cursor'));
	/** A page that answers once release is called. */
	function held() {
		let release = () => {};
		const wait = new Promise<void>((resolve) => (release = resolve));
		return { wait, release: () => release() };
	}

	describe('a link to a backup on an older page', () => {
		afterEach(() => {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		});

		it('reads on until the backup is listed, then opens its restore', async () => {
			const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
			openLink('c', ['a', 'b', 'c', 'd']);

			const dialog = await screen.findByRole('dialog');
			expect(dialog.textContent).toContain('Restore the backup from');
			expect(cursors()).toEqual([null, 'p1', 'p2']);
			expect(screen.getByText('World-c')).toBeTruthy();
			expect(screen.queryByText(/Looking for that backup/)).toBeNull();
			expect(scroll).not.toHaveBeenCalled();
			scroll.mockRestore();

			daemon.on('POST', '/instances/inst-a/backups/c/restore', () =>
				Response.json(job(), { status: 202 })
			);
			daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
			await confirmPlain('Restore backup');
			await vi.waitFor(() =>
				expect(daemon.requests('POST', '/instances/inst-a/backups/c/restore')).toHaveLength(1)
			);
		});

		it('says it is looking, and that the backup is gone once every page is read', async () => {
			const last = held();
			openLink('pruned', ['a', 'b', 'c'], (page) => (page === 2 ? last.wait : undefined));

			expect(await screen.findByText(/Looking for that backup/)).toBeTruthy();
			expect(screen.queryByText(/no longer kept/)).toBeNull();
			last.release();

			expect(await screen.findByText(/That backup is no longer kept/)).toBeTruthy();
			expect(screen.queryByText(/Looking for that backup/)).toBeNull();
			expect(cursors()).toEqual([null, 'p1', 'p2']);
			expect(screen.queryByRole('dialog')).toBeNull();
		});

		it('stops at a page that cannot be read and shows why', async () => {
			openLink('c', ['a', 'b', 'c'], (page) =>
				page === 1 ? envelope(500, 'internal', 'The catalogue cannot be read.') : undefined
			);

			expect(await screen.findByText(/The catalogue cannot be read/)).toBeTruthy();
			expect(screen.getByRole('button', { name: 'Retry loading older backups' })).toBeTruthy();
			expect(screen.getByText(/older backups could not be loaded/)).toBeTruthy();
			expect(screen.queryByText(/no longer kept/)).toBeNull();
			await flush();
			expect(cursors()).toEqual([null, 'p1']);
		});

		it('stops when the panel goes away', async () => {
			const second = held();
			const { unmount } = openLink('c', ['a', 'b', 'c'], (page) =>
				page === 1 ? second.wait : undefined
			);
			await vi.waitFor(() => expect(cursors()).toEqual([null, 'p1']));

			unmount();
			second.release();
			await flush();
			await flush();

			expect(cursors()).toEqual([null, 'p1']);
		});

		it('stops when the address changes', async () => {
			const second = held();
			openLink('b', ['a', 'b', 'c'], (page) => (page === 1 ? second.wait : undefined));
			await vi.waitFor(() => expect(cursors()).toEqual([null, 'p1']));

			nav.url = new URL('http://localhost/instances/inst-a/backups');
			second.release();
			await screen.findByText('World-b');
			await flush();

			expect(screen.queryByRole('dialog')).toBeNull();
			expect(cursors()).toEqual([null, 'p1']);
		});

		it('leaves a dialog opened meanwhile alone and says where the backup is', async () => {
			const second = held();
			openLink('b', ['a', 'b'], (page) => (page === 1 ? second.wait : undefined));
			await click(await screen.findByRole('button', { name: /^Delete the backup from/ }));
			await screen.findByRole('dialog');

			second.release();

			expect(await screen.findByText(/^The backup from .* is in the list below\.$/)).toBeTruthy();
			expect(screen.getAllByRole('dialog')).toHaveLength(1);
			expect(screen.getByRole('dialog').textContent).toContain('Delete this backup?');
		});

		it('opens nothing over a field being filled in', async () => {
			const second = held();
			const { rerender } = openLink('b', ['a', 'b'], (page) =>
				page === 1 ? second.wait : undefined
			);
			await vi.waitFor(() => expect(cursors()).toEqual([null, 'p1']));
			const field = document.body.appendChild(document.createElement('input'));
			field.focus();
			try {
				second.release();
				expect(await screen.findByText(/is in the list below/)).toBeTruthy();
				expect(screen.queryByRole('dialog')).toBeNull();

				// Reading the list again shows its first page alone, so the row pointed at is gone.
				await rerender({ instance: instance() });
				await vi.waitFor(() => expect(screen.queryByText('World-b')).toBeNull());
				expect(screen.queryByText(/is in the list below/)).toBeNull();
			} finally {
				field.remove();
			}
		});

		it('stops when the right to restore is taken away', async () => {
			const second = held();
			openLink('c', ['a', 'b', 'c'], (page) => (page === 1 ? second.wait : undefined));
			await vi.waitFor(() => expect(cursors()).toEqual([null, 'p1']));

			session.permissions = permissions('inst-a', [actions.backupsList]);
			second.release();
			await screen.findByText('World-b');
			await flush();

			expect(cursors()).toEqual([null, 'p1']);
			expect(screen.queryByText(/that backup/i)).toBeNull();
		});

		it('goes on when the list is read again meanwhile', async () => {
			const second = held();
			let firstReads = 0;
			const { rerender } = openLink('c', ['a', 'b', 'c'], (page) => {
				if (page === 0) firstReads++;
				// The list has changed by the second read, so the page after it is another one.
				if (page === 0 && firstReads === 2)
					return Response.json({
						items: [backup({ id: 'new' })],
						next_cursor: 'p2',
						removed_by_next_consistent: [],
						removed_by_next_best_effort: []
					});
				return page === 1 ? second.wait : undefined;
			});
			await vi.waitFor(() => expect(cursors()).toEqual([null, 'p1']));

			await rerender({ instance: instance() });
			await vi.waitFor(() => expect(firstReads).toBe(2));
			await flush();
			second.release();

			expect(await screen.findByRole('dialog')).toBeTruthy();
			expect(cursors()).toEqual([null, 'p1', null, 'p2']);
			expect(screen.queryByText('World-b')).toBeNull();
		});

		it('waits for an older page already being read', async () => {
			const second = held();
			const { rerender } = openLink('a', ['a', 'b'], (page) =>
				page === 1 ? second.wait : undefined
			);
			await click(
				within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' })
			);
			await click(screen.getByRole('button', { name: 'Load older backups' }));

			nav.url = new URL('http://localhost/instances/inst-a/backups?restore=b');
			await rerender({ instance: instance() });
			await screen.findByText(/Looking for that backup/);
			second.release();

			expect(await screen.findByRole('dialog')).toBeTruthy();
			expect(cursors()).toEqual([null, 'p1', null]);
		});

		it('keeps the pages it read when one of their backups is kept', async () => {
			openLink('b', ['a', 'b']);
			await click(
				within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' })
			);
			daemon.on('PATCH', '/instances/inst-a/backups/b', () => new Response(null, { status: 204 }));

			await click(screen.getAllByRole('button', { name: /^Keep the backup from/ })[1]);

			expect(await screen.findByText('Kept')).toBeTruthy();
			expect(screen.getByText('World-b')).toBeTruthy();
		});
	});

	it('says a linked backup is no longer kept instead of opening anything', async () => {
		nav.url = new URL('http://localhost/instances/inst-a/backups?restore=pruned');
		try {
			await open([actions.backupsList, actions.backupsRestore], { archives: [backup()] });
			expect(await screen.findByText(/That backup is no longer kept/)).toBeTruthy();
			expect(screen.queryByRole('dialog')).toBeNull();
		} finally {
			nav.url = new URL('http://localhost/instances/inst-a/backups');
		}
	});

	// A restore archives the world it replaces first, so one click confirms it.
	it('restores the chosen archive once confirmed', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [backup({ id: 'newest' }), backup({ id: 'older' })]
		});
		daemon.on('POST', '/instances/inst-a/backups/older/restore', () =>
			Response.json(job(), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(screen.getAllByRole('button', { name: /^Restore the backup from/ })[1]);
		expect((await screen.findByRole('dialog')).textContent).toContain('Restore the backup from');
		await confirmPlain('Restore backup');

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/backups/older/restore')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/backups/newest/restore')).toHaveLength(0);
	});

	// Which mods a world was played with matters when restoring it, which is where the Restore
	// dialog says so; the row does not repeat it.
	it('leaves the mods a backup was played with to the Restore dialog', async () => {
		await open([actions.backupsList], {
			archives: [
				backup({ id: 'same', mods_match_current: true }),
				backup({
					id: 'setup',
					mods_match_current: false,
					matching_setups: [{ id: 'setup-1', name: 'Before updating Ns-A' }]
				}),
				backup({ id: 'other', mods_match_current: false }),
				backup({ id: 'unrecorded', mods_match_current: null })
			]
		});
		expect(text(document.body)).not.toMatch(/Mods: /);
	});

	it('names the world only on a backup of another world than the current one', async () => {
		await open([actions.backupsList], {
			archives: [backup({ id: 'same' }), backup({ id: 'other', world_name: 'OldWorld' })]
		});
		expect(screen.getAllByText('OldWorld')).toHaveLength(1);
		const rows = screen.getAllByRole('listitem').filter((li) => li.textContent?.includes('Size'));
		expect(rows[0].textContent).not.toContain('MyWorld');
	});

	it('says when a backup was found still holding the world', async () => {
		await open([actions.backupsList], {
			archives: [
				backup({ id: 'kept', confirmed_at: '2026-09-21T12:00:00Z', consistent: false }),
				backup({ id: 'plain' })
			]
		});
		expect(screen.getAllByTestId('backup-unchanged')).toHaveLength(1);
		expect(screen.getByTestId('backup-unchanged').textContent).toMatch(/^World unchanged as of /);
		expect(screen.getByTestId('recovery-point-unchanged')).toBeTruthy();
	});

	it('warns before restoring a world played with other mods and offers the matching setup', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [
				backup({ id: 'same', mods_match_current: true }),
				backup({
					id: 'older',
					mods_match_current: false,
					matching_setups: [{ id: 'setup-1', name: 'Before updating Ns-A' }]
				})
			]
		});

		await click(screen.getAllByRole('button', { name: /^Restore the backup from/ })[0]);
		expect(
			within(await screen.findByRole('dialog')).queryByTestId('restore-mods-warning')
		).toBeNull();
		await click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }));

		await click(screen.getAllByRole('button', { name: /^Restore the backup from/ })[1]);
		mockPreview();
		const warning = within(await screen.findByRole('dialog')).getByTestId('restore-mods-warning');
		await click(
			within(warning).getByRole('button', {
				name: 'Roll back to Before updating Ns-A with this world instead'
			})
		);

		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		await expectRollbackWithWorld('older');
	});

	it('rolls back to a world with its mods from the Restore dialog, not a row button', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [
				backup({ id: 'same', mods_match_current: true }),
				backup({
					id: 'older',
					mods_match_current: false,
					matching_setups: [{ id: 'setup-1', name: 'Before updating Ns-A' }]
				})
			]
		});

		expect(rowActions(/ with its mods$/)).toHaveLength(0);
		mockPreview();
		await rollBackFromRestore(1);
		const panel = await expectRollbackWithWorld('older');
		expect(within(panel).getByRole('link', { name: 'Compare first' }).getAttribute('href')).toBe(
			'/instances/inst-a/setups?setup=setup-1&world=older'
		);
		await click(within(panel).getByRole('button', { name: 'Close' }));
		expect(screen.queryByTestId('restore-with-mods')).toBeNull();
	});

	it('keeps a finished rollback and its result under the row while the list is read again', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.setupsManage], {
			archives: [
				backup({
					id: 'older',
					mods_match_current: false,
					matching_setups: [{ id: 'setup-1', name: 'Before updating Ns-A' }]
				})
			]
		});
		mockPreview();
		daemon.on('POST', '/instances/inst-a/setups/setup-1/rollback', () => Response.json(job()));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(
				job({ kind: 'setup_rollback', status: 'succeeded', progress: 100, message: 'Rolled back' })
			)
		);

		await rollBackFromRestore();
		const panel = await expectRollbackWithWorld('older');
		await click(within(panel).getByRole('button', { name: 'Roll back' }));
		await confirmTyping('inst-a', 'Roll back');

		await vi.waitFor(() => expect(daemon.requests('GET', list)).toHaveLength(2));
		expect(screen.getByTestId('restore-with-mods')).toBe(panel);
		expect(within(panel).getByText(/Rolled back/)).toBeTruthy();
	});

	it('keeps the rows and an open rollback when reading the list again fails', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			archives: [
				backup({
					id: 'older',
					mods_match_current: false,
					matching_setups: [{ id: 'setup-1', name: 'Before updating Ns-A' }],
					world_attention: [{ code: 'shrunk', message: 'The world shrank.' }]
				})
			]
		});
		mockPreview();
		await rollBackFromRestore();
		const panel = await expectRollbackWithWorld('older');

		daemon.on('GET', list, () =>
			Response.json({ error: { code: 'internal', message: 'x', request_id: 'r' } }, { status: 500 })
		);
		daemon.on(
			'POST',
			'/instances/inst-a/backups/older/acknowledge',
			() => new Response(null, { status: 204 })
		);
		await click(button('Acknowledge'));

		await screen.findByRole('button', { name: 'Retry loading backups' });
		expect(screen.getByTestId('restore-with-mods')).toBe(panel);
	});

	it('says in the confirmation what a restore replaces and that it backs up first', async () => {
		await open([actions.backupsList, actions.backupsRestore]);
		const text = (el: HTMLElement) => (el.textContent ?? '').replace(/\s+/g, ' ');

		await click(button(/^Restore the backup from/));
		const dialog = text(await screen.findByRole('dialog'));
		expect(dialog).toContain('Every world on this server is replaced by this backup;');
		expect(dialog).toContain('What is there now is backed up first.');
		expect(dialog).toContain('The server stays stopped.');
		expect(dialog).toContain('mods and player lists are not');
	});

	it('says the server stays stopped when the member may stop it but not start it', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.stop], {
			row: instance({ state: 'running' })
		});
		await click(button(/^Stop and restore the backup from/));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('The server stays stopped.');
		expect(within(dialog).queryByLabelText('Start the server again when done')).toBeNull();
	});

	it('stops, restores and starts a running server in one request for a member who may stop it', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.stop, actions.start], {
			row: instance({ state: 'running' })
		});
		daemon.on('POST', '/instances/inst-a/backups/bk-1/restore', () =>
			Response.json(job(), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(button(/^Stop and restore the backup from/));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Players are disconnected while the server stops.');
		expect(within(dialog).getByLabelText('Start the server again when done')).toBeTruthy();
		await confirmPlain('Stop and restore');

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/backups/bk-1/restore')[0]?.body).toEqual({
				stop: true,
				start: true
			})
		);
	});

	it('leaves a running server stopped after restoring a world played with other mods, unless asked', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.stop, actions.start], {
			row: instance({ state: 'running' }),
			archives: [backup({ mods_match_current: false })]
		});
		daemon.on('POST', '/instances/inst-a/backups/bk-1/restore', () =>
			Response.json(job(), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(button(/^Stop and restore the backup from/));
		const dialog = await screen.findByRole('dialog');
		const start = within(dialog).getByLabelText('Start the server again when done');
		expect(start.getAttribute('aria-checked')).toBe('false');
		await confirmPlain('Stop and restore');

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/backups/bk-1/restore')[0]?.body).toEqual({
				stop: true,
				start: false
			})
		);
	});

	it('offers no start again to a member who may stop the server but not start it', async () => {
		await open([actions.backupsList, actions.backupsRestore, actions.stop], {
			row: instance({ state: 'running' })
		});

		await click(button(/^Stop and restore the backup from/));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).queryByLabelText('Start the server again when done')).toBeNull();
	});

	it('refuses a restore into a running server, and says why', async () => {
		await open([actions.backupsList, actions.backupsRestore], {
			row: instance({ state: 'running' })
		});

		expect(disabled(button(/^Restore the backup from/))).toBe(true);
		expect(screen.getByText('Stop this server to restore a world into it.')).toBeTruthy();
	});

	it('deletes an archive after naming it and typing the server back, then re-reads', async () => {
		await open([actions.backupsList, actions.backupsRestore]);
		daemon.on(
			'DELETE',
			'/instances/inst-a/backups/bk-1',
			() => new Response(null, { status: 204 })
		);

		await click(rowAction(/^Delete /)!);
		expect((await screen.findByRole('dialog')).textContent).toContain(backup().filename);
		await confirmTyping('inst-a', 'Delete backup');

		await vi.waitFor(() => expect(daemon.requests('GET', list)).toHaveLength(2));
		expect(daemon.requests('DELETE', '/instances/inst-a/backups/bk-1')).toHaveLength(1);
	});

	// A backup is the daemon's job, and the catalogue shown afterwards is the daemon's —
	// not a row the panel added because it expected one.
	it('follows the job and re-reads the catalogue only once it has finished', async () => {
		await open([actions.backupsList, actions.backupsCreate], { archives: [] });
		let status: 'running' | 'succeeded' = 'running';
		daemon.on('POST', list, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ status, progress: 40, message: 'Copying the world' }))
		);

		await click(button('Stop and back up'));
		expect(await screen.findByText(/Copying the world/)).toBeTruthy();
		expect(daemon.requests('GET', list), 'nothing re-read while it runs').toHaveLength(1);
		expect(screen.getByText('Nothing has been backed up yet'), 'and no row predicted').toBeTruthy();

		const { socket } = await import('#lib/testing/socket.js');
		status = 'succeeded';
		socket.push({
			type: 'job',
			id: 'job-1',
			kind: 'backup',
			status: 'succeeded',
			progress: 100,
			message: 'Backup complete'
		});
		await vi.waitFor(() => expect(daemon.requests('GET', list)).toHaveLength(2));
	});

	// An older recovery point the panel cannot reach is one the operator does not have.
	it('appends older pages rather than replacing what is on screen', async () => {
		await open([actions.backupsList]);
		daemon.on('GET', list, (r) =>
			r.query.get('cursor') === 'page-2'
				? Response.json({
						items: [backup({ id: 'old', world_name: 'OldWorld' })],
						next_cursor: null
					})
				: Response.json({
						items: [backup({ id: 'new', world_name: 'NewWorld' })],
						next_cursor: 'page-2'
					})
		);
		// Re-render against the paged catalogue.
		document.body.innerHTML = '';
		render(BackupsPanel, { instance: instance() });
		await screen.findByText('NewWorld');

		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		try {
			await click(button('Load older backups'));
			await screen.findByText('OldWorld');
			expect(screen.getByText('NewWorld'), 'the first page is still there').toBeTruthy();
			expect(screen.queryByRole('button', { name: 'Load older backups' })).toBeNull();
			expect(
				scroll.mock.contexts.map((el) => (el as Element).textContent?.includes('OldWorld')),
				'the first older row is scrolled into view, and nothing else'
			).toEqual([true]);
		} finally {
			scroll.mockRestore();
		}
	});
});

describe('worlds on disk', () => {
	// A backup refuses when the savedir lacks the world this server loads. Said once here,
	// beside the catalogue, rather than after each failed attempt.
	it('says when the world this server loads is not on disk', async () => {
		await open([actions.backupsList], { worlds: [world({ name: 'Other', loaded: false })] });

		expect(await screen.findByText('This server’s world is not here')).toBeTruthy();
	});

	it('says nothing is missing when the loaded world is there', async () => {
		await open([actions.backupsList]);

		await screen.findByText('Worlds on disk');
		expect(screen.queryByText('This server’s world is not here')).toBeNull();
	});

	// A 1.0 world's .db2 is a small part of it; the size shown is the whole world.
	it('shows the whole world’s size, not its database file', async () => {
		await open([actions.backupsList], {
			worlds: [world({ bytes: 40 * 1024 * 1024, db_bytes: 1024 })]
		});

		expect(await screen.findByText(/40\.0 MiB/)).toBeTruthy();
	});

	it('lists the game’s backups newest first, each restorable once the server stops', async () => {
		const backups = [
			world({
				name: 'MyWorld_backup_auto-1',
				loaded: false,
				game_backup: true,
				modified_at: '2026-09-20T08:00:00Z'
			}),
			world({
				name: 'MyWorld_backup_auto-2',
				loaded: false,
				game_backup: true,
				modified_at: '2026-09-20T10:00:00Z'
			})
		];
		await open([actions.backupsList, actions.worldImport], { worlds: [world(), ...backups] });

		await screen.findByText('Game backups');
		const names = screen.getAllByText(/_backup_auto-/).map((el) => el.textContent);
		expect(names).toEqual(['MyWorld_backup_auto-2', 'MyWorld_backup_auto-1']);
		expect(screen.getAllByRole('button', { name: /^Restore \(/ })).toHaveLength(2);
	});

	it('holds every world action until the daemon answers a restore', async () => {
		let answer = () => {};
		const answered = new Promise<void>((resolve) => (answer = resolve));
		const path = '/instances/inst-a/worlds/MyWorld_backup_auto-1/restore';
		daemon.on('POST', path, async () => {
			await answered;
			return Response.json(job(), { status: 202 });
		});
		await open([actions.backupsList, actions.worldImport], {
			worlds: [
				world(),
				world({ name: 'MyWorld_backup_auto-1', loaded: false, game_backup: true }),
				world({ name: 'MyWorld_backup_auto-2', loaded: false, game_backup: true })
			]
		});

		await click((await screen.findAllByRole('button', { name: /^Restore \(/ }))[0]);
		await confirmPlain('Replace the world');
		await vi.waitFor(() => expect(daemon.requests('POST', path)).toHaveLength(1));

		for (const button of screen.getAllByRole('button', { name: /^Restore \(/ })) {
			expect((button as HTMLButtonElement).disabled).toBe(true);
		}
		answer();
	});

	it('asks to stop a running server before restoring a game backup', async () => {
		await open([actions.backupsList, actions.worldImport], {
			row: instance({ state: 'running' }),
			worlds: [world(), world({ name: 'MyWorld_backup_auto-1', loaded: false, game_backup: true })]
		});

		expect(await screen.findByText('Stop the server to restore one of these.')).toBeTruthy();
		expect(screen.queryByRole('button', { name: /^Restore \(/ })).toBeNull();
	});

	it('stops a running server to restore a game backup for a member who may stop it', async () => {
		await open([actions.backupsList, actions.worldImport, actions.stop, actions.start], {
			row: instance({ state: 'running' }),
			worlds: [world(), world({ name: 'MyWorld_backup_auto-1', loaded: false, game_backup: true })]
		});
		const path = '/instances/inst-a/worlds/MyWorld_backup_auto-1/restore';
		daemon.on('POST', path, () => Response.json(job(), { status: 202 }));

		await click(await screen.findByRole('button', { name: /^Stop and restore this backup/ }));
		expect(screen.queryByText('Stop the server to restore one of these.')).toBeNull();
		await confirmPlain('Stop and replace the world');

		await vi.waitFor(() =>
			expect(daemon.requests('POST', path)[0]?.body).toEqual({ stop: true, start: true })
		);
	});

	// A listing that could not be read is not an empty savedir, and not a missing world.
	it('reports a failed read instead of claiming the world is missing', async () => {
		await open([actions.backupsList]);
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ error: { code: 'internal', message: 'x', request_id: 'r' } }, { status: 500 })
		);
		document.body.innerHTML = '';
		render(BackupsPanel, { instance: instance() });

		const retry = await screen.findByRole('button', { name: 'Retry reading the save directory' });
		expect(screen.queryByText('This server’s world is not here')).toBeNull();
		expect(screen.queryByText(/Nothing in this server’s save directory yet/)).toBeNull();

		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [world()], next_cursor: null })
		);
		await click(retry);
		expect(await screen.findByText('· loaded by this server')).toBeTruthy();
	});

	it('compares two backups over the window between them, showing only what the viewer may read', async () => {
		const older = backup({ id: 'bk-old', created_at: '2026-09-20T12:00:00Z', world_bytes: 1024 });
		const newer = backup({ id: 'bk-new', created_at: '2026-09-21T12:00:00Z', world_bytes: 3072 });
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({
				items: [job({ job_id: 'j-restart', kind: 'restart', status: 'succeeded' })],
				next_cursor: null
			})
		);
		await open([actions.backupsList], { archives: [newer, older] });

		await click(button('Compare two backups'));
		const boxes = screen.getAllByRole('checkbox');
		await click(boxes[0]);
		await click(boxes[1]);
		await click(button('Show what happened between them'));

		const dialog = await screen.findByRole('dialog');
		await within(dialog).findByText('Restart');
		const [sent] = daemon.requests('GET', '/instances/inst-a/jobs');
		expect(sent.query.get('since')).toBe(older.created_at);
		expect(sent.query.get('until')).toBe(newer.created_at);
		expect(within(dialog).getByTestId('compare-world').textContent).toContain('+2.0 KiB');
		expect(within(dialog).queryByTestId('compare-players')).toBeNull();
		expect(within(dialog).queryByTestId('compare-audit')).toBeNull();
		expect(daemon.requests('GET', '/audit')).toHaveLength(0);
	});

	it('lists the non-job audit entries of the window for an administrator', async () => {
		const older = backup({ id: 'bk-old', created_at: '2026-09-20T12:00:00Z' });
		const newer = backup({ id: 'bk-new', created_at: '2026-09-21T12:00:00Z' });
		const entry = (id: string, action: string, jobId: string | null) => ({
			id,
			user_id: 'u-1',
			actor: 'alice',
			instance_id: 'inst-a',
			instance: 'Alpha',
			action,
			detail: null,
			ip: null,
			outcome: null,
			job_id: jobId,
			job_error: null,
			created_at: '2026-09-20T18:00:00Z'
		});
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({ items: [], next_cursor: null })
		);
		daemon.on('GET', '/audit', () =>
			Response.json({
				items: [entry('a-1', 'instances.restart', 'j-1'), entry('a-2', 'configs.write', null)],
				next_cursor: null
			})
		);
		daemon.on('GET', list, () => Response.json({ items: [newer, older], next_cursor: null }));
		daemon.on('GET', '/instances/inst-a/worlds', () =>
			Response.json({ items: [], next_cursor: null })
		);
		session.permissions = permissions('inst-a', [actions.backupsList], [actions.auditRead]);
		render(BackupsPanel, { instance: instance() });
		await screen.findAllByText('Size');

		await click(button('Compare two backups'));
		for (const box of screen.getAllByRole('checkbox')) await click(box);
		await click(button('Show what happened between them'));

		const audit = await screen.findByTestId('compare-audit');
		await within(audit).findByRole('listitem');
		expect(within(audit).getAllByRole('listitem')).toHaveLength(1);
		expect(audit.textContent).not.toContain('No other changes');
		expect(screen.getByText('No operations finished between these backups.')).toBeTruthy();
		const [sent] = daemon.requests('GET', '/audit');
		expect(sent.query.get('since')).toBe(older.created_at);
		expect(sent.query.get('until')).toBe(newer.created_at);
	});
});
