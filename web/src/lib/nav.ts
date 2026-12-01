import { actions, type InstanceState } from '#lib/api/instances.js';
import { scheduleKinds } from '#lib/api/schedules.js';

/** The parts of a location the helpers read, which both URL and SvelteKit's readonly page.url satisfy. */
type Location = Pick<URL, 'origin' | 'pathname' | 'search'> & {
	searchParams: Pick<URLSearchParams, 'get'>;
};

/**
 * The path a visitor was trying to reach before being sent to sign in, carried through as
 * `?next=`. Only a path on this origin is honoured: anything that resolves elsewhere, however
 * it is spelled, falls back to the server list. A path that normalises to a leading `//`
 * (`/.//host`) is refused too, because a browser reads it as another host.
 */
export function returnPath(url: Location): `/${string}` {
	const next = url.searchParams.get('next');
	if (!next || !next.startsWith('/')) return '/';
	const target = new URL(next, url.origin);
	if (target.origin !== url.origin || target.pathname.startsWith('//')) return '/';
	return `${target.pathname}${target.search}${target.hash}` as `/${string}`;
}

/** The sign-in URL, carrying the path being left so it can be returned to. */
export function loginWithReturn(login: `/${string}`, from: Location): `/${string}` {
	const next = from.pathname + from.search;
	if (next === '/') return login;
	return `${login}?next=${encodeURIComponent(next)}`;
}

/** Pages anyone may open signed out: signing in, first-run setup and redeeming an invite. */
export function isPublicPath(pathname: string): boolean {
	return pathname === '/login' || pathname === '/setup' || pathname.startsWith('/redeem/');
}

/** What the shell knows of who is signed in. */
export interface ShellSession {
	loading: boolean;
	setupRequired: boolean;
	user: { password_change_required?: boolean } | null;
}

/**
 * Where the shell sends a tab at pathname, or null to let it stay: to setup before the first
 * administrator exists, to sign in when signed out, to the password form when the password
 * must change, and back to the page asked for once signed in on a public page. The published
 * status page belongs to whoever has the link and is never redirected.
 */
export function shellRedirect(
	pathname: string,
	s: ShellSession
): 'setup' | 'login' | 'password' | 'return' | null {
	if (pathname.startsWith('/status/') || s.loading) return null;
	if (s.setupRequired && pathname !== '/setup') return 'setup';
	const open = isPublicPath(pathname);
	if (!s.setupRequired && !s.user && !open) return 'login';
	if (s.user?.password_change_required && !open && pathname !== '/account/password') {
		return 'password';
	}
	return s.user && open ? 'return' : null;
}

/** Leaves the panel for an external page, such as a storage provider's sign-in. */
export function leave(url: string): void {
	window.location.assign(url);
}

/** A page of one server: its path segment under `/instances/{id}` (empty for the overview) and its tab label. */
export interface ServerSection {
	segment: string;
	label: string;
}

/** The server tabs the actions held on the server reach: everyday ones first, the mod tabs
 * together, and what is set once (notifications, access, settings) last. Compare is not a tab;
 * see `canCompare`. */
export function serverSections(allowed: readonly string[]): ServerSection[] {
	const holds = (action: string) => allowed.includes(action);
	return [
		{ segment: '', label: 'Overview', visible: true },
		{ segment: 'mods', label: 'Mods', visible: holds(actions.modsList) },
		{ segment: 'configs', label: 'Mod config', visible: holds(actions.configRead) },
		{
			segment: 'setups',
			label: 'Mod history',
			visible: holds(actions.setupsManage) || holds(actions.modsManage)
		},
		{ segment: 'backups', label: 'Backups', visible: holds(actions.backupsList) },
		{
			segment: 'players',
			label: 'Players',
			visible: holds(actions.playersManage) || holds(actions.statsRead)
		},
		{
			segment: 'maintenance',
			label: 'Maintenance',
			visible: canScheduleAny(allowed) || holds(actions.worldTools)
		},
		{
			segment: 'notifications',
			label: 'Notifications',
			visible: holds(actions.notificationsManage)
		},
		{ segment: 'access', label: 'Panel access', visible: holds(actions.grantsManage) },
		{ segment: 'settings', label: 'Settings', visible: true }
	]
		.filter((section) => section.visible)
		.map(({ segment, label }) => ({ segment, label }));
}

/** Whether the held actions reach the comparison, which reads a server's settings, mods and
 * whole configuration files, so it needs `config.edit` rather than `config.read`. */
export function canCompare(allowed: readonly string[]): boolean {
	return [actions.settings, actions.modsList, actions.configEdit].every((action) =>
		allowed.includes(action)
	);
}

/** Whether the held actions reach at least one kind of schedule. */
export function canScheduleAny(allowed: readonly string[]): boolean {
	return scheduleKinds.some((kind) => allowed.includes(kind.action));
}

/** Whether a task on a server in `state` stops it first: it is running and the member may stop it. */
export function stopsFirstFor(
	state: InstanceState | undefined,
	allowed: readonly string[]
): boolean {
	return state === 'running' && allowed.includes(actions.stop);
}

/**
 * Where choosing server `to` from a page of server `from` lands: the same section when the
 * actions held on `to` reach it, otherwise the overview of `to`. Anything after the section
 * (a file name, a query) belongs to the old server and is dropped.
 */
export function switchServerPath(
	pathname: string,
	from: string,
	to: string,
	allowedOnTarget: readonly string[]
): `/${string}` {
	const overview = `/instances/${to}` as const;
	const prefix = `/instances/${from}/`;
	if (!pathname.startsWith(prefix)) return overview;
	const segment = pathname.slice(prefix.length).split('/')[0];
	const reachable =
		segment === 'compare'
			? canCompare(allowedOnTarget)
			: serverSections(allowedOnTarget).some((section) => section.segment === segment);
	return segment !== '' && reachable ? `${overview}/${segment}` : overview;
}
