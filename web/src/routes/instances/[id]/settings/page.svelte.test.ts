import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { choose, click, flush } from '#lib/testing/interact.js';
import { envelope, gameOptions, instance, job, permissions } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { goto } from '$app/navigation';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a/settings') }
}));

const daemon = useDaemon();

/** Renders the screen for a member holding `held` on inst-a, once its first load has settled.
 * The daemon serves `/game/options` to every signed-in account, whatever it holds. */
async function open(held: string[], row = instance()) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(row));
	daemon.on('GET', '/game/options', () => Response.json(gameOptions()));
	session.permissions = permissions('inst-a', held);
	render(Page);
	await screen.findByLabelText('Server name');
}

async function type(label: string, value: string) {
	await fireEvent.input(screen.getByLabelText(label), { target: { value } });
}

const saveButton = () => screen.getByRole('button', { name: 'Save changes' });
const patches = () => daemon.requests('PATCH', '/instances/inst-a');

describe('the server settings screen', () => {
	// A refused read is a problem to retry, not proof that the server is gone.
	it('explains a throttled read without calling the server missing', async () => {
		daemon.on('GET', '/instances/inst-a', () => {
			const response = envelope(429, 'rate_limited', 'Too many requests. Try again shortly.');
			response.headers.set('Retry-After', '60');
			return response;
		});
		daemon.on('GET', '/game/options', () => Response.json(gameOptions()));
		session.permissions = permissions('inst-a', [actions.settings]);
		render(Page);

		await screen.findByText('Too many requests. Try again shortly.');
		expect(screen.getByText('You can try again in 60 s.')).toBeTruthy();
		expect(screen.queryByText('This server is not here.')).toBeNull();
	});

	// PATCH semantics (`11 §1.1`): absent means unchanged. A form that sent every field would
	// re-encrypt an untouched password on every save and rewrite settings nobody edited.
	it('sends only the fields the operator changed', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(instance({ server_name: 'Renamed' }))
		);

		expect(
			screen.queryByRole('button', { name: 'Discard changes' }),
			'nothing changed yet'
		).toBeNull();
		await type('Server name', '  Renamed  ');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body, 'one field, trimmed, and nothing else').toEqual({
			server_name: 'Renamed'
		});
	});

	// The row on screen after a save is the one the daemon returned, never the one the
	// form sent: a normalised or rejected value would otherwise be shown as saved.
	it('shows the row the daemon returned after a save', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(instance({ server_name: 'Normalised By Daemon' }))
		);

		await type('Server name', 'typed by operator');
		await click(saveButton());

		await vi.waitFor(() =>
			expect((screen.getByLabelText('Server name') as HTMLInputElement).value).toBe(
				'Normalised By Daemon'
			)
		);
		expect(screen.queryByRole('button', { name: 'Discard changes' })).toBeNull();
	});

	// A new password locks every player out until someone tells them, and the panel
	// cannot. It is the one field here that asks first.
	it('asks before changing the password, and sends nothing until confirmed', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await type('Server password', 'correct-horse');
		await click(saveButton());

		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent, 'it names the consequence').toMatch(/needs the new password/);
		expect(patches(), 'nothing is sent while the question is open').toHaveLength(0);

		await click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(patches(), 'cancelling sends nothing').toHaveLength(0);

		await click(saveButton());
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', {
				name: 'Save changes and password'
			})
		);
		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ password: 'correct-horse' });
	});

	it('saves other fields without asking', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance({ public: true })));

		await click(screen.getByRole('switch', { name: 'List publicly' }));
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(screen.queryByRole('dialog')).toBeNull();
		expect(patches()[0].body).toEqual({ public: true });
	});

	// Ordinary settings and resource limits are gated separately (ADR-121), each on the
	// action the daemon sends and never on a role.
	it('gates settings and limits on their own actions', async () => {
		await open([actions.settings]);

		expect((screen.getByLabelText('Server name') as HTMLInputElement).disabled).toBe(false);
		expect((screen.getByLabelText('Memory limit (MB)') as HTMLInputElement).disabled).toBe(true);
		expect((screen.getByLabelText('CPU limit (cores)') as HTMLInputElement).disabled).toBe(true);
		expect(screen.getByText('You can see these limits but not change them.')).toBeTruthy();
	});

	it('lets a holder of limits alone change limits and nothing else', async () => {
		await open([actions.limits]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance({ mem_limit_mb: 8192 })));

		expect((screen.getByLabelText('Server name') as HTMLInputElement).disabled).toBe(true);
		await type('Memory limit (MB)', '8192');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ mem_limit_mb: 8192 });
	});

	// Every member's screen renders the launch vocabulary from `/game/options`, whatever they hold.
	it.each([[actions.view], [actions.settings], [actions.limits]])(
		'renders the served launch vocabulary for a member holding %s',
		async (held) => {
			await open([held]);

			expect(daemon.requests('GET', '/game/options')).toHaveLength(1);
			expect(screen.getByLabelText('Combat')).toBeTruthy();
			expect(screen.getByLabelText('No map')).toBeTruthy();
			expect(screen.getByText('The game may accept other presets too.')).toBeTruthy();
		}
	);

	it('offers no save to someone who can only look', async () => {
		await open([actions.view]);

		expect(screen.getByText('You can see these settings but not change them.')).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Discard changes' })).toBeNull();
		for (const label of ['Server name', 'Server password', 'Memory limit (MB)']) {
			expect((screen.getByLabelText(label) as HTMLInputElement).disabled, label).toBe(true);
		}
	});

	// Q48. `-world` names the save file, so renaming it moves files rather than writing a
	// column. An operator who cannot find the setting concludes the panel is broken; one who
	// is told why concludes it is honest.
	it('shows the world name locked, with the reason', async () => {
		await open([actions.settings]);

		const world = screen.getByTestId('world-name');
		expect(world.textContent).toContain('MyWorld');
		expect(world.textContent).toMatch(
			/name of the save file on disk\. It cannot be changed here\./
		);
		expect(within(world).queryByRole('textbox')).toBeNull();
	});

	// Q49 (E8). What a changed preset does to an existing world is unmeasured, so the screen
	// claims neither safety nor harm.
	it('says the effect of presets and modifiers on a world is unverified', async () => {
		await open([actions.settings]);
		expect(screen.getByText(/effects on existing worlds have not been verified/)).toBeTruthy();
	});

	// A saved launch edit applies on the next start, and the screen says so whenever the
	// daemon reports the running server is behind.
	it('shows the restart notice only when the daemon says a restart is needed', async () => {
		await open(
			[actions.settings, actions.restart],
			instance({ state: 'running', restart_required: true })
		);
		expect(screen.getByText('Restart to apply settings')).toBeTruthy();
	});

	it('shows no restart notice for a server that is up to date', async () => {
		await open([actions.settings]);
		expect(screen.queryByText('Restart to apply settings')).toBeNull();
	});

	// A rejected field is rendered beside the input it belongs to, tied to it for
	// assistive technology, rather than as one message at the top.
	it('renders a rejected limit beside its input', async () => {
		await open([actions.settings, actions.limits]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			envelope(422, 'validation_failed', 'Some settings are invalid.', [
				{ field: 'mem_limit_mb', code: 'too_small', message: 'This host cannot give that much.' }
			])
		);

		await type('Memory limit (MB)', '65536');
		await click(saveButton());

		const input = screen.getByLabelText('Memory limit (MB)');
		await vi.waitFor(() => expect(input.getAttribute('aria-invalid')).toBe('true'));
		const describedBy = (input.getAttribute('aria-describedby') ?? '').split(' ');
		const messages = describedBy.map((id) => document.getElementById(id)?.textContent ?? '');
		expect(messages.join(' ')).toContain('This host cannot give that much.');
		await vi.waitFor(() => expect(document.activeElement, 'focus moves to it').toBe(input));
	});

	it('edits the status page text, sending each field trimmed and only when it changed', async () => {
		await open(
			[actions.settings],
			instance({ status_published: true, status_notice: 'Old notice' })
		);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(
				instance({
					status_published: true,
					status_connect_info: 'Join play.example\nAsk for the password.'
				})
			)
		);

		const notice = screen.getByLabelText('Status page notice') as HTMLTextAreaElement;
		expect(notice.value).toBe('Old notice');
		expect(notice.maxLength).toBe(500);
		await type('Status page notice', '');
		await type('How to join', '  Join play.example\nAsk for the password.  ');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({
			status_notice: '',
			status_connect_info: 'Join play.example\nAsk for the password.'
		});
		await vi.waitFor(() =>
			expect(screen.queryByRole('button', { name: 'Discard changes' })).toBeNull()
		);
		expect((screen.getByLabelText('How to join') as HTMLTextAreaElement).value).toBe(
			'Join play.example\nAsk for the password.'
		);
	});

	it('turns on how to join and the profile code for the status page', async () => {
		await open([actions.settings], instance({ status_published: true }));
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(
				instance({ status_published: true, status_show_join: true, status_show_modpack: true })
			)
		);

		await click(screen.getByRole('switch', { name: 'Show how to join' }));
		expect(screen.getByText(/Set a join address under Connections/)).toBeTruthy();
		await click(screen.getByRole('switch', { name: 'Show the profile code' }));
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ status_show_join: true, status_show_modpack: true });
	});

	it('edits the join address, sending it trimmed', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(
				instance({ join_host: 'play.example.com', join_address: 'play.example.com:2456' })
			)
		);

		await type('Join address', '  play.example.com  ');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ join_host: 'play.example.com' });
		await vi.waitFor(() =>
			expect(screen.queryByRole('button', { name: 'Discard changes' })).toBeNull()
		);
		expect((screen.getByLabelText('Join address') as HTMLInputElement).value).toBe(
			'play.example.com'
		);
	});

	it('renders a rejected join address beside its field', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			envelope(422, 'validation_failed', 'Some settings are invalid.', [
				{
					field: 'join_host',
					code: 'invalid',
					message: 'Enter a host name or IP address without a port, such as play.example.com.'
				}
			])
		);

		await type('Join address', 'play.example.com:2456');
		await click(saveButton());

		const input = screen.getByLabelText('Join address');
		await vi.waitFor(() => expect(input.getAttribute('aria-invalid')).toBe('true'));
	});

	it('renders a rejected status text beside its field, and locks it for a viewer', async () => {
		await open([actions.settings], instance({ status_published: true }));
		daemon.on('PATCH', '/instances/inst-a', () =>
			envelope(422, 'validation_failed', 'Some settings are invalid.', [
				{ field: 'status_notice', code: 'invalid', message: 'Use at most 500 characters.' }
			])
		);

		await type('Status page notice', 'Down until 20:00');
		await click(saveButton());

		const input = screen.getByLabelText('Status page notice');
		await vi.waitFor(() => expect(input.getAttribute('aria-invalid')).toBe('true'));
		expect(document.getElementById('status_notice-error')?.textContent).toBe(
			'Use at most 500 characters.'
		);
	});

	it('shows the status text read-only to someone who can only look', async () => {
		await open([actions.view], instance({ status_published: true }));
		for (const label of ['Status page notice', 'How to join']) {
			expect((screen.getByLabelText(label) as HTMLTextAreaElement).disabled, label).toBe(true);
		}
	});

	it('asks for the status page text only while the page is published', async () => {
		await open([actions.settings]);
		expect(screen.queryByLabelText('Status page notice')).toBeNull();

		await click(screen.getByLabelText('Publish the status page'));
		expect(screen.getByLabelText('Status page notice')).toBeTruthy();
		expect(screen.getByLabelText('How to join')).toBeTruthy();
	});

	it('renames the server in the panel, and reloads the server list for the header', async () => {
		await open([actions.settings]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(instance({ name: 'Friday Vikings' }))
		);
		daemon.on('GET', '/instances', () => Response.json({ items: [], next_cursor: null }));

		await type('Panel name', '  Friday Vikings ');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ name: 'Friday Vikings' });
		await vi.waitFor(() => expect(daemon.requests('GET', '/instances')).toHaveLength(1));
	});

	it('refuses a blank panel name before sending it', async () => {
		await open([actions.settings]);
		await type('Panel name', '  ');
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
		expect(screen.getByText('Give this server a name.')).toBeTruthy();
	});

	it('refuses a password the daemon would reject before sending it', async () => {
		await open([actions.settings]);

		await type('Server password', 'abc');
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
		expect(screen.getByText('At least 5 characters.')).toBeTruthy();
		expect(patches()).toHaveLength(0);
	});
});

