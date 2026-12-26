import { cleanup, render, screen, within, fireEvent } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type InstanceState } from '#lib/api/instances.js';
import type {
	LinkedWorldBackup,
	RollbackChoice,
	RollbackNotice,
	SetupMod,
	SetupPreview
} from '#lib/api/setups.js';
import type { Job } from '#lib/api/types.js';
import { session } from '#lib/state/session.svelte.js';
import { envelope, instance, job, launch, permissions, savedSetup } from '#lib/testing/daemon.js';
import { click, flush, text } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import SetupRollback from './setup-rollback.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();
const previews = '/instances/inst-a/setups/setup-1/preview';
const rollbacks = '/instances/inst-a/setups/setup-1/rollback';

const mod = (version: string): SetupMod => ({
	full_name: 'Author-Sailing',
	source: 'thunderstore',
	version,
	side: 'unknown',
	enabled: true,
	locked: false,
	installed_as: 'explicit'
});
const file = (name: string, sha256: string) => ({ file: name, sha256, size_bytes: 1 });
const world = (id: string, over: Partial<LinkedWorldBackup> = {}): LinkedWorldBackup => ({
	id,
	world_name: 'MyWorld',
	created_at: '2026-12-21T10:00:00Z',
	consistent: true,
	available: true,
	trigger: 'manual',
	...over
});
const note = (part: RollbackNotice['part'], words: string): RollbackNotice => ({
	part,
	level: 'note',
	text: words
});
const cannotRead: RollbackNotice = {
	part: 'world',
	level: 'confirm',
	text: 'Game 1.0.21 cannot read this world and starts a new, empty one.'
};

/** A version with an older mod, two other config files, another server name and an older game than the server. */
function preview(over: Partial<SetupPreview> = {}): SetupPreview {
	return {
		etag: '"e1"',
		ready: true,
		stop_required: false,
		problems: [],
		skips: [],
		notices: [],
		current: {
			build: '200',
			game_version: '1.0.32',
			launch: launch(),
			mods: [mod('2.0.0')],
			configs: [file('dir/a.yaml', 'now'), file('new.yaml', 'n')]
		},
		setup: {
			...savedSetup({ game_build_id: '100', game_version: '1.0.21' }),
			instance: launch({ server_name: 'Old name' }),
			mods: [mod('1.0.0')],
			configs: [file('dir/a.yaml', 'then'), file('old.json', 'o')],
			world_backups: [
				world('bk-new', { mods_match: false, consistent: false }),
				world('bk-saved', { linked: true })
			]
		},
		...over
	};
}

const everything = [
	actions.modsManage,
	actions.setupsManage,
	actions.gameUpdate,
	actions.backupsRestore,
	actions.start,
	actions.stop,
	actions.configRaw
];

/** Answers previews with what answer makes of the choice asked about. */
const answers = (answer: (query: URLSearchParams) => SetupPreview | Promise<SetupPreview>) =>
	daemon.on('GET', previews, async ({ query }) => Response.json(await answer(query)));

/** Opens the form on a server in state, for someone who may do what allowed says. */
async function open(
	o: { state?: InstanceState; allowed?: string[]; opensWith?: Partial<RollbackChoice> } = {}
) {
	const { state = 'stopped', allowed = everything, ...props } = o;
	session.permissions = permissions('inst-a', allowed);
	const server = (now: InstanceState) => instance({ id: 'inst-a', name: 'Live', state: now });
	const view = render(SetupRollback, { instance: server(state), setupId: 'setup-1', ...props });
	const is = (over: { busy: boolean }) => view.rerender(over);
	await screen.findByTestId('rollback-preview');
	await flush();
	return { is, becomes: (now: InstanceState) => view.rerender({ instance: server(now) }) };
}

const row = (name: string) => screen.getByRole('group', { name });
const tick = (name: string) => screen.queryByRole<HTMLInputElement>('checkbox', { name });
const start = () => screen.queryByRole<HTMLButtonElement>('button', { name: 'Roll back' });
const lastQuery = () => Object.fromEntries(daemon.requests('GET', previews).at(-1)!.query);

const menu = () => screen.getByTestId<HTMLSelectElement>('rollback-worlds');

