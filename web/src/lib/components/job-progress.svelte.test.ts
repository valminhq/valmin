import { render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import { job } from '#lib/testing/daemon.js';
import { flush } from '#lib/testing/interact.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import { socket } from '#lib/testing/socket.js';
import JobProgress from './job-progress.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

const done = {
	type: 'job' as const,
	id: 'job-1',
	kind: 'backup',
	status: 'succeeded',
	progress: 100,
	message: 'Done'
};

// A job can be reported finished twice: the row read and the socket event can both carry the
// terminal status. Whatever the screen does on completion — re-read, navigate, submit the next
// step — must happen once.
describe('job progress', () => {
	it('reports completion once, however many times the job is seen finished', async () => {
		daemon.on('GET', '/jobs/job-1', () => Response.json(job({ status: 'succeeded' })));
		const onfinish = vi.fn();
		render(JobProgress, { jobId: 'job-1', onfinish });

		await vi.waitFor(() => expect(onfinish).toHaveBeenCalledTimes(1));
		socket.push(done);
		socket.push({ ...done, message: 'Done again' });
		await vi.waitFor(() => expect(daemon.requests('GET', '/jobs/job-1')).toHaveLength(3));
		await flush();
		expect(onfinish).toHaveBeenCalledTimes(1);
	});

	it('renders the job the daemon reports, error included', async () => {
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ status: 'failed', message: 'Stopped', error: 'Disk full.' }))
		);
		render(JobProgress, { jobId: 'job-1' });

		expect(await screen.findByText('Disk full.')).toBeTruthy();
	});

	// A bar left at 100% on a finished job reads as a task still showing, until the page is left.
	it('draws the bar while the job runs and drops it once the job is finished', async () => {
		daemon.on('GET', '/jobs/job-1', () =>
			Response.json(job({ status: 'running', progress: 40, message: 'Copying' }))
		);
		render(JobProgress, { jobId: 'job-1' });
		await screen.findByText(/Copying/);
		expect(screen.queryByRole('progressbar')).toBeTruthy();

		socket.push(done);
		await screen.findByText('Done');
		expect(screen.queryByRole('progressbar')).toBeNull();
	});

	// The backup a job took first is the way back, offered only to a caller who may restore it.
	it('links Undo to the restore of the backup the job took first, when asked to', async () => {
		const finished = job({
			status: 'succeeded',
			instance_id: 'inst-a',
			snapshot_backup_id: 'bk-before'
		});
		daemon.on('GET', '/jobs/job-1', () => Response.json(finished));
		const view = render(JobProgress, { jobId: 'job-1', undo: true });

		const undo = await screen.findByRole('link', { name: 'Undo' });
		expect(undo.getAttribute('href')).toBe('/instances/inst-a/backups?restore=bk-before');
		view.unmount();

		render(JobProgress, { jobId: 'job-1' });
		await screen.findByText('succeeded');
		expect(screen.queryByRole('link', { name: 'Undo' })).toBeNull();
	});
});
