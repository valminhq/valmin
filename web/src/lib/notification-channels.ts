import type { Webhook } from './api/notifications';

/** What reaches a channel, as its badge says it. */
export function receiverLabel(c: Pick<Webhook, 'kind' | 'transport'>): string {
	if (c.transport === 'bot') return 'Discord bot';
	return c.kind === 'discord' ? 'Discord' : 'Generic JSON';
}

/** Whether `s` is a Discord channel ID: a number of 17 to 20 digits. */
export function isChannelId(s: string): boolean {
	return /^\d{17,20}$/.test(s);
}

/** The channels other than `c` that post in the same Discord channel, so a rule naming both sends
 * each message there twice. A channel whose Discord channel is not known yet shares none. */
export function sameChannel(c: Webhook, channels: Webhook[]): Webhook[] {
	if (c.channel_id === null) return [];
	return channels.filter((o) => o.id !== c.id && o.channel_id === c.channel_id);
}

/** The first two of the channels named by `ids` that post in the same Discord channel, or null
 * when no two do. */
export function doubledChannel(ids: string[], channels: Webhook[]): [Webhook, Webhook] | null {
	const chosen = channels.filter((c) => ids.includes(c.id));
	for (const c of chosen) {
		const other = sameChannel(c, chosen)[0];
		if (other) return [c, other];
	}
	return null;
}
