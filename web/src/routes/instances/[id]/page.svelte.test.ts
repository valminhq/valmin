import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { actions, type DiskUsage, type Instance } from '#lib/api/instances.js';
import type { Operation } from '#lib/api/operations.js';
import type { LastRollback } from '#lib/api/setups.js';
import type { JobEntry } from '#lib/api/types.js';
import type { StatsMessage } from '#lib/socket/messages.js';
import { session } from '#lib/state/session.svelte.js';
import { instance, job, permissions, capabilities, savedSetup } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { click, flush, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a') }
}));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

function disk(overrides: Partial<DiskUsage> = {}): DiskUsage {
	return {
		total_bytes: 3 * 1024 ** 3,
		server_bytes: 2 * 1024 ** 3,
		worlds_bytes: 512 * 1024 ** 2,
		logs_bytes: 0,
		backups_bytes: 512 * 1024 ** 2,
		free_bytes: 40 * 1024 ** 3,
		alarm_bytes: 1024 ** 3,
		low: false,
		server_thresholds: null,
		...overrides
	} as DiskUsage;
}

/** Renders the server page for a member holding `held`, once the server's row has loaded. */
async function open(
	held: string[],
	{
		row = instance(),
		history = [] as JobEntry[],
		next = null as string | null,
		channel = 'rcon' as 'rcon' | 'none',
		usage = disk(),
		operation = null as Operation | null,
		late = false,
		sampled = true,
		global = [] as string[],
		slowDisk = () => {}
	} = {}
) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(row));
	daemon.on('GET', '/instances/inst-a/capabilities', () =>
		Response.json(capabilities({ command_channel: channel, detected: channel !== 'none' }))
	);
	daemon.on('GET', '/instances/inst-a/jobs', () =>
		Response.json({ items: history, next_cursor: next })
	);
	daemon.on('GET', '/instances/inst-a/operation', () => Response.json(operation));
	daemon.on('GET', '/instances/inst-a/disk', () => Response.json(usage));
	daemon.on('GET', '/instances/inst-a/update-status', () =>
		Response.json({
			installed_build_id: '1',
			public_build_id: '1',
			branch: 'public',
			branch_build_id: '1',
			observed_at: null,
			update_available: false
		})
	);
	daemon.on('GET', '/instances/inst-a/stats', () =>
		Response.json({
			available: sampled,
			ts: sampled ? '2026-09-24T12:00:00Z' : null,
			cpu_pct: 12,
			mem_bytes: 1024 ** 3,
			mem_limit: 4 * 1024 ** 3,
			mem_pct: 25,
			players: null,
			last_saved_at: null,
			world_loaded: null,
			rx_bytes_per_second: 2048,
			tx_bytes_per_second: 512
		})
	);
	daemon.on('GET', '/instances/inst-a/logs', () => Response.json({ items: [] }));
	slowDisk();
	if (!late) session.permissions = permissions('inst-a', held, global);
	render(Page);
	if (late) {
		await Promise.resolve();
		session.permissions = permissions('inst-a', held);
	}
	await vi.waitFor(() => expect(document.getElementById('connect-heading')).not.toBeNull());
	await vi.waitFor(() =>
		expect(daemon.requests('GET', '/instances/inst-a/operation')).toHaveLength(1)
	);
}

/** A sample of a running server whose world was not saved yet. */
const sample = {
	type: 'stats',
	instance: 'inst-a',
	ts: '2026-09-24T12:00:02Z',
	cpu_pct: 10,
	mem_bytes: 1024 ** 3,
	mem_limit: 4 * 1024 ** 3,
	mem_pct: 25,
	players: null,
	last_saved_at: null,
	world_loaded: null,
	rx_bytes_per_second: 2048,
	tx_bytes_per_second: 512
} satisfies StatsMessage;

/** Has the daemon answer row from now on, and say so as it does after a change. */
function announce(row: Instance) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(row));
	socket.push({
		type: 'state',
		instance: row.id,
		state: row.state,
		restart_required: row.restart_required,
		pending_restart: row.pending_restart
	});
}

