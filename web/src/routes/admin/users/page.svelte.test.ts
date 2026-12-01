import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Grant, GrantPage, GrantRole } from '#lib/api/grants.js';
import type { Role, User } from '#lib/api/types.js';
import { FakeDaemon, envelope, instance } from '#lib/testing/daemon.js';
import { choose, click, text } from '#lib/testing/interact.js';
import Page from './+page.svelte';

let daemon: FakeDaemon;
let users: User[];

function user(id: string, username: string, overrides: Partial<User> = {}): User {
	return {
		id,
		username,
		role: 'member',
		disabled: false,
		owner: false,
		created_at: '2026-09-01T00:00:00Z',
		last_login_at: null,
		password_change_required: false,
		timezone: '',
		hour_cycle: '',
		date_order: '',
		...overrides
	};
}

function grant(userId: string, instanceId: string, role: GrantRole): Grant {
	return {
		user_id: userId,
		instance_id: instanceId,
		role,
		perms: [],
		granted_by: 'u-root',
		granted_at: '2026-09-01T00:00:00Z',
		expires_at: null,
		etag: '"v1"'
	};
}

const grantPage = (items: Grant[]): Response =>
	Response.json({
		items,
		next_cursor: null,
		roles: [
			{ role: 'viewer', allowed_actions: [] },
			{ role: 'operator', allowed_actions: [] }
		],
		extra_capabilities: []
	} satisfies GrantPage);

/** Serves two servers, Alpha and Beta, and four people: alice reaches both, bob only Beta,
 * carol neither, and root is the owning administrator. */
function serve() {
	users = [
		user('u-root', 'root', { role: 'admin', owner: true }),
		user('u-a', 'alice'),
		user('u-b', 'bob'),
		user('u-c', 'carol')
	];
	daemon.on('GET', '/users', () => Response.json({ items: users }));
	daemon.on('GET', '/instances', () =>
		Response.json({
			items: [instance({ id: 'inst-a', name: 'Alpha' }), instance({ id: 'inst-b', name: 'Beta' })],
			next_cursor: null
		})
	);
	daemon.on('GET', '/instances/inst-a/grants', () =>
		grantPage([grant('u-a', 'inst-a', 'operator')])
	);
	daemon.on('GET', '/instances/inst-b/grants', () =>
		grantPage([grant('u-a', 'inst-b', 'viewer'), grant('u-b', 'inst-b', 'viewer')])
	);
	daemon.on('POST', '/users', (request) => {
		const body = request.body as { username: string; role: Role };
		const created = user('u-new', body.username, { role: body.role });
		users.push(created);
		return Response.json(created, { status: 201 });
	});
}

async function open() {
	render(Page);
	await screen.findByRole('heading', { name: 'Existing users' });
	await vi.waitFor(() => expect(screen.getAllByRole('rowheader').length).toBeGreaterThan(0));
}

/** The row of one existing user, found by the name in its row header. */
function row(name: string): HTMLTableRowElement {
	const header = screen
		.getAllByRole('rowheader')
		.find((cell) => cell.querySelector('.wrap-anywhere')?.textContent === name);
	const root = header?.closest('tr');
	if (!root) throw new Error(`no row for ${name}`);
	return root;
}

/** The access cell of a user's row: the third column. */
const access = (name: string) => row(name).cells[2];

const links = (root: HTMLElement) =>
	within(root)
		.queryAllByRole('link')
		.map((link) => [text(link), link.getAttribute('href')]);

