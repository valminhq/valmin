import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { ModSummary } from '#lib/api/mods.js';
import { flush } from '#lib/testing/interact.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import ModPicker from './mod-picker.svelte';

vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

const daemon = useDaemon();

function summary(name: string): ModSummary {
	return {
		full_name: `Author-${name}`,
		source: 'thunderstore',
		namespace: 'Author',
		name,
		description: '',
		latest_version: '1.0.0',
		downloads: 0,
		rating: 0,
		is_deprecated: false,
		categories: [],
		icon_url: ''
	};
}

describe('the mod picker', () => {
	// The operator keeps typing, so an earlier search can answer after a later one.
	it('shows the results of the last search typed, not a late earlier one', async () => {
		let answerEarlier = () => {};
		const earlier = new Promise<void>((resolve) => (answerEarlier = resolve));
		daemon.on('GET', '/mods/search', async ({ query }) => {
			const q = query.get('q') ?? '';
			if (q === 'farm') await earlier;
			const items = q === 'farm' ? [summary('Stale')] : q === 'farmgrid' ? [summary('Grid')] : [];
			return Response.json({ items, next_cursor: null, synced_at: null, registries: [] });
		});
		render(ModPicker, { chosen: [] });
		const field = screen.getByPlaceholderText('Search mods by name');

		await fireEvent.input(field, { target: { value: 'farm' } });
		await vi.waitFor(() =>
			expect(daemon.requests('GET', '/mods/search').some((r) => r.query.get('q') === 'farm')).toBe(
				true
			)
		);
		await fireEvent.input(field, { target: { value: 'farmgrid' } });
		expect(await screen.findByText('Grid')).toBeTruthy();
		answerEarlier();
		await flush();

		expect(screen.queryByText('Stale')).toBeNull();
		expect(screen.getByText('Grid')).toBeTruthy();
	});
});
