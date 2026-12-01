import { describe, expect, it } from 'vitest';
import type { Grant, GrantRole } from '#lib/api/grants.js';
import { accessChoice, grantChanges, serversReached, type ServerGrants } from './user-access';

const now = Date.parse('2026-09-29T12:00:00Z');

function grant(userId: string, role: GrantRole, expiresAt: string | null = null): Grant {
	return {
		user_id: userId,
		instance_id: 'inst',
		role,
		perms: [],
		granted_by: null,
		granted_at: '2026-09-01T00:00:00Z',
		expires_at: expiresAt,
		etag: '"v1"'
	};
}

const server = (id: string, name: string, grants: Grant[]): ServerGrants => ({ id, name, grants });

describe('servers a member reaches', () => {
	const cases: Array<[name: string, servers: ServerGrants[], expected: string[]]> = [
		['no servers', [], []],
		['servers with no grants', [server('a', 'Alpha', []), server('b', 'Beta', [])], []],
		[
			'grants held by other people only',
			[server('a', 'Alpha', [grant('u-other', 'operator')])],
			[]
		],
		[
			'one grant among several people',
			[server('a', 'Alpha', [grant('u-other', 'viewer'), grant('u-1', 'operator')])],
			['Alpha:operator']
		],
		[
			'every server, in the order given, each with its own role',
			[
				server('b', 'Beta', [grant('u-1', 'viewer')]),
				server('a', 'Alpha', [grant('u-1', 'operator')])
			],
			['Beta:viewer', 'Alpha:operator']
		],
		[
			'a server without a grant is skipped',
			[
				server('a', 'Alpha', [grant('u-1', 'viewer')]),
				server('b', 'Beta', []),
				server('c', 'Gamma', [grant('u-1', 'operator')])
			],
			['Alpha:viewer', 'Gamma:operator']
		],
		[
			'an expired grant',
			[server('a', 'Alpha', [grant('u-1', 'operator', '2026-09-29T11:59:59Z')])],
			[]
		],
		[
			'a grant that expires later',
			[server('a', 'Alpha', [grant('u-1', 'operator', '2026-09-30T00:00:00Z')])],
			['Alpha:operator']
		]
	];

	it.each(cases)('%s', (_name, servers, expected) => {
		const reached = serversReached('u-1', servers, now).map((s) => `${s.name}:${s.role}`);
		expect(reached).toEqual(expected);
	});

	it('carries the server id so a name can link to its access page', () => {
		const [reached] = serversReached('u-1', [server('a', 'Alpha', [grant('u-1', 'viewer')])], now);
		expect(reached).toEqual({ id: 'a', name: 'Alpha', role: 'viewer' });
	});
});

describe('the access dialog', () => {
	const expired = '2026-09-29T11:00:00Z';
	const servers = [
		server('a', 'Alpha', [grant('u-1', 'operator'), grant('u-2', 'viewer')]),
		server('b', 'Beta', [grant('u-1', 'viewer', expired)]),
		server('c', 'Gamma', [])
	];

	it('offers each server at the access its live grant gives, an expired one as none', () => {
		expect(accessChoice('u-1', servers, now)).toEqual({ a: 'operator', b: 'none', c: 'none' });
	});

	it('writes nothing when no choice changed', () => {
		expect(grantChanges('u-1', servers, accessChoice('u-1', servers, now), now)).toEqual([]);
	});

	it('creates, replaces and removes grants in server order', () => {
		const choice = { a: 'none', b: 'operator', c: 'viewer' } as const;
		expect(grantChanges('u-1', servers, choice, now)).toEqual([
			{ server: 'a', kind: 'remove', grant: servers[0].grants[0] },
			{ server: 'b', kind: 'remove', grant: servers[1].grants[0] },
			{ server: 'b', kind: 'create', role: 'operator' },
			{ server: 'c', kind: 'create', role: 'viewer' }
		]);
	});

	it('changes a live role by replacing its grant', () => {
		expect(grantChanges('u-1', servers, { a: 'viewer' }, now)).toEqual([
			{ server: 'a', kind: 'replace', role: 'viewer', grant: servers[0].grants[0] }
		]);
	});

	it('judges a grant at the time given, not when the changes are written', () => {
		const later = Date.parse(expired) + 1;
		const opened = Date.parse(expired) - 1;
		const choice = accessChoice('u-1', servers, opened);
		expect(choice.b).toBe('viewer');
		expect(grantChanges('u-1', servers, choice, opened)).toEqual([]);
		expect(grantChanges('u-1', servers, choice, later)).toHaveLength(2);
	});

	it('leaves alone a server the dialog did not show', () => {
		expect(grantChanges('u-1', servers, { c: 'viewer' }, now)).toEqual([
			{ server: 'c', kind: 'create', role: 'viewer' }
		]);
	});
});