/** Picks a world backup, and waits until its meaning is known. */
async function pick(backup: string) {
	await fireEvent.change(menu(), { target: { value: backup } });
	await flush();
	await flush();
}

/** Ticks or unticks a part, and waits until its meaning is known. */
async function toggle(name: string) {
	await click(tick(name)!);
	await flush();
	await flush();
}

/** Presses Roll back and confirms, typing the server's name when it is asked for. Returns the request sent. */
async function rollBack() {
	const before = daemon.requests('POST', rollbacks).length;
	await click(start()!);
	const dialog = screen.getByRole('dialog');
	const asked = within(dialog).queryByRole<HTMLInputElement>('textbox');
	const lines = text(within(dialog).getByTestId('rollback-confirmation'));
	if (asked) {
		asked.value = 'Live';
		asked.dispatchEvent(new Event('input', { bubbles: true }));
		await flush();
	}
	await click(within(dialog).getByRole('button', { name: 'Roll back' }));
	await vi.waitFor(() => expect(daemon.requests('POST', rollbacks)).toHaveLength(before + 1));
	const { body, headers } = daemon.requests('POST', rollbacks).at(-1)!;
	return { body, headers, asked: asked !== null, lines };
}

beforeEach(() => {
	answers(() => preview());
	daemon.on('POST', rollbacks, () => Response.json(job({ kind: 'setup_rollback' })));
	daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'setup_rollback' })));
});

