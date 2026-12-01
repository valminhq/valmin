import { formatInstant } from '#lib/api/schedules.js';
import { render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Invite } from '#lib/api/admin.js';
import type { GrantPage } from '#lib/api/grants.js';
import type { User } from '#lib/api/types.js';
import { FakeDaemon, instance } from '#lib/testing/daemon.js';
import { click, text } from '#lib/testing/interact.js';
import Page from './+page.svelte';

const app = vi.hoisted(() => ({
	page: { url: new URL('http://localhost/admin/invites') }
}));

vi.mock('$app/state', () => app);

const hour = 3_600_000;
const day = 24 * hour;
const at = (offset: number) => new Date(Date.now() + offset).toISOString();
const shown = (iso: string) => formatInstant(iso);

function user(id: string, username: string): User {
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
		date_order: ''
	};
}

function invite(id: string, overrides: Partial<Invite> = {}): Invite {
	return {
		id,
		created_by: 'u-root',
		instance_ids: [],
		instance_id: null,
		grant_role: null,
		grant_perms: [],
		expires_at: at(3 * day + hour),
		created_at: at(-day),
		redeemed_at: null,
		redeemed_by: null,
		revoked_at: null,
		...overrides
	};
}

let daemon: FakeDaemon;
let invites: Invite[];

/** Serves two servers, Alpha and Beta, and five invites: two active (one expiring within the
 * hour), one redeemed by alice, one revoked and one expired. */
function serve() {
	invites = [
		invite('i-far', {
			instance_ids: ['inst-a', 'inst-b'],
			instance_id: 'inst-a',
			grant_role: 'viewer',
			grant_perms: ['mods.manage']
		}),
		invite('i-soon', { expires_at: at(2 * hour) }),
		invite('i-used', { redeemed_at: at(-hour), redeemed_by: 'u-a' }),
		invite('i-revoked', { revoked_at: at(-2 * hour) }),
		invite('i-old', { expires_at: at(-day) })
	];
	daemon.on('GET', '/invites', () => Response.json({ items: invites, next_cursor: null }));
	daemon.on('GET', '/users', () =>
		Response.json({ items: [{ ...user('u-root', 'root'), role: 'admin' }, user('u-a', 'alice')] })
	);
	daemon.on('GET', '/instances', () =>
		Response.json({
			items: [instance({ id: 'inst-a', name: 'Alpha' }), instance({ id: 'inst-b', name: 'Beta' })],
			next_cursor: null
		})
	);
	daemon.on('GET', '/instances/inst-b/grants', () =>
		Response.json({
			items: [],
			next_cursor: null,
			roles: [{ role: 'viewer', allowed_actions: [] }],
			extra_capabilities: []
		} satisfies GrantPage)
	);
	daemon.on('POST', '/invites', () =>
		Response.json(
			{ token: 'tok', url: 'http://panel/redeem/tok', expires_at: at(7 * day) },
			{ status: 201 }
		)
	);
}

async function open(search = '') {
	app.page.url = new URL(`http://localhost/admin/invites${search}`);
	render(Page);
	await screen.findByRole('group', { name: 'Invite status' });
}

/** The invite cards the history currently lists. */
function rows(): HTMLElement[] {
	const section = screen.getByRole('heading', { name: 'Invite history' }).closest('section')!;
	return [...section.querySelectorAll<HTMLElement>('[data-slot="card"]')];
}

