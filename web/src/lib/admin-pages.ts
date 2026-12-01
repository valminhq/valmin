import type { RouteId } from '$app/types';
import { actions, type Action } from '#lib/api/instances.js';
import Bot from '@lucide/svelte/icons/bot';
import BellRing from '@lucide/svelte/icons/bell-ring';
import CloudUpload from '@lucide/svelte/icons/cloud-upload';
import HardDrive from '@lucide/svelte/icons/hard-drive';
import KeyRound from '@lucide/svelte/icons/key-round';
import Link from '@lucide/svelte/icons/link';
import PackageOpen from '@lucide/svelte/icons/package-open';
import ScrollText from '@lucide/svelte/icons/scroll-text';
import Stethoscope from '@lucide/svelte/icons/stethoscope';
import UserRoundCog from '@lucide/svelte/icons/user-round-cog';
import Users from '@lucide/svelte/icons/users';
import Zap from '@lucide/svelte/icons/zap';

/** The header menu's groups, in the order it lists them. */
export const adminGroups = ['People', 'Integrations', 'System', 'Advanced'] as const;

/** One admin page: its route, its title, the global action it needs, and its header entry. */
export interface AdminPage {
	route: RouteId & `/admin/${string}`;
	label: string;
	action: Action;
	/** Where the header lists it; null for a page reached only from another one. */
	menu: { group: (typeof adminGroups)[number]; icon: typeof Users } | null;
}

/**
 * Every admin page. The header shows a link to each one the member's actions reach, the root
 * layout titles the tab from it, and the admin layout renders a page only for a holder of its
 * action.
 */
export const adminPages: readonly AdminPage[] = [
	{
		route: '/admin/users',
		label: 'Users',
		action: actions.usersManage,
		menu: { group: 'People', icon: UserRoundCog }
	},
	{
		route: '/admin/invites',
		label: 'Invites',
		action: actions.invitesManage,
		menu: { group: 'People', icon: Link }
	},
	{
		route: '/admin/players',
		label: 'Players',
		action: actions.playersManage,
		menu: { group: 'People', icon: Users }
	},
	{
		route: '/admin/audit',
		label: 'Audit log',
		action: actions.auditRead,
		menu: { group: 'System', icon: ScrollText }
	},
	{
		route: '/admin/remote-backups',
		label: 'Remote backups',
		action: actions.panelSettings,
		menu: { group: 'Integrations', icon: CloudUpload }
	},
	{
		route: '/admin/rclone-callback',
		label: 'Remote backups',
		action: actions.panelSettings,
		menu: null
	},
	{
		route: '/admin/webhooks',
		label: 'Notifications',
		action: actions.panelSettings,
		menu: { group: 'Integrations', icon: BellRing }
	},
	{
		route: '/admin/shutdowns',
		label: 'Power cuts',
		action: actions.schedulesGlobal,
		menu: { group: 'System', icon: Zap }
	},
	{
		route: '/admin/discord',
		label: 'Discord bot',
		action: actions.panelSettings,
		menu: { group: 'Integrations', icon: Bot }
	},
	{
		route: '/admin/diagnostics',
		label: 'Diagnostics',
		action: actions.panelSettings,
		menu: { group: 'System', icon: Stethoscope }
	},
	{
		route: '/admin/cache',
		label: 'Cache',
		action: actions.panelSettings,
		menu: { group: 'System', icon: HardDrive }
	},
	{
		route: '/admin/export',
		label: 'Export installation',
		action: actions.panelSettings,
		menu: { group: 'Advanced', icon: PackageOpen }
	},
	{
		route: '/admin/keys',
		label: 'Encryption keys',
		action: actions.panelSettings,
		menu: { group: 'Advanced', icon: KeyRound }
	}
];

/** Whether a holder of granted may open the admin page at pathname. */
export function mayOpenAdminPage(pathname: string, granted: string[]): boolean {
	const route = `/admin/${pathname.split('/')[2] ?? ''}`;
	const found = adminPages.find((p) => p.route === route);
	return found !== undefined && granted.includes(found.action);
}
