import { api, apiUrl } from './client';
import type { GrantRole } from './grants';
import type { InstanceState } from './instances';
import type { Job, Role, User } from './types';

interface Page<T> {
	items: T[];
}

export interface CreateUser {
	username: string;
	password: string;
	role: Role;
}

export interface UpdateUser {
	role?: Role;
	disabled?: boolean;
}

export interface Invite {
	id: string;
	created_by: string;
	/** The servers the invite gives access to, in the order they were named. */
	instance_ids: string[];
	/** The first of instance_ids, or null. */
	instance_id: string | null;
	grant_role: GrantRole | null;
	grant_perms: string[];
	expires_at: string;
	created_at: string;
	redeemed_at: string | null;
	redeemed_by: string | null;
	revoked_at: string | null;
}

export interface IssueInvite {
	/** The servers to give access to, each with the one role and capabilities below. */
	instance_ids: string[];
	grant_role: GrantRole | null;
	grant_perms: string[];
}

export interface IssuedInvite {
	token: string;
	url: string;
	expires_at: string;
}

export const userAdmin = {
	list: () => api.get<Page<User>>('/users').then((page) => page.items),
	create: (body: CreateUser) => api.post<User>('/users', body),
	update: (id: string, body: UpdateUser) =>
		api.patch<User>(`/users/${encodeURIComponent(id)}`, body),
	remove: (id: string) => api.del<void>(`/users/${encodeURIComponent(id)}`),
	resetPassword: (id: string) =>
		api.post<{ password: string }>(`/users/${encodeURIComponent(id)}/password/reset`)
};

export const inviteAdmin = {
	list: () => api.get<Page<Invite>>('/invites').then((page) => page.items),
	issue: (body: IssueInvite) => api.post<IssuedInvite>('/invites', body),
	revoke: (id: string) => api.del<void>(`/invites/${encodeURIComponent(id)}`),
	redeem: (token: string, username: string, password: string) =>
		api.post<User>(`/invites/${encodeURIComponent(token)}/redeem`, { username, password })
};

/** How an audited action ended. A job-backed entry is `requested` until its job finishes. */
export type AuditOutcome = 'requested' | 'succeeded' | 'failed' | 'cancelled';

/** One row of the permanent trail. `actor` and `instance` are the names at the time of the
 * event, and null once the user or instance the row describes is gone; the ids stay. */
export interface AuditEntry {
	id: string;
	user_id: string | null;
	actor: string | null;
	instance_id: string | null;
	instance: string | null;
	action: string;
	detail: string | null;
	ip: string | null;
	outcome: AuditOutcome | null;
	job_id: string | null;
	job_error: string | null;
	created_at: string;
}

/** The filter allowlist the daemon accepts. Anything else is a 400. `since` is inclusive and
 * `until` exclusive, both RFC 3339. */
export interface AuditFilter {
	instance_id?: string;
	user_id?: string;
	action?: string;
	since?: string;
	until?: string;
}

export interface AuditPage {
	items: AuditEntry[];
	next_cursor: string | null;
}

export interface AuditSubject {
	id: string;
	name: string;
}

/** What the trail contains, including users and servers that no longer exist. */
export interface AuditFilters {
	actions: string[];
	actors: AuditSubject[];
	instances: AuditSubject[];
}

function auditQuery(filter: AuditFilter, cursor?: string): string {
	const query = new URLSearchParams();
	for (const [key, value] of Object.entries(filter)) if (value) query.set(key, value);
	if (cursor) query.set('cursor', cursor);
	return query.toString();
}

export const auditLog = {
	list: (filter: AuditFilter, cursor?: string, signal?: AbortSignal) =>
		api.get<AuditPage>(`/audit?${auditQuery(filter, cursor)}`, signal),
	filters: (signal?: AbortSignal) => api.get<AuditFilters>('/audit/filters', signal),
	/** A plain href: the browser downloads it with the session cookie it already has. */
	exportUrl: (filter: AuditFilter) => {
		const query = auditQuery(filter);
		return apiUrl(`/audit/export${query ? `?${query}` : ''}`);
	}
};

