import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type Instance, type UpdateStatus } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, instance, job, permissions } from '#lib/testing/daemon.js';
import { click, text } from '#lib/testing/interact.js';
import UpdateNotice from './update-notice.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;

function status(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
	return {
		installed_build_id: '21981590',
		public_build_id: '22110001',
		branch: 'public',
		branch_build_id: '22110001',
		observed_at: '2026-09-24T08:00:00Z',
		update_available: true,
		...overrides
	};
}

async function open(held: string[], answer: UpdateStatus, row: Instance = instance()) {
	daemon.on('GET', '/instances/inst-a/update-status', () => Response.json(answer));
	session.permissions = permissions('inst-a', held);
	render(UpdateNotice, { instance: row });
	await vi.waitFor(() =>
		expect(daemon.requests('GET', '/instances/inst-a/update-status')).toHaveLength(1)
	);
}

const updates = () => daemon.requests('POST', '/instances/inst-a/update');

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	daemon.on('POST', '/instances/inst-a/update', () => Response.json(job(), { status: 202 }));
	daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
});

afterEach(() => {
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the update notice', () => {
	// Before the status arrives nothing is known, so no "unchecked" notice may flash and vanish.
	it('draws nothing until the status has been read', async () => {
		let answer!: (r: Response) => void;
		daemon.on(
			'GET',
			'/instances/inst-a/update-status',
			() => new Promise<Response>((resolve) => (answer = resolve))
		);
		session.permissions = permissions('inst-a', [actions.view, actions.gameUpdate]);
		render(UpdateNotice, { instance: instance() });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/instances/inst-a/update-status')).toHaveLength(1)
		);

		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.queryByRole('button', { name: 'Update the game' })).toBeNull();

		answer(Response.json(status({ update_available: false })));
		expect(await screen.findByText(/is the current public build\./)).toBeTruthy();
	});

	// The test on a copy reads the daemon when it mounts, so the status arriving must not
	// rebuild it, and it comes before the update it tests.
	it('builds the test on a copy once, and puts it before the update button', async () => {
		let answer!: (r: Response) => void;
		daemon.on(
			'GET',
			'/instances/inst-a/update-status',
			() => new Promise<Response>((resolve) => (answer = resolve))
		);
		let mounts = 0;
		const test = createRawSnippet(() => ({
			render: () => '<p data-testid="copy-test">copy test</p>',
			setup: () => void mounts++
		}));
		session.permissions = permissions('inst-a', [actions.view, actions.gameUpdate]);
		render(UpdateNotice, { instance: instance({ modded: true }), test });
		await vi.waitFor(() => expect(mounts).toBe(1));

		answer(Response.json(status()));
		const update = await screen.findByRole('button', { name: 'Update the game' });
		expect(mounts).toBe(1);
		const slot = screen.getByTestId('copy-test');
		expect(slot.compareDocumentPosition(update) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(text(screen.getByTestId('modded-notice'))).toContain('Test it on a copy first.');
	});

	// An available update is a property of the server, stated beside it.
	it('names both builds when a newer one is available', async () => {
		await open([actions.view], status());

		expect(await screen.findByText('A newer game build is available')).toBeTruthy();
		expect(text(screen.getByRole('region'))).toContain('This server runs build 21981590');
		expect(text(screen.getByRole('region'))).toContain('the public branch is on 22110001');
	});

	// Being on the current build is a fact about the server, not something to decide.
	it('states the current build quietly when nothing is outstanding', async () => {
		await open([actions.view, actions.gameUpdate], status({ update_available: false }));

		expect(await screen.findByText(/is the current public build\./)).toBeTruthy();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Reinstall' })).toBeTruthy();
	});

	it("compares with the server's own branch and tells players to match it", async () => {
		await open(
			[actions.view, actions.gameUpdate],
			status({ branch: 'default_old', branch_build_id: '20460518' }),
			instance({ game_branch: 'default_old' })
		);
		const alert = await screen.findByRole('region');
		expect(text(alert)).toContain('the default_old branch is on 20460518');
		expect(text(alert)).toContain('Players need the same branch');
	});

	it('offers an update for a password branch whose builds Steam does not list', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			status({ branch: 'public-test', branch_build_id: null, update_available: null }),
			instance({ game_branch: 'public-test' })
		);
		expect(await screen.findByText(/Steam does not list this branch's builds/)).toBeTruthy();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Update' })).toBeTruthy();
	});

	it('says no check has run rather than that the server is current', async () => {
		await open(
			[actions.view],
			status({ public_build_id: null, observed_at: null, update_available: null })
		);
		expect(await screen.findByText(/No update check has completed yet\./)).toBeTruthy();
	});

	it('calls the build unknown, not current, when the server reports none installed', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			status({ installed_build_id: null, update_available: null })
		);

		expect(await screen.findByText(/game build is unknown/)).toBeTruthy();
		expect(screen.queryByText(/current public build/)).toBeNull();
		expect(screen.queryByText(/No update check has completed yet/)).toBeNull();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Update' })).toBeTruthy();
	});

	it('shows nothing to a member who cannot update a server that is current', async () => {
		await open([actions.view], status({ update_available: false }));
		await vi.waitFor(() => expect(screen.queryByRole('region')).toBeNull());
		expect(screen.queryByText(/current public build/)).toBeNull();
		expect(screen.queryByRole('button')).toBeNull();
	});

	// A new build can break every mod, so a modded server is told and left to its
	// operator — and the update tells the daemon the operator answered for the mods.
	it('warns a modded server and sends the operator’s answer for its mods', async () => {
		await open([actions.view, actions.gameUpdate], status(), instance({ modded: true }));

		expect(await screen.findByTestId('modded-notice')).toBeTruthy();
		expect(text(screen.getByTestId('modded-notice'))).toContain(
			'A new build can break a mod, and the panel cannot check which.'
		);
		await click(screen.getByRole('button', { name: 'Update the game' }));
		const dialog = await screen.findByRole('dialog');
		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a' }
		});
		await click(within(dialog).getByRole('button', { name: 'Update' }));

		await vi.waitFor(() => expect(updates()).toHaveLength(1));
		expect(updates()[0].body).toEqual({ confirm_modded: true });
	});

	// Instance.update is never grantable, and the control renders from it.
	it('offers the update only to a holder of instance.update', async () => {
		await open([actions.view, actions.settings], status());
		await screen.findByText('A newer game build is available');
		expect(screen.queryByRole('button', { name: 'Update the game' })).toBeNull();
	});

	// The update replaces the server tree, so it is confirmed, needs a stopped
	// server, and leaves the server stopped afterwards.
	it('refuses a running server, and says why', async () => {
		await open([actions.view, actions.gameUpdate], status(), instance({ state: 'running' }));

		const button = (await screen.findByRole('button', {
			name: 'Update the game'
		})) as HTMLButtonElement;
		expect(button.disabled).toBe(true);
		expect(screen.getByText('Stop this server to update it.')).toBeTruthy();
	});

	it('stops, updates and starts a running server for a member who may stop it', async () => {
		await open(
			[actions.view, actions.gameUpdate, actions.stop, actions.start],
			status(),
			instance({ state: 'running' })
		);

		await click(await screen.findByRole('button', { name: 'Stop and update' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('Connected players are disconnected');
		expect(text(dialog)).not.toContain('stays stopped afterwards');
		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: 'inst-a' }
		});
		await click(within(dialog).getByRole('button', { name: 'Stop and update' }));

		await vi.waitFor(() => expect(updates()).toHaveLength(1));
		expect(updates()[0].body).toEqual({ confirm_modded: false, stop: true, start: true });
	});

	it('sends nothing until the confirmation that says the server stays stopped', async () => {
		await open([actions.view, actions.gameUpdate], status());

		await click(await screen.findByRole('button', { name: 'Update the game' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('This server stays stopped afterwards');
		expect(text(dialog)).toContain('build 22110001');
		await click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(updates()).toHaveLength(0);
	});
});
