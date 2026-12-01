import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type InstanceState } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { click } from '#lib/testing/interact.js';
import { FakeDaemon, envelope, instance, job, permissions } from '#lib/testing/daemon.js';
import Page from './+page.svelte';

vi.mock('$app/state', () => ({
	page: { params: { id: 'inst-a' }, url: new URL('http://localhost/instances/inst-a/players') }
}));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;

/** A player list as the daemon serves it: the ids and the ETag guarding a replacement. */
function list(ids: string[], etag: string): Response {
	return Response.json({ ids }, { headers: { ETag: etag } });
}

async function open(
	held: string[],
	{
		admins = ['76561198000000001'],
		state = 'running',
		crossplay = false
	}: { admins?: string[]; state?: InstanceState; crossplay?: boolean } = {}
) {
	daemon.on('GET', '/instances/inst-a', () => Response.json(instance({ state, crossplay })));
	daemon.on('GET', '/instances/inst-a/admins', () => list(admins, '"a1"'));
	daemon.on('GET', '/instances/inst-a/bans', () => list([], '"b1"'));
	daemon.on('GET', '/instances/inst-a/permitted', () => list([], '"p1"'));
	daemon.on('GET', '/instances/inst-a/players/seen', () =>
		Response.json({
			items: [
				{
					platform_id: 'Steam_76561198000000007',
					name: 'Kari',
					first_seen_at: '2026-09-20T10:00:00Z',
					last_seen_at: '2026-09-20T11:00:00Z',
					names: [
						{ name: 'Kari', exact: true, hits: 0, likely: true },
						{ name: 'Newbald', exact: false, hits: 2, likely: false }
					],
					wrong_password_at: null
				},
				{
					platform_id: 'Steam_76561198000000008',
					name: '',
					first_seen_at: '2026-09-20T12:00:00Z',
					last_seen_at: '2026-09-20T12:00:00Z',
					names: [],
					wrong_password_at: '2026-09-20T12:00:05Z'
				}
			],
			next_cursor: null
		})
	);
	session.permissions = permissions('inst-a', held);
	render(Page);
	await screen.findByRole('heading', { name: 'Players' });
}

/** The card for one of the three lists, found by its title. */
async function card(title: string) {
	const heading = await screen.findByText(title, { selector: '[data-slot="card-title"]' });
	const root = heading.closest<HTMLElement>('[data-slot="card"]');
	if (!root) throw new Error(`no card titled ${title}`);
	await within(root).findByLabelText('Player IDs');
	return root;
}

const puts = () => daemon.requests('PUT', '/instances/inst-a/admins');

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
});