describe('the rows of a rollback', () => {
	it('says for each part what goes back and what stays', async () => {
		await open();
		expect(text(row('Mods'))).toContain('Author-Sailing 2.0.0 → 1.0.0');
		expect(text(row('Configs'))).toContain('3 files change');
		expect(text(row('Settings'))).toContain('Server name');
		expect(text(row('Game'))).toContain('Stays at 1.0.32. This version ran on 1.0.21');
		expect(text(row('World'))).toContain('Stays as it is. 2 backups to choose from');
		expect([tick('Mods'), tick('Configs'), tick('Settings')].map((t) => t?.checked)).toEqual([
			true,
			true,
			true
		]);
		expect([tick('Game')?.checked, tick('World')?.checked]).toEqual([false, false]);
		expect(lastQuery()).toEqual({});

		await toggle('Configs');
		expect(text(row('Configs'))).toContain('Stay as they are');
		expect(lastQuery()).toEqual({ configs: 'false' });
	});

	it('sends any mix of parts as one rollback', async () => {
		await open();
		await toggle('Mods');
		await toggle('Settings');
		await toggle('Game');
		expect(text(row('Game'))).toContain('1.0.32 → 1.0.21');
		const { body, headers, asked, lines } = await rollBack();
		expect(body).toEqual({ mods: false, mods_only: true, game: true });
		expect(headers['If-Match']).toBe('"e1"');
		expect(asked, 'no world is replaced').toBe(false);
		expect(lines).toContain('Game: 1.0.32 → 1.0.21');
		expect(lines).not.toContain('Mods:');
	});

	it('shows what the daemon says of a part under that part, and what will be skipped', async () => {
		answers((query) =>
			preview({
				skips: [{ full_name: 'Author-Sailing', version: '2.0.0' }],
				notices: query.has('game') ? [note('game', 'Updates will skip game 1.0.32.')] : []
			})
		);
		await open();
		const skipped = 'will skip Author-Sailing 2.0.0';
		expect(text(row('Mods'))).toContain(skipped);
		await toggle('Game');
		expect(text(row('Game'))).toContain('Updates will skip game 1.0.32.');
		await toggle('Mods');
		expect(text(row('Mods'))).not.toContain(skipped);
	});

	it('opens the changes of a part, and reads a config file only when it is opened', async () => {
		daemon.on('GET', '/instances/inst-a/configs/dir%2Fa.yaml/raw', () => new Response('a: 2\n'));
		const saved = '/instances/inst-a/setups/setup-1/configs/dir%2Fa.yaml';
		daemon.on('GET', saved, () => new Response('a: 1\n'));
		await open();
		await click(screen.getByRole('button', { name: 'Details of Mods' }));
		expect(within(row('Mods')).getByText('Different version')).toBeTruthy();
		await click(screen.getByRole('button', { name: 'Details of Settings' }));
		expect(within(row('Settings')).getByText('Old name')).toBeTruthy();

		await click(screen.getByRole('button', { name: 'Details of Configs' }));
		expect(within(row('Configs')).getByRole('heading', { name: 'Removed (1)' })).toBeTruthy();
		expect(screen.getByText('new.yaml')).toBeTruthy();
		expect(within(row('Configs')).getByRole('heading', { name: 'Added (1)' })).toBeTruthy();
		expect(daemon.requests('GET', saved)).toHaveLength(0);
		const details = screen.getByText('dir/a.yaml').closest('details')!;
		details.open = true;
		details.dispatchEvent(new Event('toggle'));
		expect(await within(details).findByText(/a: 1/)).toBeTruthy();
		expect(within(details).getByText(/a: 2/)).toBeTruthy();
	});

	it('offers a member only what they may change, and says who can do the rest', async () => {
		await open({ allowed: [actions.modsManage] });
		expect(tick('Settings')).toBeNull();
		expect(tick('Game')).toBeNull();
		expect(tick('World')).toBeNull();
		expect(text(row('Settings'))).toContain('Only an administrator can change them');
		expect(text(row('Game'))).toContain('Only an administrator can change the game.');
		expect(text(row('World'))).toContain('You may not restore one of its 2 backups');
		expect(screen.queryByRole('checkbox', { name: /Start the server/ })).toBeNull();
		expect((await rollBack()).body).toEqual({ mods_only: true });
	});

	it.each([
		{ files: 'missing', ran: '100', want: 'which Valmin has no copy of' },
		{ files: 'held', ran: '200', want: 'Same as now' },
		{ files: 'held', ran: '', want: 'The game of this version is not known' }
	] as const)('offers no game: $want', async ({ files, ran, want }) => {
		const { setup } = preview();
		answers(() => preview({ setup: { ...setup, game_files: files, game_build_id: ran } }));
		await open();
		expect(tick('Game')).toBeNull();
		expect(text(row('Game'))).toContain(want);
	});

	it('does not send a game once there is none to go back to', async () => {
		const { setup, current } = preview();
		let gone = false;
		answers(() => preview({ setup: { ...setup, game_files: gone ? 'missing' : 'held' } }));
		await open();
		await toggle('Game');
		gone = true;
		await toggle('Configs');
		await vi.waitFor(() => expect(tick('Game')).toBeNull());
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
		expect((await rollBack()).body).toEqual({ configs: false });
		cleanup();

		answers(() => preview({ current: { ...current, build: '', game_version: null } }));
		await open();
		expect(text(row('Game')), 'the running game is not known').toContain(
			'Stays at an unknown game. This version ran on 1.0.21'
		);
		expect(tick('Game')).toBeTruthy();
	});

	it('says when nothing ticked differs, and that the game does', async () => {
		const { setup, current } = preview();
		const same = { ...current, launch: setup.instance, mods: setup.mods, configs: setup.configs };
		answers(() => preview({ current: same }));
		await open();
		expect(text(screen.getByTestId('already-applied'))).toContain(
			'Since this version the game changed: 1.0.21 → 1.0.32. Tick Game to go back.'
		);
		expect(start()?.disabled).toBe(false);
		await toggle('Game');
		expect(screen.queryByTestId('already-applied')).toBeNull();
	});

	it('says that the same files repair a server that has the version', async () => {
		const { setup } = preview();
		const { instance: saved, mods, configs } = setup;
		answers(() =>
			preview({ current: { build: '100', game_version: '1.0.21', launch: saved, mods, configs } })
		);
		await open();
		expect(text(screen.getByTestId('already-applied'))).toContain(
			'repairs missing or damaged ones'
		);
	});

	it('leaves settings alone that are the same as now', async () => {
		const { setup } = preview();
		answers(() => preview({ setup: { ...setup, instance: launch() } }));
		await open();
		expect(tick('Settings')).toBeNull();
		expect(text(row('Settings'))).toContain('Same as now');
		expect((await rollBack()).body).toEqual({ mods_only: true });
		cleanup();
		await open();
		for (const part of ['Mods', 'Configs']) await toggle(part);
		expect(screen.getByTestId('rollback-blocked').textContent).toContain('Tick at least one part');
	});

	it('asks for at least one part', async () => {
		await open();
		for (const part of ['Mods', 'Configs', 'Settings']) await toggle(part);
		expect(start()?.disabled).toBe(true);
		expect(screen.getByTestId('rollback-blocked').textContent).toContain('Tick at least one part');
		expect(daemon.requests('GET', previews).every((r) => r.query.size < 3)).toBe(true);
	});
});

