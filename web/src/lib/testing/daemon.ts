import { vi } from 'vitest';
import type { GameOptions, Instance } from '#lib/api/instances.js';
import type { Backup } from '#lib/api/backups.js';
import type { Job, MyPermissions, User } from '#lib/api/types.js';
import type { Grant } from '#lib/api/grants.js';
import type { SavedSetup } from '#lib/api/setups.js';
import type { Schedule } from '#lib/api/schedules.js';
import type { ManifestLaunch } from '#lib/api/manifest.js';
import type { InstalledMod, ModSummary } from '#lib/api/mods.js';
import type { CommandCapabilities, UpdateStatus } from '#lib/api/instances.js';

/** One request the screen under test sent, as the daemon received it. */
export interface Sent {
	method: string;
	/** Below `/api/v1`, without the query string: routes match on this. */
	path: string;
	query: URLSearchParams;
	headers: Record<string, string>;
	/** Parsed when the page sent JSON; the text itself for a raw `.cfg` write. */
	body: unknown;
}

type Handler = (request: Sent) => Response | Promise<Response>;

/**
 * A stand-in for the daemon behind `fetch`, so a screen test drives the real API client and
 * asserts on the requests that left the page — what the daemon would have acted on — rather
 * than on the code meant to build them. An unrouted request answers 404 with the panel's
 * envelope, the way the daemon answers a path it does not serve.
 */
export class FakeDaemon {
	readonly sent: Sent[] = [];
	private readonly routes = new Map<string, Handler>();

	/** Answers `method path` (the path below `/api/v1`) with handler, replacing any earlier one. */
	on(method: string, path: string, handler: Handler): this {
		this.routes.set(`${method} ${path}`, handler);
		return this;
	}

	/** Answers a job's row at `GET /jobs/{id}`, as a screen following it reads it. */
	job(row: Job): this {
		return this.on('GET', `/jobs/${row.job_id}`, () => Response.json(row));
	}

	/** Forgets every route and every request sent, for the next test. */
	reset(): void {
		this.routes.clear();
		this.sent.length = 0;
	}

	/** Every request of method to path, in the order the screen sent them. */
	requests(method: string, path: string): Sent[] {
		return this.sent.filter((r) => r.method === method && r.path === path);
	}

	install(): void {
		vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
			const url = new URL(String(input), 'http://localhost');
			const headers = { ...(init?.headers as Record<string, string> | undefined) };
			const json = (headers['Content-Type'] ?? '').includes('application/json');
			const request: Sent = {
				method: init?.method ?? 'GET',
				path: url.pathname.replace(/^\/api\/v1/, ''),
				query: url.searchParams,
				headers,
				body: json && typeof init?.body === 'string' ? JSON.parse(init.body) : init?.body
			};
			this.sent.push(request);
			const handler = this.routes.get(`${request.method} ${request.path}`);
			return handler ? handler(request) : envelope(404, 'not_found', 'Not found.');
		});
	}
}

/** The panel's error envelope (`11 §2.1`), with per-field problems on a 422 (`11 §2.4`). */
export function envelope(
	status: number,
	code: string,
	message: string,
	fields?: { field: string; code: string; message: string }[]
): Response {
	return Response.json(
		{ error: { code, message, request_id: 'req-test', details: fields ? { fields } : undefined } },
		{ status }
	);
}

export function instance(overrides: Partial<Instance> = {}): Instance {
	return {
		id: 'inst-a',
		name: 'inst-a',
		state: 'stopped',
		base_port: 2456,
		server_name: 'My Server',
		world_name: 'MyWorld',
		public: false,
		crossplay: false,
		crossplay_instance_id: '',
		crossplay_join_code: null,
		crossplay_address_missing: false,
		modded: false,
		restart_required: false,
		pending_restart: false,
		mem_limit_mb: 4096,
		cpu_limit: null,
		backup_keep_cold: 7,
		backup_keep_hot: 3,
		backup_keep_daily: 7,
		backup_keep_weekly: 4,
		backup_on_restart: false,
		auto_stop_minutes: 0,
		watchdog: 'off',
		setup_before_update: 'full',
		setup_versions_kept: 10,
		setup_worlds_kept: 3,
		game_builds_kept: 2,
		remote_backup_enabled: false,
		remote_keep_cold: 10,
		remote_keep_hot: 5,
		remote_keep_snapshots: 10,
		game_branch: 'public',
		game_backups: 4,
		status_published: false,
		status_show_join: false,
		status_show_modpack: false,
		status_notice: '',
		status_connect_info: '',
		join_host: '',
		join_address: null,
		steam_join_url: null,
		world_not_loaded_at: null,
		created_at: '2026-09-01T00:00:00Z',
		updated_at: '2026-09-01T00:00:00Z',
		...overrides
	};
}

