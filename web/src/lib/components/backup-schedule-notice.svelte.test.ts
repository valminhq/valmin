import { render, screen } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { actions, type Instance } from '#lib/api/instances.js';
import type { ChainStep, Schedule } from '#lib/api/schedules.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, envelope, permissions } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import { socket } from '#lib/testing/socket.js';
import BackupScheduleNotice from './backup-schedule-notice.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;
let rows: Schedule[] = [];

function schedule(overrides: Partial<Schedule> = {}): Schedule {
	return {
		id: 'sch-1',
		instance_id: 'inst-a',
		kind: 'backup',
		cron: '00 04 * * *',
		enabled: true,
		last_run_at: null,
		next_run_at: '2026-11-29T04:00:00Z',
		created_by: null,
		created_by_username: null,
		timezone: 'UTC',
		wait_for_empty: true,
		max_deferral_seconds: 7200,
		unknown_players: 'wait',
		deferred_since: null,
		deferred_until: null,
		upcoming_runs: [],
		steps: null,
		apply: null,
		...overrides
	};
}

const chain = (...types: ChainStep['type'][]) =>
	schedule({ kind: 'chain', steps: types.map((type) => ({ type })) });

const instance: Pick<Instance, 'id' | 'backup_on_restart' | 'test_of'> = {
	id: 'inst-a',
	backup_on_restart: false
};
const notice = () => screen.queryByText('No automatic backups');
const loaded = () => vi.waitFor(() => expect(daemon.requests('GET', '/schedules')).toHaveLength(1));

beforeEach(() => {
	rows = [];
	daemon = new FakeDaemon();
	daemon.install();
	daemon.on('GET', '/schedules', () => Response.json({ items: rows, next_cursor: null }));
	session.permissions = permissions('inst-a', [actions.backupsCreate]);
});

afterEach(() => {
	session.permissions = null;
	socket.reset();
	vi.unstubAllGlobals();
});

describe('the backup schedule notice', () => {
	it('says so when no schedule backs the server up', async () => {
		rows = [schedule({ kind: 'restart' }), schedule({ instance_id: 'inst-b' })];
		render(BackupScheduleNotice, { instance });

		expect(await screen.findByText('No automatic backups')).toBeTruthy();
		expect(screen.getByRole('link', { name: 'Maintenance' }).getAttribute('href')).toBe(
			'/instances/inst-a/maintenance'
		);
	});

	it.each([
		['a backup schedule', [schedule()], false],
		['a sequence with a backup step', [chain('stop', 'backup', 'start')], false],
		['a restart, backing up on restarts', [schedule({ kind: 'restart' })], true],
		['a sequence that stops, backing up on restarts', [chain('command', 'stop', 'start')], true]
	])('stays away with %s', async (_name, schedules, onRestart) => {
		rows = schedules;
		render(BackupScheduleNotice, { instance: { ...instance, backup_on_restart: onRestart } });
		await loaded();

		expect(notice()).toBeNull();
	});

	it('counts a paused backup schedule as none', async () => {
		rows = [schedule({ enabled: false })];
		render(BackupScheduleNotice, { instance });

		expect(await screen.findByText('No automatic backups')).toBeTruthy();
	});

	it.each([
		['to someone who cannot back the server up', [], instance],
		['on a test copy', [actions.backupsCreate], { ...instance, test_of: 'inst-src' }]
	])('says nothing and reads nothing %s', async (_name, allowed, inst) => {
		session.permissions = permissions('inst-a', allowed);
		render(BackupScheduleNotice, { instance: inst });
		await new Promise((resolve) => setTimeout(resolve, 20));

		expect(daemon.requests('GET', '/schedules')).toHaveLength(0);
		expect(notice()).toBeNull();
	});

	it('adds the daily backup and goes away', async () => {
		daemon.on('POST', '/schedules', (request) => {
			rows = [schedule()];
			return Response.json({ ...schedule(), ...(request.body as object) }, { status: 201 });
		});
		render(BackupScheduleNotice, { instance });
		await click(await screen.findByRole('button', { name: 'Back up every day at 04:00' }));

		await vi.waitFor(() => expect(notice()).toBeNull());
		expect(daemon.requests('POST', '/schedules')[0].body).toMatchObject({
			instance_id: 'inst-a',
			kind: 'backup',
			cron: '00 04 * * *',
			wait_for_empty: true
		});
	});

	it('judges the server it shows, not a late reply about the last one', async () => {
		let releaseFirst = () => {};
		const first = new Promise<void>((resolve) => (releaseFirst = resolve));
		let reads = 0;
		daemon.on('GET', '/schedules', async () => {
			// The first read, for inst-a, answers after the read for inst-b.
			if (++reads === 1) await first;
			return Response.json({ items: [schedule({ instance_id: 'inst-b' })], next_cursor: null });
		});
		const allowed = permissions('inst-a', [actions.backupsCreate]);
		allowed.instances.push({ instance_id: 'inst-b', allowed_actions: [actions.backupsCreate] });
		session.permissions = allowed;
		const { rerender } = render(BackupScheduleNotice, { instance });
		await vi.waitFor(() => expect(reads).toBe(1));
		await rerender({ instance: { ...instance, id: 'inst-b' } });
		await vi.waitFor(() => expect(reads).toBe(2));
		releaseFirst();
		await new Promise((resolve) => setTimeout(resolve, 20));

		expect(notice()).toBeNull();
	});

	it('keeps the notice and says why when the schedule is refused', async () => {
		daemon.on('POST', '/schedules', () =>
			envelope(409, 'invalid_state', 'This server cannot take a schedule right now.')
		);
		render(BackupScheduleNotice, { instance });
		await click(await screen.findByRole('button', { name: 'Back up every day at 04:00' }));

		expect(await screen.findByText('This server cannot take a schedule right now.')).toBeTruthy();
		expect(notice()).toBeTruthy();
	});
});
