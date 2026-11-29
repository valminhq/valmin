import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render } from 'svelte/server';
import { actions, type Instance } from '#lib/api/instances.js';
import BackupsPanel from './backups-panel.svelte';
import ModsPage from '../../routes/instances/[id]/mods/+page.svelte';

const state = vi.hoisted(() => ({ allowed: [] as string[] }));
vi.mock('$app/state', () => ({
	page: { params: { id: 'server-a' }, url: new URL('http://localhost/instances/server-a/mods') }
}));
vi.mock('$app/paths', () => ({
	resolve: (route: string, params?: { id: string }) => route.replace('[id]', params?.id ?? '')
}));
vi.mock('#lib/state/session.svelte.js', () => ({
	session: { allowed: () => state.allowed, allowedGlobally: () => [] }
}));

const instance = {
	id: 'server-a',
	name: 'Friday night',
	world_name: 'Midgard',
	state: 'stopped'
} as Instance;
beforeEach(() => {
	state.allowed = [];
});

describe('backup task grouping', () => {
	it('points to Settings for retention, and to Maintenance only for a scheduler', () => {
		state.allowed = [actions.backupsList];
		const { body } = render(BackupsPanel, { props: { instance } });
		expect(body).toContain('Backup history');
		expect(body).toContain('href="/instances/server-a/settings#backups"');
		expect(body).not.toContain('/instances/server-a/maintenance');
	});

	it('points a scheduler to Maintenance independent of backup-list permissions', () => {
		state.allowed = [actions.restart];
		const { body } = render(BackupsPanel, { props: { instance } });
		expect(body).toContain('href="/instances/server-a/maintenance"');
		expect(body).toContain('Backups are not available to you.');
	});
});

it('opens Mods on Installed and exposes all three tasks as accessible tabs', () => {
	state.allowed = [actions.modsList];
	const { body } = render(ModsPage);
	expect(body).toContain('role="tablist"');
	expect(body.match(/role="tab"/g)).toHaveLength(3);
	expect(body.match(/aria-selected="true"/g)).toHaveLength(1);
	expect(body).toContain('Browse mods');
	expect(body).toContain('Player modpack');
});
