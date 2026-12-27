import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { actions, type Instance } from '#lib/api/instances.js';
import type {
	CodePreview,
	CodeRow,
	ExportEntry,
	InstalledMod,
	ModSummary,
	PluginLoad,
	QueuedMod,
	ResolvedNode,
	UpdatePreview
} from '#lib/api/mods.js';
import { session } from '#lib/state/session.svelte.js';
import {
	envelope,
	instance,
	job,
	permissions,
	modSummary,
	installedMod
} from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { choose, click, flush, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a/mods') }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const base = '/instances/inst-a/mods';
const daemon = useDaemon();

function installed(overrides: Partial<InstalledMod> = {}): InstalledMod {
	return installedMod({
		full_name: 'Author-Sailing',
		name: 'Sailing',
		file_count: 2,
		...overrides
	});
}

function node(overrides: Partial<ResolvedNode> = {}): ResolvedNode {
	return {
		full_name: 'Author-Farming',
		source: 'thunderstore',
		from_version: '',
		version: '2.1.0',
		change: 'install',
		transitive: false,
		no_op: false,
		skipped: false,
		...overrides
	};
}

/** The parts of a resolve answer a plain install leaves empty. */
const noChange = { removals: [], kept: [], conflicts: [] };

const boot: PluginLoad = {
	observed_at: '2026-09-20T12:00:00Z',
	declared: 1,
	loaded: 1,
	failed: 0,
	complete: true,
	discrepancy: null
};

/** Renders the mod screen for a member holding `held`, once the installed list has loaded. */
async function open(
	held: string[],
	{
		mods = [installed()],
		row = instance(),
		catalogue = [modSummary()],
		load = boot,
		queued = [],
		global = [],
		playerMods = []
	}: {
		mods?: InstalledMod[];
		row?: Instance;
		catalogue?: ModSummary[];
		load?: PluginLoad | null;
		queued?: QueuedMod[];
		global?: string[];
		playerMods?: ExportEntry[];
	} = {}
) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(row));
	daemon.on('GET', base, () => Response.json({ mods, plugin_load: load }));
	daemon.on('GET', `${base}/queue`, () => Response.json({ queued }));
	daemon.on('GET', `${base}/export`, () =>
		Response.json({ profile_name: 'p', mods: playerMods, excluded: [], conflicts: [] })
	);
	daemon.on('GET', '/mods/search', () =>
		Response.json({
			items: catalogue,
			next_cursor: null,
			synced_at: '2026-09-20T12:00:00Z',
			registries: [
				{ source: 'thunderstore', enabled: true, synced_at: '2026-09-20T12:00:00Z' },
				{ source: 'hexium', enabled: true, synced_at: '2026-09-20T12:00:00Z' }
			]
		})
	);
	session.permissions = permissions('inst-a', held, global);
	render(Page);
	await screen.findByRole('tab', { name: /Installed \d/ });
}

async function browse() {
	await click(screen.getByRole('tab', { name: 'Browse mods' }));
	await screen.findAllByText('Farming');
}

const button = (name: string | RegExp) => screen.getByRole('button', { name });
/** A mod row's action button, such as Disable or Change version, by what it does. */
async function rowAction(mod: string, name: string): Promise<HTMLElement> {
	return screen.findByRole('button', { name: new RegExp(`^${name}( of)? ${mod}$`) });
}
const disabled = (el: HTMLElement) => (el as HTMLButtonElement).disabled;
const manage = [actions.modsList, actions.modsManage];