/** Creates a user through the form, as the given role. */
async function create(username: string, role: 'Member' | 'Administrator') {
	await fireEvent.input(screen.getByLabelText('Username'), { target: { value: username } });
	if (role !== 'Member') await choose(document.querySelector<HTMLElement>('#new-role')!, role);
	await click(screen.getByRole('button', { name: 'Create user' }));
	await screen.findByText('Copy this password now');
}

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	serve();
});

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('server access on each user', () => {
	it('names the servers a member reaches with the base role, each linking to its access page', async () => {
		await open();

		const alice = row('alice');
		expect(text(access('alice')).trim()).toBe('Alpha (Operator), Beta (Viewer)');
		expect(links(alice)).toEqual([
			['Alpha', '/instances/inst-a/access?user=u-a'],
			['Beta', '/instances/inst-b/access?user=u-a']
		]);
		expect(text(access('bob')).trim()).toBe('Beta (Viewer)');
	});

	it('says a member has no access yet and offers to give it on the row', async () => {
		await open();

		expect(text(access('carol')).trim()).toBe('None yet');
		expect(links(row('carol'))).toEqual([]);
		expect(
			within(row('carol')).getByRole('button', { name: 'Give carol server access' })
		).toBeTruthy();
	});

	it('says an administrator reaches every server, with no links', async () => {
		await open();

		const root = row('root');
		expect(text(access('root')).trim()).toBe('Every server (administrator)');
		expect(links(root)).toEqual([]);
	});

	it('offers no link when no server exists', async () => {
		daemon.on('GET', '/instances', () => Response.json({ items: [], next_cursor: null }));
		await open();

		expect(text(access('carol')).trim()).toBe('None yet');
		expect(within(row('carol')).queryByRole('button', { name: /server access/ })).toBeNull();
		expect(links(row('carol'))).toEqual([]);
	});

	it('shows what loaded and names the server whose grants could not be read', async () => {
		daemon.on('GET', '/instances/inst-b/grants', () => envelope(500, 'internal', 'Failed.'));
		await open();

		expect((await screen.findByRole('status')).textContent).toBe(
			'Access on Beta could not be read, so it may be missing below.'
		);
		expect(text(access('alice')).trim()).toBe('Alpha (Operator)');
	});

	it('keeps the user list and says so when the servers cannot be listed', async () => {
		daemon.on('GET', '/instances', () => envelope(500, 'internal', 'Failed.'));
		render(Page);

		expect((await screen.findByRole('status')).textContent).toBe(
			'Server access could not be loaded.'
		);
		expect(text(row('root'))).toContain('Every server (administrator)');
		expect(text(access('alice')).trim()).toBe('');
		expect(links(row('alice'))).toEqual([]);
	});
});

