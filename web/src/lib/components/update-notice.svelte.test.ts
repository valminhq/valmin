import { fireEvent, render, screen, within } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
	actions,
	type Instance,
	type UpdatePreview,
	type UpdateStatus
} from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { instance, job, permissions, updateStatus } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { socket } from '#lib/testing/socket.js';
import { click, text } from '#lib/testing/interact.js';
import UpdateNotice from './update-notice.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

async function open(held: string[], answer: UpdateStatus, row: Instance = instance()) {
	daemon.on('GET', '/instances/inst-a/update-status', () => Response.json(answer));
	session.permissions = permissions('inst-a', held);
	render(UpdateNotice, { instance: row });
	await vi.waitFor(() =>
		expect(daemon.requests('GET', '/instances/inst-a/update-status')).toHaveLength(1)
	);
}

const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name });

const updates = () => daemon.requests('POST', '/instances/inst-a/update');

beforeEach(() => {
	daemon.on('POST', '/instances/inst-a/update', () => Response.json(job(), { status: 202 }));
	daemon.on('GET', '/jobs/job-1', () => Response.json(job()));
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

		answer(Response.json(updateStatus({ update_available: false })));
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

		answer(Response.json(updateStatus()));
		const update = await screen.findByRole('button', { name: 'Update the game' });
		expect(mounts).toBe(1);
		const slot = screen.getByTestId('copy-test');
		expect(slot.compareDocumentPosition(update) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(text(screen.getByTestId('modded-notice'))).toContain('Test it on a copy first.');
	});

	// An available update is a property of the server, stated beside it.
	it('names both builds when a newer one is available', async () => {
		await open([actions.view], updateStatus());

		expect(await screen.findByText('A newer game build is available')).toBeTruthy();
		expect(text(screen.getByRole('region'))).toContain('This server runs build 21981590');
		expect(text(screen.getByRole('region'))).toContain('the public branch is on build 22110001');
	});

	it('names the game versions once they are known', async () => {
		const versions = { installed_version: '1.0.21', branch_version: '1.0.32' };
		await open([actions.view, actions.gameUpdate], updateStatus(versions));

		expect(text(await screen.findByRole('region'))).toContain(
			'This server runs Valheim 1.0.21 (build 21981590); the public branch is on Valheim 1.0.32 (build 22110001).'
		);
		await click(screen.getByRole('button', { name: 'Update the game' }));
		expect(text(await screen.findByRole('dialog'))).toContain(
			'replaced with Valheim 1.0.32 (build 22110001)'
		);
	});

	// Being on the current build is a fact about the server, not something to decide.
	it('states the current build quietly when nothing is outstanding', async () => {
		await open([actions.view, actions.gameUpdate], updateStatus({ update_available: false }));

		expect(await screen.findByText(/is the current public build\./)).toBeTruthy();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Reinstall' })).toBeTruthy();
	});

	it("compares with the server's own branch and tells players to match it", async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ branch: 'default_old', branch_build_id: '20460518', older_build: true }),
			instance({ game_branch: 'default_old' })
		);
		const alert = await screen.findByRole('region');
		expect(text(alert)).toContain('the default_old branch is on build 20460518');
		expect(text(alert)).toContain('Players need the same branch');
		expect(text(alert)).toContain('may start a new, empty one');
	});

	describe('a skipped build', () => {
		const versions = { installed_version: '1.0.21', branch_version: '1.0.32' };
		const skippedStatus = (overrides: Partial<UpdateStatus> = {}) =>
			updateStatus({ update_available: false, update_skipped: true, ...versions, ...overrides });
		const administrator = [actions.view, actions.gameUpdate];

		it('skips the offered build and draws the test on a copy anew', async () => {
			let answer = updateStatus(versions);
			daemon.on('GET', '/instances/inst-a/update-status', () => Response.json(answer));
			daemon.on('PUT', '/instances/inst-a/update-skip', () => {
				answer = skippedStatus();
				return new Response(null, { status: 204 });
			});
			let mounts = 0;
			const test = createRawSnippet(() => ({
				render: () => '<p>copy test</p>',
				setup: () => void mounts++
			}));
			const onchange = vi.fn();
			session.permissions = permissions('inst-a', administrator);
			render(UpdateNotice, { instance: instance(), test, onchange });

			await click(await screen.findByRole('button', { name: 'Skip this version' }));

			const line = await screen.findByTestId('skipped-build');
			expect(daemon.requests('PUT', '/instances/inst-a/update-skip')[0].body).toEqual({
				build_id: '22110001'
			});
			expect(text(line)).toContain(
				'Valheim 1.0.32 (build 22110001) is skipped until this branch gets another build.'
			);
			expect(text(line)).toContain(
				'Players whose game has already updated may not be able to join.'
			);
			expect(screen.queryByRole('region')).toBeNull();
			expect(screen.queryByRole('button', { name: 'Skip this version' })).toBeNull();
			expect(mounts).toBe(2);
			expect(onchange).toHaveBeenCalledOnce();
			await vi.waitFor(() => expect(document.activeElement).toBe(button('Allow again')));
		});

		it('is offered once it is allowed again', async () => {
			let answer = skippedStatus();
			daemon.on('GET', '/instances/inst-a/update-status', () => Response.json(answer));
			daemon.on('DELETE', '/instances/inst-a/update-skip', () => {
				answer = updateStatus(versions);
				return new Response(null, { status: 204 });
			});
			session.permissions = permissions('inst-a', administrator);
			render(UpdateNotice, { instance: instance() });

			await click(await screen.findByRole('button', { name: 'Allow again' }));

			expect(await screen.findByText('A newer game build is available')).toBeTruthy();
			expect(daemon.requests('DELETE', '/instances/inst-a/update-skip')).toHaveLength(1);
			await vi.waitFor(() => expect(document.activeElement).toBe(button('Skip this version')));
		});

		it('can still be installed, as an update and not a reinstall', async () => {
			await open(administrator, skippedStatus());

			await click(await screen.findByRole('button', { name: 'Update anyway' }));
			const dialog = await screen.findByRole('dialog');
			expect(text(dialog)).toContain('Update inst-a?');
			expect(text(dialog)).toContain('replaced with Valheim 1.0.32 (build 22110001)');
			await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
				target: { value: 'inst-a' }
			});
			await click(within(dialog).getByRole('button', { name: 'Update' }));
			await vi.waitFor(() => expect(updates()).toHaveLength(1));
		});

		it('keeps the button and says why when the skip fails', async () => {
			daemon.on('PUT', '/instances/inst-a/update-skip', () =>
				Response.json(
					{ error: { code: 'internal', message: 'Could not skip it.', request_id: 'r' } },
					{ status: 500 }
				)
			);
			await open(administrator, updateStatus());

			await click(await screen.findByRole('button', { name: 'Skip this version' }));

			expect(await screen.findByText(/Could not skip it\./)).toBeTruthy();
			expect(button('Skip this version').disabled).toBe(false);
		});

		it('is a fact without buttons to someone who cannot update the game', async () => {
			await open([actions.view, actions.modsManage], skippedStatus());

			expect(text(await screen.findByTestId('skipped-build'))).toContain('is skipped until');
			expect(screen.queryAllByRole('button')).toHaveLength(0);
		});

		it('does not send players of a newer game away from an older build', async () => {
			await open(administrator, skippedStatus({ older_build: true }));

			expect(text(await screen.findByTestId('skipped-build'))).not.toContain('able to join');
		});

		it('names no build on a branch whose newest one is not known', async () => {
			await open(
				administrator,
				skippedStatus({
					branch: 'public-test',
					branch_build_id: null,
					update_available: null,
					older_build: null
				})
			);

			expect(text(await screen.findByTestId('skipped-build'))).toContain(
				'the newest build of branch public-test is not known'
			);
			expect(button('Allow again')).toBeTruthy();
		});
	});

	it('offers no skip to someone who cannot update', async () => {
		await open([actions.view], updateStatus());
		await screen.findByRole('region');
		expect(screen.queryByRole('button', { name: 'Skip this version' })).toBeNull();
	});

	it('offers no skip before a check has found a build', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ public_build_id: null, branch_build_id: null, update_available: null })
		);
		expect(await screen.findByRole('button', { name: 'Update the game' })).toBeTruthy();
		expect(screen.queryByRole('button', { name: 'Skip this version' })).toBeNull();
	});

	/** Opens the update confirmation of a stopped server and returns it. */
	async function confirmation(button: string) {
		await click(await screen.findByRole('button', { name: button }));
		return await screen.findByRole('dialog');
	}

	// Going back from a test branch to public is an older build too, so the branch name says
	// nothing about it.
	it('warns before an older build is installed, on the public branch as well', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ branch_build_id: '20460518', older_build: true })
		);
		expect(await screen.findByText('Branch public has an older game build')).toBeTruthy();
		expect(screen.queryByText('Recent game patch notes')).toBeNull();
		expect(screen.queryByText('A newer game build is available')).toBeNull();
		const dialog = await confirmation('Update the game');
		expect(text(within(dialog).getByTestId('older-build'))).toContain(
			'This build is older than the one installed. It may not load the current world'
		);
	});

	it.each(['public', 'default_old'])('gives no warning before a newer %s build', async (branch) => {
		await open([actions.view, actions.gameUpdate], updateStatus({ branch }));
		expect(await screen.findByText('Recent game patch notes')).toBeTruthy();
		const dialog = await confirmation('Update the game');
		expect(within(dialog).queryByTestId('older-build')).toBeNull();
	});

	it('says the installed game cannot read the world, and where the ways out are', async () => {
		await open(
			[actions.view, actions.gameUpdate, actions.backupsList],
			updateStatus({ installed_version: '0.221.12', world_fits_installed: false })
		);

		const alert = await screen.findByRole('alert');
		expect(text(alert)).toContain(
			'Valheim 0.221.12 (build 21981590) would start a new, empty world'
		);
		expect(text(alert)).toContain('Update the game, or restore an older backup from Backups.');
		expect(within(alert).getByRole('link', { name: 'Backups' }).getAttribute('href')).toBe(
			'/instances/inst-a/backups'
		);
		expect(button('Update the game').disabled).toBe(false);
	});

	it('sends to a newer game version when the branch cannot read the world either', async () => {
		const neither = updateStatus({
			installed_version: '0.221.12',
			branch: 'default_old',
			branch_build_id: '21981590',
			branch_version: '0.221.12',
			update_available: false,
			world_fits_installed: false,
			world_fits_branch: false
		});
		await open([actions.view, actions.gameUpdate, actions.backupsList], neither);

		const alert = await screen.findByRole('alert');
		expect(text(alert)).toContain(
			'Choose a newer game version under Settings, then update, or restore an older backup from Backups.'
		);
		expect(within(alert).getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe(
			'/instances/inst-a/settings#game-version'
		);
		expect(button('Reinstall').disabled).toBe(false);
		// The alert has said it, so the button does not repeat it.
		expect(screen.queryByText(/^Valheim 0\.221\.12 .* cannot read this server's world/)).toBeNull();
	});

	it('offers no settings to someone who cannot change the game version', async () => {
		await open(
			[actions.view, actions.backupsList],
			updateStatus({ world_fits_installed: false, world_fits_branch: false })
		);

		const alert = await screen.findByRole('alert');
		expect(text(alert)).toContain(
			'Ask an administrator to install a newer game version, or restore an older backup from Backups.'
		);
		expect(within(alert).queryByRole('link', { name: 'Settings' })).toBeNull();
	});

	it.each([true, null])('says nothing of the world when the game reads it: %s', async (fits) => {
		await open([actions.view, actions.gameUpdate], updateStatus({ world_fits_installed: fits }));

		await screen.findByRole('button', { name: 'Update the game' });
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('asks an administrator to confirm a build that cannot read the world', async () => {
		await open(
			[actions.view, actions.gameUpdate, actions.stop, actions.start],
			updateStatus({
				older_build: true,
				installed_version: '1.0.32',
				branch_version: '0.221.12',
				world_fits_installed: true,
				world_fits_branch: false
			}),
			instance({ state: 'running' })
		);
		const warning =
			"Valheim 0.221.12 (build 22110001) cannot read this server's world and would start a new, empty one.";
		expect(await screen.findByText(warning)).toBeTruthy();
		expect(screen.queryByText(/An older build may not load/)).toBeNull();

		await click(button('Stop and update'));
		const dialog = await screen.findByRole('dialog');
		const told = text(within(dialog).getByTestId('unreadable-build'));
		expect(told).toContain(warning);
		expect(told).toContain('Valheim 1.0.32 (build 21981590), which is installed now, reads it.');
		expect(within(dialog).queryByTestId('older-build')).toBeNull();
		expect(within(dialog).queryByRole('switch')).toBeNull();
		expect(text(dialog)).toContain('This server stays stopped afterwards');
		expect(updates()).toHaveLength(0);

		await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
			target: { value: instance().name }
		});
		await click(within(dialog).getByRole('button', { name: 'Stop and update' }));
		await vi.waitFor(() => expect(updates()).toHaveLength(1));
		expect(updates()[0].body).toEqual({
			confirm_modded: false,
			stop: true,
			start: false,
			allow_new_world: true
		});
	});

	it.each(['the request', 'the job', 'the job, seen live,'])(
		'offers the confirmation once %s was refused for a build Steam does not list',
		async (refusedBy) => {
			const tooNew = { code: 'world_too_new', message: 'Cannot read it.', request_id: 'r' };
			daemon.on('POST', '/instances/inst-a/update', () =>
				refusedBy === 'the request'
					? Response.json({ error: tooNew }, { status: 409 })
					: Response.json(job(), { status: 202 })
			);
			let ended = refusedBy === 'the job';
			daemon.on('GET', '/jobs/job-1', () =>
				Response.json(
					ended
						? job({ status: 'failed', error_code: 'world_too_new', error: 'Cannot read it.' })
						: job({ status: 'running' })
				)
			);
			await open(
				[actions.view, actions.gameUpdate],
				updateStatus({ branch: 'closed', branch_build_id: null, world_fits_branch: null })
			);
			const refused =
				"The latest build of branch closed cannot read this server's world and would start a new, empty one.";
			for (const consent of [undefined, true]) {
				if (consent) await screen.findByText(refused);
				const update = await screen.findByRole('button', { name: /^Update/ });
				await vi.waitFor(() => expect((update as HTMLButtonElement).disabled).toBe(false));
				await click(update);
				const dialog = await screen.findByRole('dialog');
				expect(within(dialog).queryByTestId('unreadable-build') !== null).toBe(consent === true);
				await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
					target: { value: instance().name }
				});
				const before = updates().length;
				await click(within(dialog).getByRole('button', { name: /^Update/ }));
				await vi.waitFor(() => expect(updates()).toHaveLength(before + 1));
				const sent = updates()[before].body;
				expect(sent).toEqual({ confirm_modded: false, ...(consent && { allow_new_world: true }) });
				if (refusedBy === 'the job, seen live,' && !consent) {
					await screen.findByText(/^running/);
					ended = true;
					socket.push({
						type: 'job',
						id: 'job-1',
						kind: 'game_update',
						status: 'failed',
						progress: 0,
						message: ''
					});
				}
				await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
			}
		}
	);

	it('blames no build it has not compared, and drops the refusal with the branch', async () => {
		daemon.on('POST', '/instances/inst-a/update', () =>
			Response.json(job({ job_id: `job-${updates().length}` }), { status: 202 })
		);
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(
				job({ status: 'failed', error_code: 'world_too_new', error: 'Cannot read it.' })
			)
		);
		await open([actions.view, actions.gameUpdate], updateStatus({ world_fits_branch: null }));
		const update = async () => {
			await click(await screen.findByRole('button', { name: 'Update the game' }));
			const dialog = await screen.findByRole('dialog');
			await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
				target: { value: instance().name }
			});
			await click(within(dialog).getByRole('button', { name: 'Update' }));
			await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		};
		await update();
		const refused = /^The latest build of branch public cannot read this server's world/;
		expect(await screen.findByText(refused)).toBeTruthy();

		daemon.on('GET', '/instances/inst-a/update-status', () =>
			Response.json(updateStatus({ branch: 'other', world_fits_branch: null }))
		);
		for (const jobId of ['job-2', 'job-3']) {
			daemon.on('GET', `/jobs/${jobId}`, () =>
				Response.json(job({ job_id: jobId, status: 'succeeded' }))
			);
		}
		await update();
		await vi.waitFor(() =>
			expect(screen.queryByText(/cannot read this server's world/)).toBeNull()
		);
		await update();
		await vi.waitFor(() => expect(updates()).toHaveLength(3));
		expect(updates().map((sent) => sent.body)).toEqual([
			{ confirm_modded: false },
			{ confirm_modded: false, allow_new_world: true },
			{ confirm_modded: false }
		]);
	});

	it.each([true, null])(
		'confirms nothing about the world when the build reads it: %s',
		async (fits) => {
			await open([actions.view, actions.gameUpdate], updateStatus({ world_fits_branch: fits }));
			await click(await screen.findByRole('button', { name: 'Update the game' }));
			const dialog = await screen.findByRole('dialog');
			expect(within(dialog).queryByTestId('unreadable-build')).toBeNull();
			await fireEvent.input(within(dialog).getByLabelText(/to confirm/), {
				target: { value: instance().name }
			});
			await click(within(dialog).getByRole('button', { name: 'Update' }));
			await vi.waitFor(() => expect(updates()).toHaveLength(1));
			expect(updates()[0].body).toEqual({ confirm_modded: false });
		}
	);

	it('does not warn about an older build that is known to read the world', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ older_build: true, world_fits_branch: true })
		);

		await click(await screen.findByRole('button', { name: 'Update the game' }));
		await screen.findByRole('dialog');
		expect(screen.queryByText(/An older build may not load/)).toBeNull();
		expect(screen.queryByTestId('older-build')).toBeNull();
	});

	it('warns that a password branch may hold an older build', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({
				branch: 'public-test',
				branch_build_id: null,
				update_available: null,
				older_build: null
			}),
			instance({ game_branch: 'public-test' })
		);
		const dialog = await confirmation('Update');
		expect(text(within(dialog).getByTestId('older-build'))).toContain(
			'Valmin cannot tell whether this build is older'
		);
	});

	it('offers an update for a password branch whose builds Steam does not list', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ branch: 'public-test', branch_build_id: null, update_available: null }),
			instance({ game_branch: 'public-test' })
		);
		expect(await screen.findByText(/Steam does not list this branch's builds/)).toBeTruthy();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Update' })).toBeTruthy();
	});

	it('says no check has run rather than that the server is current', async () => {
		await open(
			[actions.view],
			updateStatus({ public_build_id: null, observed_at: null, update_available: null })
		);
		expect(await screen.findByText(/No update check has completed yet\./)).toBeTruthy();
	});

	it('calls the build unknown, not current, when the server reports none installed', async () => {
		await open(
			[actions.view, actions.gameUpdate],
			updateStatus({ installed_build_id: null, update_available: null })
		);

		expect(await screen.findByText(/game build is unknown/)).toBeTruthy();
		expect(screen.queryByText(/current public build/)).toBeNull();
		expect(screen.queryByText(/No update check has completed yet/)).toBeNull();
		expect(screen.queryByRole('region')).toBeNull();
		expect(screen.getByRole('button', { name: 'Update' })).toBeTruthy();
	});

	it('shows nothing to a member who cannot update a server that is current', async () => {
		await open([actions.view], updateStatus({ update_available: false }));
		await vi.waitFor(() => expect(screen.queryByRole('region')).toBeNull());
		expect(screen.queryByText(/current public build/)).toBeNull();
		expect(screen.queryByRole('button')).toBeNull();
	});

	// A new build can break every mod, so a modded server is told and left to its
	// operator — and the update tells the daemon the operator answered for the mods.
	it('warns a modded server and sends the operator’s answer for its mods', async () => {
		await open([actions.view, actions.gameUpdate], updateStatus(), instance({ modded: true }));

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
		await open([actions.view, actions.settings], updateStatus());
		await screen.findByText('A newer game build is available');
		expect(screen.queryByRole('button', { name: 'Update the game' })).toBeNull();
	});

	// The update replaces the server tree, so it is confirmed, needs a stopped
	// server, and leaves the server stopped afterwards.
	it('refuses a running server, and says why', async () => {
		await open([actions.view, actions.gameUpdate], updateStatus(), instance({ state: 'running' }));

		const button = (await screen.findByRole('button', {
			name: 'Update the game'
		})) as HTMLButtonElement;
		expect(button.disabled).toBe(true);
		expect(screen.getByText('Stop this server to update it.')).toBeTruthy();
	});

	it('stops, updates and starts a running server for a member who may stop it', async () => {
		await open(
			[actions.view, actions.gameUpdate, actions.stop, actions.start],
			updateStatus(),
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

	describe('the files somebody added', () => {
		/** Opens the confirmation of a server whose preview answers respond. */
		async function confirm(respond: () => Response) {
			daemon.on('GET', '/instances/inst-a/update-preview', respond);
			await open([actions.view, actions.gameUpdate], updateStatus());
			expect(daemon.requests('GET', '/instances/inst-a/update-preview')).toHaveLength(0);
			await click(await screen.findByRole('button', { name: 'Update the game' }));
			return screen.findByRole('dialog');
		}
		const answer = (overrides: Partial<UpdatePreview>) => () =>
			Response.json({ kept: [], removed: [], removed_known: true, ...overrides });

		it('are summed up, with the paths folded away', async () => {
			const dialog = await confirm(
				answer({
					kept: [
						{ kind: 'mod', name: 'Arena', file_count: 7, files: ['BepInEx/plugins/Arena/0.dll'] }
					],
					removed: [{ kind: 'other', name: 'start.sh', file_count: 1, files: ['start.sh'] }]
				})
			);
			const added = await within(dialog).findByTestId('added-files');
			expect(text(added)).toContain('Kept: 1 mod you added (Arena).');
			expect(text(added)).toContain('Removed: 1 other file. Copy them somewhere else first.');
			expect(text(added.querySelector('details'))).toContain('BepInEx/plugins/Arena/0.dll, …');
			expect(added.querySelector('details')?.open).toBe(false);
			expect(text(added)).not.toContain('no longer in the cache');
		});

		it('are not mentioned when there are none', async () => {
			const dialog = await confirm(answer({}));
			await vi.waitFor(() =>
				expect(daemon.requests('GET', '/instances/inst-a/update-preview')).toHaveLength(1)
			);
			expect(within(dialog).queryByTestId('added-files')).toBeNull();
			expect(text(dialog)).not.toContain('outside the mods folder');
		});

		it('are warned about when the panel cannot tell them apart', async () => {
			const dialog = await confirm(answer({ removed_known: false }));
			expect(text(await within(dialog).findByTestId('added-files'))).toContain(
				'The panel cannot list them'
			);
			expect(within(dialog).queryByText('Show files')).toBeNull();
		});

		it('are warned about when the list cannot be read', async () => {
			const dialog = await confirm(() => new Response(null, { status: 500 }));
			expect(await within(dialog).findByText(/They could not be listed/)).toBeTruthy();
		});
	});

	describe('what the update saves first', () => {
		/** Opens the confirmation of row and returns it once the preview is in. */
		async function confirm(known: boolean, row: Partial<Instance>, status: Partial<UpdateStatus>) {
			daemon.on('GET', '/instances/inst-a/update-preview', () =>
				Response.json({ kept: [], removed: [], removed_known: known })
			);
			await open([actions.view, actions.gameUpdate], updateStatus(status), instance(row));
			await click(await screen.findByRole('button', { name: /^(Update the game|Reinstall)$/ }));
			const dialog = await screen.findByRole('dialog');
			await vi.waitFor(() =>
				expect(daemon.requests('GET', '/instances/inst-a/update-preview')).toHaveLength(1)
			);
			return dialog;
		}
		const version = { installed_version: '1.0.21' };
		const lost = 'Valmin has no copy of the game this server runs.';

		it('names the old game while the panel keeps a copy of it', async () => {
			const dialog = await confirm(true, { modded: true }, version);
			await vi.waitFor(() =>
				expect(text(dialog)).toContain(
					'Saved first: the world, your mods and settings, and game 1.0.21. ' +
						'Valmin cannot put the old game back by itself yet.'
				)
			);
			expect(text(dialog)).not.toContain(lost);
		});

		it('does not promise a game this server keeps none of', async () => {
			const dialog = await confirm(true, { game_builds_kept: 0 }, version);
			await vi.waitFor(() =>
				expect(text(dialog)).toContain('Saved first: the world and your settings.')
			);
		});

		it('warns when the old game is the last copy', async () => {
			const dialog = await confirm(false, {}, version);
			expect(text(await within(dialog).findByTestId('last-copy'))).toContain(lost);
			expect(text(dialog)).not.toContain('the old game back');
			expect(text(dialog)).toContain('Saved first: the world and your settings.');
		});

		it('promises no version of a test copy, which saves none', async () => {
			const dialog = await confirm(false, { modded: true, test_of: 'inst-b' }, version);
			await vi.waitFor(() => expect(text(dialog)).toContain('The panel cannot list them'));
			expect(text(dialog)).toContain('Saved first: the world.');
			expect(text(dialog)).not.toContain(lost);
			expect(document.body.textContent).toContain('The world is saved first');
			expect(document.body.textContent).not.toContain('mods and settings are saved');
		});

		it('says nothing of an old game when it reinstalls the same one', async () => {
			const dialog = await confirm(
				false,
				{},
				{
					...version,
					update_available: false,
					branch_build_id: '21981590',
					installed_build_id: '21981590'
				}
			);
			await vi.waitFor(() => expect(text(dialog)).toContain('The panel cannot list them'));
			expect(text(dialog)).not.toContain(lost);
			expect(text(dialog)).not.toContain('the old game back');
		});
	});

	it('sends nothing until the confirmation that says the server stays stopped', async () => {
		await open([actions.view, actions.gameUpdate], updateStatus());

		await click(await screen.findByRole('button', { name: 'Update the game' }));
		const dialog = await screen.findByRole('dialog');
		expect(text(dialog)).toContain('This server stays stopped afterwards');
		expect(text(dialog)).toContain('build 22110001');
		await click(within(dialog).getByRole('button', { name: 'Cancel' }));
		expect(updates()).toHaveLength(0);
	});
});
