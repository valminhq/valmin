import { describe, expect, it } from 'vitest';
import type { Webhook } from './api/notifications';
import { doubledChannel, isChannelId, receiverLabel, sameChannel } from './notification-channels';

function channel(
	id: string,
	channel_id: string | null,
	transport: Webhook['transport'] = 'webhook'
): Webhook {
	return {
		id,
		name: id,
		kind: 'discord',
		transport,
		channel_id,
		enabled: true,
		instance_id: null,
		created_at: '2026-09-01T00:00:00Z',
		updated_at: '2026-09-01T00:00:00Z'
	};
}

const hook = channel('hook', '42');
const bot = channel('bot', '42', 'bot');
const elsewhere = channel('elsewhere', '7');
const unknown = channel('unknown', null);
const alsoUnknown = channel('also-unknown', null);
const all = [hook, bot, elsewhere, unknown, alsoUnknown];

describe('receiverLabel', () => {
	it.each([
		[{ kind: 'discord', transport: 'bot' }, 'Discord bot'],
		[{ kind: 'discord', transport: 'webhook' }, 'Discord'],
		[{ kind: 'generic', transport: 'webhook' }, 'Generic JSON']
	] as const)('names %o as %s', (c, want) => {
		expect(receiverLabel(c)).toBe(want);
	});
});

describe('isChannelId', () => {
	it.each([
		['123456789012345678', true],
		['12345678901234567', true],
		['12345678901234567890', true],
		['1234567890123456', false],
		['123456789012345678901', false],
		['#admins', false],
		[' 123456789012345678', false],
		['', false]
	])('%j is %s', (s, want) => {
		expect(isChannelId(s)).toBe(want);
	});
});

describe('sameChannel', () => {
	it('finds the other channels posting in the same Discord channel', () => {
		expect(sameChannel(hook, all)).toEqual([bot]);
		expect(sameChannel(bot, all)).toEqual([hook]);
		expect(sameChannel(elsewhere, all)).toEqual([]);
	});

	it('shares nothing while the Discord channel is unknown', () => {
		expect(sameChannel(unknown, all)).toEqual([]);
	});
});

describe('doubledChannel', () => {
	it('names two chosen channels posting in one Discord channel', () => {
		expect(doubledChannel(['hook', 'elsewhere', 'bot'], all)).toEqual([hook, bot]);
	});

	it('is null when no two chosen channels share one', () => {
		expect(doubledChannel(['hook', 'elsewhere'], all)).toBeNull();
		expect(doubledChannel(['unknown', 'also-unknown'], all)).toBeNull();
		expect(doubledChannel([], all)).toBeNull();
	});
});