export function gameOptions(overrides: Partial<GameOptions> = {}): GameOptions {
	return {
		build: '21981590',
		presets: ['casual', 'hard'],
		presets_complete: false,
		modifier_keys: ['combat'],
		modifier_values_measured: true,
		modifiers: [
			{
				key: 'combat',
				label: 'Combat',
				values: [
					{ value: 'easy', label: 'Easy' },
					{ value: '', label: 'Normal' },
					{ value: 'hard', label: 'Hard' }
				]
			}
		],
		world_keys: [{ value: 'nomap', label: 'No map' }],
		save_defaults: {
			save_interval_seconds: 1800,
			backups: 4,
			backup_short_seconds: 7200,
			backup_long_seconds: 43200
		},
		crossplay_untested: [],
		min_password_length: 5,
		min_memory_limit_mb: 2048,
		custom_seed: {
			namespace: 'DeeJay',
			name: 'CustomSeed',
			source: 'thunderstore',
			max_length: 10
		},
		branches: [
			{ name: 'public', build_id: '21981590' },
			{ name: 'default_old', build_id: '20460518', description: 'Previous stable' }
		],
		...overrides
	};
}

/** The permission set a signed-in member holding exactly `actions` on one instance sees, and
 * `global` for what belongs to no instance — creating a server, for one. */
export function permissions(
	instanceId: string,
	actions: string[],
	global: string[] = []
): MyPermissions {
	return {
		user_id: 'u-test',
		role: 'member',
		allowed_actions: global,
		instances: [{ instance_id: instanceId, allowed_actions: actions }]
	};
}

export function backup(overrides: Partial<Backup> = {}): Backup {
	return {
		id: 'bk-1',
		instance_id: 'inst-a',
		size_bytes: 3 * 1024 * 1024,
		sha256: 'ab',
		world_name: 'MyWorld',
		trigger: 'manual',
		consistent: true,
		created_at: '2026-09-20T12:00:00Z',
		confirmed_at: null,
		filename: 'inst-a-MyWorld-20260920T120000Z-bk-1.tar.gz',
		prunes_next: false,
		world_bytes: 2 * 1024 * 1024,
		world_version: null,
		game_version: null,
		fits_game: null,
		world_attention: [],
		world_check: overrides.world_attention?.length ? 'attention' : 'passed',
		world_unchecked: null,
		kept_for_setup: false,
		kept: false,
		mods_match_current: null,
		...overrides
	};
}

export function schedule(overrides: Partial<Schedule> = {}): Schedule {
	return {
		id: 'sch-1',
		instance_id: 'inst-a',
		kind: 'backup',
		cron: '00 04 * * *',
		enabled: true,
		last_run_at: null,
		next_run_at: '2026-11-29T04:00:00Z',
		created_by: null,
		created_by_username: null,
		timezone: 'UTC',
		wait_for_empty: true,
		max_deferral_seconds: 7200,
		unknown_players: 'wait',
		deferred_since: null,
		deferred_until: null,
		upcoming_runs: [],
		steps: null,
		apply: null,
		update_mods: null,
		wait_for_mod_release: null,
		...overrides
	};
}

export function job(overrides: Partial<Job> = {}): Job {
	return {
		job_id: 'job-1',
		kind: 'backup',
		status: 'running',
		progress: 0,
		scheduled: false,
		created_at: '2026-09-20T12:00:00Z',
		...overrides
	};
}

/** A signed-in account, a member with no preferences set. */
export function user(overrides: Partial<User> = {}): User {
	return {
		id: 'u-test',
		username: 'ada',
		role: 'member',
		disabled: false,
		owner: false,
		created_at: '2026-09-01T00:00:00Z',
		last_login_at: null,
		password_change_required: false,
		timezone: '',
		hour_cycle: '',
		date_order: '',
		...overrides
	};
}

/** The default user's viewer grant on inst-a, given by u-root and never expiring. */
export function grant(overrides: Partial<Grant> = {}): Grant {
	return {
		user_id: 'u-test',
		instance_id: 'inst-a',
		role: 'viewer',
		perms: [],
		granted_by: 'u-root',
		granted_at: '2026-09-01T00:00:00Z',
		expires_at: null,
		etag: '"v1"',
		...overrides
	};
}