describe('the mod screen', () => {
	// Q38. `failed` is the loader saying it could not load a plugin; the screen names the mod
	// and shows the loader's own line. `not_seen` stays distinct: nothing said it failed.
	it('names a mod that failed to load, with the loader’s reason', async () => {
		await open([actions.modsList], {
			mods: [installed({ load_status: 'failed', load_error: 'TypeLoadException: Jotunn.Manager' })]
		});

		const alert = screen.getByRole('alert');
		expect(text(alert)).toContain('1 of 1 mod failed to load');
		expect(text(alert)).toContain('Author-Sailing: TypeLoadException: Jotunn.Manager');
		expect(screen.getByText('failed to load')).toBeTruthy();
	});

	it('links the loader log beside a failure, for a user who can read the console', async () => {
		const mods = [installed({ load_status: 'failed', load_error: 'TypeLoadException' })];
		await open([actions.modsList, actions.consoleRead], { mods });

		const link = within(screen.getByRole('alert')).getByRole('link', { name: 'Loader log' });
		expect(link.getAttribute('href')).toBe('/api/v1/instances/inst-a/loader-log');
		expect(link.hasAttribute('download')).toBe(true);
	});

	it('leaves the loader log out for a user who cannot read the console', async () => {
		await open([actions.modsList], {
			mods: [installed({ load_status: 'failed', load_error: 'TypeLoadException' })]
		});

		expect(screen.queryByRole('link', { name: 'Loader log' })).toBeNull();
	});

	it('links the loader log when everything loaded', async () => {
		await open([actions.modsList, actions.consoleRead], {
			mods: [installed({ load_status: 'loaded' })]
		});

		expect(screen.getByText('Everything loaded')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Loader log' })).toBeTruthy();
	});

	it('counts the loader errors that name a mod and lists them with their stacks', async () => {
		const log_errors = [
			{
				line: '[Error  : Unity Log] NullReferenceException: Object reference not set',
				detail: ['Stack trace:', 'Sailing.Plugin.Awake () (at <e341>:0)'],
				count: 1
			},
			{ line: '[Error  :Sailing] Could not read config', detail: [], count: 40 }
		];
		await open([actions.modsList, actions.consoleRead], {
			mods: [installed({ log_errors, log_error_count: 7 })]
		});

		// The mod loaded, so the row stays out of the failure alert and says it in amber.
		expect(screen.queryByRole('alert')).toBeNull();
		expect(screen.getByText('7 errors')).toBeTruthy();
		const list = screen.getByText(/7 errors in the loader log name this mod/).closest('details');
		expect(list).toBeTruthy();
		const inside = within(list as HTMLElement);
		expect(inside.getByText(/:Sailing\] Could not read config/)).toBeTruthy();
		expect(inside.getByText(/Sailing\.Plugin\.Awake/)).toBeTruthy();
		expect(inside.getAllByText('Stack trace')).toHaveLength(1);
		expect(inside.getByText('×40')).toBeTruthy();
		expect(inside.queryByText('×1')).toBeNull();
		expect(inside.getByText(/Showing 2 of 7\./)).toBeTruthy();
		expect(inside.getByRole('link', { name: 'Loader log' })).toBeTruthy();
	});

	it('names the mods with logged errors instead of saying everything loaded', async () => {
		await open([actions.modsList, actions.consoleRead], {
			mods: [
				installed({ log_error_count: 2 }),
				installed({ full_name: 'Author-Biomes', name: 'Biomes', log_error_count: 1 }),
				installed({ full_name: 'Author-Plain', name: 'Plain' })
			]
		});

		expect(screen.getByText('2 mods reported errors')).toBeTruthy();
		expect(screen.queryByText('Everything loaded')).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();

		const chips = within(screen.getByRole('group', { name: 'Show' }));
		expect(chips.queryByRole('button', { name: /^Problems/ })).toBeNull();
		await click(chips.getByRole('button', { name: /^Log errors\s*2$/ }));
		expect(screen.queryByText('Plain')).toBeNull();
		expect(screen.getByText('Biomes')).toBeTruthy();
	});

	it('names a mod that crashed while loading, with its error, among the problems', async () => {
		await open([actions.modsList], {
			mods: [
				installed({
					load_status: 'crashed',
					load_error: 'MissingFieldException: Field not found',
					log_error_count: 1
				}),
				installed({ full_name: 'Author-Plain', name: 'Plain' }),
				installed({ full_name: 'Author-Noisy', name: 'Noisy', log_error_count: 3 })
			]
		});

		expect(screen.getByText('1 mod crashed while loading')).toBeTruthy();
		expect(screen.getByText('1 more reported errors')).toBeTruthy();
		expect(screen.queryByText('Everything loaded')).toBeNull();
		expect(screen.queryByText('1 mod reported errors')).toBeNull();
		expect(screen.getByText('crashed while loading')).toBeTruthy();
		expect(screen.getByText('MissingFieldException: Field not found')).toBeTruthy();

		const chips = within(screen.getByRole('group', { name: 'Show' }));
		await click(chips.getByRole('button', { name: /^Problems\s*1$/ }));
		expect(screen.queryByText('Plain')).toBeNull();
	});

	it('names crashed mods beside the ones the loader refused', async () => {
		await open([actions.modsList], {
			mods: [
				installed({ load_status: 'failed', load_error: 'refused' }),
				installed({ full_name: 'Author-Crash', name: 'Crash', load_status: 'crashed' })
			]
		});

		const alert = screen.getByRole('alert');
		expect(alert.textContent).toMatch(/1 of 2\s+mods failed to load/);
		expect(alert.textContent).toContain('Crashed while loading: Author-Crash');
	});

	it('shows no error count on a mod no error names', async () => {
		await open([actions.modsList], { mods: [installed()] });

		expect(screen.queryByText(/errors? in the loader log/)).toBeNull();
		expect(screen.queryByText(/^\d+ errors?$/)).toBeNull();
	});

	it('keeps a mod that was never seen loading apart from one that failed', async () => {
		await open([actions.modsList], {
			mods: [installed({ load_status: 'not_seen' }), installed({ full_name: 'Author-Other' })]
		});

		expect(text(screen.getByRole('alert'))).toContain('1 of 2 mods did not load');
		expect(screen.getByText('not loading')).toBeTruthy();
		expect(screen.queryByText('failed to load')).toBeNull();
	});

	// Q39: a package its own registry no longer lists has no update and no deprecation flag to
	// read, so the screen states that rather than showing a row with nothing to say.
	it('says when a mod is no longer in its registry’s index', async () => {
		await open([actions.modsList], { mods: [installed({ not_indexed: true })] });

		expect(screen.getByText('not in the index')).toBeTruthy();
		expect(screen.getByText(/Thunderstore no longer lists this mod/)).toBeTruthy();
	});

	it('links a mod to its config files: the editor for one, the searched list for several', async () => {
		await open([actions.modsList, actions.configRead], {
			mods: [
				installed({ config_files: ['Author.Sailing.cfg'] }),
				installed({
					full_name: 'Author-Biomes',
					name: 'Biomes',
					config_files: ['Author.Biomes.Ashlands.cfg', 'Author.Biomes.cfg']
				}),
				installed({ full_name: 'Author-Plain', name: 'Plain' })
			]
		});

		const href = (name: string) => screen.getByRole('link', { name }).getAttribute('href');
		expect(href('Configure Author-Sailing')).toBe('/instances/inst-a/configs/Author.Sailing.cfg');
		expect(href('Configure Author-Biomes')).toBe('/instances/inst-a/configs?q=Author.Biomes.');
		expect(screen.queryByRole('link', { name: 'Configure Author-Plain' })).toBeNull();
	});

	it('offers no configure link without config.read', async () => {
		await open(manage, { mods: [installed({ config_files: ['Author.Sailing.cfg'] })] });

		expect(screen.queryByRole('link', { name: /Configure/ })).toBeNull();
	});

	it('says everything loaded only when the load report says so', async () => {
		await open([actions.modsList]);
		expect(screen.getByText('Everything loaded')).toBeTruthy();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	// A row says what sets it apart: a mod that loaded and the registry most mods come from
	// go without saying.
	it('marks only the exceptions: a mod that did not load, and a less used registry', async () => {
		await open([actions.modsList], {
			mods: [
				installed(),
				installed({ full_name: 'Author-Farming', name: 'Farming' }),
				installed({ full_name: 'Other-Fishing', name: 'Fishing', source: 'hexium' }),
				installed({ full_name: 'Author-Mining', name: 'Mining', load_status: 'failed' })
			]
		});
		await screen.findByText('Sailing');
		expect(screen.queryByText('loaded')).toBeNull();
		expect(screen.getByText('failed to load')).toBeTruthy();
		expect(screen.getByRole('columnheader', { name: 'Source' })).toBeTruthy();
		const table = screen.getByRole('table');
		expect(within(table).queryByText('Thunderstore')).toBeNull();
		expect(within(table).getByText('Hexium')).toBeTruthy();
	});

	it('explains only the row icons that some row shows', async () => {
		await open(manage, { mods: [installed({ enabled: false })] });
		const legend = await screen.findByTestId('row-action-legend');
		expect(legend.textContent).toContain('Enable');
		expect(legend.textContent).not.toContain('Disable');
		expect(legend.textContent).not.toContain('Change version');
	});

	it('leaves out the source column when every mod comes from one registry', async () => {
		await open([actions.modsList], { mods: [installed()] });
		await screen.findByText('Sailing');
		expect(screen.queryByRole('columnheader', { name: 'Source' })).toBeNull();
	});

	// What is offered comes from the actions the daemon sent.
	it('offers a member who can only list mods no change at all', async () => {
		await open([actions.modsList], { mods: [installed({ update_version: '1.1.0' })] });

		expect(
			screen.queryByRole('button', {
				name: /^(Remove |Disable |Enable |Lock |Unlock |Change version of |Update$)/
			})
		).toBeNull();
		expect(screen.getByText('Unknown'), 'the side is shown as a label').toBeTruthy();
		await browse();
		expect(screen.queryByRole('button', { name: /Install/ })).toBeNull();
	});

	// Mods change only on a stopped server, so on a running one every change is queued for the
	// next stop or restart, and the screen says so before the click.
	it('queues a disable on a running server instead of starting a job', async () => {
		await open(manage, { row: instance({ state: 'running' }) });
		expect(screen.getByTestId('mod-actions-blocked').textContent).toContain(
			'Mod changes wait until it stops or restarts'
		);
		const entry = {
			full_name: 'Author-Sailing',
			action: 'disable',
			version: '',
			source: '',
			created_at: '2026-10-07T12:00:00Z'
		};
		daemon.on('POST', `${base}/queue`, () => Response.json(entry, { status: 201 }));
		daemon.on('GET', `${base}/queue`, () => Response.json({ queued: [entry] }));

		await click(await rowAction('Author-Sailing', 'Disable'));

		await vi.waitFor(() => expect(daemon.requests('POST', `${base}/queue`)).toHaveLength(1));
		expect(daemon.requests('POST', `${base}/queue`)[0].body).toEqual({
			action: 'disable',
			full_name: 'Author-Sailing'
		});
		expect(
			daemon.requests('PATCH', `${base}/Author-Sailing`),
			'no toggle job on a running server'
		).toHaveLength(0);
		const queue = await screen.findByTestId('mod-queue');
		expect(queue.textContent).toContain('Author-Sailing');
		expect(queue.textContent).toContain('Disable');
	});

	it('offers to enable a mod whose disable is queued, which withdraws it', async () => {
		await open(manage, {
			row: instance({ state: 'running' }),
			queued: [
				{
					full_name: 'Author-Sailing',
					action: 'disable',
					version: '',
					source: '',
					created_at: '2026-10-07T12:00:00Z'
				}
			]
		});
		daemon.on('POST', `${base}/queue`, () => new Response(null, { status: 204 }));
		daemon.on('GET', `${base}/queue`, () => Response.json({ queued: [] }));

		await click(await rowAction('Author-Sailing', 'Enable'));

		await vi.waitFor(() => expect(screen.queryByTestId('mod-queue')).toBeNull());
		expect(daemon.requests('POST', `${base}/queue`)[0].body).toEqual({
			action: 'enable',
			full_name: 'Author-Sailing'
		});
		expect(await rowAction('Author-Sailing', 'Disable')).toBeTruthy();
	});

	it('queues a removal on a running server with the options chosen', async () => {
		await open(manage, { row: instance({ state: 'running' }) });
		daemon.on('POST', `${base}/queue`, () =>
			Response.json(
				{
					full_name: 'Author-Sailing',
					action: 'uninstall',
					version: '',
					source: '',
					remove_orphans: true,
					created_at: '2026-10-07T12:00:00Z'
				},
				{ status: 201 }
			)
		);

		await click(await rowAction('Author-Sailing', 'Remove'));
		const dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByLabelText(/Remove unused dependencies too/));
		await click(within(dialog).getByRole('button', { name: 'Remove when stopped' }));

		await vi.waitFor(() => expect(daemon.requests('POST', `${base}/queue`)).toHaveLength(1));
		expect(daemon.requests('POST', `${base}/queue`)[0].body).toEqual({
			action: 'uninstall',
			full_name: 'Author-Sailing',
			remove_orphans: true,
			remove_configs: false
		});
		expect(
			daemon.requests('DELETE', `${base}/Author-Sailing`),
			'no uninstall job on a running server'
		).toHaveLength(0);
	});

	// A confirmed install on a running server is queued, never sent as a job.
	it('queues an install on a running server', async () => {
		await open(manage, { mods: [], row: instance({ state: 'running' }) });
		daemon.on('POST', `${base}/resolve`, () => Response.json({ ...noChange, nodes: [node()] }));
		const entry = {
			full_name: 'Author-Farming',
			action: 'install',
			version: '2.1.0',
			source: 'thunderstore',
			created_at: '2026-10-07T12:00:00Z'
		};
		daemon.on('POST', `${base}/queue`, () => Response.json(entry, { status: 201 }));
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByTestId('queue-notice')).toBeTruthy();
		daemon.on('GET', `${base}/queue`, () => Response.json({ queued: [entry] }));
		await click(within(dialog).getByRole('button', { name: 'Install when stopped' }));

		await vi.waitFor(() => expect(daemon.requests('POST', `${base}/queue`)).toHaveLength(1));
		expect(daemon.requests('POST', `${base}/queue`)[0].body).toEqual({
			full_name: 'Author-Farming',
			version: '2.1.0',
			source: 'thunderstore'
		});
		expect(daemon.requests('POST', base), 'no install job on a running server').toHaveLength(0);
		expect((await screen.findByTestId('mod-queue')).textContent).toContain('Author-Farming');
	});

	it('removes a queued install', async () => {
		await open(manage, {
			row: instance({ state: 'running' }),
			queued: [
				{
					full_name: 'Author-Farming',
					action: 'install',
					version: '2.1.0',
					source: 'thunderstore',
					created_at: '2026-10-07T12:00:00Z'
				}
			]
		});
		daemon.on('DELETE', `${base}/queue/Author-Farming`, () => new Response(null, { status: 204 }));

		await click(button('Remove Author-Farming from the queue'));

		await vi.waitFor(() => expect(screen.queryByTestId('mod-queue')).toBeNull());
		expect(daemon.requests('DELETE', `${base}/queue/Author-Farming`)).toHaveLength(1);
	});

	it('says the queue is installing on a stopped server and re-reads it on a mods signal', async () => {
		await open(manage, {
			row: instance({ state: 'stopped' }),
			queued: [
				{
					full_name: 'Author-Farming',
					action: 'install',
					version: '2.1.0',
					source: 'thunderstore',
					created_at: '2026-10-07T12:00:00Z'
				}
			]
		});
		expect(screen.getByTestId('mod-queue').textContent).toContain('Applying queued mod changes');

		daemon.on('GET', `${base}/queue`, () => Response.json({ queued: [] }));
		socket.push({ type: 'mods', instance: 'inst-a' });

		await vi.waitFor(() => expect(screen.queryByTestId('mod-queue')).toBeNull());
	});

	// Q37: the side tag is recorded and nothing on disk reads it, so it stays editable while
	// the server is up — that is when an operator learns what their players need.
	it('keeps the side label editable while the server runs', async () => {
		await open(manage, { row: instance({ state: 'running' }) });

		expect(disabled(screen.getByLabelText(/Client requirement/))).toBe(false);
	});

	// Resolve before install. The operator agrees to the whole closure before
	// anything downloads, and only the dialog's confirm sends the install.
	it('installs only after the resolved closure is confirmed', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({
				...noChange,
				nodes: [node(), node({ full_name: 'Author-Lib', version: '0.3.0', transitive: true })]
			})
		);
		daemon.on('POST', base, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Install Farming?');
		expect(dialog.textContent).toContain('2 packages will be installed or changed.');
		expect(within(dialog).getByText('Author-Lib').parentElement?.textContent).toContain(
			'dependency'
		);
		expect(daemon.requests('POST', `${base}/resolve`)[0].body).toEqual({
			full_name: 'Author-Farming',
			version: '2.1.0',
			source: 'thunderstore'
		});
		expect(daemon.requests('POST', base), 'nothing installs before the confirm').toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Install mod' }));
		await vi.waitFor(() => expect(daemon.requests('POST', base)).toHaveLength(1));
		expect(daemon.requests('POST', base)[0].body).toEqual({
			full_name: 'Author-Farming',
			version: '2.1.0',
			source: 'thunderstore'
		});
	});

	it('asks before replacing files no mod owns, and installs again with the answer', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () => Response.json({ ...noChange, nodes: [node()] }));
		daemon.on('POST', base, () => Response.json(job(), { status: 202 }));
		const stopped = job({
			status: 'failed',
			error_code: 'mod_unowned_files',
			error: 'these files are already on the server: BepInEx/plugins/Operator.dll'
		});
		daemon.on('GET', '/jobs/job-1', () => Response.json(stopped));
		await browse();

		await click(button(/Install/));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Install mod' })
		);
		const dialog = await screen.findByRole('dialog', { name: 'Replace files no mod owns?' });
		expect(within(dialog).getByTestId('unowned-files').textContent).toContain(
			'BepInEx/plugins/Operator.dll'
		);

		await click(within(dialog).getByRole('button', { name: 'Keep existing files' }));
		await vi.waitFor(() => expect(daemon.requests('POST', base)).toHaveLength(2));
		expect(daemon.requests('POST', base)[1].body).toEqual({
			full_name: 'Author-Farming',
			version: '2.1.0',
			source: 'thunderstore',
			unowned: 'keep'
		});
	});

	it('sends nothing when the closure is cancelled', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () => Response.json({ ...noChange, nodes: [node()] }));
		await browse();

		await click(button(/Install/));
		await click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }));
		expect(daemon.requests('POST', base)).toHaveLength(0);
	});

	it('offers no install when everything required is already there', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({ ...noChange, nodes: [node({ no_op: true })] })
		);
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Everything required is already installed.');
		expect(disabled(within(dialog).getByRole('button', { name: 'Install mod' }))).toBe(true);
	});

	// The list is re-read when the job the daemon reported finishes, not flipped here.
	it('re-reads the installed list when the install job finishes, and not before', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () => Response.json({ ...noChange, nodes: [node()] }));
		daemon.on('POST', base, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ message: 'Downloading' })));
		await browse();

		await click(button(/Install/));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Install mod' })
		);
		await screen.findByText(/Downloading/);
		expect(daemon.requests('GET', base)).toHaveLength(1);

		socket.push({
			type: 'job',
			id: 'job-1',
			kind: 'mod_install',
			status: 'succeeded',
			progress: 100,
			message: 'Installed'
		});
		await vi.waitFor(() => expect(daemon.requests('GET', base)).toHaveLength(2));
	});

	// Each read clears only its own error, so a refused change stays on screen until the
	// operator acts again.
	it('keeps a refused change on screen across a search and a server state change', async () => {
		await open(manage, { row: instance({ state: 'running' }) });
		daemon.on('POST', `${base}/queue`, () =>
			envelope(409, 'invalid_state', 'The queue cannot take this change.')
		);
		await click(await rowAction('Author-Sailing', 'Disable'));
		await screen.findByText('The queue cannot take this change.');

		await browse();
		const searches = daemon.requests('GET', '/mods/search').length;
		await fireEvent.input(screen.getByLabelText('Search mods'), { target: { value: 'farm' } });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/mods/search').length).toBeGreaterThan(searches)
		);
		await flush();
		expect(screen.getByText('The queue cannot take this change.')).toBeTruthy();
		socket.push({
			type: 'state',
			instance: 'inst-a',
			state: 'stopping',
			restart_required: false,
			pending_restart: false
		});
		await vi.waitFor(() => expect(daemon.requests('GET', base)).toHaveLength(2));
		await flush();

		expect(screen.getByText('The queue cannot take this change.')).toBeTruthy();
	});

	it('refreshes the catalogue on request and re-reads it when the sync finishes', async () => {
		await open(manage, { global: [actions.panelSettings] });
		daemon.on('POST', '/mods/sync', () =>
			Response.json(job({ kind: 'thunderstore_sync' }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'thunderstore_sync' })));
		await browse();
		const searches = daemon.requests('GET', '/mods/search').length;

		await click(button('Refresh catalogue'));
		await screen.findByText('Refreshing catalogue…');
		expect(daemon.requests('POST', '/mods/sync')).toHaveLength(1);

		socket.push({
			type: 'job',
			id: 'job-1',
			kind: 'thunderstore_sync',
			status: 'succeeded',
			progress: 100,
			message: ''
		});
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/mods/search').length).toBeGreaterThan(searches)
		);
	});

	it('offers no catalogue refresh without panel.settings', async () => {
		await open(manage);
		await browse();
		expect(screen.queryByRole('button', { name: 'Refresh catalogue' })).toBeNull();
	});

	// Removal names the mod, and orphan removal is the operator's explicit choice. The
	// count is of the files removal deletes: config files are left in place.
	it('removes a mod only through the confirmation that names it', async () => {
		await open(manage, { mods: [installed({ file_count: 3, config_file_count: 1 })] });
		daemon.on('DELETE', `${base}/Author-Sailing`, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(await rowAction('Author-Sailing', 'Remove'));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Remove Author-Sailing?');
		expect(text(dialog)).toContain('The 2 files it placed are deleted.');
		expect(text(dialog)).toContain('Its config files stay');
		expect(daemon.requests('DELETE', `${base}/Author-Sailing`)).toHaveLength(0);

		await click(within(dialog).getByLabelText(/Remove unused dependencies too/));
		await click(within(dialog).getByRole('button', { name: 'Remove mod' }));
		await vi.waitFor(() =>
			expect(daemon.requests('DELETE', `${base}/Author-Sailing`)).toHaveLength(1)
		);
		expect(daemon.requests('DELETE', `${base}/Author-Sailing`)[0].query.get('remove_orphans')).toBe(
			'true'
		);
		expect(daemon.requests('DELETE', `${base}/Author-Sailing`)[0].query.get('remove_configs')).toBe(
			'false'
		);
	});

	it('offers to remove the config files a mod leaves behind', async () => {
		await open([...manage, actions.configEdit], {
			mods: [installed({ leftover_configs: ['Author.Sailing.cfg'] })]
		});
		daemon.on('DELETE', `${base}/Author-Sailing`, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(await rowAction('Author-Sailing', 'Remove'));
		const dialog = await screen.findByRole('dialog');
		const offer = within(dialog).getByLabelText(/Remove its config files too/);
		expect(text(dialog)).toContain('Author.Sailing.cfg');

		await click(offer);
		expect(text(dialog)).toContain('Its config files are deleted too.');
		await click(within(dialog).getByRole('button', { name: 'Remove mod' }));
		await vi.waitFor(() =>
			expect(daemon.requests('DELETE', `${base}/Author-Sailing`)).toHaveLength(1)
		);
		expect(daemon.requests('DELETE', `${base}/Author-Sailing`)[0].query.get('remove_configs')).toBe(
			'true'
		);
	});

	it('does not offer config removal without config.edit', async () => {
		await open(manage, { mods: [installed({ leftover_configs: ['Author.Sailing.cfg'] })] });

		await click(await rowAction('Author-Sailing', 'Remove'));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).queryByLabelText(/Remove its config files too/)).toBeNull();
	});

	// An installed row says when a newer version is known, and says nothing when none is:
	// "no newer version known" and "up to date" are different claims.
	it('offers an update on the installed row when the daemon knows a newer version', async () => {
		await open(manage, { mods: [installed({ update_version: '1.2.0' })] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({
				...noChange,
				nodes: [node({ full_name: 'Author-Sailing', from_version: '1.0.0', version: '1.2.0' })],
				backup: true
			})
		);

		expect(screen.getByText('1.2.0 available')).toBeTruthy();
		await click(button('Update'));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Update Sailing?');
		expect(text(dialog)).toContain('1.0.0 → 1.2.0');
		expect(dialog.textContent).toContain('The world is backed up first.');
		expect(within(dialog).getByRole('button', { name: 'Back up and update' })).toBeTruthy();
		expect(daemon.requests('POST', `${base}/resolve`)[0].body).toMatchObject({ version: '1.2.0' });
	});

	it('shows what an install replaces and backs up the world first', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({
				...noChange,
				nodes: [
					node(),
					node({
						full_name: 'denikson-BepInExPack_Valheim',
						from_version: '5.4.2200',
						version: '5.4.2333',
						transitive: true
					}),
					node({ full_name: 'Author-Lib', version: '0.3.0', transitive: true })
				],
				backup: true
			})
		);
		daemon.on('POST', base, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		const framework = text(within(dialog).getByText('denikson-BepInExPack_Valheim').parentElement);
		expect(framework).toContain('5.4.2200 → 5.4.2333');
		expect(framework).toContain('update');
		expect(framework).not.toContain('dependency');
		expect(within(dialog).getByText('Author-Lib').parentElement?.textContent).toContain(
			'dependency'
		);
		expect(text(dialog)).toContain(
			'The world is backed up first. The backup is kept even if the install fails.'
		);

		await click(within(dialog).getByRole('button', { name: 'Back up and install' }));
		await vi.waitFor(() => expect(daemon.requests('POST', base)).toHaveLength(1));
	});

	it('says nothing about a backup when the install replaces nothing', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({ ...noChange, nodes: [node()], backup: false })
		);
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).not.toContain('backed up');
		expect(within(dialog).getByRole('button', { name: 'Install mod' })).toBeTruthy();
	});

	it('claims nothing about a mod with no newer version known', async () => {
		await open(manage);
		expect(screen.queryByText(/^\S+ available$/)).toBeNull();
		expect(screen.queryByRole('button', { name: 'Update' })).toBeNull();
	});

	// Q39: one combined diff from the daemon, confirmed once, with the backup said out loud.
	it('updates all mods through one confirmed diff that says the world and setup are saved', async () => {
		await open(manage, { mods: [installed({ update_version: '1.2.0' })] });
		const preview: UpdatePreview = {
			targets: [{ full_name: 'Author-Sailing', source: 'thunderstore', version: '1.2.0' }],
			nodes: [
				{
					full_name: 'Author-Sailing',
					source: 'thunderstore',
					from_version: '1.0.0',
					version: '1.2.0',
					change: 'upgrade',
					transitive: false,
					skipped: false
				},
				{
					full_name: 'Author-Lib',
					source: 'thunderstore',
					from_version: '',
					version: '0.3.0',
					change: 'install',
					transitive: true,
					skipped: false
				}
			],
			conflicts: [],
			backup: true,
			setup: true
		};
		daemon.on('POST', `${base}/updates/resolve`, () => Response.json(preview));
		daemon.on('POST', `${base}/updates`, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(button('Update all mods (1)'));
		const dialog = await screen.findByRole('dialog');
		const diff = within(dialog).getByTestId('update-all-diff');
		expect(text(diff)).toContain('1.0.0 → 1.2.0');
		expect(diff.textContent).toContain('new dependency');
		expect(dialog.textContent).toContain(
			'The world and the current setup are saved first. Both are kept even if the update fails.'
		);
		expect(daemon.requests('POST', `${base}/updates`)).toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Back up and update' }));
		await vi.waitFor(() => expect(daemon.requests('POST', `${base}/updates`)).toHaveLength(1));
		expect(daemon.requests('POST', `${base}/updates`)[0].body).toEqual({
			targets: preview.targets
		});
	});

	it('queues every update in one request on a running server instead of starting a job', async () => {
		await open(manage, {
			mods: [installed({ update_version: '1.2.0' })],
			row: instance({ state: 'running' })
		});
		const preview: UpdatePreview = {
			targets: [
				{ full_name: 'Author-Sailing', source: 'thunderstore', version: '1.2.0' },
				{ full_name: 'Author-Lib', source: 'thunderstore', version: '0.4.0' }
			],
			nodes: [],
			conflicts: [],
			backup: true,
			setup: true
		};
		const queued = preview.targets.map((t) => ({
			...t,
			action: 'install',
			created_at: '2026-10-08T12:00:00Z'
		}));
		daemon.on('POST', `${base}/updates/resolve`, () => Response.json(preview));
		daemon.on('POST', `${base}/updates/queue`, () => Response.json({ queued }, { status: 201 }));

		await click(button('Update all mods (1)'));
		const dialog = await screen.findByRole('dialog');
		expect(within(dialog).getByTestId('update-all-queue-notice')).toBeTruthy();
		await click(within(dialog).getByRole('button', { name: 'Update when stopped' }));

		await vi.waitFor(() =>
			expect(daemon.requests('POST', `${base}/updates/queue`)).toHaveLength(1)
		);
		expect(daemon.requests('POST', `${base}/updates/queue`)[0].body).toEqual({
			targets: preview.targets
		});
		expect(daemon.requests('POST', `${base}/queue`), 'no per-mod queue requests').toHaveLength(0);
		expect(
			daemon.requests('POST', `${base}/updates`),
			'no update job on a running server'
		).toHaveLength(0);
		expect((await screen.findByTestId('mod-queue')).textContent).toContain('Author-Lib');
	});

	// Q37: disabling moves files, so it is a job like any other change, and the row is not
	// flipped before the daemon has done it.
	it('disables a mod through a job and does not flip the row ahead of it', async () => {
		await open(manage);
		daemon.on('PATCH', `${base}/Author-Sailing`, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ message: 'Moving files' })));

		await click(await rowAction('Author-Sailing', 'Disable'));
		await screen.findByText(/Moving files/);
		expect(daemon.requests('PATCH', `${base}/Author-Sailing`)[0].body).toEqual({ enabled: false });
		expect(screen.queryByText('disabled'), 'still enabled until the job says so').toBeNull();
		expect(await rowAction('Author-Sailing', 'Disable')).toBeTruthy();
	});

	it('narrows the installed list by state and by name', async () => {
		await open(manage, {
			mods: [
				installed({ update_version: '1.1.0' }),
				installed({ full_name: 'Author-Biomes', name: 'Biomes', enabled: false }),
				installed({ full_name: 'Other-Farming', namespace: 'Other', name: 'Farming' })
			]
		});
		const rows = () =>
			screen.getAllByRole('button', { name: /^Remove [^ ]+$/ }).map((b) => b.ariaLabel);

		expect(rows()).toHaveLength(3);
		await click(button('Disabled 1'));
		expect(rows()).toEqual(['Remove Author-Biomes']);
		await click(button('Updates 1'));
		expect(rows()).toEqual(['Remove Author-Sailing']);
		expect(screen.queryByRole('button', { name: /^Problems/ }), 'no chip for none').toBeNull();

		await click(button('All 3'));
		await fireEvent.input(screen.getByLabelText('Filter installed mods by name'), {
			target: { value: 'farm' }
		});
		expect(rows()).toEqual(['Remove Other-Farming']);
		await fireEvent.input(screen.getByLabelText('Filter installed mods by name'), {
			target: { value: 'nothing' }
		});
		expect(screen.getByText('No installed mod matches.')).toBeTruthy();
	});

	it('labels a disabled mod and offers to enable it', async () => {
		await open(manage, { mods: [installed({ enabled: false })] });
		expect(screen.getByText('disabled')).toBeTruthy();
		expect(await rowAction('Author-Sailing', 'Enable')).toBeTruthy();
	});

	// Q37: a side label is recorded, re-read from the daemon, and never stops the server.
	it('records a side label and re-reads the list', async () => {
		await open(manage, { row: instance({ state: 'running' }) });
		daemon.on('PATCH', `${base}/Author-Sailing`, () =>
			Response.json(installed({ side: 'client_required' }))
		);

		await choose(screen.getByLabelText(/Client requirement/), 'Client required');

		await vi.waitFor(() =>
			expect(daemon.requests('PATCH', `${base}/Author-Sailing`)).toHaveLength(1)
		);
		expect(daemon.requests('PATCH', `${base}/Author-Sailing`)[0].body).toEqual({
			side: 'client_required'
		});
		await vi.waitFor(() => expect(daemon.requests('GET', base)).toHaveLength(2));
		expect(
			daemon.sent.some((r) => r.path.endsWith('/stop')),
			'the server is left running'
		).toBe(false);
	});

	// The registry switch must re-run the search: a control that only changes its highlight
	// is the defect most likely to ship.
	it('narrows the catalogue to the registry chosen', async () => {
		await open(manage, { mods: [] });
		await browse();
		const before = daemon.requests('GET', '/mods/search').length;

		const group = screen.getByRole('group', { name: 'Mod registry' });
		await click(within(group).getByRole('button', { name: 'Hexium' }));
		expect(within(group).getByRole('button', { name: 'Hexium' }).getAttribute('aria-pressed')).toBe(
			'true'
		);
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/mods/search').length).toBeGreaterThan(before)
		);
		expect(daemon.requests('GET', '/mods/search').at(-1)?.query.get('source')).toBe('hexium');
	});

	// A search that answers late must not replace the results of one typed after it.
	it('never lets an older search overwrite a newer one', async () => {
		await open(manage, { mods: [] });
		await browse();
		let release = () => {};
		const page = (name: string) =>
			Response.json({
				items: [modSummary({ name, full_name: `Author-${name}` })],
				next_cursor: null,
				synced_at: null,
				registries: []
			});
		daemon.on('GET', '/mods/search', (r) =>
			r.query.get('q') === 'old'
				? new Promise<Response>((done) => (release = () => done(page('Stale'))))
				: page('Fresh')
		);

		const box = screen.getByLabelText('Search mods');
		await fireEvent.input(box, { target: { value: 'old' } });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/mods/search').some((r) => r.query.get('q') === 'old')).toBe(
				true
			)
		);
		await fireEvent.input(box, { target: { value: 'new' } });
		await screen.findByText('Fresh');

		release();
		// The late answer is already in hand; one macrotask lets its promise chain run to the
		// point where the page either renders it or throws it away.
		await new Promise((done) => setTimeout(done, 0));
		expect(screen.queryByText('Stale')).toBeNull();
		expect(screen.getByText('Fresh')).toBeTruthy();
	});

	// One package on both registries is two rows with one name. Keyed on the name alone,
	// Svelte throws on the duplicate — a crash on a real catalogue.
	it('lists a package carried by both registries as two rows', async () => {
		await open(manage, {
			mods: [],
			catalogue: [modSummary(), modSummary({ source: 'hexium' })]
		});
		await browse();

		expect(screen.getAllByText('Farming')).toHaveLength(2);
		const rows = screen.getAllByText('Farming').map((el) => el.closest('li')?.textContent ?? '');
		expect(rows[0]).toContain('Thunderstore');
		expect(rows[1]).toContain('Hexium');
	});

	it('downgrades to a version picked in the dialog and says what a downgrade leaves alone', async () => {
		await open(manage, { mods: [installed({ version: '1.2.0' })] });
		daemon.on('GET', '/mods/Author/Sailing', () =>
			Response.json({
				...modSummary({ full_name: 'Author-Sailing', name: 'Sailing' }),
				versions: [
					{ version: '1.2.0', source: 'thunderstore', dependencies: [] },
					{ version: '1.0.0', source: 'thunderstore', dependencies: [] }
				]
			})
		);
		daemon.on('POST', `${base}/resolve`, (request) => {
			const version = (request.body as { version: string }).version;
			const sailing = { full_name: 'Author-Sailing', from_version: '1.2.0', version };
			return Response.json({
				...noChange,
				nodes: [
					version === '1.2.0'
						? node({ ...sailing, change: 'none', no_op: true })
						: node({ ...sailing, change: 'downgrade' })
				]
			});
		});
		daemon.on('POST', base, () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));

		await click(await rowAction('Author-Sailing', 'Change version'));
		const dialog = await screen.findByRole('dialog');
		expect(daemon.requests('POST', `${base}/resolve`)[0].body).toMatchObject({ version: '1.2.0' });
		await choose(await within(dialog).findByLabelText('Version'), '1.0.0');

		await within(dialog).findByText('Downgrade Sailing?');
		expect(text(dialog)).toContain('1.2.0 → 1.0.0');
		expect(text(dialog)).toContain('It does not restore the world or config files');
		expect(text(within(dialog).getByTestId('downgrade-skips')).trim()).toBe(
			'Update all and schedules will skip Author-Sailing 1.2.0, but still install newer versions. To stay at 1.0.0, lock the mod.'
		);
		await click(within(dialog).getByRole('button', { name: 'Downgrade mod' }));
		await vi.waitFor(() => expect(daemon.requests('POST', base)).toHaveLength(1));
		expect(daemon.requests('POST', base)[0].body).toEqual({
			full_name: 'Author-Sailing',
			version: '1.0.0',
			source: 'thunderstore'
		});
	});

	it('promises no skip when a modpack goes down, since nothing updates one by itself', async () => {
		await open(manage, { mods: [installed({ version: '1.2.0', is_pack: true })] });
		daemon.on('GET', '/mods/Author/Sailing', () =>
			Response.json({
				...modSummary({ full_name: 'Author-Sailing', name: 'Sailing' }),
				versions: [{ version: '1.2.0', source: 'thunderstore', dependencies: [] }]
			})
		);
		const sailing = { full_name: 'Author-Sailing', from_version: '1.2.0', version: '1.0.0' };
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({ ...noChange, nodes: [node({ ...sailing, change: 'downgrade' })] })
		);
		await click(await rowAction('Author-Sailing', 'Change version'));
		const dialog = await screen.findByRole('dialog');
		await within(dialog).findByText('Downgrade Sailing?');
		expect(within(dialog).queryByTestId('downgrade-skips')).toBeNull();
	});

	it('reads the changelog of the version now picked, not the one picked before', async () => {
		await open(manage, { mods: [installed({ version: '1.0.0' })] });
		daemon.on('GET', '/mods/Author/Sailing', () =>
			Response.json({
				...modSummary({ full_name: 'Author-Sailing', name: 'Sailing' }),
				versions: ['1.2.0', '1.1.0', '1.0.0'].map((version) => ({
					version,
					source: 'thunderstore',
					dependencies: []
				}))
			})
		);
		daemon.on('POST', `${base}/resolve`, (request) => {
			const version = (request.body as { version: string }).version;
			return Response.json({
				...noChange,
				nodes: [node({ full_name: 'Author-Sailing', from_version: '1.0.0', version })]
			});
		});
		const changelog = `${base}/Author-Sailing/changelog`;
		daemon.on('GET', changelog, (request) => {
			const version = request.query.get('version');
			return Response.json({
				version,
				text: `Notes for ${version}`,
				truncated: false,
				registry_url: ''
			});
		});

		await click(await rowAction('Author-Sailing', 'Change version'));
		const dialog = await screen.findByRole('dialog');
		await choose(await within(dialog).findByLabelText('Version'), '1.2.0');
		await click(await within(dialog).findByText('Changelog'));
		expect(await within(dialog).findByText('Notes for 1.2.0')).toBeTruthy();

		await choose(within(dialog).getByLabelText('Version'), '1.1.0');
		await vi.waitFor(() => expect(text(dialog)).toContain('1.0.0 → 1.1.0'));
		await click(within(dialog).getByText('Changelog'));

		expect(await within(dialog).findByText('Notes for 1.1.0')).toBeTruthy();
		expect(within(dialog).queryByText('Notes for 1.2.0')).toBeNull();
	});

	it('names what a change would break and will not apply it', async () => {
		await open(manage, { mods: [] });
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({
				...noChange,
				nodes: [node()],
				conflicts: [
					{
						full_name: 'Author-Farming',
						version: '2.1.0',
						dependency: 'Author-Lib',
						requires: '1.1.0',
						have: '1.0.0',
						locked: true
					}
				]
			})
		);
		await browse();

		await click(button(/Install/));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain(
			'Author-Farming 2.1.0 needs Author-Lib 1.1.0 or newer, and this change leaves it at 1.0.0. Author-Lib is locked.'
		);
		expect(disabled(within(dialog).getByRole('button', { name: 'Install mod' }))).toBe(true);
	});

	it('shows what a modpack update removes and which of your changes it keeps', async () => {
		await open(manage, {
			mods: [
				installed({
					full_name: 'Author-Pack',
					name: 'Pack',
					is_pack: true,
					update_version: '2.0.0'
				}),
				installed({
					pack: 'Author-Pack',
					pack_version: '1.0.0',
					version: '1.5.0',
					pack_override: true
				})
			]
		});
		expect(screen.getByText('modpack')).toBeTruthy();
		expect(screen.getByText(/Part of the Pack modpack, which has 1.0.0/)).toBeTruthy();
		daemon.on('POST', `${base}/resolve`, () =>
			Response.json({
				nodes: [node({ full_name: 'Author-Pack', from_version: '1.0.0', version: '2.0.0' })],
				removals: [{ full_name: 'Author-Old', source: 'thunderstore', version: '1.0.0' }],
				kept: [
					{ full_name: 'Author-Sailing', version: '1.5.0', pack_version: '2.0.0', reason: 'manual' }
				],
				conflicts: [],
				backup: true
			})
		);

		await click(button('Update'));
		const dialog = await screen.findByRole('dialog');
		expect(text(within(dialog).getByText('Author-Old').parentElement)).toContain('removed');
		expect(text(within(dialog).getByTestId('kept-members'))).toContain(
			"Author-Sailing stays at 1.5.0, not the modpack's 2.0.0: you installed this version yourself."
		);
		expect(within(dialog).getByRole('button', { name: 'Back up and update' })).toBeTruthy();
	});

	describe('skipped updates', () => {
		const update = { update_version: '1.2.0' };
		const skip = { skipped_version: '1.2.0' };
		const patches = () =>
			daemon.requests('PATCH', `${base}/Author-Sailing`).map((sent) => sent.body);
		/** Answers the next list reads with mods, as the daemon does once a change is saved. */
		const thenList = (mods: InstalledMod[]) =>
			daemon.on('GET', base, () => Response.json({ mods, plugin_load: boot }));

		it('skips an update, moves focus to allowing it, and offers it again', async () => {
			await open(manage, { mods: [installed(update)], row: instance({ state: 'running' }) });
			expect(button('Update all mods (1)')).toBeTruthy();
			daemon.on('PATCH', `${base}/Author-Sailing`, () => {
				thenList([installed(skip)]);
				return Response.json(installed(skip));
			});

			const press = await rowAction('Author-Sailing', 'Skip this update');
			press.focus();
			await click(press);

			const allow = await rowAction('Author-Sailing', 'Allow again');
			await vi.waitFor(() => expect(document.activeElement).toBe(allow));
			expect(screen.getByText('1.2.0 skipped')).toBeTruthy();
			expect(button('Update')).toBeTruthy();
			expect(screen.queryByRole('button', { name: /^Update all mods/ })).toBeNull();
			expect(screen.queryByRole('button', { name: /^Updates/ })).toBeNull();
			expect(button(/^Skipped\s*1$/)).toBeTruthy();

			daemon.on('PATCH', `${base}/Author-Sailing`, () => {
				thenList([installed(update)]);
				return Response.json(installed(update));
			});
			await click(allow);
			await vi.waitFor(async () =>
				expect(document.activeElement).toBe(await rowAction('Author-Sailing', 'Skip this update'))
			);
			expect(screen.getByText('1.2.0 available')).toBeTruthy();
			expect(patches()).toEqual([{ skip_version: '1.2.0' }, { skip_version: '' }]);
		});

		it('moves focus to the filter when the row leaves the list', async () => {
			await open(manage, {
				mods: [installed(update), installedMod({ update_version: '2.0.0' })]
			});
			await click(button(/^Updates\s*2$/));
			daemon.on('PATCH', `${base}/Author-Sailing`, () => {
				thenList([installed(skip), installedMod({ update_version: '2.0.0' })]);
				return Response.json(installed(skip));
			});
			const press = await rowAction('Author-Sailing', 'Skip this update');
			press.focus();
			await click(press);
			await vi.waitFor(() => expect(document.activeElement).toBe(button(/^Updates\s*1$/)));
		});

		it('updates a skipped mod on request, to the skipped version', async () => {
			await open(manage, { mods: [installed(skip)] });
			daemon.on('POST', `${base}/resolve`, () =>
				Response.json({
					...noChange,
					nodes: [
						node({
							full_name: 'Author-Sailing',
							version: '1.2.0',
							change: 'upgrade',
							skipped: true
						})
					],
					backup: true,
					setup: true
				})
			);
			await click(button('Update'));
			const dialog = await screen.findByRole('dialog');
			expect(within(dialog).getByText('skipped version')).toBeTruthy();
			expect(daemon.requests('POST', `${base}/resolve`)[0].body).toMatchObject({
				full_name: 'Author-Sailing',
				version: '1.2.0'
			});
		});

		it('says why an update waits for a skipped one, and leaves it out of the count', async () => {
			await open(manage, {
				mods: [
					installed({
						...update,
						held_back_by: { full_name: 'Author-Farming', version: '2.0.0' }
					}),
					installedMod({ skipped_version: '2.0.0' }),
					installed({ full_name: 'Author-Trading', name: 'Trading', update_version: '3.0.0' })
				]
			});
			expect(button('Update all mods (1)')).toBeTruthy();
			expect(
				screen
					.getByText(/Left out of Update all/)
					.textContent?.replace(/\s+/g, ' ')
					.trim()
			).toBe('Left out of Update all: 1.2.0 needs Farming 2.0.0, which is skipped.');
		});

		it('allows every skipped update again', async () => {
			const both = [installed(skip), installedMod({ skipped_version: '2.0.0' })];
			await open(manage, { mods: both });
			daemon.on('DELETE', `${base}/skips`, () => {
				thenList([installed(update), installedMod({ update_version: '2.0.0' })]);
				return new Response(null, { status: 204 });
			});
			expect(screen.getByText(/^2 updates are skipped/)).toBeTruthy();
			const press = button('Allow all again');
			press.focus();
			await click(press);
			expect(await screen.findByRole('button', { name: 'Update all mods (2)' })).toBeTruthy();
			await vi.waitFor(() => expect(document.activeElement).toBe(button(/^All\s*2$/)));
			expect(screen.queryByText(/updates are skipped/)).toBeNull();
			expect(daemon.requests('DELETE', `${base}/skips`)).toHaveLength(1);
		});

		it.each<[string, Partial<InstalledMod>]>([
			['locked', { locked: true }],
			['disabled', { enabled: false }],
			['a modpack', { is_pack: true }],
			['kept by its modpack', { pack: 'Author-Pack', pack_version: '1.0.0' }]
		])('offers no skip on a mod Update all leaves alone: %s', async (_, state) => {
			await open(manage, { mods: [installed({ ...update, ...state })] });
			expect(screen.getByText('1.2.0 available')).toBeTruthy();
			expect(screen.queryByRole('button', { name: /^Skip this update/ })).toBeNull();
		});

		it('shows a viewer what is skipped and no way to change it', async () => {
			const mods = [
				installed(skip),
				installedMod({ skipped_version: '2.0.0' }),
				installed({ full_name: 'Author-Trading', name: 'Trading', update_version: '3.0.0' })
			];
			await open([actions.modsList], { mods });
			expect(screen.getByText('1.2.0 skipped')).toBeTruthy();
			expect(screen.queryByRole('button', { name: /Allow (all )?again|Skip this/ })).toBeNull();
		});
	});

	it('locks a mod and stops offering it an update', async () => {
		await open(manage, { mods: [installed({ update_version: '1.2.0' })] });
		daemon.on('PATCH', `${base}/Author-Sailing`, () =>
			Response.json(installed({ update_version: '1.2.0', locked: true }))
		);
		daemon.on('GET', base, () =>
			Response.json({
				mods: [installed({ update_version: '1.2.0', locked: true })],
				plugin_load: boot
			})
		);

		await click(await rowAction('Author-Sailing', 'Lock the version'));
		await rowAction('Author-Sailing', 'Unlock the version');
		expect(daemon.requests('PATCH', `${base}/Author-Sailing`)[0].body).toEqual({ locked: true });
		expect(screen.queryByRole('button', { name: 'Update' })).toBeNull();
		expect(screen.queryByRole('button', { name: /^Change version of / })).toBeNull();
	});

	describe('the player modpack code', () => {
		const sailing: ExportEntry = {
			full_name: 'Author-Sailing',
			version: '1.0.0',
			source: 'thunderstore',
			side: 'client_required',
			reason: 'tagged'
		};
		const key = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee';

		async function openPlayers(playerMods: ExportEntry[]) {
			await open(manage, { playerMods });
			await click(screen.getByRole('tab', { name: 'Player modpack' }));
		}

		it('uploads the list and shows the code with where it is stored', async () => {
			await openPlayers([sailing]);
			daemon.on('POST', `${base}/export/code`, () =>
				Response.json({ code: key, registry: 'thunderstore' })
			);

			await click(button('Create profile code'));

			const field = (await screen.findByLabelText('Profile code')) as HTMLInputElement;
			expect(field.value).toBe(key);
			expect(daemon.requests('POST', `${base}/export/code`)).toHaveLength(1);
			expect(screen.getByText(/r2modman and Gale both read it/)).toBeTruthy();
		});

		it('says a Hexium code is for Gale only', async () => {
			await openPlayers([{ ...sailing, source: 'hexium' }]);
			daemon.on('POST', `${base}/export/code`, () =>
				Response.json({ code: key, registry: 'hexium' })
			);

			await click(button('Create profile code'));

			await screen.findByLabelText('Profile code');
			expect(screen.getByText(/r2modman reads Thunderstore codes only/)).toBeTruthy();
		});

		// A code stays valid until the modpack it was made from changes.
		it('keeps the code across a server state change', async () => {
			await openPlayers([sailing]);
			daemon.on('POST', `${base}/export/code`, () =>
				Response.json({ code: key, registry: 'thunderstore' })
			);
			await click(button('Create profile code'));
			await screen.findByLabelText('Profile code');

			socket.push({
				type: 'state',
				instance: 'inst-a',
				state: 'starting',
				restart_required: false,
				pending_restart: false
			});
			await vi.waitFor(() => expect(daemon.requests('GET', `${base}/export`)).toHaveLength(3));
			await flush();

			expect(screen.getByLabelText('Profile code')).toBeTruthy();
		});

		it('drops the code once the modpack it was made from changes', async () => {
			await openPlayers([sailing]);
			daemon.on('POST', `${base}/export/code`, () =>
				Response.json({ code: key, registry: 'thunderstore' })
			);
			await click(button('Create profile code'));
			await screen.findByLabelText('Profile code');

			daemon.on('GET', `${base}/export`, () =>
				Response.json({ profile_name: 'p', mods: [], excluded: [], conflicts: [] })
			);
			socket.push({ type: 'mods', instance: 'inst-a' });

			await vi.waitFor(() => expect(screen.queryByLabelText('Profile code')).toBeNull());
		});

		it('offers no code for an empty list', async () => {
			await openPlayers([]);

			expect(disabled(button('Create profile code'))).toBe(true);
		});

		it('reports a registry that did not take the upload and shows no code', async () => {
			await openPlayers([sailing]);
			daemon.on('POST', `${base}/export/code`, () =>
				envelope(503, 'unavailable', 'The registry did not accept the modpack.')
			);

			await click(button('Create profile code'));

			await screen.findByText(/The registry did not accept the modpack/);
			expect(screen.queryByLabelText('Profile code')).toBeNull();
		});
	});

	describe('update from a code', () => {
		const key = '11111111-2222-3333-4444-555555555555';

		function row(overrides: Partial<CodeRow>): CodeRow {
			return {
				full_name: 'Author-Sailing',
				installed_version: '1.0.0',
				version: '2.0.0',
				source: 'thunderstore',
				change: 'upgrade',
				skipped: false,
				selected: true,
				...overrides
			};
		}

		function codePreview(overrides: Partial<CodePreview> = {}): CodePreview {
			const rows = overrides.rows ?? [
				row({}),
				row({
					full_name: 'Hex-New',
					installed_version: '',
					version: '1.0.0',
					source: 'hexium',
					change: 'install'
				}),
				row({
					full_name: 'Author-Old',
					installed_version: '3.0.0',
					version: '2.0.0',
					change: 'downgrade',
					selected: false
				}),
				row({
					full_name: 'Hex-Held',
					installed_version: '1.0.0',
					version: '2.0.0',
					source: 'hexium',
					change: undefined,
					skip: 'not_in_registry',
					selected: false
				})
			];
			return {
				profile_name: 'Friends',
				registry: 'thunderstore',
				matching: 4,
				rows,
				targets: rows
					.filter((r) => r.selected)
					.map((r) => ({
						full_name: r.full_name,
						source: r.source as 'thunderstore',
						from_version: r.installed_version,
						version: r.version
					})),
				nodes: [],
				conflicts: [],
				problems: [],
				backup: true,
				setup: true,
				...overrides
			};
		}

		async function paste(held: string[], row_ = instance(), preview = codePreview()) {
			await open(held, { row: row_ });
			daemon.on('POST', `${base}/code/preview`, () => Response.json(preview));
			await click(button('Update from code'));
			await fireEvent.input(await screen.findByLabelText('Profile code'), {
				target: { value: key }
			});
			await click(button('Check code'));
			await screen.findByTestId('code-rows');
		}

		it('lists installs and raises ticked, a downgrade unticked, and what is left alone', async () => {
			await paste(manage);

			expect((screen.getByLabelText('Author-Sailing') as HTMLInputElement).checked).toBe(true);
			expect((screen.getByLabelText('Hex-New') as HTMLInputElement).checked).toBe(true);
			expect((screen.getByLabelText('Author-Old') as HTMLInputElement).checked).toBe(false);
			expect(text(screen.getByTestId('code-rows'))).toContain('Hexium');
			expect(text(screen.getByTestId('code-skipped'))).toContain(
				'Hex-Held 1.0.0 → 2.0.0: this version is not in the registry it is installed from.'
			);
			expect(screen.queryByTestId('code-skips')).toBeNull();
			expect(daemon.requests('POST', `${base}/code/preview`)[0].body).toEqual({ code: key });
		});

		it('marks a skipped version and the dependencies raised to one', async () => {
			const preview = codePreview({
				rows: [row({ skipped: true, selected: false })],
				nodes: [
					{
						full_name: 'Author-Lib',
						source: 'thunderstore',
						from_version: '1.0.0',
						version: '1.1.0',
						change: 'upgrade',
						transitive: true,
						skipped: true
					}
				]
			});
			await paste(manage, instance(), preview);
			expect(within(screen.getByTestId('code-rows')).getByText('skipped version')).toBeTruthy();
			expect((screen.getByLabelText('Author-Sailing') as HTMLInputElement).checked).toBe(false);
			expect(text(screen.getByRole('dialog'))).toContain(
				'Author-Lib 1.1.0 (Thunderstore, a skipped version)'
			);
		});

		it('says which versions a chosen downgrade leaves', async () => {
			const lowered = {
				change: 'downgrade',
				installed_version: '1.2.0',
				version: '1.0.0'
			} as const;
			await paste(
				manage,
				instance(),
				codePreview({
					rows: [
						row({ ...lowered, selected: true }),
						row({ ...lowered, full_name: 'Author-Old', selected: false })
					]
				})
			);
			expect(text(screen.getByTestId('code-skips')).trim()).toBe(
				'Update all and schedules will skip Author-Sailing 1.2.0, but still install newer versions.'
			);
		});

		it('asks again with the chosen rows when one is ticked', async () => {
			await paste(manage);

			await click(screen.getByLabelText('Author-Old'));

			await vi.waitFor(() =>
				expect(daemon.requests('POST', `${base}/code/preview`)).toHaveLength(2)
			);
			expect(daemon.requests('POST', `${base}/code/preview`)[1].body).toEqual({
				code: key,
				select: ['Author-Sailing', 'Hex-New', 'Author-Old']
			});
		});

		it('applies the confirmed targets with the registry that served the code', async () => {
			await paste(manage);
			daemon.on('POST', `${base}/code/apply`, () => Response.json(job(), { status: 202 }));

			await click(button('Back up and apply'));

			await vi.waitFor(() => expect(daemon.requests('POST', `${base}/code/apply`)).toHaveLength(1));
			expect(daemon.requests('POST', `${base}/code/apply`)[0].body).toEqual({
				targets: [
					{
						full_name: 'Author-Sailing',
						source: 'thunderstore',
						from_version: '1.0.0',
						version: '2.0.0'
					},
					{ full_name: 'Hex-New', source: 'hexium', from_version: '', version: '1.0.0' }
				],
				registry: 'thunderstore'
			});
		});

		it('puts a row back as it was when the re-check fails', async () => {
			await paste(manage);
			daemon.on('POST', `${base}/code/preview`, () =>
				envelope(503, 'unavailable', 'The profile could not be downloaded.')
			);

			await click(screen.getByLabelText('Author-Old'));

			await screen.findByText(/The profile could not be downloaded/);
			await vi.waitFor(() =>
				expect((screen.getByLabelText('Author-Old') as HTMLInputElement).checked).toBe(false)
			);
		});

		it('drops a check that answers after the dialog was closed', async () => {
			await paste(manage);
			let release: () => void = () => {};
			const held = new Promise<void>((resolve) => (release = resolve));
			daemon.on('POST', `${base}/code/preview`, async () => {
				await held;
				return Response.json(codePreview());
			});
			await click(screen.getByLabelText('Author-Old'));
			await vi.waitFor(() =>
				expect(daemon.requests('POST', `${base}/code/preview`)).toHaveLength(2)
			);

			await click(button('Cancel'));
			release();
			await flush();
			await click(button('Update from code'));
			await screen.findByLabelText('Profile code');
			expect(screen.queryByTestId('code-rows')).toBeNull();
		});

		it('re-checks the code that was checked, not what has been typed since', async () => {
			await paste(manage);
			await fireEvent.input(screen.getByLabelText('Profile code'), { target: { value: 'other' } });

			await click(screen.getByLabelText('Author-Old'));

			await vi.waitFor(() =>
				expect(daemon.requests('POST', `${base}/code/preview`)).toHaveLength(2)
			);
			expect(daemon.requests('POST', `${base}/code/preview`)[1].body).toMatchObject({ code: key });
		});

		it('will not apply while the server runs, and says to stop it', async () => {
			await paste(manage, instance({ state: 'running' }));

			expect(disabled(button('Back up and apply'))).toBe(true);
			expect(screen.getByTestId('code-blocked').textContent).toMatch(/Stop it to apply a code/);
		});

		it('will not apply while a problem stands in the way', async () => {
			await paste(
				manage,
				instance(),
				codePreview({
					problems: ['Author-Off is disabled. Enable it before applying these changes.']
				})
			);

			expect(disabled(button('Back up and apply'))).toBe(true);
			expect(screen.getByText(/Author-Off is disabled/)).toBeTruthy();
		});

		it('offers the button only to someone who can manage mods', async () => {
			await open([actions.modsList]);

			expect(screen.queryByRole('button', { name: 'Update from code' })).toBeNull();
		});
	});
});

