import { describe, expect, it, vi } from 'vitest';
import { render } from 'svelte/server';
import type { InboxItem, InboxKind } from '#lib/api/inbox.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { permissions } from '#lib/testing/daemon.js';
import ConditionChips from './condition-chips.svelte';
import ConditionDetails from './condition-details.svelte';

vi.mock('$app/paths', () => ({
	resolve: (route: string, params: { id: string }) => route.replace('[id]', params.id)
}));

function item(kind: InboxKind, over: Partial<InboxItem> = {}): InboxItem {
	return {
		kind,
		severity: 'warning',
		instance_id: 'one',
		since_at: new Date(Date.now() - 15 * 60_000).toISOString(),
		...over
	};
}

const chips = (items: InboxItem[], open = false) =>
	render(ConditionChips, { props: { items, open, controls: 'why' } }).body;
const body = (items: InboxItem[]) => render(ConditionDetails, { props: { items } }).body;

describe('condition chips', () => {
	it('renders nothing when a server has no conditions', () => {
		expect(chips([])).not.toContain('<button');
	});

	it('puts the chips in one toggle rather than one tab stop each', () => {
		const html = chips([item('crash_loop', { severity: 'critical' }), item('stale_backup')]);
		expect((html.match(/<button/g) ?? []).length).toBe(1);
		expect(html).toContain('aria-controls="why"');
		expect(html).toContain('aria-expanded="false"');
		expect(html).toContain('What these mean');
		expect(chips([item('stale_backup')], true)).toContain('aria-expanded="true"');
	});

	it('draws a routine notice apart from a problem', () => {
		const update = chips([item('update_available')]);
		const failed = chips([item('job_failed')]);
		expect(update, 'the outline variant').toContain('border-border');
		expect(update).not.toContain('amber');
		expect(failed).toContain('amber');
	});

	it('renders the explanation as content, not only as a title attribute', () => {
		const html = body([item('low_disk', { detail: { Free: '1073741824', Alarm: '5368709120' } })]);
		expect(html).toContain('The host is running out of disk space');
		expect(html).toContain('1.0 GiB free, below the 5.0 GiB floor');
		expect(html, 'a hover-only tooltip is what this replaced').not.toContain('title=');
	});

	it('separates the sentence from its detail', () => {
		const html = body([item('low_disk', { detail: { Free: '1073741824', Alarm: '5368709120' } })]);
		// The whitespace around a block tag is trimmed, so a separator written as markup runs the
		// sentence into the detail: "…disk space· 1.0 GiB free". The space the bug removed is the
		// one before the separator, and it survives the block boundary SSR writes between them,
		// so the assertion reads the output as rendered rather than editing it first.
		expect(html).toContain(' · 1.0 GiB free, below the 5.0 GiB floor');
		expect(html, 'nothing runs into a separator').not.toMatch(/\S·/);
	});

	it('says how long each condition has been open', () => {
		expect(body([item('unclean_stop')])).toContain('open for 15 minutes');
	});

	it('links a condition to where it is acted on', () => {
		session.permissions = permissions('one', [actions.modsList, actions.backupsList]);
		expect(body([item('stale_backup')])).toContain('href="/instances/one/backups"');
		expect(body([item('backup_attention')])).toContain('href="/instances/one/backups"');
		expect(body([item('world_not_loaded')])).toContain('href="/instances/one/backups"');
		expect(body([item('mods_failed')])).toContain('href="/instances/one/mods"');
		expect(body([item('update_available')])).toContain('href="/instances/one"');
	});

	it.each<[InboxKind, string]>([
		['stale_backup', actions.modsList],
		['backup_attention', actions.modsList],
		['world_not_loaded', actions.modsList],
		['mods_failed', actions.backupsList]
	])('links %s to no tab the reader does not have', (kind, held) => {
		session.permissions = permissions('one', [held]);
		expect(body([item(kind)])).not.toContain('<a ');
	});

	it('offers no link for a condition with nowhere of its own to go', () => {
		expect(body([item('low_disk', { instance_id: null })])).not.toContain('<a ');
	});

	it('marks a critical condition with more than colour', () => {
		expect(chips([item('crash_loop', { severity: 'critical' })])).toMatch(
			/<svg[^>]*lucide-triangle-alert/
		);
	});
});