/** An installed mod, chosen by the operator, enabled and loaded, with no update known. */
export function installedMod(overrides: Partial<InstalledMod> = {}): InstalledMod {
	return {
		full_name: 'Author-Farming',
		source: 'thunderstore',
		namespace: 'Author',
		name: 'Farming',
		version: '1.0.0',
		installed_as: 'explicit',
		update_version: '',
		skipped_version: '',
		held_back_by: null,
		is_deprecated: false,
		not_indexed: false,
		side: 'unknown',
		suggested_side: '',
		enabled: true,
		locked: false,
		is_pack: false,
		pack: '',
		pack_version: '',
		pack_override: false,
		installed_at: '2026-09-01T00:00:00Z',
		file_count: 1,
		config_file_count: 0,
		config_files: [],
		load_status: 'loaded',
		load_error: null,
		log_errors: [],
		log_error_count: 0,
		...overrides
	};
}

/** A setup an operator saved by hand, holding no mods and no world backup. */
export function savedSetup(overrides: Partial<SavedSetup> = {}): SavedSetup {
	return {
		id: 'setup-1',
		name: 'Before the update',
		created_at: '2026-09-20T12:00:00Z',
		created_by: 'ada',
		game_build_id: '21981590',
		game_version: null,
		game_files: 'held',
		world_name: 'MyWorld',
		world_backups_count: 0,
		world_backups_newest_at: null,
		config_tree: true,
		configs_truncated: false,
		automatic: false,
		light: false,
		world_pending: false,
		kept: false,
		mods: [],
		configs_digest: '',
		...overrides
	};
}

/** A server's command capabilities: RCON detected and usable, no world tools or ValminEye. */
export function capabilities(overrides: Partial<CommandCapabilities> = {}): CommandCapabilities {
	return {
		command_channel: 'rcon',
		detected: true,
		allowed_commands: [],
		allowed_actions: [],
		world_tools: { upgrade_world: false, fresh_world: false },
		valmin_eye: null,
		packages: {
			rcon: 'Tristan-ValheimRcon',
			upgrade_world: 'JereKuusela-Upgrade_World',
			fresh_world: 'sighsorry-FreshWorld',
			valmin_eye: 'valminhq-ValminEye'
		},
		...overrides
	};
}

/** A text resource as the daemon serves a raw `.cfg`: the bytes and the ETag guarding them. */
export function textResource(text: string, etag: string): Response {
	return new Response(text, {
		headers: { 'Content-Type': 'text/plain; charset=utf-8', ETag: etag }
	});
}

/** A member's permissions holding, on each server named in held, the actions listed for it. */
export function grants(held: Record<string, string[]>): MyPermissions {
	return {
		user_id: 'u-test',
		role: 'member',
		allowed_actions: [],
		instances: Object.entries(held).map(([instance_id, allowed_actions]) => ({
			instance_id,
			allowed_actions
		}))
	};
}

/** A manifest's launch settings. */
export function launch(overrides: Partial<ManifestLaunch> = {}): ManifestLaunch {
	return {
		server_name: 'My Server',
		world_name: 'MyWorld',
		public: false,
		crossplay: false,
		mem_limit_mb: 4096,
		cpu_limit: null,
		backup_keep_cold: 7,
		backup_keep_hot: 3,
		backup_on_restart: false,
		...overrides
	};
}

/** A catalogue entry, as a search returns it. */
export function modSummary(overrides: Partial<ModSummary> = {}): ModSummary {
	return {
		full_name: 'Author-Farming',
		source: 'thunderstore',
		namespace: 'Author',
		name: 'Farming',
		description: 'Crops.',
		latest_version: '2.1.0',
		downloads: 1200,
		rating: 5,
		is_deprecated: false,
		categories: [],
		icon_url: '',
		...overrides
	};
}

/** A server's game update status, with a newer public build waiting. */
export function updateStatus(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
	return {
		installed_build_id: '21981590',
		public_build_id: '22110001',
		branch: 'public',
		branch_build_id: '22110001',
		observed_at: '2026-09-24T08:00:00Z',
		update_available: true,
		update_skipped: false,
		older_build: false,
		installed_version: null,
		branch_version: null,
		world_fits_installed: null,
		world_fits_branch: null,
		...overrides
	};
}