afterEach(() => {
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the player-list screen', () => {
	it('shows the three lists to a holder of players.manage', async () => {
		await open([actions.view, actions.playersManage]);
		for (const title of ['Admins', 'Banned', 'Allowlist']) await card(title);
		const admins = within(await card('Admins')).getByLabelText('Player IDs') as HTMLTextAreaElement;
		expect(admins.value).toBe('76561198000000001');
	});

	it('explains the id format once for all three lists, without a standing alert', async () => {
		await open([actions.view, actions.playersManage]);
		const fields = [];
		for (const title of ['Admins', 'Banned', 'Allowlist']) {
			fields.push(within(await card(title)).getByLabelText('Player IDs'));
		}
		const hints = screen.getAllByText(/One ID per line/);
		expect(hints).toHaveLength(1);
		for (const field of fields) {
			expect(field.getAttribute('aria-describedby')).toBe(hints[0].id);
		}
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('marks only the seen account whose latest attempt was refused for a wrong password', async () => {
		await open([actions.view, actions.playersManage]);
		const refused = await screen.findByText(/Refused: wrong password/);
		expect(refused.closest('li')?.textContent).toContain('Steam_76561198000000008');
		expect(screen.getAllByText(/Refused: wrong password/)).toHaveLength(1);
	});

	it('shows no list to a member without players.manage', async () => {
		await open([actions.view]);
		expect(
			await screen.findByText('You cannot read or change this server’s player lists.')
		).toBeTruthy();
		expect(screen.queryByLabelText('Player IDs')).toBeNull();
		expect(daemon.requests('GET', '/instances/inst-a/admins')).toHaveLength(0);
	});

	// A replacement says which version it started from, and the ids go back
	// exactly as entered — no platform invented, no reordering.
	it('saves the ids as entered, with the ETag they were loaded under', async () => {
		await open([actions.view, actions.playersManage]);
		daemon.on('PUT', '/instances/inst-a/admins', () =>
			list(['Steam_2', '76561198000000001'], '"a2"')
		);
		const admins = await card('Admins');

		await fireEvent.input(within(admins).getByLabelText('Player IDs'), {
			target: { value: 'Steam_2\n76561198000000001' }
		});
		await click(within(admins).getByRole('button', { name: 'Save list' }));

		await vi.waitFor(() => expect(puts()).toHaveLength(1));
		expect(puts()[0].headers['If-Match']).toBe('"a1"');
		expect(puts()[0].body).toEqual({ ids: ['Steam_2', '76561198000000001'] });
	});

	// A refused save is a decision for the operator: their edits stay, the other version is
	// shown, and nothing is written again until they choose.
	it('keeps local edits and shows the saved version after a stale write', async () => {
		await open([actions.view, actions.playersManage]);
		daemon.on('PUT', '/instances/inst-a/admins', () =>
			envelope(412, 'stale_write', 'The list changed since you opened it.')
		);
		const admins = await card('Admins');
		const field = within(admins).getByLabelText('Player IDs') as HTMLTextAreaElement;

		await fireEvent.input(field, { target: { value: 'mine' } });
		daemon.on('GET', '/instances/inst-a/admins', () => list(['theirs'], '"a9"'));
		await click(within(admins).getByRole('button', { name: 'Save list' }));

		const alert = await within(admins).findByText('This list changed elsewhere');
		expect(alert).toBeTruthy();
		expect(field.value, 'the edit is still in the field').toBe('mine');
		expect(within(admins).getByText('theirs')).toBeTruthy();
		expect(puts(), 'no second write on its own').toHaveLength(1);

		daemon.on('PUT', '/instances/inst-a/admins', () => list(['mine'], '"a10"'));
		await click(within(admins).getByRole('button', { name: 'Overwrite saved list' }));
		await vi.waitFor(() => expect(puts()).toHaveLength(2));
		expect(puts()[1].headers['If-Match']).toBe('"a9"');
	});

	it('discards local edits for the saved version when asked', async () => {
		await open([actions.view, actions.playersManage]);
		daemon.on('PUT', '/instances/inst-a/admins', () =>
			envelope(412, 'stale_write', 'The list changed since you opened it.')
		);
		const admins = await card('Admins');
		const field = within(admins).getByLabelText('Player IDs') as HTMLTextAreaElement;

		await fireEvent.input(field, { target: { value: 'mine' } });
		daemon.on('GET', '/instances/inst-a/admins', () => list(['theirs'], '"a9"'));
		await click(within(admins).getByRole('button', { name: 'Save list' }));
		await click(await within(admins).findByRole('button', { name: 'Discard my edits' }));

		expect(field.value).toBe('theirs');
		expect(puts()).toHaveLength(1);
	});

	// A rejected id is reported against its line.
	it('names the line of a rejected id', async () => {
		await open([actions.view, actions.playersManage]);
		daemon.on('PUT', '/instances/inst-a/admins', () =>
			envelope(422, 'validation_failed', 'Some ids are invalid.', [
				{ field: 'ids.1', code: 'invalid', message: 'Not a player id.' }
			])
		);
		const admins = await card('Admins');
		const field = within(admins).getByLabelText('Player IDs');

		await fireEvent.input(field, { target: { value: '76561198000000001\nnonsense' } });
		await click(within(admins).getByRole('button', { name: 'Save list' }));

		expect(await within(admins).findByText('Line 2: Not a player id.')).toBeTruthy();
		expect(field.getAttribute('aria-invalid')).toBe('true');
	});

	// Saving a list does not restart the server; restarting is the ordinary restart job,
	// behind its own action and its own confirmation.
	it('never restarts on save, and restarts only through the confirmed restart job', async () => {
		await open([actions.view, actions.playersManage, actions.restart]);
		daemon.on('PUT', '/instances/inst-a/admins', () => list(['x'], '"a2"'));
		daemon.on('POST', '/instances/inst-a/restart', () => Response.json(job(), { status: 202 }));
		daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
		const admins = await card('Admins');

		expect(screen.getByText(/Saving a list does not restart the server\./)).toBeTruthy();
		await fireEvent.input(within(admins).getByLabelText('Player IDs'), {
			target: { value: 'x' }
		});
		await click(within(admins).getByRole('button', { name: 'Save list' }));
		await vi.waitFor(() => expect(puts()).toHaveLength(1));
		expect(daemon.requests('POST', '/instances/inst-a/restart')).toHaveLength(0);

		await click(screen.getByRole('button', { name: 'Restart' }));
		const dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByRole('button', { name: 'Restart' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/restart')).toHaveLength(1)
		);
	});

	it('offers no restart without the restart action', async () => {
		await open([actions.view, actions.playersManage]);
		await card('Admins');
		expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull();
	});
});

// The sightings are evidence about people, and most of them come from a connection attempt
// that may have been refused. The screen must not promise the account played, and must show
// the id exactly as the daemon sent it: rewriting one form into the other strips an admin of
// admin (Q30).
describe('the seen-players list', () => {
	it('says what seen means, and shows the id exactly as sent', async () => {
		await open([actions.view, actions.playersManage]);

		expect(await screen.findByText('Steam_76561198000000007')).toBeTruthy();
		expect(screen.getByText(/not that it played or was let in/)).toBeTruthy();
		expect(screen.getByRole('button', { name: 'Copy Steam_76561198000000007' })).toBeTruthy();
	});

	it('shows a believed name plainly and a guessed one as a maybe with its count', async () => {
		await open([actions.view, actions.playersManage]);

		expect(await screen.findByText('Kari')).toBeTruthy();
		expect(screen.getByText('maybe Newbald · 2×')).toBeTruthy();
	});
});

// Row actions write the same list files through the same conditional write as the editors.
describe('the seen-players actions', () => {
	const bans = () => daemon.requests('PUT', '/instances/inst-a/bans');
	const kari = 'Steam_76561198000000007';

	/** Picks an action on Kari's row and confirms it. */
	async function act(name: string, confirm: string) {
		await click(await screen.findByRole('button', { name: `${name} ${kari}` }));
		const dialog = await screen.findByRole('dialog');
		await click(within(dialog).getByRole('button', { name: confirm }));
	}

	it('names a listed id, bare or prefixed, after the account the server saw', async () => {
		await open([actions.view, actions.playersManage], {
			admins: ['76561198000000007', 'Steam_76561198000000008', 'stranger']
		});
		const names = within(await card('Admins')).getByRole('list', { name: 'Admins: names' });

		expect(within(names).getByText('76561198000000007').closest('li')?.textContent).toContain(
			'Kari'
		);
		expect(within(names).getByText('stranger').closest('li')?.textContent).toContain(
			'not seen on this server'
		);
	});

	it('bans through the list write, with its ETag, and reloads the Banned list', async () => {
		await open([actions.view, actions.playersManage]);
		await card('Banned');
		daemon.on('PUT', '/instances/inst-a/bans', () => list([kari], '"b2"'));
		// After the write, the editor's reload reads the list with the id on it.
		daemon.on('GET', '/instances/inst-a/bans', () =>
			bans().length ? list([kari], '"b2"') : list([], '"b1"')
		);

		await act('Ban', 'Ban');
		await vi.waitFor(() => expect(bans()).toHaveLength(1));
		expect(bans()[0].headers['If-Match']).toBe('"b1"');
		expect(bans()[0].body).toEqual({ ids: [kari] });

		const notice = await screen.findByText('Added to Banned.');
		expect(notice.closest('li')?.textContent, 'on the row acted on').toContain(kari);
		const row = notice.closest('li')!;
		expect(within(row).getByText('Banned'), 'the list it is on shows beside the ID').toBeTruthy();
		expect(document.activeElement, 'focus stays on the row').toBe(row);
	});

	it('re-reads and appends once more when the list changed under it', async () => {
		await open([actions.view, actions.playersManage]);
		let reads = 0;
		daemon.on('GET', '/instances/inst-a/bans', () =>
			++reads < 3 ? list([], '"b1"') : list(['other'], '"b5"')
		);
		daemon.on('PUT', '/instances/inst-a/bans', () =>
			bans().length === 1
				? envelope(412, 'stale_write', 'The list changed since you opened it.')
				: list(['other', kari], '"b6"')
		);
		await card('Banned');

		await act('Ban', 'Ban');
		await vi.waitFor(() => expect(bans()).toHaveLength(2));
		expect(bans()[1].headers['If-Match']).toBe('"b5"');
		expect(bans()[1].body).toEqual({ ids: ['other', kari] });
	});

	it('shows a list the account is on instead of offering to add it, bare or prefixed', async () => {
		await open([actions.view, actions.playersManage], { admins: ['76561198000000007'] });
		await card('Admins');
		const row = (await screen.findByRole('button', { name: `Ban ${kari}` })).closest('li')!;

		expect(within(row).getByText('Admin')).toBeTruthy();
		expect(within(row).queryByRole('button', { name: `Make admin ${kari}` })).toBeNull();
		expect(
			screen.getByRole('button', { name: 'Make admin Steam_76561198000000008' }),
			'an account not on the list keeps the action'
		).toBeTruthy();
	});

	it('writes nothing for an id added elsewhere since the page loaded', async () => {
		await open([actions.view, actions.playersManage]);
		await card('Banned');
		daemon.on('GET', '/instances/inst-a/bans', () => list(['76561198000000007'], '"b1"'));

		await act('Ban', 'Ban');
		expect(await screen.findByText('Already on Banned.')).toBeTruthy();
		expect(bans()).toHaveLength(0);
	});

	it('warns that allowing someone can turn the allowlist on', async () => {
		await open([actions.view, actions.playersManage]);
		await click(await screen.findByRole('button', { name: `Allow ${kari}` }));
		expect(within(await screen.findByRole('dialog')).getByText(/turns it on/)).toBeTruthy();
	});

	// The game matches a connection's host name: the platform id on crossplay, the bare
	// SteamID on a Steam-only server.
	it.each([
		{ crossplay: true, command: `kick ${kari}` },
		{ crossplay: false, command: 'kick 76561198000000007' }
	])(
		'kicks crossplay=$crossplay by the id the game names the connection with',
		async ({ crossplay, command }) => {
			daemon.on('GET', '/instances/inst-a/capabilities', () =>
				Response.json({ command_channel: 'rcon', allowed_commands: ['kick'] })
			);
			daemon.on('POST', '/instances/inst-a/commands', () =>
				Response.json({ accepted: true, output: 'Kicked Steam_76561198000000007' })
			);
			await open([actions.view, actions.playersManage, actions.commandsSend], { crossplay });

			await act('Kick', 'Kick');

			await vi.waitFor(() =>
				expect(daemon.requests('POST', '/instances/inst-a/commands')).toHaveLength(1)
			);
			expect(daemon.requests('POST', '/instances/inst-a/commands')[0].body).toEqual({ command });
		}
	);

	it('offers no kick on a stopped server', async () => {
		daemon.on('GET', '/instances/inst-a/capabilities', () =>
			Response.json({ command_channel: 'rcon', allowed_commands: [] })
		);
		await open([actions.view, actions.playersManage, actions.commandsSend], { state: 'stopped' });
		await screen.findByRole('button', { name: `Ban ${kari}` });
		expect(screen.queryByRole('button', { name: `Kick ${kari}` })).toBeNull();
	});
});
