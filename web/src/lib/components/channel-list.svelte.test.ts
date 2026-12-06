import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import { notifications } from '#lib/api/notifications.js';
import { useDaemon } from '#lib/testing/use-daemon.js';
import ChannelList from './channel-list.svelte';

useDaemon();

/** The receivers the add form offers. */
async function receivers(): Promise<string[]> {
	await fireEvent.pointerDown(screen.getByLabelText('Receiver'), {
		button: 0,
		pointerType: 'mouse'
	});
	await screen.findByRole('option', { name: 'Discord webhook' });
	return screen.getAllByRole('option').map((o) => o.textContent.trim());
}

// The bot posts in whichever Discord channel it is given, so only the shared channels, which
// only administrators manage, may be reached through it.
describe('the channel list', () => {
	it('offers the bot for a shared channel once it is set up', async () => {
		render(ChannelList, {
			api: notifications(),
			channels: [],
			rules: [],
			bot: true,
			onchange: () => {}
		});
		expect(await receivers()).toEqual(['Discord webhook', 'Discord bot', 'Generic JSON']);
	});

	it('never offers the bot for a server’s own channel', async () => {
		render(ChannelList, {
			api: notifications('inst-a'),
			channels: [],
			rules: [],
			server: 'inst-a',
			bot: true,
			onchange: () => {}
		});
		expect(await receivers()).toEqual(['Discord webhook', 'Generic JSON']);
		expect(document.body.textContent).not.toContain('set it up under');
	});
});
