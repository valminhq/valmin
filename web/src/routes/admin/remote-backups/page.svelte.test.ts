import { fireEvent, render, screen } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { RemoteDestination, RemoteSummary } from '#lib/api/remote-backups.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, permissions } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import Page from './+page.svelte';

let daemon: FakeDaemon;

const summary: RemoteSummary = {
	destination_id: 'dest-1',
	enabled: true,
	last_success_at: '2026-09-29T12:00:00Z',
	last_archive_at: '2026-09-29T11:00:00Z',
	last_consistent_archive_at: '2026-09-28T11:00:00Z',
	pending: 2,
	failed: 1,
	cleanup_pending: 1
};

function destination(overrides: Partial<RemoteDestination> = {}): RemoteDestination {
	return {
		id: 'dest-1',
		kind: 'webdav',
		enabled: true,
		endpoint: 'https://cloud.example.test/dav/backups',
		username: 'valmin',
		remote_name: '',
		folder: 'worlds',
		has_credentials: true,
		last_test_at: null,
		last_test_error: '',
		summary,
		...overrides
	};
}

async function open(global: string[], row: RemoteDestination | null = destination()) {
	daemon.on('GET', '/admin/remote-backup-destination', () => Response.json(row));
	session.permissions = permissions('', [], global);
	render(Page);
	if (global.includes(actions.panelSettings))
		await screen.findByRole('button', { name: 'Save destination' });
}

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
});

afterEach(() => {
	session.permissions = null;
	vi.unstubAllGlobals();
});

describe('the remote backup destination screen', () => {
	// Any socket topic error re-reads the permissions; one that fails must not cost the admin
	// what they typed.
	it('keeps typed fields when a permissions re-read fails and recovers', async () => {
		await open([actions.panelSettings]);
		const folder = screen.getByLabelText('Destination folder') as HTMLInputElement;
		await fireEvent.input(folder, { target: { value: 'new-worlds' } });
		await fireEvent.input(screen.getByLabelText('App password'), { target: { value: 'secret' } });

		session.permissions = null;
		flushSync();
		session.permissions = permissions('', [], [actions.panelSettings]);
		flushSync();
		await Promise.resolve();

		expect(daemon.requests('GET', '/admin/remote-backup-destination')).toHaveLength(1);
		expect((screen.getByLabelText('Destination folder') as HTMLInputElement).value).toBe(
			'new-worlds'
		);
		expect((screen.getByLabelText('App password') as HTMLInputElement).value).toBe('secret');
	});

	it('shows connection health and keeps the saved app password redacted when saving', async () => {
		await open([actions.panelSettings], destination({ last_test_error: 'Authentication failed' }));

		expect(screen.getByRole('status').textContent).toContain('Authentication failed');
		expect((screen.getByLabelText('App password') as HTMLInputElement).value).toBe('');
		expect(screen.getByPlaceholderText('Leave blank to keep saved password')).toBeTruthy();
		expect(document.body.textContent).toContain('2 pending · 1 failed · 1 awaiting remote cleanup');

		daemon.on('PUT', '/admin/remote-backup-destination', () => Response.json(destination()));
		await fireEvent.input(screen.getByLabelText('Destination folder'), {
			target: { value: 'new-worlds' }
		});
		await click(screen.getByRole('button', { name: 'Save destination' }));

		await vi.waitFor(() =>
			expect(daemon.requests('PUT', '/admin/remote-backup-destination')).toHaveLength(1)
		);
		expect(daemon.requests('PUT', '/admin/remote-backup-destination')[0].body).toEqual({
			kind: 'webdav',
			enabled: true,
			folder: 'new-worlds',
			endpoint: 'https://cloud.example.test/dav/backups',
			username: 'valmin',
			remote_name: ''
		});
	});

	it('loads configured rclone remotes before allowing an rclone destination to be saved', async () => {
		await open([actions.panelSettings], null);
		await fireEvent.change(screen.getByLabelText('Storage connection'), {
			target: { value: 'rclone' }
		});
		daemon.on('GET', '/admin/remote-backup-destination/remotes', () =>
			Response.json({ items: ['archive-drive', 's3-cold'] })
		);
		await click(screen.getByRole('button', { name: 'Load configured remotes' }));

		const remote = screen.getByLabelText('Configured remote') as HTMLInputElement;
		await vi.waitFor(() =>
			expect(
				document.querySelector('datalist#remote-names option[value="archive-drive"]')
			).toBeTruthy()
		);
		await fireEvent.input(remote, { target: { value: 'archive-drive' } });
		await fireEvent.input(screen.getByLabelText('Destination folder'), {
			target: { value: 'bucket/backups' }
		});
		daemon.on('PUT', '/admin/remote-backup-destination', () =>
			Response.json(
				destination({ kind: 'rclone', remote_name: 'archive-drive', folder: 'bucket/backups' })
			)
		);
		await click(screen.getByRole('button', { name: 'Save destination' }));

		await vi.waitFor(() =>
			expect(daemon.requests('PUT', '/admin/remote-backup-destination')).toHaveLength(1)
		);
		expect(daemon.requests('PUT', '/admin/remote-backup-destination')[0].body).toEqual({
			kind: 'rclone',
			enabled: false,
			folder: 'bucket/backups',
			endpoint: '',
			username: '',
			remote_name: 'archive-drive'
		});
	});
});