describe('the world of a rollback', () => {
	it('offers the backup saved with the version first, and says what is lost', async () => {
		await open();
		await toggle('World');
		expect(lastQuery()).toEqual({ world_backup_id: 'bk-saved' });
		expect(menu().value).toBe('bk-saved');
		expect(text(screen.getByTestId('rollback-world-loss'))).toMatch(
			/^Saved with this version\. Play after .* is lost\. The current world is backed up first\.\s*$/
		);
		expect(screen.queryByTestId('rollback-world-mods-warning')).toBeNull();
		await pick('bk-new');
		expect(screen.getByTestId('rollback-world-mods-warning')).toBeTruthy();
		expect(text(screen.getByTestId('rollback-world-loss'))).toContain('may not restore');
		await flush();
		await flush();
		const { body, asked, lines } = await rollBack();
		expect(body).toEqual({ world_backup_id: 'bk-new' });
		expect(asked).toBe(true);
		expect(lines).toContain('Everything played since then is lost.');
	});

	it('waits for a backup to be chosen when none was saved with the version', async () => {
		const { setup } = preview();
		const worlds = Array.from({ length: 7 }, (_, i) => world(`bk-${i}`, { fits_game: i !== 1 }));
		answers(() => preview({ setup: { ...setup, world_backups: worlds } }));
		await open();
		await toggle('World');
		expect(start()?.disabled).toBe(true);
		expect(screen.getByTestId('rollback-blocked').textContent).toBe('Choose a world backup.');
		const offered = [...menu().options].slice(1);
		expect(offered, 'all of them are in the one menu').toHaveLength(7);
		expect(offered.filter((option) => option.disabled).map((option) => option.value)).toEqual([
			'bk-1'
		]);
		expect(offered.at(-1)?.textContent).toContain('Game 1.0.32 cannot read it');
		await pick('bk-6');
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
	});

	it('opens with the backup it was given', async () => {
		await open({ opensWith: { worldBackupId: 'bk-new' } });
		expect(lastQuery()).toEqual({ world_backup_id: 'bk-new' });
		expect(tick('World')?.checked).toBe(true);
		expect(menu().value).toBe('bk-new');
	});

	it('keeps the world when the backup it opens with is gone', async () => {
		daemon.on('GET', previews, ({ query }) =>
			query.has('world_backup_id')
				? envelope(422, 'validation_failed', 'Some values are invalid.')
				: Response.json(preview())
		);
		await open({ opensWith: { worldBackupId: 'bk-gone' } });
		expect(tick('World')?.checked).toBe(false);
		expect(screen.getByText(/backup you chose is no longer available/)).toBeTruthy();
		expect(screen.queryByText('Some values are invalid.')).toBeNull();
		expect(start()?.disabled).toBe(false);
	});

	it('keeps the backup it opens with when the server cannot be read', async () => {
		let down = true;
		daemon.on('GET', previews, () =>
			down ? envelope(500, 'internal', 'Valmin has a problem.') : Response.json(preview())
		);
		session.permissions = permissions('inst-a', everything);
		render(SetupRollback, {
			instance: instance({ id: 'inst-a' }),
			setupId: 'setup-1',
			opensWith: { worldBackupId: 'bk-new' }
		});
		await click(await screen.findByRole('button', { name: 'Check again' }));
		down = false;
		await click(screen.getByRole('button', { name: 'Check again' }));
		await screen.findByTestId('rollback-preview');
		expect(tick('World')?.checked).toBe(true);
		expect(lastQuery()).toEqual({ world_backup_id: 'bk-new' });
	});

	it('still asks about the world when it opens with a backup that may not be restored', async () => {
		answers((q) => preview({ notices: q.has('start') ? [cannotRead] : [] }));
		await open({
			opensWith: { worldBackupId: 'bk-new' },
			allowed: [actions.modsManage, actions.start]
		});
		await click(screen.getByRole('checkbox', { name: 'Start the server when done' }));
		await flush();
		await flush();
		expect(screen.getByRole<HTMLInputElement>('radio', { name: /^Restore/ }).checked).toBe(false);
		expect(start()?.disabled).toBe(true);
	});

	it('keeps the world once it is unticked again', async () => {
		await open();
		await toggle('World');
		await toggle('World');
		expect(lastQuery()).toEqual({});
		expect((await rollBack()).body).toEqual({});
	});

	it('asks for no world and no start that the person may not have', async () => {
		await open({
			state: 'running',
			opensWith: { worldBackupId: 'bk-new' },
			allowed: [actions.modsManage, actions.stop]
		});
		expect(lastQuery()).toEqual({ mods_only: 'true' });
		expect((await rollBack()).body).toEqual({ mods_only: true });
	});

	/** Answers as a daemon whose older game cannot read the world. */
	const unreadable = () =>
		answers((q) =>
			preview({ notices: q.has('game') && !q.has('world_backup_id') ? [cannotRead] : [] })
		);
	const radio = (name: RegExp) => screen.getByRole<HTMLInputElement>('radio', { name });

	it('makes a person choose when the game cannot read the world, and keeps it only then', async () => {
		unreadable();
		await open();
		await toggle('Game');
		expect(radio(/^Keep it/).checked).toBe(false);
		expect(radio(/^Restore a backup/).checked).toBe(false);
		expect(text(row('World'))).toContain(cannotRead.text);
		expect(start()?.disabled).toBe(true);
		expect(screen.getByTestId('rollback-blocked').textContent).toContain('Choose what happens');

		await click(radio(/^Keep it/));
		expect(start()?.disabled).toBe(false);
		const { body, asked, lines } = await rollBack();
		expect(body).toEqual({ game: true, allow_new_world: true });
		expect(asked).toBe(true);
		expect(lines).toContain('the server may start a new, empty one');
	});

	it('lets the answer be changed to a backup, without the consent', async () => {
		unreadable();
		await open();
		await toggle('Game');
		await click(radio(/^Keep it/));
		await click(radio(/^Restore a backup/));
		await flush();
		await flush();
		expect(radio(/^Keep it/).checked).toBe(false);
		expect(text(row('World')), 'the question stays in place').toContain(cannotRead.text);
		expect((await rollBack()).body).toEqual({ game: true, world_backup_id: 'bk-saved' });
	});

	it('forgets the consent when the game stays after all', async () => {
		unreadable();
		await open();
		await toggle('Game');
		await click(radio(/^Keep it/));
		await toggle('Game');
		expect(screen.queryByRole('radio')).toBeNull();
		await toggle('Game');
		expect(radio(/^Keep it/).checked).toBe(false);
	});

	it('leaves the consent to an administrator', async () => {
		answers((q) => preview({ notices: q.has('start') ? [cannotRead] : [] }));
		await open({ allowed: [actions.modsManage, actions.start] });
		await click(screen.getByRole('checkbox', { name: 'Start the server when done' }));
		await flush();
		await flush();
		expect(radio(/^Keep it/).disabled).toBe(true);
		expect(text(row('World'))).toContain('You can leave the server stopped instead.');
	});
});