describe('settings gathered from other tabs', () => {
	it('reads the server once, so typing is not wiped by a reload', async () => {
		await open([actions.settings]);
		await type('Server name', 'Typed');
		await flush();

		expect(daemon.requests('GET', '/instances/inst-a')).toHaveLength(1);
		expect((screen.getByLabelText('Server name') as HTMLInputElement).value).toBe('Typed');
	});

	/** Serves the remote copies read, with or without a destination. */
	function remote(configured: boolean) {
		daemon.on('GET', '/instances/inst-a/remote-copies', () =>
			Response.json({
				items: [],
				next_cursor: null,
				summary: {
					destination_id: configured ? 'dest-1' : null,
					enabled: configured,
					pending: 0,
					failed: 0
				}
			})
		);
	}
	const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement;

	it('saves fields from several sections in one request', async () => {
		remote(false);
		await open([actions.settings, actions.stop, actions.backupsList, actions.backupsRestore]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await type('Consistent backups to keep', '9');
		await click(screen.getByRole('switch', { name: 'Stop when empty' }));
		await fireEvent.change(screen.getByLabelText('When the server stops responding'), {
			target: { value: 'alert' }
		});
		expect(screen.getByText(/3 settings changed/)).toBeTruthy();
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({
			backup_keep_cold: 9,
			auto_stop_minutes: 30,
			watchdog: 'alert'
		});
	});

	it('leaves backup counts to whoever may delete backups', async () => {
		await open([actions.settings, actions.backupsList]);

		for (const label of ['Consistent backups to keep', 'Days to keep', 'Weeks to keep'])
			expect(field(label).disabled, label).toBe(true);
		expect(
			(
				screen.getByRole('switch', {
					name: 'Back up on restarts and automatic stops'
				}) as HTMLButtonElement
			).disabled
		).toBe(false);
	});

	it('shows no backup counts to a member who cannot list backups', async () => {
		await open([actions.settings]);
		expect(screen.queryByLabelText('Consistent backups to keep')).toBeNull();
		expect(field('Game backups kept').disabled).toBe(false);
	});

	it('sends the days and weeks to keep a backup of', async () => {
		remote(false);
		await open([actions.settings, actions.backupsList, actions.backupsRestore]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await type('Days to keep', '14');
		await type('Weeks to keep', '0');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ backup_keep_daily: 14, backup_keep_weekly: 0 });
	});

	it('will not save a negative backup count', async () => {
		remote(false);
		await open([actions.settings, actions.backupsList, actions.backupsRestore]);

		await type('Best-effort backups to keep', '-1');
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
		expect(screen.getByText('Enter zero or a positive whole number.')).toBeTruthy();
	});

	it('sets the remote upload policy once a destination is configured', async () => {
		remote(true);
		await open([actions.settings, actions.backupsList, actions.backupsRestore]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await screen.findByLabelText('Consistent copies to keep');
		await type('Consistent copies to keep', '0');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ remote_keep_cold: 0 });
	});

	it('says remote storage is not configured instead of offering its policy', async () => {
		remote(false);
		await open([actions.settings, actions.backupsList, actions.backupsRestore]);

		expect(await screen.findByText(/Remote storage is not configured/)).toBeTruthy();
		expect(screen.queryByLabelText('Consistent copies to keep')).toBeNull();
	});

	it('will not save an auto-stop delay below the minimum', async () => {
		await open([actions.settings, actions.stop], instance({ auto_stop_minutes: 30 }));

		await type('Minutes with no players', '2');
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);
		expect(screen.getByText(/Enter a whole number from 5 to 1440/)).toBeTruthy();
	});

	it.each([[[actions.settings]], [[actions.stop]]])(
		'keeps auto-stop read-only with only %j',
		async (held) => {
			await open(held, instance({ auto_stop_minutes: 30 }));
			expect(
				(screen.getByRole('switch', { name: 'Stop when empty' }) as HTMLButtonElement).disabled
			).toBe(true);
		}
	);

	it('offers the watchdog restart only to someone who may restart the server', async () => {
		await open([actions.settings]);
		const option = screen.getByRole('option', {
			name: 'Alert me and restart the server'
		}) as HTMLOptionElement;
		expect(option.disabled).toBe(true);
	});

	it('saves what mod changes save first, and how many automatic setups are kept', async () => {
		await open([actions.settings, actions.setupsManage]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await click(screen.getByRole('switch', { name: /Keep package files/ }));
		expect(screen.getByText(/It fails for a version the registry has removed/)).toBeTruthy();
		await type('Automatic versions to keep', '0');
		expect(screen.getByText('Enter a whole number from 1 to 100.')).toBeTruthy();
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);

		await type('Automatic versions to keep', '5');
		await click(saveButton());
		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ setup_before_update: 'light', setup_versions_kept: 5 });
	});

	it('saves how many older game versions are kept, none included', async () => {
		await open([actions.settings, actions.setupsManage]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await type('Older game versions to keep', '11');
		expect(screen.getByText('Enter a whole number from 0 to 10.')).toBeTruthy();
		expect((saveButton() as HTMLButtonElement).disabled).toBe(true);

		await type('Older game versions to keep', '0');
		await click(saveButton());
		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ game_builds_kept: 0 });
	});

	it('turns off saving a setup before mod changes', async () => {
		await open([actions.settings, actions.setupsManage]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));

		await click(screen.getByRole('switch', { name: 'Save a version before mod changes' }));
		expect(screen.queryByRole('switch', { name: /Keep package files/ })).toBeNull();
		await click(saveButton());
		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ setup_before_update: 'off' });
	});

	it('shows saved setup settings only to a member who manages setups', async () => {
		await open([actions.settings]);
		expect(screen.queryByLabelText('Automatic versions to keep')).toBeNull();
		expect(screen.queryByLabelText('Older game versions to keep')).toBeNull();
	});

	it('saves a game branch Steam lists, and offers the update that switches to it', async () => {
		await open([actions.view, actions.gameUpdate]);
		daemon.on('PATCH', '/instances/inst-a', () =>
			Response.json(instance({ game_branch: 'default_old' }))
		);
		await choose(screen.getByLabelText('Game version'), 'default_old — Previous stable');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({ game_branch: 'default_old' });
		expect(await screen.findByText('Run the game update to switch')).toBeTruthy();
	});

	it('saves a password branch with its password', async () => {
		await open([actions.view, actions.gameUpdate]);
		daemon.on('PATCH', '/instances/inst-a', () => Response.json(instance()));
		await choose(screen.getByLabelText('Game version'), 'Password branch…');
		await type('Branch name', 'public-test');
		await type('Branch password', 'letmein');
		await click(saveButton());

		await vi.waitFor(() => expect(patches()).toHaveLength(1));
		expect(patches()[0].body).toEqual({
			game_branch: 'public-test',
			game_branch_password: 'letmein'
		});
	});

	it('hides the game version from a member who cannot update the game', async () => {
		await open([actions.view, actions.settings]);
		expect(screen.queryByLabelText('Game version')).toBeNull();
	});
});