describe('the server page', () => {
	it('reads each resource once when the permission set arrives after the page opened', async () => {
		await open([actions.view, actions.statsRead], { late: true });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/disk')).toHaveLength(1)
		);

		for (const path of ['', '/capabilities', '/operation', '/jobs', '/disk']) {
			expect(daemon.requests('GET', `/instances/inst-a${path}`)).toHaveLength(1);
		}
	});

	describe('the ways back', () => {
		const versions = '/instances/inst-a/setups';
		const manager = [actions.view, actions.modsManage];
		const administrator = [...manager, actions.setupsManage, actions.gameUpdate];
		const rolledBack: LastRollback = {
			setup_id: 'good',
			name: 'Known good',
			finished_at: '2026-12-21T10:00:00Z',
			start_failed: true,
			undo: {
				setup_id: 'before',
				mods: true,
				configs: false,
				settings: false,
				game: false,
				world: false,
				world_backup_id: null
			},
			lost: [],
			game: null
		};
		const serve = (last_rollback: LastRollback | null = null) =>
			daemon.on('GET', versions, () =>
				Response.json({
					items: [
						savedSetup({
							id: 'old',
							game_build_id: '100',
							game_version: '1.0.21',
							game_files: 'held'
						})
					],
					current_game: { build: '200', game_version: '1.0.32', game_files: 'held' },
					setup_before_update: last_rollback ? null : 'old',
					last_rollback
				})
			);
		const goBack = () => screen.queryByRole('link', { name: 'Go back to game 1.0.21' });

		it('leads back to the game from before an update', async () => {
			serve();
			await open(administrator);
			await vi.waitFor(() =>
				expect(goBack()?.getAttribute('href')).toBe('/instances/inst-a/setups?setup=old&parts=game')
			);
			expect(screen.queryByTestId('last-rollback')).toBeNull();
		});

		it('offers that game only to someone who may bring it back', async () => {
			serve();
			await open(manager);
			await vi.waitFor(() => expect(daemon.requests('GET', versions)).toHaveLength(1));
			await flush();
			expect(goBack()).toBeNull();
		});

		it('shows the last rollback in place of that, once it has ended', async () => {
			serve();
			await open(administrator);
			await vi.waitFor(() => expect(goBack()).toBeTruthy());
			serve(rolledBack);
			socket.push({
				type: 'state',
				instance: 'inst-a',
				state: 'error',
				restart_required: false,
				pending_restart: false
			});
			expect(await screen.findByTestId('last-rollback')).toBeTruthy();
			expect(goBack()).toBeNull();
			expect(screen.getByRole('link', { name: 'Undo this' }).getAttribute('href')).toBe(
				'/instances/inst-a/setups?setup=before&parts=mods'
			);
		});

		it('adds that the world loaded once a sample from after the rollback says so', async () => {
			serve({ ...rolledBack, start_failed: false });
			await open([...administrator, actions.statsRead], { row: instance({ state: 'running' }) });
			const box = await screen.findByTestId('last-rollback');
			const sampled = async (ts: string, world_loaded: boolean | null) => {
				socket.push({ ...sample, ts, world_loaded });
				await flush();
				return text(box).includes('The world loaded.');
			};
			expect(await sampled('2026-12-21T09:59:58Z', true), 'the boot before').toBe(false);
			expect(await sampled('2026-12-21T10:00:30Z', null), 'not known yet').toBe(false);
			expect(await sampled('2026-12-21T10:01:10Z', false), 'a new world').toBe(false);
			expect(await sampled('2026-12-21T10:01:12Z', true)).toBe(true);
			announce(instance({ state: 'stopped' }));
			await flush();
			expect(text(box), 'the server stopped').not.toContain('The world loaded.');
		});

		it('does not ask for the versions without the right to see them', async () => {
			await open([actions.view, actions.gameUpdate]);
			await flush();
			expect(daemon.requests('GET', versions)).toHaveLength(0);
		});
	});

	it('shows a lost world as soon as the daemon announces it, until it is kept', async () => {
		const lost = instance({ state: 'running', world_not_loaded_at: '2026-12-26T12:02:00Z' });
		await open([actions.view, actions.worldImport], { row: instance({ state: 'running' }) });
		expect(screen.queryByTestId('world-not-loaded')).toBeNull();

		announce(lost);
		expect(await screen.findByTestId('world-not-loaded')).toBeTruthy();

		daemon.on('POST', '/instances/inst-a/worlds/keep', () => {
			daemon.on('GET', '/instances/inst-a', () => Response.json(instance({ state: 'running' })));
			return Response.json(instance({ state: 'running' }));
		});
		await click(screen.getByRole('button', { name: 'Keep this world' }));
		await vi.waitFor(() => expect(screen.queryByTestId('world-not-loaded')).toBeNull());
	});

	// The page waits for its slowest answer, the disk's, so what the daemon says meanwhile is newer than the row.
	describe('what the daemon announces while the page still loads', () => {
		const held = [actions.view, actions.statsRead];
		const lost = instance({ state: 'running', world_not_loaded_at: '2026-12-26T12:02:00Z' });

		/** Holds the disk's answer back until release is called. */
		function holdDisk() {
			let release = () => {};
			const held = new Promise<void>((resolve) => (release = resolve));
			const hold = () =>
				daemon.on('GET', '/instances/inst-a/disk', async () => {
					await held;
					return Response.json(disk());
				});
			return { hold, release };
		}

		/** Runs act once the page has its answer to the read of the row numbered reads, and still waits. */
		async function during(reads: number, act: () => void) {
			await vi.waitFor(() =>
				expect(daemon.requests('GET', '/instances/inst-a')).toHaveLength(reads)
			);
			await flush();
			act();
			await flush();
		}

		it('shows on the first open', async () => {
			const { hold, release } = holdDisk();
			const opened = open(held, { row: instance({ state: 'stopped' }), slowDisk: hold });
			await during(1, () => announce(lost));
			release();
			await opened;
			expect(await screen.findByTestId('world-not-loaded')).toBeTruthy();
			expect(await screen.findByText('Players'), 'it runs').toBeTruthy();
		});

		it('stays on a reconnect', async () => {
			await open(held, { row: instance({ state: 'stopped' }) });
			const { hold, release } = holdDisk();
			hold();
			socket.reconnect();
			await during(2, () => announce(lost));
			expect(screen.getByTestId('world-not-loaded')).toBeTruthy();
			// A read after this one is still under way when the page lands its older row.
			daemon.on('GET', '/instances/inst-a', () => new Promise<Response>(() => {}));
			release();
			await flush();
			expect(screen.getByTestId('world-not-loaded')).toBeTruthy();
			expect(screen.getByText('Players'), 'it runs').toBeTruthy();
		});

		it('leaves with the world someone keeps, without waiting for the disk', async () => {
			await open([...held, actions.worldImport], { row: lost });
			daemon.on('POST', '/instances/inst-a/worlds/keep', () => {
				daemon.on('GET', '/instances/inst-a', () => Response.json(instance({ state: 'running' })));
				return Response.json(instance({ state: 'running' }));
			});
			const { hold, release } = holdDisk();
			hold();
			await click(screen.getByRole('button', { name: 'Keep this world' }));
			await vi.waitFor(() => expect(screen.queryByTestId('world-not-loaded')).toBeNull());
			release();
		});

		it('includes a join code', async () => {
			const row = instance({ state: 'running', crossplay: true });
			const { hold, release } = holdDisk();
			const opened = open(held, { row, slowDisk: hold });
			await during(1, () => {
				daemon.on('GET', '/instances/inst-a', () =>
					Response.json({ ...row, crossplay_join_code: '482913' })
				);
				socket.push({
					type: 'join_code',
					instance: 'inst-a',
					code: '482913',
					address_missing: false
				});
			});
			release();
			await opened;
			expect(await screen.findByText('482913')).toBeTruthy();
		});
	});

	// `error` is a parking state whose only exit is a human's. Acknowledging re-runs
	// reconciliation, and the daemon decides where the row lands, so the page reads it again.
	it('offers a check on a parked server and re-reads the row the daemon lands on', async () => {
		await open([actions.view, actions.start], {
			row: instance({ state: 'error' }),
			history: [job({ kind: 'start', status: 'failed' })]
		});
		daemon.on('POST', '/instances/inst-a/acknowledge', () =>
			Response.json(instance({ state: 'stopped' }))
		);

		expect(text(screen.getByRole('alert'))).toContain('The last start failed');
		daemon.on('GET', '/instances/inst-a', () => Response.json(instance({ state: 'stopped' })));
		await click(screen.getByRole('button', { name: 'Check this server' }));

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/acknowledge')).toHaveLength(1)
		);
		await vi.waitFor(() => expect(screen.queryByText('This server needs a check')).toBeNull());
		expect(daemon.requests('GET', '/instances/inst-a')).toHaveLength(2);
	});

	it('offers only a retry when the install itself failed', async () => {
		await open([actions.view, actions.start, actions.create], {
			row: instance({ state: 'error' }),
			history: [
				job({ kind: 'provision', status: 'failed', error: 'game files are not owned by uid 10000' })
			],
			operation: {
				id: 'op-1',
				kind: 'create',
				state: 'interrupted',
				cursor: 0,
				steps: [{ kind: 'provision' }, { kind: 'start' }],
				created_at: '2026-10-10T08:00:00Z',
				updated_at: '2026-10-10T08:01:00Z'
			}
		});

		expect(await screen.findByRole('button', { name: 'Resume setup' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Skip remaining steps' })).toBeNull();
		expect(screen.queryByRole('button', { name: 'Check this server' })).toBeNull();
		expect(screen.queryByText('This server needs a check')).toBeNull();
		expect(
			text(screen.getByText('Setup did not finish').closest<HTMLElement>('[data-slot="alert"]'))
		).toContain('game files are not owned by uid 10000');
	});

	it('offers no game update while the install is outstanding', async () => {
		await open([actions.view, actions.gameUpdate], {
			row: instance({ state: 'error' }),
			operation: {
				id: 'op-1',
				kind: 'create',
				state: 'interrupted',
				cursor: 0,
				steps: [{ kind: 'provision' }, { kind: 'start' }],
				created_at: '2026-10-10T08:00:00Z',
				updated_at: '2026-10-10T08:01:00Z'
			}
		});
		await screen.findByText('Setup did not finish');

		expect(screen.queryByRole('button', { name: 'Reinstall' })).toBeNull();
		expect(screen.queryByText(/current public build/)).toBeNull();
		expect(daemon.requests('GET', '/instances/inst-a/update-status')).toHaveLength(0);
	});

	it('shows a parked server to a viewer without offering the check', async () => {
		await open([actions.view], { row: instance({ state: 'error' }) });

		expect(screen.getByText('This server needs a check')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Check this server' })).toBeNull();
	});

	it('says what the failed job reported on a parked server', async () => {
		await open([actions.view], {
			row: instance({ state: 'error' }),
			history: [job({ kind: 'start', status: 'failed', error: 'container exited with code 1' })]
		});

		expect(text(screen.getByRole('alert'))).toContain('container exited with code 1');
	});

	it('says which step failed, also after an operation that began later', async () => {
		const at = (time: string) => `2026-10-11T${time}:00Z`;
		await open([actions.view], {
			row: instance({ state: 'error' }),
			history: [
				job({ job_id: 'job-2', kind: 'backup', status: 'succeeded', created_at: at('03:10') }),
				{
					...job({ job_id: 'job-1', kind: 'chain', status: 'failed', created_at: at('03:00') }),
					steps: [
						job({
							job_id: 'job-3',
							kind: 'restart',
							status: 'failed',
							error: 'container exited with code 1',
							created_at: at('03:40')
						})
					]
				}
			]
		});
		const alert = text(screen.getByRole('alert'));
		expect(alert).toContain('The last restart failed');
		expect(alert).toContain('container exited with code 1');
	});

	it('raises one red alert at a time', async () => {
		await open([actions.view, actions.start], {
			row: instance({ state: 'error' }),
			history: [
				job({ job_id: 'job-2', kind: 'start', status: 'failed' }),
				job({ job_id: 'job-1', kind: 'stop', status: 'succeeded', clean: false })
			],
			operation: {
				id: 'op-1',
				kind: 'create',
				state: 'interrupted',
				cursor: 2,
				steps: [{ kind: 'provision' }, { kind: 'mod_install' }, { kind: 'start' }],
				created_at: '2026-10-10T08:00:00Z',
				updated_at: '2026-10-10T08:01:00Z'
			}
		});
		await screen.findByText('Setup did not finish');

		const red = screen
			.getAllByRole('alert')
			.filter((alert) => alert.classList.contains('text-destructive'));
		expect(red.map((alert) => text(alert))).toEqual([
			expect.stringContaining('This server needs a check')
		]);
		expect(screen.queryByText('The last stop was not confirmed')).toBeNull();
	});

	// Q25: the join code is logged seconds after the server is up, so it arrives on the state
	// topic, and a null clears it.
	it('shows the live crossplay join code, and drops it when the daemon clears it', async () => {
		await open([actions.view], { row: instance({ state: 'running', crossplay: true }) });

		socket.push({ type: 'join_code', instance: 'inst-a', code: '482913', address_missing: false });
		expect(await screen.findByText('482913')).toBeTruthy();

		socket.push({ type: 'join_code', instance: 'inst-a', code: null, address_missing: false });
		await vi.waitFor(() => expect(screen.queryByText('482913')).toBeNull());
	});

	it('explains a failed start above the page, for a user who can read the console', async () => {
		daemon.on('GET', '/instances/inst-a/diagnosis', () =>
			Response.json({
				findings: [
					{
						code: 'plugin_failed',
						severity: 'error',
						title: 'Example-Thing did not load',
						detail: 'It is not active on this server.',
						fixes: []
					}
				],
				checked_at: '2026-10-11T00:00:00Z'
			})
		);
		await open([actions.view, actions.consoleRead], { row: instance({ state: 'running' }) });

		const problems = await screen.findByRole('region', { name: 'Start problems' });
		const below = (heading: string) =>
			problems.compareDocumentPosition(screen.getByText(heading)) &
			Node.DOCUMENT_POSITION_FOLLOWING;
		expect(below('Join this server')).toBeTruthy();
		expect(below('Console')).toBeTruthy();
	});

	it('asks for no diagnosis for a user who cannot read the console', async () => {
		await open([actions.view], { row: instance({ state: 'running' }) });
		await screen.findByText('Join this server');
		expect(daemon.requests('GET', '/instances/inst-a/diagnosis')).toHaveLength(0);
	});

	it('refetches the notices only when the id or state they depend on changes', async () => {
		await open([actions.view, actions.consoleRead], { row: instance({ state: 'running' }) });
		const reads = () =>
			[
				'/instances/inst-a/diagnosis',
				'/instances/inst-a/update-status',
				'/schedules',
				'/instances/inst-a/jobs'
			].map((path) => daemon.requests('GET', path).length);
		await vi.waitFor(() => expect(reads()).toEqual([1, 1, 1, 1]));

		for (let i = 0; i < 10; i++) {
			socket.push({ type: 'join_code', instance: 'inst-a', code: `${i}`, address_missing: false });
		}
		announce(instance({ state: 'running' }));
		await vi.waitFor(() => expect(reads()).toEqual([1, 1, 1, 2]));

		announce(instance({ state: 'stopping' }));
		await vi.waitFor(() => expect(reads()).toEqual([2, 1, 1, 3]));
	});

	// A clone copies a world at rest: the link is there for a holder of instance.clone and
	// leads anywhere only while the source is stopped.
	it('renders an unknown player count as a dash, never as 0', async () => {
		await open([actions.view, actions.statsRead], { row: instance({ state: 'running' }) });

		const players = (await screen.findByText('Players')).nextElementSibling;
		await vi.waitFor(() => expect(text(players).trim()).toBe('—'));

		socket.push({ ...sample, players: 3 });
		await vi.waitFor(() => expect(text(players).trim()).toBe('3'));
	});

	it('says how long ago the world was saved, and a dash while nothing is sampled', async () => {
		await open([actions.view, actions.statsRead], { row: instance({ state: 'running' }) });
		const saved = (await screen.findByText('Last saved')).nextElementSibling;
		await vi.waitFor(() => expect(text(saved).trim()).toBe('No save since it started'));

		socket.push({ ...sample, world_loaded: true });
		await vi.waitFor(() => expect(text(saved).trim()).toBe('World loaded, not saved yet'));
		socket.push({ ...sample, world_loaded: false });
		await vi.waitFor(() => expect(text(saved).trim()).toBe('No save since it started'));

		socket.push({
			...sample,
			ts: '2026-09-24T12:12:30Z',
			last_saved_at: '2026-09-24T12:00:00Z',
			world_loaded: true
		});
		await vi.waitFor(() => expect(text(saved).trim()).toBe('12 minutes ago'));
	});

	it('shows a dash for the last save while the server has no sample', async () => {
		await open([actions.view, actions.statsRead], {
			row: instance({ state: 'running' }),
			sampled: false
		});
		const saved = (await screen.findByText('Last saved')).nextElementSibling;
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/stats')).toHaveLength(1)
		);
		expect(text(saved).trim()).toBe('—');
	});

	// The rates come from the seed read, and a sample that cannot tell (the first after a
	// restart) reads as unknown rather than as a quiet server.
	it('shows network traffic as rates, and a dash when a sample cannot tell', async () => {
		await open([actions.view, actions.statsRead], { row: instance({ state: 'running' }) });

		const network = (await screen.findByText('Network')).nextElementSibling;
		await vi.waitFor(() => expect(text(network).trim()).toBe('↓ 2.0 KiB/s ↑ 512 B/s'));
		expect(screen.getByText('Received')).toBeTruthy();
		expect(screen.getByText('Sent')).toBeTruthy();

		socket.push({ ...sample, rx_bytes_per_second: null, tx_bytes_per_second: null });
		await vi.waitFor(() => expect(text(network).trim()).toBe('—'));
	});

	// Below its own floor the server stops saving the world without an error, so free
	// space is on screen, and the daemon's `low` is what raises the alarm.
	it('shows free space, and warns when the daemon calls it low', async () => {
		await open([actions.view, actions.statsRead], {
			usage: disk({ free_bytes: 512 * 1024 ** 2, low: true })
		});

		expect((await screen.findByText('Free')).nextElementSibling?.textContent).toBe('512.0 MiB');
		expect(screen.getByText(/Below 1\.0 GiB free\./)).toBeTruthy();
		expect(screen.queryByRole('link', { name: 'Cache' }), 'not theirs to open').toBeNull();
	});

	it('sends an administrator with a low disk to the cache', async () => {
		await open([actions.view, actions.statsRead], {
			usage: disk({ free_bytes: 512 * 1024 ** 2, low: true }),
			global: [actions.panelSettings]
		});
		expect((await screen.findByRole('link', { name: 'Cache' })).getAttribute('href')).toBe(
			'/admin/cache'
		);
	});

	it('does not warn when there is room', async () => {
		await open([actions.view, actions.statsRead]);
		await screen.findByText('Free');
		expect(screen.queryByText(/free space here before playing further/)).toBeNull();
	});
});

describe('the operation history', () => {
	// The question the card exists to answer: which update failed, and why.
	it('lists the recent operations and opens a failed one to its error', async () => {
		await open([actions.view], {
			history: [
				job({ job_id: 'job-2', kind: 'backup', status: 'succeeded' }),
				job({
					job_id: 'job-1',
					kind: 'game_update',
					status: 'failed',
					error: 'download stalled',
					error_code: 'steam_unreachable'
				})
			]
		});

		expect(screen.getByText('Backup')).toBeTruthy();
		const failed = screen.getByText('Game update').closest('li');
		expect(text(failed)).toContain('Failed');
		expect(text(failed)).toContain('download stalled');
		expect(text(failed)).toContain('Code steam_unreachable');
	});

	it('fetches older operations by cursor, and stops offering them at the end', async () => {
		await open([actions.view], {
			history: [job({ job_id: 'job-2', kind: 'backup', status: 'succeeded' })],
			next: 'cursor-1'
		});
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({
				items: [job({ job_id: 'job-1', kind: 'game_update', status: 'failed' })],
				next_cursor: null
			})
		);

		await click(screen.getByRole('button', { name: 'Show older operations' }));

		expect(await screen.findByText('Game update')).toBeTruthy();
		expect(screen.getByText('Backup')).toBeTruthy();
		const sent = daemon.requests('GET', '/instances/inst-a/jobs').at(-1);
		const nested = daemon
			.requests('GET', '/instances/inst-a/jobs')
			.map((r) => r.query.get('nested'));
		expect(new Set(nested), 'steps are in the job they belong to').toEqual(new Set(['true']));
		expect(sent?.query.get('cursor')).toBe('cursor-1');
		expect(screen.queryByRole('button', { name: 'Show older operations' })).toBeNull();
	});

	it('keeps older operations on screen when a state change re-reads the newest page', async () => {
		const newest = Array.from({ length: 10 }, (_, i) =>
			job({ job_id: `job-${20 - i}`, kind: 'backup', status: 'succeeded' })
		);
		await open([actions.view], { history: newest, next: 'cursor-1' });
		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({
				items: [job({ job_id: 'job-1', kind: 'game_update', status: 'failed' })],
				next_cursor: null
			})
		);
		// The first click shows the loaded rows the overview folds away; the second fetches.
		await click(screen.getByRole('button', { name: 'Show older operations' }));
		await click(screen.getByRole('button', { name: 'Show older operations' }));
		expect(await screen.findByText('Game update')).toBeTruthy();

		daemon.on('GET', '/instances/inst-a/jobs', () =>
			Response.json({
				items: [
					job({ job_id: 'job-21', kind: 'restart', status: 'succeeded' }),
					...newest.slice(0, 9)
				],
				next_cursor: 'cursor-2'
			})
		);
		socket.push({
			type: 'state',
			instance: 'inst-a',
			state: 'running',
			restart_required: false,
			pending_restart: false
		});

		expect(await screen.findByText('Restart')).toBeTruthy();
		expect(screen.getByText('Game update')).toBeTruthy();
	});

	it('keeps the resources card short while the server is not running', async () => {
		await open([actions.view, actions.statsRead], { row: instance({ state: 'stopped' }) });

		expect(await screen.findByText('Free')).toBeTruthy();
		expect(
			screen.getByText('CPU, memory, network and players show here while the server runs.')
		).toBeTruthy();
		expect(screen.queryByText('CPU')).toBeNull();
		expect(screen.queryByText('Network')).toBeNull();
		expect(screen.queryByText('Players')).toBeNull();
	});

	// Older pages sit in the same list, so an old unconfirmed stop must not read as the last one.
	it('warns of an unconfirmed stop only when it is the newest stop on record', async () => {
		const stop = (job_id: string, clean: boolean) =>
			job({ job_id, kind: 'stop', status: 'succeeded', clean });
		await open([actions.view], { history: [stop('job-2', true), stop('job-1', false)] });
		expect(screen.queryByText('The last stop was not confirmed')).toBeNull();
	});

	it.each([
		{ rolledBack: false, before: true, warns: true },
		{ rolledBack: true, before: false, warns: false }
	])('counts the stop inside a rollback: $warns', async ({ rolledBack, before, warns }) => {
		const stop = (job_id: string, clean: boolean, created_at: string) =>
			job({ job_id, kind: 'stop', status: 'succeeded', clean, created_at });
		await open([actions.view], {
			history: [
				{
					...job({ job_id: 'job-2', kind: 'setup_rollback', status: 'succeeded' }),
					created_at: '2026-10-11T10:00:00Z',
					steps: [stop('job-3', rolledBack, '2026-10-11T10:00:00Z')]
				},
				stop('job-1', before, '2026-10-11T09:00:00Z')
			]
		});
		expect(screen.queryByText('The last stop was not confirmed') !== null).toBe(warns);
	});

	it('warns when the newest stop was not confirmed', async () => {
		const stop = (job_id: string, clean: boolean) =>
			job({ job_id, kind: 'stop', status: 'succeeded', clean });
		await open([actions.view], { history: [stop('job-2', false), stop('job-1', true)] });
		expect(screen.getByText('The last stop was not confirmed')).toBeTruthy();
	});
});