export const keyAdmin = {
	/** Publishes a new derived-key generation and re-encrypts every stored secret under it
	 * (`10 §3.3`). Retrying after an interrupted run continues the same generation. */
	rotate: () => api.post<Job>('/admin/keys/rotate')
};

export type ExportMode = 'light' | 'full';

/** The newest finished installation export. */
export interface InstallExport {
	filename: string;
	mode: ExportMode;
	size_bytes: number;
	created_at: string;
}

export const installExport = {
	/** Writes an export as a job. It holds every server's lock while it runs. */
	create: (mode: ExportMode) => api.post<Job>('/admin/export', { mode }),
	/** The newest export, null when there is none. */
	latest: (signal?: AbortSignal) =>
		api.get<{ latest: InstallExport | null }>('/admin/export', signal),
	/** A plain href: the browser downloads it with the session cookie it already has. */
	downloadUrl: apiUrl('/admin/export/download')
};

export type CacheKind = 'mod_archive' | 'game_build' | 'setup_blob' | 'partial_download';

/**
 * One cached file or directory and who still uses it. `prunable` says a prune now removes it;
 * `prunable_at` is null while in use.
 */
export interface CacheEntry {
	kind: CacheKind;
	name: string;
	registry: string | null;
	size_bytes: number;
	reclaimable_bytes: number;
	in_use: boolean;
	prunable: boolean;
	servers: { id: string; name: string }[];
	setups: number;
	prunable_at: string | null;
	/** The version of a game build the panel has read. */
	game_version: string | null;
	/** The servers a game build is kept for besides the ones running it: as one they ran before, or
	 * for a version someone keeps. */
	held_for: { id: string; name: string }[];
	/** The versions saved on a game build, newest first. Only a kept one keeps it. */
	versions: CacheVersion[];
	/** From when a game build no server runs can be deleted on its own; null for anything else. */
	deletable_at: string | null;
}

/** A saved version of a server, as the cache names it. */
export interface CacheVersion {
	id: string;
	name: string;
	server: { id: string; name: string };
	/** Marked to be kept, and its game build with it. */
	kept: boolean;
}

export interface CacheInventory {
	items: CacheEntry[];
	next_cursor: string | null;
	total: number | null;
	summary: { kind: CacheKind; count: number; size_bytes: number; reclaimable_bytes: number }[];
	grace_seconds: number;
}

export const caches = {
	/** Every cached mod archive, game build and setup file, with what pruning would free. */
	inventory: (signal?: AbortSignal) => api.get<CacheInventory>('/admin/cache', signal),
	/** Removes what nothing uses as a job. It holds every server's lock while it runs. */
	prune: () => api.post<Job>('/admin/cache/prune'),
	/** Deletes the given game builds alone as the same kind of job, whoever keeps them. */
	deleteBuilds: (builds: string[]) => api.post<Job>('/admin/cache/prune', { builds })
};

/**
 * What a deleted server left on disk. `name` and `deleted_at` come from the audit log and are
 * empty or null when it holds no deletion of that server.
 */
export interface Leftover {
	instance_id: string;
	name: string;
	deleted_at: string | null;
	worlds: string[];
	worlds_bytes: number;
	backups: number;
	backups_bytes: number;
	size_bytes: number;
}

export const leftovers = {
	/** Data directories and backup archives no server claims, largest first. */
	list: (signal?: AbortSignal) =>
		api.get<Page<Leftover>>('/admin/leftovers', signal).then((p) => p.items),
	/** Removes one deleted server's worlds and backup archives for good. */
	remove: (instanceId: string) =>
		api.del<void>(`/admin/leftovers/${encodeURIComponent(instanceId)}`)
};

/** One diagnosed fact. `status` and `source` are closed sets the backend owns. */
export interface DiagnosticCheck {
	id: string;
	group: string;
	title: string;
	status: 'ok' | 'warn' | 'fail' | 'unknown';
	source: 'live' | 'startup' | 'job' | 'config';
	detail: string;
	/** Verbatim output from whatever was probed. Absent from the support bundle. */
	diagnostic?: string;
	remedy?: string;
	/** A guide explaining the remedy, where there is one. */
	docs?: string;
	measured_at?: string;
	last_successful_sync_at?: string;
}