describe('suggested labels', () => {
	const suggested = [
		installed({
			full_name: 'Author-Sailing',
			name: 'Sailing',
			suggested_side: 'client_required'
		}),
		installed({ full_name: 'Author-Tidy', name: 'Tidy', suggested_side: 'client_optional' }),
		installed({ full_name: 'Author-Rcon', name: 'Rcon', suggested_side: 'server_only' }),
		installed({ full_name: 'Author-Plain', name: 'Plain' })
	];
	const accepted = () => daemon.requests('POST', `${base}/sides`).map((r) => r.body);

	/** Opens the review from the installed list and returns the dialog. */
	async function review(): Promise<HTMLElement> {
		expect(screen.getByText('3 mods have a suggested label')).toBeTruthy();
		await click(button('Review'));
		return screen.findByRole('dialog', { name: 'Review suggested labels' });
	}

	it('sends the ticked labels and says what else changed', async () => {
		await open(manage, { mods: suggested });
		daemon.on('POST', `${base}/sides`, () =>
			Response.json({
				raised: [{ full_name: 'Author-Library', side: 'client_required' }],
				skipped: ['Author-Library', 'Author-Tidy']
			})
		);
		const dialog = await review();
		const group = (name: string) => within(within(dialog).getByRole('group', { name }));
		expect(group('Client required').getByLabelText('Author-Sailing')).toBeTruthy();
		expect(group('Client optional').getByLabelText('Author-Tidy')).toBeTruthy();
		expect(within(dialog).queryByLabelText('Author-Plain')).toBeNull();

		await click(group('Server only').getByLabelText('Author-Rcon'));
		await click(within(dialog).getByRole('button', { name: 'Accept 2 labels' }));

		expect(await within(dialog).findByText('Author-Library')).toBeTruthy();
		expect(text(dialog)).toContain('Author-Library Client required');
		expect(text(dialog)).toContain('Not changed: Author-Tidy.');
		expect(accepted()).toEqual([
			{
				sides: [
					{ full_name: 'Author-Sailing', side: 'client_required' },
					{ full_name: 'Author-Tidy', side: 'client_optional' }
				]
			}
		]);
		expect(daemon.requests('GET', base), 'the list is read again').toHaveLength(2);
	});

	it('closes when nothing else changed', async () => {
		await open(manage, { mods: suggested });
		daemon.on('POST', `${base}/sides`, () => Response.json({ raised: [], skipped: [] }));
		await click(within(await review()).getByRole('button', { name: 'Accept 3 labels' }));
		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
	});

	it('keeps the choices when the daemon refuses, with its reason', async () => {
		await open(manage, { mods: suggested });
		daemon.on('POST', `${base}/sides`, () =>
			Response.json(
				{
					error: {
						code: 'mod_conflict',
						message: 'That conflicts.',
						request_id: 'r',
						details: { reason: 'The labels changed meanwhile.' }
					}
				},
				{ status: 409 }
			)
		);
		const dialog = await review();
		await click(within(dialog).getByLabelText('Author-Rcon'));
		await click(within(dialog).getByRole('button', { name: 'Accept 2 labels' }));
		expect(await within(dialog).findByText('The labels changed meanwhile.')).toBeTruthy();
		expect(within(dialog).getByRole('button', { name: 'Accept 2 labels' })).toBeTruthy();
	});

	it('cannot accept with nothing ticked', async () => {
		await open(manage, { mods: suggested.slice(0, 1) });
		expect(screen.getByText('1 mod has a suggested label')).toBeTruthy();
		await click(button('Review'));
		const dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByLabelText('Author-Sailing'));
		expect(disabled(within(dialog).getByRole('button', { name: 'Accept 0 labels' }))).toBe(true);
	});

	it('offers the review beside the unlabelled mods of the player modpack', async () => {
		await open(manage, { mods: suggested });
		daemon.on('GET', `${base}/export`, () =>
			Response.json({
				profile_name: 'p',
				mods: [],
				excluded: suggested.map((m) => ({
					full_name: m.full_name,
					version: m.version,
					source: m.source,
					side: 'unknown',
					reason: 'unknown'
				})),
				conflicts: []
			})
		);
		socket.push({ type: 'mods', instance: 'inst-a' });
		await click(screen.getByRole('tab', { name: 'Player modpack' }));
		await click(await screen.findByRole('button', { name: 'Review 3 suggested labels' }));
		expect(await screen.findByRole('dialog', { name: 'Review suggested labels' })).toBeTruthy();
	});

	it('offers nothing to a user who may not change mods, or with nothing suggested', async () => {
		await open([actions.modsList], { mods: suggested });
		expect(screen.queryByRole('button', { name: /^Review/ })).toBeNull();
		cleanup();
		await open(manage, { mods: suggested.slice(3) });
		expect(screen.queryByRole('button', { name: /^Review/ })).toBeNull();
	});
});