describe('managing the server', () => {
	it('links to cloning for a holder of instance.clone while the server is stopped', async () => {
		await open([actions.view, actions.clone]);
		expect(screen.getByText('Clone', { selector: 'a' }).getAttribute('href')).toBe(
			'/instances/inst-a/clone'
		);
	});

	it('links to cloning a running server, which the clone stops first', async () => {
		await open([actions.view, actions.clone], instance({ state: 'running' }));
		expect(screen.getByText('Clone', { selector: 'a' }).getAttribute('href')).toBe(
			'/instances/inst-a/clone'
		);
	});

	it('offers no link to cloning a server that is changing state', async () => {
		await open([actions.view, actions.clone], instance({ state: 'stopping' }));
		expect(
			screen.getByText('Wait for this server to stop or start before cloning it.')
		).toBeTruthy();
		expect(screen.getByText('Clone', { selector: 'a' }).hasAttribute('href')).toBe(false);
	});

	it('offers neither cloning nor deleting without their actions', async () => {
		await open([actions.view]);
		expect(screen.queryByText('Manage server')).toBeNull();
	});

	// Deleting a server names it, and it is typed back before anything is sent. The worlds
	// are kept either way, and the request says so.
	it('deletes the server only after its name is typed back, keeping its worlds', async () => {
		await open([actions.view, actions.remove]);
		daemon.on('DELETE', '/instances/inst-a', () => Response.json(job(), { status: 202 }));

		await click(screen.getByRole('button', { name: 'Delete server' }));
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('Its worlds and backup archives stay on disk');
		const confirm = within(dialog).getByRole('button', { name: 'Delete server' });
		await click(confirm);
		expect(daemon.requests('DELETE', '/instances/inst-a')).toHaveLength(0);

		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a' }
		});
		await click(confirm);
		await vi.waitFor(() => expect(daemon.requests('DELETE', '/instances/inst-a')).toHaveLength(1));
		expect(daemon.requests('DELETE', '/instances/inst-a')[0].query.get('keep_worlds')).toBe('true');
		await vi.waitFor(() => expect(goto).toHaveBeenCalledWith('/'));
	});

	it('deletes the worlds and backups too only when asked', async () => {
		await open([actions.view, actions.remove]);
		daemon.on('DELETE', '/instances/inst-a', () => Response.json(job(), { status: 202 }));

		await click(screen.getByRole('button', { name: 'Delete server' }));
		const dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByRole('switch', { name: /Also delete its worlds/ }));
		expect(dialog.textContent).toContain('removed for good');
		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a' }
		});
		await click(within(dialog).getByRole('button', { name: 'Delete server' }));
		await vi.waitFor(() => expect(daemon.requests('DELETE', '/instances/inst-a')).toHaveLength(1));
		expect(daemon.requests('DELETE', '/instances/inst-a')[0].query.get('keep_worlds')).toBe(
			'false'
		);
	});

	it('asks again whether to delete the worlds each time the dialog opens', async () => {
		await open([actions.view, actions.remove]);
		await click(screen.getByRole('button', { name: 'Delete server' }));
		let dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByRole('switch', { name: /Also delete its worlds/ }));
		await click(within(dialog).getByRole('button', { name: 'Cancel' }));
		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

		await click(screen.getByRole('button', { name: 'Delete server' }));
		dialog = await screen.findByRole('dialog');
		expect(
			within(dialog)
				.getByRole('switch', { name: /Also delete its worlds/ })
				.getAttribute('aria-checked')
		).toBe('false');
		expect(dialog.textContent).not.toContain('removed for good');
	});

	it('leaves secret settings out, warns about suspicious values, and takes per-file choices', async () => {
		daemon.on('GET', '/instances/inst-a/manifest/code', (request) => {
			const excluded = request.query.getAll('exclude').includes('Bot.cfg');
			const secrets = request.query.getAll('include_secrets').includes('Bot.cfg');
			return Response.json({
				code: 'valmin1:code',
				mods: 1,
				settings: excluded ? 0 : secrets ? 3 : 2,
				secrets_left_out: excluded || secrets ? 0 : 1,
				disabled_left_out: 0,
				configs: [
					{
						file: 'Bot.cfg',
						excluded,
						secrets_included: secrets,
						settings: [
							{ key: 'General.Prefix', value: '!', secret: false, suspicious: false },
							{
								key: 'General.Server',
								value: 'https://example.com',
								secret: false,
								suspicious: true
							},
							{ key: 'General.BotToken', value: 'abc', secret: true, suspicious: false }
						]
					}
				]
			});
		});
		const requests = () => daemon.requests('GET', '/instances/inst-a/manifest/code');
		await open([actions.view, actions.settings, actions.modsList, actions.configEdit]);

		await click(screen.getByRole('button', { name: 'Create template code' }));
		expect(await screen.findByText(/look like a\s+webhook, a token or a key/)).toBeTruthy();
		expect(screen.getAllByText('looks secret')).toHaveLength(1);
		expect(screen.getByText('left out')).toBeTruthy();
		expect(screen.getByText(/1 secret-looking setting left out/)).toBeTruthy();

		await click(screen.getByLabelText('Include secret settings'));
		await vi.waitFor(() => expect(requests()).toHaveLength(2));
		expect(requests()[1].query.getAll('include_secrets')).toEqual(['Bot.cfg']);
		await vi.waitFor(() => expect(screen.getAllByText('looks secret')).toHaveLength(2));

		await click(screen.getByLabelText('Bot.cfg'));
		await vi.waitFor(() => expect(requests()).toHaveLength(3));
		expect(requests()[2].query.getAll('exclude')).toEqual(['Bot.cfg']);
		await vi.waitFor(() => expect(screen.queryByText(/webhook, a token or a key/)).toBeNull());
		expect(screen.getByText(/1 config file left out/)).toBeTruthy();
	});

	it('offers no template export to a member who cannot edit mod settings', async () => {
		await open([actions.view, actions.settings, actions.modsList, actions.configRead]);

		expect(screen.queryByRole('button', { name: 'Create template code' })).toBeNull();
	});

	it('lists the changed config files templates leave out, with the reason', async () => {
		daemon.on('GET', '/instances/inst-a/manifest/files', () =>
			Response.json({
				carried: [],
				left_out: [{ file: 'Other.cfg', reason: 'changed outside the panel' }]
			})
		);
		await open([actions.view, actions.settings, actions.modsList, actions.configEdit]);
		expect(await screen.findByText('1 changed config file is not included')).toBeTruthy();
		expect(screen.getByText(/changed outside the panel/)).toBeTruthy();
	});
});