describe('running a rollback', () => {
	it('starts a running server again unless told not to, and a stopped one only when asked', async () => {
		const view = await open({ state: 'running' });
		expect(screen.getByText(/Players are disconnected\./)).toBeTruthy();
		const { body, headers } = await rollBack();
		expect(body).toEqual({ start: true });
		expect(headers['If-Match']).toBeUndefined();
		await view.becomes('stopped');
		expect(screen.queryByText(/Players are disconnected\./)).toBeNull();
		const box = screen.getByRole<HTMLInputElement>('checkbox', {
			name: 'Start the server when done'
		});
		expect(box.checked).toBe(false);
	});

	it('has a server in error checked right there, and then offers to start it', async () => {
		daemon.on('POST', '/instances/inst-a/acknowledge', () => Response.json(instance()));
		const view = await open({ state: 'error' });
		expect(start()?.disabled).toBe(true);
		await click(screen.getByRole('button', { name: 'Check this server' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/acknowledge')).toHaveLength(1)
		);
		await flush();
		await view.becomes('stopped');
		expect(screen.queryByTestId('rollback-check')).toBeNull();
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
		expect((await rollBack()).body).toEqual({ start: true });
	});

	it('says who can check a server in error to someone who cannot', async () => {
		await open({ state: 'error', allowed: [actions.modsManage] });
		expect(screen.queryByRole('button', { name: 'Check this server' })).toBeNull();
		expect(text(screen.getByTestId('rollback-check'))).toContain('Someone who may start it');
	});

	it('is held back by a problem, which it shows', async () => {
		const missing = { part: 'mods', level: 'block', text: 'A payload is missing.' } as const;
		const full = { part: 'server', level: 'block', text: 'The disk is full.' } as const;
		answers((q) =>
			preview(q.has('mods') ? {} : { ready: false, problems: ['x'], notices: [missing, full] })
		);
		await open();
		expect(text(row('Mods'))).toContain(missing.text);
		expect(screen.getByText(full.text)).toBeTruthy();
		expect(start()?.disabled).toBe(true);
		await toggle('Mods');
		expect(start()?.disabled).toBe(false);
	});

	it('says how far it can be undone', async () => {
		await open();
		const saved = /The server is saved first, so you can undo this\./;
		expect(screen.getByText(saved)).toBeTruthy();
		answers(() => preview({ notices: [note('undo', 'This cannot be undone: x.')] }));
		await toggle('Configs');
		expect(screen.getByText('This cannot be undone: x.')).toBeTruthy();
		expect(screen.queryByText(saved)).toBeNull();
	});

	it('keeps the answer to the last choice when an earlier one lands late', async () => {
		const held = Promise.withResolvers<SetupPreview>();
		await open();
		answers((q) => (q.has('mods_only') ? preview() : q.has('configs') ? held.promise : preview()));
		await click(tick('Configs')!);
		await flush();
		expect(start()?.disabled, 'no answer yet').toBe(true);
		await toggle('Settings');
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
		held.resolve(preview({ ready: false, notices: [note('server', 'Late')] }));
		await flush();
		await flush();
		expect(screen.queryByText('Late')).toBeNull();
		expect(start()?.disabled).toBe(false);
	});

	it('reads the server again when a rollback is refused, and does not try once more', async () => {
		daemon.on('POST', rollbacks, () => envelope(409, 'world_too_new', 'Someone started it.'));
		await open();
		answers(() => preview({ notices: [cannotRead] }));
		await rollBack();
		await screen.findByText('Someone started it.');
		expect(await screen.findByRole('radio', { name: /^Keep it/ })).toBeTruthy();
		expect(start()?.disabled).toBe(true);
		expect(daemon.requests('POST', rollbacks)).toHaveLength(1);
	});

	it('reads the server again once its state or another task changed it, and not meanwhile', async () => {
		const view = await open();
		const reads = () => daemon.requests('GET', previews).length;
		// Chosen by a person, the start no longer follows the server's state.
		await toggle('Start the server when done');
		expect(reads()).toBe(2);
		await view.becomes('starting');
		await flush();
		expect(reads()).toBe(2);
		await view.becomes('running');
		await vi.waitFor(() => expect(reads()).toBe(3));
		await view.becomes('stopped');
		await vi.waitFor(() => expect(reads(), 'a change it saw no middle of').toBe(4));

		await view.is({ busy: true });
		await flush();
		expect(start()?.disabled).toBe(true);
		const answer = Promise.withResolvers<SetupPreview>();
		answers(() => answer.promise);
		await view.is({ busy: false });
		await vi.waitFor(() => expect(reads()).toBe(5));
		expect(start()?.disabled, 'the old answer no longer counts').toBe(true);
		answer.resolve(preview());
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
	});

	it('does not say that it is checking when it could not', async () => {
		await open();
		daemon.on('GET', previews, () => envelope(500, 'internal', 'Valmin has a problem.'));
		await toggle('Configs');
		expect(await screen.findByText('Valmin has a problem.')).toBeTruthy();
		expect(start()?.disabled).toBe(true);
		expect(screen.queryByTestId('rollback-blocked')).toBeNull();
	});

	it('shows the server as it is after a rollback of the game alone', async () => {
		const { current, setup } = preview();
		await open();
		for (const part of ['Mods', 'Configs', 'Settings', 'Game']) await toggle(part);
		answers(() => preview({ current: { ...current, build: '100', game_version: '1.0.21' } }));
		await rollBack();
		await screen.findByRole('progressbar');
		const done = { kind: 'setup_rollback', status: 'succeeded' } as const;
		daemon.on('GET', '/jobs/job-1', () => Response.json(job(done)));
		socket.push({ type: 'job', id: 'job-1', ...done, progress: 100, message: '' });
		await vi.waitFor(() => expect(text(row('Game'))).toContain('Same as now'));
		expect(setup.game_build_id).toBe('100');
		expect([tick('Mods')?.checked, tick('Configs')?.checked]).toEqual([true, true]);
	});

	it('has something ticked after a rollback of the settings alone', async () => {
		const { setup } = preview();
		await open();
		for (const part of ['Mods', 'Configs']) await toggle(part);
		answers(() => preview({ setup: { ...setup, instance: launch() } }));
		await rollBack();
		await screen.findByRole('progressbar');
		const done = { kind: 'setup_rollback', status: 'succeeded' } as const;
		daemon.on('GET', '/jobs/job-1', () => Response.json(job(done)));
		socket.push({ type: 'job', id: 'job-1', ...done, progress: 100, message: '' });
		await vi.waitFor(() => expect(tick('Settings')).toBeNull());
		expect([tick('Mods')?.checked, tick('Configs')?.checked]).toEqual([true, true]);
	});

	it.each(['Settings', 'Game'])('leaves %s alone ticked after it failed', async (part) => {
		await open();
		for (const other of ['Mods', 'Configs', 'Settings']) if (other !== part) await toggle(other);
		if (part === 'Game') await toggle('Game');
		await rollBack();
		await screen.findByRole('progressbar');
		const failed = { kind: 'setup_rollback', status: 'failed' } as const;
		daemon.on('GET', '/jobs/job-1', () => Response.json(job(failed)));
		socket.push({ type: 'job', id: 'job-1', ...failed, progress: 50, message: '' });
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
		const ticked = ['Mods', 'Configs', 'Settings', 'Game'].filter((name) => tick(name)?.checked);
		expect(ticked).toEqual([part]);
	});

	it('is not held up by saved settings that it does not send', async () => {
		const { setup } = preview();
		const notices = [{ part: 'settings', level: 'block', text: 'Cannot be read.' }] as const;
		answers((q) => {
			const asked = !q.has('mods_only');
			return preview({
				setup: { ...setup, instance: launch() },
				ready: !asked,
				notices: asked ? [...notices] : []
			});
		});
		await open();
		await vi.waitFor(() => expect(start()?.disabled).toBe(false));
	});

	it('says that the server stays stopped to someone who may not start it', async () => {
		const stays = /stays stopped afterwards, because you may not start it/;
		await open({ state: 'running', allowed: [actions.modsManage, actions.stop] });
		expect(screen.getByText(stays)).toBeTruthy();
		cleanup();
		await open({ state: 'running' });
		expect(screen.queryByText(stays)).toBeNull();
	});

	it('keeps the chosen world after a cancel, and forgets it after a rollback', async () => {
		let next = '';
		let running: Job = job();
		daemon.on('POST', rollbacks, () => {
			running = job({ job_id: next, kind: 'setup_rollback' });
			return Response.json(running);
		});
		await open({ opensWith: { worldBackupId: 'bk-new' } });
		await toggle('Game');
		for (const [id, status, kept] of [
			['job-1', 'cancelled', true],
			['job-2', 'succeeded', false]
		] as const) {
			next = id;
			daemon.on('GET', `/jobs/${id}`, () => Response.json(running));
			await vi.waitFor(() => expect(start()?.disabled).toBe(false));
			expect((await rollBack()).body).toEqual({ game: true, world_backup_id: 'bk-new' });
			await screen.findByRole('progressbar');
			running = job({ job_id: id, kind: 'setup_rollback', status });
			const ended = { kind: 'setup_rollback', status, progress: 100, message: '' };
			socket.push({ type: 'job', id, ...ended });
			await vi.waitFor(() => expect(screen.queryByRole('progressbar')).toBeNull());
			expect(tick('World')?.checked, `after a ${status} rollback`).toBe(kept);
			expect(tick('Game')?.checked, `after a ${status} rollback`).toBe(kept);
		}
	});
});
