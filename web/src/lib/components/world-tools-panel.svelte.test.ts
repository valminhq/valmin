import { render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type Instance } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, instance, job, permissions } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import WorldToolsPanel from './world-tools-panel.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const capsPath = '/instances/inst-a/capabilities';
let daemon: FakeDaemon;

function capabilities(tools: { upgrade_world: boolean; fresh_world: boolean }, rcon = true) {
	daemon.on('GET', capsPath, () =>
		Response.json({
			command_channel: rcon ? 'rcon' : 'none',
			detected: true,
			allowed_commands: [],
			allowed_actions: [],
			world_tools: tools,
			packages: {
				rcon: 'Tristan-ValheimRcon',
				upgrade_world: 'JereKuusela-Upgrade_World',
				fresh_world: 'sighsorry-FreshWorld'
			}
		})
	);
}

async function open(
	row: Partial<Instance> = {},
	held: string[] = [actions.view, actions.worldTools]
) {
	session.permissions = permissions('inst-a', held);
	render(WorldToolsPanel, { instance: instance(row) });
	if (held.includes(actions.worldTools)) {
		await vi.waitFor(() => expect(daemon.requests('GET', capsPath)).toHaveLength(1));
	}
}

const button = (name: string) => screen.getByRole('button', { name }) as HTMLButtonElement;

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
});

afterEach(() => {
	socket.reset();
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the world tools panel', () => {
	it('is not shown to someone who may not run world tools', async () => {
		await open({}, [actions.view, actions.backupsRestore]);

		expect(screen.queryByText('World tools')).toBeNull();
		expect(daemon.requests('GET', capsPath)).toHaveLength(0);
	});

	it('shows only an install link for a tool whose mod is missing', async () => {
		capabilities({ upgrade_world: false, fresh_world: true });
		await open();

		await vi.waitFor(() =>
			expect(screen.getByText(/Install JereKuusela-Upgrade_World/)).toBeTruthy()
		);
		expect(screen.queryByRole('button', { name: 'Clean world' })).toBeNull();
		expect(button('Run FreshWorld').disabled).toBe(false);
		const link = screen.getByRole('link', { name: 'Find it in mods' }) as HTMLAnchorElement;
		expect(link.getAttribute('href')).toContain('/instances/inst-a/mods?q=Upgrade_World');
	});

	it('asks for the RCON mod when it is missing', async () => {
		capabilities({ upgrade_world: true, fresh_world: true }, false);
		await open();

		await vi.waitFor(() =>
			expect(screen.getAllByText(/Install Tristan-ValheimRcon/)).toHaveLength(2)
		);
		expect(screen.queryByRole('button', { name: 'Run FreshWorld' })).toBeNull();
	});

	it('asks for the server to be stopped first', async () => {
		capabilities({ upgrade_world: true, fresh_world: true });
		await open({ state: 'running' });

		await vi.waitFor(() => expect(screen.getAllByText(/Stop the server first/)).toHaveLength(2));
		expect(button('Clean world').disabled).toBe(true);
	});

	it('runs a world clean once confirmed', async () => {
		capabilities({ upgrade_world: true, fresh_world: false });
		daemon.on('POST', '/instances/inst-a/world-tools', () =>
			Response.json(job({ job_id: 'job-1', kind: 'world_tool', status: 'queued' }), {
				status: 202
			})
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'world_tool' })));
		await open();

		await vi.waitFor(() => expect(button('Clean world').disabled).toBe(false));
		await click(button('Clean world'));
		await screen.findByRole('dialog');
		expect(screen.queryByLabelText(/to confirm/)).toBeNull();
		await click(button('Clean the world'));

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/world-tools')).toHaveLength(1)
		);
		expect(daemon.requests('POST', '/instances/inst-a/world-tools')[0].body).toEqual({
			tool: 'upgrade_world',
			action: 'world_clean'
		});
	});

	it('cannot run a tool again before the daemon answers', async () => {
		capabilities({ upgrade_world: true, fresh_world: false });
		let answer = () => {};
		const answered = new Promise<void>((resolve) => (answer = resolve));
		daemon.on('POST', '/instances/inst-a/world-tools', async () => {
			await answered;
			return Response.json(job({ kind: 'world_tool', status: 'queued' }), { status: 202 });
		});
		await open();
		await vi.waitFor(() => expect(button('Clean world').disabled).toBe(false));
		await click(button('Clean world'));
		await click(await screen.findByRole('button', { name: 'Clean the world' }));
		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/world-tools')).toHaveLength(1)
		);

		expect(button('Clean world').disabled).toBe(true);
		answer();
	});

	it('stops a running server first for a member who may stop it', async () => {
		capabilities({ upgrade_world: true, fresh_world: false });
		daemon.on('POST', '/instances/inst-a/world-tools', () =>
			Response.json(job({ job_id: 'job-1', kind: 'world_tool', status: 'queued' }), {
				status: 202
			})
		);
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ kind: 'world_tool' })));
		await open({ state: 'running' }, [actions.view, actions.worldTools, actions.stop]);

		await vi.waitFor(() => expect(button('Clean world').disabled).toBe(false));
		expect(screen.queryByText(/Stop the server first/)).toBeNull();
		await click(button('Clean world'));
		expect((await screen.findByRole('dialog')).textContent).toContain(
			'Connected players are disconnected'
		);
		await screen.findByRole('dialog');
		expect(screen.queryByLabelText(/to confirm/)).toBeNull();
		await click(button('Clean the world'));

		await vi.waitFor(() =>
			expect(daemon.requests('POST', '/instances/inst-a/world-tools')[0]?.body).toEqual({
				tool: 'upgrade_world',
				action: 'world_clean',
				stop: true
			})
		);
	});
});