export interface DiagnosticInstance {
	id: string;
	name: string;
	state: InstanceState;
	image: string;
	base_port: number;
	expected_ports: number[];
	bound_ports: number[] | null;
	mods: number;
	mods_error?: string;
	inspection_error?: string;
	exit_code: number | null;
	oom_killed: boolean | null;
	restart_count: number | null;
	finished_at?: string;
	restart_required: boolean;
	pending_restart: boolean;
	running: boolean;
	log_reader_attached: boolean;
	server_free_bytes: number | null;
	port_issue?: string;
	image_issue?: string;
	runtime_issue?: string;
}

export interface DiagnosticsReport {
	generated_at: string;
	build: { version: string; commit: string; built_at: string; modified: boolean; go: string };
	started_at: string;
	checks: DiagnosticCheck[];
	instances: DiagnosticInstance[];
	migrations: string[];
	failed_jobs: { id: string; kind: string; instance_id?: string }[];
}

export const diagnostics = {
	read: () => api.get<DiagnosticsReport>('/admin/diagnostics'),
	/** The deep checks spawn containers, so they are a job rather than a request. */
	run: () => api.post<Job>('/admin/diagnostics/run'),
	/** A plain href: the browser downloads it with the session cookie it already has. */
	bundleUrl: () => apiUrl('/admin/diagnostics/bundle')
};

/** What the Discord bot is doing now. */
export interface DiscordStatus {
	state: 'disabled' | 'connecting' | 'connected' | 'failed';
	bot_name?: string;
	application_id?: string;
	error?: string;
}

/** A Discord server, or one channel in it, and the panel servers its commands reach. An empty
 * `channel_id` covers every channel of the Discord server. */
export interface DiscordLink {
	guild_id: string;
	channel_id: string;
	allow_start: boolean;
	instance_ids: string[];
}

/** The bot's settings. The token is never returned; `configured` says whether one is stored. */
export interface DiscordSettings {
	configured: boolean;
	enabled: boolean;
	links: (DiscordLink & { id: string })[];
	/** Discord user or role IDs whose holders may run the bot's admin commands. */
	admin_ids: string[];
	/** The zone the times bot admins type are read in. */
	timezone: string;
	status: DiscordStatus;
	invite_url?: string;
}

/** A whole settings document. An absent or empty `token` keeps the stored one. */
export interface DiscordInput {
	token?: string;
	enabled: boolean;
	links: DiscordLink[];
	admin_ids: string[];
	timezone: string;
}

export const discordAdmin = {
	get: () => api.get<DiscordSettings>('/admin/discord'),
	save: (body: DiscordInput) => api.put<DiscordSettings>('/admin/discord', body),
	remove: () => api.del<void>('/admin/discord')
};

/** A planned power cut: every running server stops at `stop_at`, and players are warned at
 * `warn_at`. `created_by_username` names the panel account that planned it, `created_by_name`
 * anyone else, such as a Discord admin. */
export interface PlannedShutdown {
	id: string;
	power_off_at: string;
	stop_at: string;
	warn_at: string;
	created_by_username: string | null;
	created_by_name: string;
}

export const shutdowns = {
	list: () => api.get<Page<PlannedShutdown>>('/admin/shutdowns').then((page) => page.items),
	/** `local_time` is a `datetime-local` value read on the clock of `timezone`. */
	create: (local_time: string, timezone: string) =>
		api.post<PlannedShutdown>('/admin/shutdowns', { local_time, timezone }),
	remove: (id: string) => api.del<void>(`/admin/shutdowns/${encodeURIComponent(id)}`)
};

/** The Valmin version the panel runs, and the newest release when that is newer. */
export interface ReleaseStatus {
	running: string;
	/** Null when there is no newer release, and when the panel does not know. */
	newer: { version: string; url: string } | null;
}

/** Needs `panel.settings`. */
export const releaseStatus = () => api.get<ReleaseStatus>('/release');