describe('giving a member access on several servers', () => {
	it('adds, changes and removes grants as chosen, and only where the choice changed', async () => {
		daemon.on('PUT', '/instances/inst-a/grants/u-a', () =>
			Response.json(grant('u-a', 'inst-a', 'viewer'))
		);
		daemon.on('DELETE', '/instances/inst-b/grants/u-a', () => new Response(null, { status: 204 }));
		daemon.on('PUT', '/instances/inst-a/grants/u-c', () =>
			Response.json(grant('u-c', 'inst-a', 'operator'), { status: 201 })
		);
		await open();

		await click(within(row('alice')).getByRole('button', { name: 'Give alice server access' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.change(within(dialog).getByLabelText('Alpha'), { target: { value: 'viewer' } });
		await fireEvent.change(within(dialog).getByLabelText('Beta'), { target: { value: 'none' } });
		await click(within(dialog).getByRole('button', { name: 'Save access' }));
		await vi.waitFor(() =>
			expect(daemon.requests('DELETE', '/instances/inst-b/grants/u-a')).toHaveLength(1)
		);
		const changed = daemon.requests('PUT', '/instances/inst-a/grants/u-a')[0];
		expect(changed.body).toEqual({ role: 'viewer', perms: [] });
		expect(changed.headers['If-Match']).toBe('"v1"');

		await click(within(row('carol')).getByRole('button', { name: 'Give carol server access' }));
		const second = await screen.findByRole('dialog');
		await fireEvent.change(within(second).getByLabelText('Alpha'), {
			target: { value: 'operator' }
		});
		await click(within(second).getByRole('button', { name: 'Save access' }));
		await vi.waitFor(() =>
			expect(daemon.requests('PUT', '/instances/inst-a/grants/u-c')).toHaveLength(1)
		);
		const added = daemon.requests('PUT', '/instances/inst-a/grants/u-c')[0];
		expect(added.body).toEqual({ role: 'operator', perms: [] });
		expect(added.headers['If-None-Match']).toBe('*');
		expect(daemon.requests('PUT', '/instances/inst-b/grants/u-c')).toHaveLength(0);
	});

	it('gives access over an expired grant by removing it and granting afresh', async () => {
		daemon.on('GET', '/instances/inst-b/grants', () =>
			grantPage([{ ...grant('u-b', 'inst-b', 'viewer'), expires_at: '2026-01-01T00:00:00Z' }])
		);
		daemon.on('DELETE', '/instances/inst-b/grants/u-b', () => new Response(null, { status: 204 }));
		daemon.on('PUT', '/instances/inst-b/grants/u-b', () =>
			Response.json(grant('u-b', 'inst-b', 'operator'), { status: 201 })
		);
		await open();

		await click(within(row('bob')).getByRole('button', { name: 'Give bob server access' }));
		const dialog = await screen.findByRole('dialog');
		expect((within(dialog).getByLabelText('Beta') as HTMLSelectElement).value).toBe('none');
		await fireEvent.change(within(dialog).getByLabelText('Beta'), {
			target: { value: 'operator' }
		});
		await click(within(dialog).getByRole('button', { name: 'Save access' }));

		await vi.waitFor(() =>
			expect(daemon.requests('PUT', '/instances/inst-b/grants/u-b')).toHaveLength(1)
		);
		expect(daemon.requests('DELETE', '/instances/inst-b/grants/u-b')[0].headers['If-Match']).toBe(
			'"v1"'
		);
		const granted = daemon.requests('PUT', '/instances/inst-b/grants/u-b')[0];
		expect(granted.body).toEqual({ role: 'operator', perms: [] });
		expect(granted.headers['If-None-Match']).toBe('*');
	});

	it('offers nothing to an administrator, who reaches every server already', async () => {
		await open();
		expect(within(row('root')).queryByRole('button', { name: /server access/ })).toBeNull();
	});
});

describe('after creating a user', () => {
	it('offers each server as a link that preselects the new member', async () => {
		await open();
		await create('dave', 'Member');

		const panel = screen.getByText('Copy this password now').closest('section')!;
		expect(text(panel)).toContain('Give server access');
		expect(links(panel)).toEqual([
			['Alpha', '/instances/inst-a/access?user=u-new'],
			['Beta', '/instances/inst-b/access?user=u-new']
		]);
		expect(daemon.requests('POST', '/users')[0].body).toMatchObject({
			username: 'dave',
			role: 'member'
		});
	});

	it('says an administrator needs no server access, with no links', async () => {
		await open();
		await create('erin', 'Administrator');

		const panel = screen.getByText('Copy this password now').closest('section')!;
		expect(text(panel)).toContain(
			'Administrators reach every server, so erin needs no server access.'
		);
		expect(text(panel)).not.toContain('Give server access');
		expect(links(panel)).toEqual([]);
	});

	it('says there is nothing to give access to when no server exists', async () => {
		daemon.on('GET', '/instances', () => Response.json({ items: [], next_cursor: null }));
		await open();
		await create('dave', 'Member');

		const panel = screen.getByText('Copy this password now').closest('section')!;
		expect(text(panel)).toContain('No servers exist yet, so there is nothing to give access to.');
		expect(links(panel)).toEqual([]);
	});

	it('leaves the access step out of a password reset', async () => {
		daemon.on('POST', '/users/u-a/password/reset', () => Response.json({ password: 'fresh' }));
		await open();

		await click(within(row('alice')).getByRole('button', { name: "Reset alice's password" }));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Reset password' })
		);
		const panel = (await screen.findByText('Copy this password now')).closest('section')!;

		expect(text(panel)).not.toContain('Give server access');
		expect(text(panel)).not.toContain('needs no server access');
	});
});

describe('role explanations', () => {
	it('describes both roles beside the create form', async () => {
		await open();

		const form = screen.getByRole('button', { name: 'Create user' }).closest('form')!;
		expect(text(form)).toContain(
			'Member: Uses only the servers they are given access to, at the level each grant allows.'
		);
		expect(text(form)).toContain(
			'Administrator: Reaches every server and manages the panel: servers, users, access, settings, schedules, and the audit log.'
		);
	});

	it('does not repeat the role explanation on each user', async () => {
		users.push(user('u-e', 'erin', { role: 'admin' }));
		await open();

		expect(text(row('alice'))).not.toContain('Uses only the servers');
		expect(text(row('erin'))).not.toContain('Reaches every server and manages the panel');
	});

	it('shows the owner as a fixed administrator who cannot be disabled or deleted', async () => {
		await open();

		const owner = row('root');
		expect(text(owner.cells[1]).trim()).toBe('Administrator');
		expect(within(owner).queryByRole('combobox')).toBeNull();
		expect(within(owner).queryByRole('button', { name: /sign-in|^Delete/ })).toBeNull();
		expect(within(owner).getByRole('button', { name: "Reset root's password" })).toBeTruthy();
		expect(screen.getByText(/The owner is always an administrator/)).toBeTruthy();
	});
});

describe('confirming risky changes', () => {
	it('resets a password only after the reset is confirmed', async () => {
		const reset = vi.fn(() => Response.json({ password: 'fresh' }));
		daemon.on('POST', '/users/u-a/password/reset', reset);
		await open();

		await click(within(row('alice')).getByRole('button', { name: "Reset alice's password" }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('Reset the password of alice?');
		expect(reset).not.toHaveBeenCalled();

		await click(within(dialog).getByRole('button', { name: 'Reset password' }));
		await screen.findByText('Copy this password now');
		expect(reset).toHaveBeenCalledOnce();
	});

	it('hides a shown password once another change is made', async () => {
		daemon.on('POST', '/users/u-a/password/reset', () => Response.json({ password: 'fresh' }));
		daemon.on('PATCH', '/users/u-b', (request) =>
			Response.json(user('u-b', 'bob', request.body as Partial<User>))
		);
		await open();

		await click(within(row('alice')).getByRole('button', { name: "Reset alice's password" }));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Reset password' })
		);
		await screen.findByText('Copy this password now');

		await click(within(row('bob')).getByRole('button', { name: 'Disable sign-in for bob' }));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Disable sign-in' })
		);
		await vi.waitFor(() => expect(screen.queryByText('Copy this password now')).toBeNull());
	});

	it('disables sign-in only after confirming, and leaves it on when cancelled', async () => {
		const patch = vi.fn((request: { body: unknown }) =>
			Response.json(user('u-a', 'alice', request.body as Partial<User>))
		);
		daemon.on('PATCH', '/users/u-a', patch);
		await open();

		await click(within(row('alice')).getByRole('button', { name: 'Disable sign-in for alice' }));
		await click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }));
		expect(patch).not.toHaveBeenCalled();

		await click(within(row('alice')).getByRole('button', { name: 'Disable sign-in for alice' }));
		await click(
			within(await screen.findByRole('dialog')).getByRole('button', { name: 'Disable sign-in' })
		);
		await vi.waitFor(() => expect(patch).toHaveBeenCalledOnce());
		expect(patch.mock.calls[0][0].body).toEqual({ disabled: true });
	});

	it('promotes to administrator only after confirming, and shows the stored role when cancelled', async () => {
		const patch = vi.fn((request: { body: unknown }) =>
			Response.json(user('u-a', 'alice', request.body as Partial<User>))
		);
		daemon.on('PATCH', '/users/u-a', patch);
		await open();
		const roleSelect = () => document.querySelector<HTMLElement>('#role-u-a')!;

		await choose(roleSelect(), 'Administrator');
		await click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }));
		await vi.waitFor(() => expect(text(roleSelect())).toContain('Member'));

		await choose(roleSelect(), 'Administrator');
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('Make alice an administrator?');
		expect(patch).not.toHaveBeenCalled();

		await click(within(dialog).getByRole('button', { name: 'Make administrator' }));
		await vi.waitFor(() => expect(patch).toHaveBeenCalledOnce());
		expect(patch.mock.calls[0][0].body).toEqual({ role: 'admin' });
	});
});
