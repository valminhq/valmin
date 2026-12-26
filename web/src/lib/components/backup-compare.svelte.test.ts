import { render, screen } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { backup, job, permissions } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import BackupCompare from './backup-compare.svelte';

const daemon = useDaemon();
const jobs = '/instances/inst-a/jobs';

afterEach(() => {
	session.permissions = null;
});

it('lists what ran between two backups, with the steps of an operation inside it, on every page', async () => {
	session.permissions = permissions('inst-a', [actions.view]);
	const rollback = {
		...job({ job_id: 'job-1', kind: 'setup_rollback', status: 'succeeded' }),
		steps: [job({ job_id: 'job-2', kind: 'stop', status: 'succeeded' })]
	};
	daemon.on('GET', jobs, ({ query }) =>
		Response.json(
			query.has('cursor')
				? {
						items: [job({ job_id: 'job-3', kind: 'backup', status: 'succeeded' })],
						next_cursor: null
					}
				: { items: [rollback], next_cursor: 'older' }
		)
	);
	const older = backup({ id: 'older', created_at: '2026-10-10T10:00:00Z' });
	const newer = backup({ id: 'newer', created_at: '2026-10-11T10:00:00Z' });
	render(BackupCompare, {
		instanceId: 'inst-a',
		pair: [older, newer],
		list: [newer, older],
		open: true
	});

	expect(
		await screen.findByRole('list', { name: 'Steps of Setup rollback', hidden: true })
	).toBeTruthy();
	await click(screen.getByRole('button', { name: 'Show older operations' }));
	expect(await screen.findByText('Backup')).toBeTruthy();
	await vi.waitFor(() => expect(daemon.requests('GET', jobs)).toHaveLength(2));
	for (const { query } of daemon.requests('GET', jobs)) {
		expect(query.get('nested')).toBe('true');
		expect([query.get('since'), query.get('until')]).toEqual([older.created_at, newer.created_at]);
	}
});
