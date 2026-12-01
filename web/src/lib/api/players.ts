import { api, type JSONResource } from './client';
import { ApiError } from './errors';

export type PlayerListKind = 'admins' | 'bans' | 'permitted';

export interface PlayerList {
	ids: string[];
}

function path(instanceId: string, kind: PlayerListKind): string {
	return `/instances/${instanceId}/${kind}`;
}

/** One point in the observed history. `players` null is an observation gap — the panel could
 * not tell, which is not the same fact as nobody being connected — and must render as a gap,
 * never as zero. */
export interface PlayerObservation {
	id: string;
	observed_at: string;
	players: number | null;
}

interface Page<T> {
	items: T[];
	next_cursor: string | null;
}

export interface PlayerHistoryRange {
	from: string;
	to: string;
	initial: PlayerObservation | null;
}

export interface RangedPlayerHistoryPage extends Page<PlayerObservation> {
	range: PlayerHistoryRange;
}

export const playerHistory = {
	/** Newest first, keyset-paginated. Authorized on `stats.read`, like the live count. */
	list: (instanceId: string, limit = 200) =>
		api.get<Page<PlayerObservation>>(`/instances/${instanceId}/players/history?limit=${limit}`),
	range: (instanceId: string, from: string, to: string, cursor?: string) => {
		const params = new URLSearchParams({ from, to, limit: '200' });
		if (cursor) params.set('cursor', cursor);
		return api.get<RangedPlayerHistoryPage>(
			`/instances/${instanceId}/players/history?${params.toString()}`
		);
	}
};

/** One account the server named in its log. `name` is empty for the lines that carry no
 * name, and the id is still the useful half. Seen, not played: the line most sightings come
 * from is a connection attempt, and one measured instance of it was rejected for a wrong
 * password. */
export interface SeenPlayer {
	platform_id: string;
	name: string;
	first_seen_at: string;
	last_seen_at: string;
	/** Every name the account was seen with, the ones to believe first. */
	names: PlayerName[];
	/** When the server refused this account's latest attempt for a wrong password, or null. */
	wrong_password_at: string | null;
}

/** One name of an account. `exact` names were read beside the platform id; the others were
 * matched by timing, counted in `hits`, and `likely` once the evidence is clear. */
export interface PlayerName {
	name: string;
	exact: boolean;
	hits: number;
	likely: boolean;
}

export const seenPlayers = {
	/** One row per account, most recent first. Authorized on `players.manage`, like the
	 * three lists it is the raw material for. */
	list: (instanceId: string) => api.get<Page<SeenPlayer>>(`/instances/${instanceId}/players/seen`)
};

/** One account across every server. */
export interface HostPlayer {
	platform_id: string;
	names: PlayerName[];
	servers: {
		instance_id: string;
		instance_name: string;
		name: string;
		first_seen_at: string;
		last_seen_at: string;
	}[];
	last_seen_at: string;
}

export const hostPlayers = {
	/** Every account any server has seen, most recent first. Administrators only. */
	list: () => api.get<Page<HostPlayer>>('/players').then((page) => page.items)
};

export const playerLists = {
	get: (instanceId: string, kind: PlayerListKind): Promise<JSONResource<PlayerList>> =>
		api.getJSON<PlayerList>(path(instanceId, kind)),
	put: (
		instanceId: string,
		kind: PlayerListKind,
		ids: string[],
		etag: string
	): Promise<JSONResource<PlayerList>> =>
		api.putJSON<PlayerList>(path(instanceId, kind), { ids }, etag)
};

/** Whether two list entries name one account: equal, or one is the other without its
 * platform prefix. */
export function sameID(a: string, b: string): boolean {
	const bare = (id: string) => id.slice(id.indexOf('_') + 1);
	return a === b || a === bare(b) || bare(a) === b;
}

/** Adds one id to a server's list through the list's own conditional write. A list changed
 * between the read and the write is read again and the id appended once more; an append has no
 * edits of its own to lose. Reports whether the id, in either form, was already there. */
export async function addToPlayerList(
	instanceId: string,
	kind: PlayerListKind,
	id: string
): Promise<'added' | 'present'> {
	for (let attempt = 0; ; attempt++) {
		const current = await playerLists.get(instanceId, kind);
		if (current.data.ids.some((listed) => sameID(listed, id))) return 'present';
		try {
			await playerLists.put(instanceId, kind, [...current.data.ids, id], current.etag);
			return 'added';
		} catch (err) {
			if (attempt > 0 || !(err instanceof ApiError) || err.code !== 'stale_write') throw err;
		}
	}
}
