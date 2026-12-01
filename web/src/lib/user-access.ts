import type { Grant, GrantRole } from '#lib/api/grants.js';

/** A server and the grants read from it. */
export interface ServerGrants {
	id: string;
	name: string;
	grants: Grant[];
}

/** A server a member reaches, and the base role their grant gives there. */
export interface ServerReach {
	id: string;
	name: string;
	role: GrantRole;
}

/** Whether a grant still gives access at now. */
const live = (grant: Grant, now: number) =>
	grant.expires_at === null || Date.parse(grant.expires_at) > now;

/** The member's grant on a server, expired or not, or undefined. */
function grantOn(server: ServerGrants, userId: string): Grant | undefined {
	return server.grants.find((item) => item.user_id === userId);
}

/** The servers a member reaches through a live grant, in the order given. An expired grant
 * reaches nothing. */
export function serversReached(
	userId: string,
	servers: ServerGrants[],
	now = Date.now()
): ServerReach[] {
	return servers.flatMap(({ id, name, grants }) => {
		const grant = grants.find((item) => item.user_id === userId && live(item, now));
		return grant ? [{ id, name, role: grant.role }] : [];
	});
}

/** The base access a member has on each server, by server id, as the access dialog offers it.
 * An expired grant reads as none, as in the list of servers reached. */
export function accessChoice(
	userId: string,
	servers: ServerGrants[],
	now = Date.now()
): Record<string, GrantRole | 'none'> {
	return Object.fromEntries(
		servers.map((server) => {
			const grant = grantOn(server, userId);
			return [server.id, grant && live(grant, now) ? grant.role : 'none'];
		})
	);
}

/** One grant write the access dialog makes on a server. */
export type GrantChange =
	| { server: string; kind: 'create'; role: GrantRole }
	| { server: string; kind: 'replace'; role: GrantRole; grant: Grant }
	| { server: string; kind: 'remove'; grant: Grant };

/**
 * The writes that give a member the chosen base access on each server, in server order, judged
 * at now. A server missing from choice was not shown and is left alone. A changed role keeps the
 * grant's extra capabilities. A replace keeps a grant's expiry, so access given over an expired
 * grant removes it and creates a new one.
 */
export function grantChanges(
	userId: string,
	servers: ServerGrants[],
	choice: Record<string, GrantRole | 'none'>,
	now = Date.now()
): GrantChange[] {
	return servers.flatMap((server): GrantChange[] => {
		if (!(server.id in choice)) return [];
		const wanted = choice[server.id];
		const grant = grantOn(server, userId);
		if (!grant)
			return wanted === 'none' ? [] : [{ server: server.id, kind: 'create', role: wanted }];
		if (!live(grant, now)) {
			if (wanted === 'none') return [];
			return [
				{ server: server.id, kind: 'remove', grant },
				{ server: server.id, kind: 'create', role: wanted }
			];
		}
		if (wanted === grant.role) return [];
		if (wanted === 'none') return [{ server: server.id, kind: 'remove', grant }];
		return [{ server: server.id, kind: 'replace', role: wanted, grant }];
	});
}