const pick = (name: RegExp) => click(screen.getByRole('button', { name }));

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	serve();
});

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('invite history filters', () => {
	it('lists only active invites by default and counts every status', async () => {
		await open();

		const filters = within(screen.getByRole('group', { name: 'Invite status' }))
			.getAllByRole('button')
			.map((button) => [text(button).trim(), button.getAttribute('aria-pressed')]);
		expect(filters).toEqual([
			['Active 2', 'true'],
			['Redeemed 1', 'false'],
			['Revoked 1', 'false'],
			['Expired 1', 'false'],
			['All 5', 'false']
		]);
		expect(rows()).toHaveLength(2);
		expect(rows().every((row) => within(row).queryByRole('button', { name: /revoke/i }))).toBe(
			true
		);
	});

	it('shows who redeemed an invite and when, with nothing to revoke', async () => {
		await open();
		await pick(/^Redeemed/);

		const [row] = rows();
		expect(rows()).toHaveLength(1);
		expect(text(row)).toContain(`Redeemed by alice on ${shown(invites[2].redeemed_at!)}`);
		expect(within(row).queryByRole('button', { name: /revoke/i })).toBeNull();
	});

	it('shows when an invite was revoked', async () => {
		await open();
		await pick(/^Revoked/);

		expect(rows()).toHaveLength(1);
		expect(text(rows()[0])).toContain(`Revoked on ${shown(invites[3].revoked_at!)}`);
	});

	it('shows when an invite expired', async () => {
		await open();
		await pick(/^Expired/);

		expect(rows()).toHaveLength(1);
		expect(text(rows()[0])).toContain(`Expired on ${shown(invites[4].expires_at)}`);
	});

	it('lists every invite under All', async () => {
		await open();
		await pick(/^All/);
		expect(rows()).toHaveLength(5);
	});

	it('says so when a status has no invites', async () => {
		invites.splice(3, 1);
		await open();
		await pick(/^Revoked/);

		expect(rows()).toHaveLength(0);
		expect(screen.getByText('No revoked invites.')).toBeTruthy();
	});
});

describe('active invite expiry', () => {
	it('shows the relative and absolute expiry, and warns within a day', async () => {
		await open();
		const [far, soon] = rows();

		const farLine = within(far).getByText(/^Expires/);
		expect(text(farLine).trim()).toBe(`Expires in 3 days (${shown(invites[0].expires_at)})`);
		expect(farLine.className).not.toContain('amber');

		const soonLine = within(soon).getByText(/^Expires/);
		expect(text(soonLine).trim()).toMatch(/^Expires in (1|2) hours? \(/);
		expect(soonLine.className).toContain('amber');
	});
});

describe('the ?instance= link', () => {
	const box = (name: string) => screen.getByRole('checkbox', { name }) as HTMLInputElement;
	const selected = () =>
		['Alpha', 'Beta'].filter(
			(name) => (screen.queryByRole('checkbox', { name }) as HTMLInputElement | null)?.checked
		);

	it('preselects that server and issues the invite for it', async () => {
		await open('?instance=inst-b');
		await vi.waitFor(() => expect(selected()).toEqual(['Beta']));
		await vi.waitFor(() =>
			expect(screen.getByRole('button', { name: 'Create invite' })).toHaveProperty(
				'disabled',
				false
			)
		);

		await click(screen.getByRole('button', { name: 'Create invite' }));
		await screen.findByText('Copy this invite now');
		expect(daemon.requests('POST', '/invites')[0].body).toEqual({
			instance_ids: ['inst-b'],
			grant_role: 'viewer',
			grant_perms: []
		});
	});

	it('issues one invite for every server picked', async () => {
		await open('?instance=inst-b');
		await vi.waitFor(() => expect(selected()).toEqual(['Beta']));
		await click(box('Alpha'));
		await vi.waitFor(() =>
			expect(screen.getByRole('button', { name: 'Create invite' })).toHaveProperty(
				'disabled',
				false
			)
		);

		await click(screen.getByRole('button', { name: 'Create invite' }));
		await screen.findByText('Copy this invite now');
		expect(daemon.requests('POST', '/invites')[0].body).toEqual({
			instance_ids: ['inst-b', 'inst-a'],
			grant_role: 'viewer',
			grant_perms: []
		});
	});

	it('ignores a server the caller cannot see', async () => {
		await open('?instance=inst-missing');
		expect(selected()).toEqual([]);
	});

	it('names every server an invite gives access to', async () => {
		await open();
		expect(text(rows()[0])).toContain('Alpha, Beta');
	});

	it('names the access an invite gives in words, not identifiers', async () => {
		await open();
		expect(text(rows()[0])).toContain('Viewer access, and can manage mods');
		expect(text(rows()[0])).not.toContain('mods.manage');
	});
});