// E3, 07 §5: commands go through RCON, and the input is live only when RCON is there, the
// member may send, and the server is running — with the reason said when it is not.
describe('the server console', () => {
	const input = () => screen.getByLabelText('Server command') as HTMLInputElement;
	const reason = () => text(document.getElementById('console-input-reason')).trim();
	const console = [actions.view, actions.consoleRead, actions.commandsSend];

	it('takes a command when every prerequisite holds, and sends it', async () => {
		await open(console, { row: instance({ state: 'running' }) });
		daemon.on('POST', '/instances/inst-a/commands', () => Response.json({ output: 'ok' }));

		expect(input().disabled).toBe(false);
		await fireEvent.input(input(), { target: { value: 'save' } });
		await click(screen.getByRole('button', { name: 'Send' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/commands')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/commands')[0].body).toEqual({
			command: 'save'
		});
	});

	it('says RCON is missing when it is', async () => {
		await open(console, { row: instance({ state: 'running' }), channel: 'none' });
		expect(input().disabled).toBe(true);
		expect(reason()).toBe('Install Tristan-ValheimRcon to send commands.');
	});

	it('says the member may not send commands', async () => {
		await open([actions.view, actions.consoleRead], { row: instance({ state: 'running' }) });
		expect(input().disabled).toBe(true);
		expect(reason()).toBe('You do not have permission to send commands.');
	});

	it('says the server has to be running', async () => {
		await open(console);
		expect(input().disabled).toBe(true);
		expect(reason()).toBe('Start the server before sending a command.');
	});

	it('says so while there is no output yet', async () => {
		await open(console);
		expect(
			await screen.findByText('No output yet. The server log shows here once it starts.')
		).toBeTruthy();
	});

	it('is not shown without console.read', async () => {
		await open([actions.view]);
		expect(screen.queryByLabelText('Server command')).toBeNull();
	});
});
