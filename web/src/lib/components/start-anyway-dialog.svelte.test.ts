import { render, screen, within } from '@testing-library/svelte';
import { fireEvent } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { WorldTooNew } from '#lib/api/instances.js';
import { formatInstant } from '#lib/format.js';
import { click, text } from '#lib/testing/interact.js';
import StartAnywayDialog from './start-anyway-dialog.svelte';

const taken = '2026-09-20T12:00:00Z';

function refusal(overrides: Partial<WorldTooNew> = {}): WorldTooNew {
	return {
		world_version: 42,
		reads_up_to: 37,
		game_version: '0.221.12',
		world_game_version: '1.0.32',
		backup: { id: 'bk/1', created_at: taken },
		...overrides
	};
}

/** Renders the open dialog of the server Midgard for someone who may do everything, unless
 * overridden, and returns what it was asked to start. */
async function open(
	overrides: Partial<{
		refusal: WorldTooNew;
		canForce: boolean;
		canRestore: boolean;
		canUpdate: boolean;
	}> = {}
) {
	const onstart = vi.fn();
	const props = {
		open: true,
		instance: { id: 'inst-a', name: 'Midgard' },
		refusal: refusal(),
		canForce: true,
		canRestore: true,
		canUpdate: true,
		onstart,
		...overrides
	};
	const view = render(StartAnywayDialog, props);
	return { onstart, view, props, dialog: await screen.findByRole('dialog') };
}

const start = (dialog: HTMLElement) =>
	within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Start anyway' });
const typeName = (dialog: HTMLElement, name: string) =>
	fireEvent.input(within(dialog).getByLabelText(/to confirm/), { target: { value: name } });
const backUp = (dialog: HTMLElement) =>
	within(dialog).getByRole('switch', { name: 'Back up the world first' });

describe('the start anyway dialog', () => {
	it('names the server and says what the game would do to its world', async () => {
		const { dialog } = await open();

		expect(
			within(dialog).getByText('Start "Midgard" with a world this game cannot read?')
		).toBeTruthy();
		expect(text(dialog)).toContain(
			'This world was saved by Valheim 1.0.32. The server runs 0.221.12, which would start a new, empty world instead.'
		);
		expect(text(dialog)).toContain(
			'What is played in the new world can be lost at its next start, so Valmin asks again every time.'
		);
	});

	it.each([
		[
			'the world',
			{ world_game_version: null },
			'This world has world version 42. The server runs 0.221.12, which reads worlds up to version 37 and would start a new, empty world instead.'
		],
		[
			'the server',
			{ game_version: null },
			"This world was saved by Valheim 1.0.32 and has world version 42. The server's game reads worlds up to version 37 and would start a new, empty world instead."
		],
		[
			'both',
			{ game_version: null, world_game_version: null },
			"This world has world version 42. The server's game reads worlds up to version 37 and would start a new, empty world instead."
		]
	])('falls back to world versions without the game version of %s', async (_, missing, want) => {
		const { dialog } = await open({ refusal: refusal(missing) });

		expect(text(dialog)).toContain(want);
		expect(text(dialog)).not.toMatch(/null|undefined/);
	});

	it.each([
		['both ways out', {}, true, true],
		['no restore for someone who may not', { canRestore: false }, false, true],
		['no restore without a backup', { refusal: refusal({ backup: null }) }, false, true],
		['no update for someone who may not', { canUpdate: false }, true, false],
		['neither', { canRestore: false, canUpdate: false }, false, false]
	])('offers %s', async (_, overrides, restores, updates) => {
		const { dialog } = await open(overrides);

		const restore = within(dialog).queryByRole('link', {
			name: `Restore the backup from ${formatInstant(taken)}`
		});
		const update = within(dialog).queryByRole('link', { name: 'Install a newer game version' });
		expect(restore?.getAttribute('href') ?? null).toBe(
			restores ? '/instances/inst-a/backups?restore=bk%2F1' : null
		);
		expect(update?.getAttribute('href') ?? null).toBe(updates ? '/instances/inst-a' : null);
		expect(within(dialog).queryByText('Better:') !== null).toBe(restores || updates);
	});

	it('closes when a way out is followed', async () => {
		const { dialog, onstart } = await open();
		// jsdom cannot navigate, so the click only reaches the dialog.
		dialog.addEventListener('click', (event) => event.preventDefault());

		await click(within(dialog).getByRole('link', { name: 'Install a newer game version' }));

		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(onstart).not.toHaveBeenCalled();
	});

	it('starts only once the name is typed, with a backup first', async () => {
		const { dialog, onstart } = await open();
		expect(start(dialog).disabled).toBe(true);
		await typeName(dialog, 'midgard');
		expect(start(dialog).disabled).toBe(true);

		await typeName(dialog, 'Midgard');
		await click(start(dialog));

		expect(onstart.mock.calls).toEqual([[{ backUpFirst: true }]]);
		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
	});

	it('starts without a backup when the switch is off, and has it on again next time', async () => {
		const { dialog, onstart, view, props } = await open();
		expect(text(dialog)).toContain('Valmin keeps this backup until you delete it.');
		await click(backUp(dialog));
		await typeName(dialog, 'Midgard');
		await click(start(dialog));
		expect(onstart.mock.calls).toEqual([[{ backUpFirst: false }]]);
		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());

		await view.rerender({ ...props, open: false });
		await view.rerender({ ...props, open: true });

		const again = await screen.findByRole('dialog');
		expect(backUp(again).getAttribute('aria-checked')).toBe('true');
		expect(start(again).disabled).toBe(true);
	});

	it('only explains to someone who may not start it anyway', async () => {
		const { dialog, onstart } = await open({ canForce: false });

		expect(text(dialog)).toContain('This world was saved by Valheim 1.0.32.');
		expect(within(dialog).getAllByRole('link')).toHaveLength(2);
		expect(text(dialog)).toContain('Ask an administrator to start it anyway.');
		expect(within(dialog).queryByRole('switch')).toBeNull();
		expect(within(dialog).queryByRole('textbox')).toBeNull();
		expect(text(dialog)).not.toContain('asks again every time');

		const [close, ...others] = within(dialog).getAllByRole('button');
		expect(others).toEqual([]);
		expect(text(close)).toContain('Close');
		await click(close);
		await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
		expect(onstart).not.toHaveBeenCalled();
	});
});
