import { describe, expect, it } from 'vitest';
import { envelope } from '#lib/testing/daemon.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { AutoBackupChoice } from './auto-backup-choice.svelte';

const daemon = useDaemon();

describe('the backups a new server starts with', () => {
	it('starts on, at 04:00, keeping 7 with a backup on restart, and unchanged', () => {
		const backup = new AutoBackupChoice();
		expect([backup.ready, backup.changed]).toEqual([true, false]);
		expect(backup.retention()).toEqual({ backup_keep_cold: 7, backup_on_restart: true });
	});

	it.each<[string, Partial<AutoBackupChoice>, boolean]>([
		['a half-typed time', { atTime: '4:' }, false],
		['a keep count left blank', { keep: null }, false],
		['a negative keep count', { keep: -1 }, false],
		['anything while off', { on: false, atTime: '', keep: null }, true]
	])('is ready to send with %s', (_, values, ready) => {
		const backup = Object.assign(new AutoBackupChoice(), values);
		expect(backup.ready).toBe(ready);
	});

	it.each<[string, Partial<AutoBackupChoice>]>([
		['turned off', { on: false }],
		['another time', { atTime: '05:00' }],
		['another count', { keep: 3 }],
		['no backup on restart', { onRestart: false }]
	])('counts as changed when %s', (_, values) => {
		expect(Object.assign(new AutoBackupChoice(), values).changed).toBe(true);
	});

	it('sends no retention while off or with the keep count blank', () => {
		expect(Object.assign(new AutoBackupChoice(), { on: false }).retention()).toEqual({});
		expect(Object.assign(new AutoBackupChoice(), { keep: null }).retention()).toEqual({});
	});

	it('adds the daily schedule at the chosen time once the server exists', async () => {
		daemon.on('POST', '/schedules', () => Response.json({}, { status: 201 }));
		const backup = Object.assign(new AutoBackupChoice(), { atTime: '05:30' });
		backup.schedule('inst-a');
		await backup.added;

		const [sent] = daemon.requests('POST', '/schedules');
		expect(sent.body).toMatchObject({ instance_id: 'inst-a', kind: 'backup', cron: '30 05 * * *' });
		expect(backup.failure).toBeNull();
	});

	it('keeps a refused schedule as its failure, and adds none while off', async () => {
		daemon.on('POST', '/schedules', () => envelope(403, 'forbidden', 'No.'));
		const backup = new AutoBackupChoice();
		backup.schedule('inst-a');
		await backup.added;
		expect(backup.failure).toBeTruthy();

		const off = Object.assign(new AutoBackupChoice(), { on: false });
		off.schedule('inst-a');
		await off.added;
		expect(daemon.requests('POST', '/schedules')).toHaveLength(1);
	});
});
