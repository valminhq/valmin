import { api, apiUrl } from './client';
import { ApiError } from './errors';
import type { ModSource } from './mods';
import type { AroundStop, Job, JobEntry, Page, PlayerWait } from './types';

/** One line of `GET /instances/{id}/logs`. No `seq`: these come from Docker, while sequence
 * numbers belong to the panel's ring buffer, so the two cannot be spliced together. */
export interface LogLine {
	ts: string;
	stream: 'stdout' | 'stderr';
	line: string;
}

/** One explained cause of a failed or degraded start. The daemon writes every word of it. */
export interface Finding {
	code: string;
	severity: 'error' | 'warning';
	title: string;
	detail: string;
	fixes: string[];
	/** The log line the finding rests on. */
	evidence?: string;
	/** What failed only as a consequence of this finding. */
	related?: string[];
	/** Where the fix happens. */
	target?: 'mods' | 'settings';
	/** The installed mod at fault, by its full name, when one is known. */
	mod?: string;
}

/** What changed on a server before the start its findings are about, newest first. */
export interface StartChanges {
	/** Mod changes, game updates and setup restores that succeeded. */
	jobs: Job[];
	/** Config files saved in the panel; empty for a user who may not read them. */
	configs: { file: string; saved_at: string; saved_by: string }[];
	/** How many changes both lists leave out. */
	more: number;
	/** Whether the server had already started once with these changes. */
	started_since: boolean;
	/** Whether something changed after the start, so the findings may no longer hold. */
	changed_after: boolean;
	/** The version saved before the changes; null when there is none to roll back to. */
	undo: { setup_id: string; name: string; partial: boolean } | null;
}

/** `GET /instances/{id}/diagnosis`: why the current start failed, most actionable first. */
export interface Diagnosis {
	findings: Finding[];
	checked_at: string;
	/** Null without findings, or when no change is on record. */
	changes: StartChanges | null;
}

/** `GET /instances/{id}/stats`, the one-shot read behind subscribe-then-fetch for a graph.
 * Every number is nullable: a stopped server has no resource usage, and a zero would read as
 * one. */
export interface StatsReading {
	available: boolean;
	ts: string | null;
	cpu_pct: number | null;
	mem_bytes: number | null;
	mem_limit: number | null;
	mem_pct: number | null;
	/** Players connected, or null when the panel cannot say. Render "unknown", never 0. */
	players: number | null;
	/** When the server last finished saving its world since it started, null when no save was seen. */
	last_saved_at: string | null;
	/** Whether the server loaded its saved world since it started: false when it opened a new one, null
	 * when its log has shown neither. */
	world_loaded: boolean | null;
	/** Network traffic since the previous sample; null until there is one, and after a restart. */
	rx_bytes_per_second: number | null;
	tx_bytes_per_second: number | null;
}

export interface CommandCapabilities {
	command_channel: 'rcon' | 'none';
	detected: boolean;
	allowed_commands: string[];
	allowed_actions: string[];
	/** Which world-maintenance mods the server has installed. */
	world_tools: { upgrade_world: boolean; fresh_world: boolean };
	/** The installed ValminEye version, or null without the plugin. */
	valmin_eye: string | null;
	/** The full name of the mod that provides each capability. */
	packages: { rcon: string; upgrade_world: string; fresh_world: string; valmin_eye: string };
}

/** One world-maintenance action a mod runs inside the server. */
export interface WorldToolRequest {
	tool: 'upgrade_world' | 'fresh_world';
	action: 'zones_reset' | 'upgrade' | 'world_clean' | 'run';
	operation?: string;
	min_distance_m?: number;
	/** Stops a running server first. */
	stop?: boolean;
}

export interface CommandResult {
	accepted: boolean;
	output: string;
}

/** One measurement behind a reachability verdict. */
export interface ReachabilityStep {
	name: string;
	status: 'ok' | 'warn' | 'unknown';
	detail: string;
}

/** The answer to a reachability check. `public_address` is where players connect directly,
 * absent when the host's address is unknown or the server joins by code. */
export interface Reachability {
	status: 'ok' | 'warn' | 'unknown';
	public_address?: string;
	detail: string;
	remedy?: string;
	steps: ReachabilityStep[];
	checked_at: string;
}

/** Every state a server can be in, as the daemon reports it. */
export const instanceStates = [
	'created',
	'provisioning',
	'stopped',
	'starting',
	'running',
	'stopping',
	'backing_up',
	'restoring',
	'updating',
	'deleting',
	'error'
] as const;
export type InstanceState = (typeof instanceStates)[number];

/** An instances row as `GET /instances` serves it (`04 §2`). `password` is deliberately absent:
 * it has its own audited endpoint (`11 §9`), and a missing field cannot be rendered by
 * accident. */
export interface Instance {
	id: string;
	name: string;
	state: InstanceState;
	base_port: number;
	server_name: string;
	world_name: string;
	public: boolean;
	crossplay: boolean;
	crossplay_instance_id: string;
	/** This boot's crossplay join code, read from the server's log. Null until the session
	 * logs one, and null again after a restart until the new session does. */
	crossplay_join_code: string | null;
	/** The server logged that code without an address, so players may not be able to join. */
	crossplay_address_missing: boolean;
	preset?: string;
	modifiers?: string;
	extra_args?: string;
	modded: boolean;
	restart_required: boolean;
	/** A config or mod change, or a queued mod change, waiting for the next start. Raises no
	 * alert, unlike restart_required. */
	pending_restart: boolean;
	mem_limit_mb: number;
	cpu_limit: number | null;
	game_build_id?: string;
	/** The Steam branch the next install or game update fetches. */
	game_branch: string;
	/** How many rolling backups the game keeps beside the world. */
	game_backups: number;
	/** Retention, counted per class (`02 §4.4` step 7). Zero keeps everything in that class. */
	backup_keep_cold: number;
	backup_keep_hot: number;
	/** For how many earlier days and weeks one consistent backup is also kept; 0 is off. */
	backup_keep_daily: number;
	backup_keep_weekly: number;
	backup_on_restart: boolean;
	/** Minutes with no players after which the running server is stopped; 0 is off. */
	auto_stop_minutes: number;
	/** What happens to a running server whose log has gone quiet: nothing, an alert, or a restart. */
	watchdog: WatchdogMode;
	/** What a mod install, removal or update saves of the setup before it changes anything. */
	setup_before_update: SetupBeforeUpdate;
	/** How many automatic setups the server keeps. */
	setup_versions_kept: number;
	/** How many of those, newest first, keep their world backup. */
	setup_worlds_kept: number;
	/** How many game builds the server ran before this one stay, with the versions saved on them last. */
	game_builds_kept: number;
	remote_backup_enabled: boolean;
	remote_keep_cold: number;
	remote_keep_hot: number;
	remote_keep_snapshots: number;
	/** Whether this server's status is readable without signing in. Off unless an admin turned
	 * it on; it is the whole authorization for that route (`ADR-156`). Distinct from `public`,
	 * which is the game's own community-browser listing. */
	status_published: boolean;
	/** Plain text shown on the public status page: an announcement, and how to join. Empty
	 * when unset. */
	status_notice: string;
	status_connect_info: string;
	/** Whether the status page shows how to join, and the current profile code. */
	status_show_join: boolean;
	status_show_modpack: boolean;
	/** The host name or IP address players connect to, without a port. Empty when unset. */
	join_host: string;
	/** The join host with the game port, ready to paste into the game. Null when no join host
	 * is set. */
	join_address: string | null;
	/** Starts the game through Steam and connects it to `join_address`. Null without a join
	 * address, for an IPv6 address, or with crossplay on. */
	steam_join_url: string | null;
	/** The server this one is an update-test copy of. Absent on an ordinary server. */
	test_of?: string;
	/** When the server opened a new world although it had a saved one, null once that is dealt with. */
	world_not_loaded_at: string | null;
	created_at: string;
	updated_at: string;
}

export interface LaunchOption {
	value: string;
	label: string;
}

/** `GET /game/options`, the measured launch vocabulary of `03 §1.3`. Served rather than
 * hardcoded here, since the frontend holds no Valheim knowledge (F2). */
export interface GameOptions {
	build: string;
	presets: string[];
	/** False: the preset list is confirmed but not exhaustive, and the UI says so. */
	presets_complete: boolean;
	modifier_keys: string[];
	modifier_values_measured: boolean;
	/** Each axis's values in slider order; the empty value is Normal, sent as no entry. */
	modifiers: { key: string; label: string; values: LaunchOption[] }[];
	/** World keys, held in the modifiers map as `"on"` when set. */
	world_keys: LaunchOption[];
	save_defaults: {
		save_interval_seconds: number;
		backups: number;
		backup_short_seconds: number;
		backup_long_seconds: number;
	};
	crossplay_untested: string[];
	min_password_length: number;
	min_memory_limit_mb: number;
	/** The package that gives a new world a chosen seed, and the longest seed it accepts. */
	custom_seed: { namespace: string; name: string; source: ModSource; max_length: number };
	/** Every Steam branch the last update check saw, public first; empty before the first
	 * check. A password branch is never listed. */
	branches: SteamBranch[];
}

/** A branch Steam lists for the dedicated server, with its description from Steam and when
 * Steam received its build. */
export interface SteamBranch {
	name: string;
	build_id: string;
	description?: string;
	build_updated_at?: string;
}

/** `GET /instances/{id}/disk`, allocated bytes as `du` reports them. Split by category because
 * they differ in what losing them costs: `server` is a re-download, `backups` is prunable,
 * `worlds` is gone for good (`02 §5`). */
export interface DiskUsage {
	total_bytes: number;
	server_bytes: number;
	worlds_bytes: number;
	logs_bytes: number;
	backups_bytes: number;
	/** What is left on the filesystem, which footprint cannot answer. Below the game's own
	 * floor the server runs normally and stops persisting the world silently, so this is the
	 * number that moves when that is about to happen and total_bytes is the one that does not
	 * (`03 §3.4`). */
	free_bytes: number;
	/** The floor the panel calls low, and whether free_bytes is under it. The decision is the
	 * panel's, so every surface gives the same answer. */
	alarm_bytes: number;
	low: boolean;
	/** What the server itself last reported about its own floors, or null if it has not. */
	server_thresholds: {
		available_bytes: number;
		blocked_below_bytes: number;
		warn_below_bytes: number;
	} | null;
	measured_at: string;
}

export interface CreateInstance {
	name: string;
	server_name: string;
	world_name: string;
	password: string;
	public: boolean;
	crossplay: boolean;
	preset?: string;
	modifiers?: Record<string, string>;
	mem_limit_mb?: number;
	cpu_limit?: number | null;
	start_after_provision?: boolean;
	/** Installed after provisioning and before the first start, so a mod affecting the world
	 * applies before the world is written. The daemon resolves each one's dependencies and
	 * refuses the whole request if any closure cannot be computed. */
	mods?: { full_name: string; version: string; source?: ModSource }[];
	/** Written to the custom seed package's config before the first start. Needs that package
	 * in `mods`, directly or as a direct dependency of one. */
	seed?: string;
	/** The Steam branch to install; public when absent. */
	game_branch?: string;
	/** Required by a password branch, refused for any other. */
	game_branch_password?: string;
	/** The backup policy, as `PatchInstance` names it; absent keeps the panel's default. */
	backup_keep_cold?: number;
	backup_keep_hot?: number;
	backup_on_restart?: boolean;
}

/** Whether count is a backup retention count the daemon takes: a whole number, 0 for all. */
export function validKeepCount(count: number | null): boolean {
	return count !== null && Number.isInteger(count) && count >= 0;
}

/** What a retention count field says when validKeepCount refuses it. */
export const keepCountError = 'Enter zero or a positive whole number.';

/** The launch fields `PATCH /instances/{id}` accepts from a settings screen. Absent means
 * unchanged (`11 §1.1`), so the form sends only what was touched. `world_name` is missing on
 * purpose: `-world` names the save file on disk, so a rename moves files rather than writing a
 * column (Q48). The resource fields the endpoint also takes belong to other capabilities. */
export interface PatchInstance {
	/** The panel name. Changing it needs no restart. */
	name?: string;
	server_name?: string;
	password?: string;
	public?: boolean;
	crossplay?: boolean;
	preset?: string;
	modifiers?: Record<string, string>;
	mem_limit_mb?: number;
	/** Null removes the CPU quota; absence leaves it unchanged. */
	cpu_limit?: number | null;
	/** How many rolling backups the game keeps, `GAME_BACKUPS_MIN` to `GAME_BACKUPS_MAX`. */
	game_backups?: number;
	/** Retention, counted per class: quiesced archives and hot copies never share a budget,
	 * or a burst of cheap hot copies evicts every archive worth restoring (`02 §4.4` step 7).
	 * Zero keeps everything in that class. */
	backup_keep_cold?: number;
	backup_keep_hot?: number;
	backup_keep_daily?: number;
	backup_keep_weekly?: number;
	/** Take a quiesced archive whenever this server restarts. Off by default: it makes every
	 * restart wait for the archive. */
	backup_on_restart?: boolean;
	remote_backup_enabled?: boolean;
	remote_keep_cold?: number;
	remote_keep_hot?: number;
	remote_keep_snapshots?: number;
	/** Publish or withdraw the unauthenticated status page for this server. */
	status_published?: boolean;
	/** The status page's text, at most `STATUS_TEXT_MAX` characters each. Empty clears it. */
	status_notice?: string;
	status_connect_info?: string;
	status_show_join?: boolean;
	status_show_modpack?: boolean;
	/** A host name or IP address without a port. Empty clears it. */
	join_host?: string;
	/** 0 turns auto-stop off; otherwise `AUTO_STOP_MIN` to `AUTO_STOP_MAX` minutes. */
	auto_stop_minutes?: number;
	/** `restart` needs the right to restart the server as well as to change its settings. */
	watchdog?: WatchdogMode;
	/** Needs the right to manage saved setups. */
	setup_before_update?: SetupBeforeUpdate;
	/** `SETUP_KEPT_MIN` to `SETUP_KEPT_MAX`; needs the right to manage saved setups. Lowering it
	 * removes the oldest automatic setups at once. */
	setup_versions_kept?: number;
	/** 0 to `SETUP_KEPT_MAX`; needs the right to manage saved setups. */
	setup_worlds_kept?: number;
	/** 0 to `GAME_BUILDS_KEPT_MAX`; needs the right to manage saved setups. */
	game_builds_kept?: number;
	/** The branch the next game update installs. Sent with the password for a password branch;
	 * a branch sent without one clears the stored password. */
	game_branch?: string;
	game_branch_password?: string;
}

/** The range of rolling backups the game may be told to keep. */
export const GAME_BACKUPS_MIN = 1;
export const GAME_BACKUPS_MAX = 50;

/** What the daemon does about a running server whose log has gone quiet. */
export type WatchdogMode = 'off' | 'alert' | 'restart';

/** What a mod change saves of the setup first: a full setup, a light one, or nothing beyond the
 * world backup an update takes. */
export type SetupBeforeUpdate = 'full' | 'light' | 'off';

/** The range of automatic setups a server may keep. */
export const SETUP_KEPT_MIN = 1;
export const SETUP_KEPT_MAX = 100;
/** The most older game versions a server may keep. */
export const GAME_BUILDS_KEPT_MAX = 10;

/** The range of idle minutes auto-stop accepts when it is on. */
export const AUTO_STOP_MIN = 5;
export const AUTO_STOP_MAX = 1440;

/** The longest notice or connection guidance the daemon accepts, in characters. */
export const STATUS_TEXT_MAX = 500;

/** What a group of files added to a server looks like, guessed from their names. */
export type AddedFilesKind = 'loader' | 'mod' | 'mod_files' | 'other';

/** Files added to a server that look like one thing. `files` names the first few of `file_count`. */
export interface AddedFilesGroup {
	kind: AddedFilesKind;
	/** The mod, package, folder or file; empty for the loader and for groups past the limit. */
	name: string;
	file_count: number;
	files: string[];
}

/** `GET /instances/{id}/update-preview` — what a game update does with the files that neither the
 * game nor an installed mod placed. */
export interface UpdatePreview {
	kept: AddedFilesGroup[];
	removed: AddedFilesGroup[];
	/** False when added files outside BepInEx cannot be told from the game's own. */
	removed_known: boolean;
}

/** `GET /instances/{id}/update-status` — the last successful observation of the instance's
 * branch, against what it has installed. The build fields are nullable: nothing has been
 * observed until a check has run, a failed check never replaces a good reading, and Steam
 * never lists a password branch's build. */
export interface UpdateStatus {
	installed_build_id: string | null;
	public_build_id: string | null;
	branch: string;
	branch_build_id: string | null;
	observed_at: string | null;
	update_available: boolean | null;
	/** The server skips the update: only a person installs it. While the branch's build is not known, it
	 * skips a newer build that may be it. */
	update_skipped: boolean;
	/** Updating would install an older build, which may not load the world. Null when either
	 * build is unknown. */
	older_build: boolean | null;
	/** The game versions of the installed build and the branch's, null for one the panel has not
	 * read. */
	installed_version: string | null;
	branch_version: string | null;
	/** Whether each of the two builds reads the server's world. One that does not starts a new, empty
	 * world, so the daemon refuses it. Null when that is not known. */
	world_fits_installed: boolean | null;
	world_fits_branch: boolean | null;
}

/** Why a start is refused when the installed game cannot read the server's world. Save versions
 * count up with the game; a game reads worlds up to its own. */
export interface WorldTooNew {
	/** The save version of the server's world. */
	world_version: number;
	/** The newest save version the installed game reads. */
	reads_up_to: number;
	/** The version of the installed game, null when it is not known. */
	game_version: string | null;
	/** The version of the game the world was last played with, null when it is not known. */
	world_game_version: string | null;
	/** The newest backup the installed game can read, null when there is none. */
	backup: { id: string; created_at: string } | null;
}

/** The refusal of a start whose game cannot read the server's world, null for any other failure. */
export function worldTooNewRefusal(err: unknown): WorldTooNew | null {
	if (!(err instanceof ApiError) || err.code !== 'world_too_new') return null;
	const { world_version, reads_up_to, game_version, world_game_version, backup } = err.details;
	if (typeof world_version !== 'number' || typeof reads_up_to !== 'number') return null;
	return {
		world_version,
		reads_up_to,
		game_version: typeof game_version === 'string' ? game_version : null,
		world_game_version: typeof world_game_version === 'string' ? world_game_version : null,
		backup: readableBackup(backup)
	};
}

/** The backup a refusal names, null when it names none. */
function readableBackup(value: unknown): WorldTooNew['backup'] {
	if (typeof value !== 'object' || value === null || !('id' in value) || !('created_at' in value)) {
		return null;
	}
	const { id, created_at } = value;
	return typeof id === 'string' && typeof created_at === 'string' ? { id, created_at } : null;
}

/** One of the game's recent patch posts, `GET /game/patch-notes`. `text` is plain lines. */
export interface PatchNote {
	title: string;
	url: string;
	published_at: string;
	text: string;
}

/** Where Steam posts the game's news, for when the patch notes could not be fetched. */
export const STEAM_NEWS_URL = 'https://store.steampowered.com/news/app/892970';

/** A package whose version differs between a server and its update-test copy. */
export interface UpdateTestModChange {
	full_name: string;
	from?: string;
	to: string;
	/** The registry the copy's files came from. */
	source: ModSource;
}

/** A mod the copy's loader said it could not load, with the loader's own line. */
export interface UpdateTestFailure {
	full_name: string;
	load_error: string;
}

/** A plugin that threw while loading on the copy, with the exception. `before` is what the
 * server's own last start said about it: loaded without this crash, crashed the same way, or
 * unknown. */
export interface UpdateTestCrash {
	name: string;
	version: string;
	load_error: string;
	before: 'loaded' | 'crashed' | 'unknown';
}

/** `needs_look` is a test that found nothing broken but could not confirm the update works. */
export type UpdateTestResult = 'passed' | 'needs_look' | 'failed';

/** What `GET /instances/{id}/update-test` reports about the copy. Build ids are empty and the
 * lists empty while the copy is still being created. */
export interface UpdateTest {
	copy_id: string;
	copy_name: string;
	copy_state: InstanceState;
	copy_port: number;
	copy_mem_limit_mb: number;
	copy_cpu_limit: number | null;
	branch: string;
	source_build_id: string;
	copy_build_id: string;
	/** Whether the copy runs a newer game build than the server, which an apply then installs. */
	game_newer: boolean;
	/** Whether the copy can be applied now: it is settled and its test ran to the end. */
	applicable: boolean;
	/** Why the copy cannot be applied, null when it can. */
	apply_blocker: string | null;
	/** How the test came out, null while it runs and for one a person started that did not run to
	 * the end. Only a passed test is ever applied on its own. */
	result: UpdateTestResult | null;
	/** What speaks against the test, as phrases; empty for one that passed. */
	problems: string[];
	/** The test failed because the copy started a new world instead of loading the server's. */
	new_world: boolean;
	mod_changes: UpdateTestModChange[];
	failed: UpdateTestFailure[];
	not_seen: string[];
	/** The plugins that crashed while loading, which the loader counts as loaded. */
	crashed: UpdateTestCrash[];
	/** Null until the copy's loader has written a log. */
	plugin_load: {
		observed_at: string;
		declared: number | null;
		loaded: number;
		failed: number;
		/** Whether the loader logged that it finished; until then the counts are partial. */
		complete: boolean;
	} | null;
	/** Whether the copy runs the mod framework; without it there is no loader log to read. */
	modded: boolean;
	/** Whether a schedule made the copy, so that schedule's next run replaces it. */
	made_by_schedule: boolean;
}

/** A container carrying this panel's labels that no instance row claims (`08 §6.1`). With no
 * row to belong to, the list is the only place it can appear. */
export interface Orphan {
	container_id: string;
	name: string;
	instance_id: string;
	base_port: number;
	running: boolean;
}

export interface AdoptionPreview extends Orphan {
	crossplay_instance_id: string;
	game_build_id: string;
	modded: boolean;
	required_fields: string[];
}

export interface AdoptInstance {
	name: string;
	server_name: string;
	world_name: string;
	password: string;
	public: boolean;
	crossplay: boolean;
	preset: string;
	modifiers: Record<string, string>;
	extra_args: string;
	mem_limit_mb: number;
	cpu_limit: number | null;
}

/** Admin-only: the endpoint is gated on the never-grantable `instance.adopt`. */
export const orphans = () => api.get<Page<Orphan>>('/instances/orphans').then((p) => p.items);

export const adoption = {
	preview: (containerID: string) =>
		api.get<AdoptionPreview>(`/orphans/${encodeURIComponent(containerID)}`),
	adopt: (containerID: string, body: AdoptInstance) =>
		api.post<Job>(`/orphans/${encodeURIComponent(containerID)}`, body),
	/** Removes an orphan container that cannot be recovered; its files stay on disk. */
	remove: (containerID: string) => api.del<void>(`/orphans/${encodeURIComponent(containerID)}`)
};

export const instances = {
	list: () => api.get<Page<Instance>>('/instances').then((p) => p.items),
	get: (id: string) => api.get<Instance>(`/instances/${id}`),
	options: () => api.get<GameOptions>('/game/options'),
	/** The last `tail` recorded lines, or with `q` the last `tail` lines of the whole log that
	 * contain it, ignoring case. */
	logs: (id: string, tail = 500, q = '') => {
		const params = new URLSearchParams({ tail: String(tail) });
		if (q !== '') params.set('q', q);
		return api.get<Page<LogLine>>(`/instances/${id}/logs?${params}`).then((p) => p.items);
	},
	/** Plain hrefs: the browser downloads them with the session cookie it already has. */
	logDownloadUrl: (id: string) => apiUrl(`/instances/${id}/logs/download`),
	loaderLogUrl: (id: string) => apiUrl(`/instances/${id}/loader-log`),
	diagnosis: (id: string) => api.get<Diagnosis>(`/instances/${id}/diagnosis`),
	stats: (id: string) => api.get<StatsReading>(`/instances/${id}/stats`),
	capabilities: (id: string) => api.get<CommandCapabilities>(`/instances/${id}/capabilities`),
	command: (id: string, command: string) =>
		api.post<CommandResult>(`/instances/${id}/commands`, { command }),
	/** Stops a running server when asked, backs up the world, starts the server and runs the
	 * tool's command. */
	runWorldTool: (id: string, request: WorldToolRequest) =>
		api.post<Job>(`/instances/${id}/world-tools`, request),
	/** Not folded into stats(): that one is an in-memory sample, this one walks the instance's
	 * tree. Read it on demand, never on a poll. */
	disk: (id: string) => api.get<DiskUsage>(`/instances/${id}/disk`),
	/** The server's game password. Every read is audited, so call it on request only. */
	password: (id: string) =>
		api.get<{ password: string }>(`/instances/${id}/password`).then((r) => r.password),
	/** Whether players outside the host can find this server, measured from the panel host.
	 * Every call makes outbound requests and is rate limited, so call it on request only. */
	reachability: (id: string) => api.get<Reachability>(`/instances/${id}/reachability`),
	/** What is actually in this server's savedir. The answer to a backup that refuses to
	 * verify: the world may be under another name, in another directory, or absent. */
	worlds: (id: string) =>
		api.get<Page<WorldOnDisk>>(`/instances/${id}/worlds`).then((p) => p.items),
	/** This instance's job history, newest first. The only place `registration unconfirmed`
	 * (ADR-043) and `clean=false` (`12 §3.4`) are reported. `scheduled` keeps only the runs a
	 * schedule enqueued. */
	jobs: (id: string, limit = 20, scheduled = false) =>
		api
			.get<Page<Job>>(`/instances/${id}/jobs?limit=${limit}${scheduled ? '&scheduled=true' : ''}`)
			.then((p) => p.items),
	/** One page of this instance's job history with the cursor for the next, newest first.
	 * `since` (inclusive) and `until` (exclusive) keep the jobs that finished then, or were
	 * created then while unfinished. `nested` puts the steps of a job inside it. */
	jobPage: (
		id: string,
		limit: number,
		cursor?: string | null,
		filter: { since?: string; until?: string; nested?: boolean } = {}
	) => {
		const { nested, ...window } = filter;
		const params = new URLSearchParams({ limit: String(limit), ...window });
		if (nested) params.set('nested', 'true');
		if (cursor) params.set('cursor', cursor);
		return api.get<Page<JobEntry>>(`/instances/${id}/jobs?${params}`);
	},

	// Every one of these returns a job, never the resource (ADR-028, `11 §3`). The job holds its
	// lock, so a second click is `409 job_in_progress` rather than a second run.
	create: (body: CreateInstance) => api.post<Job>('/instances', body),
	/** The exception: this writes columns, so it returns the row rather than a job. The container
	 * catches up on the next start, which rebuilds it if the row no longer describes it
	 * (ADR-118, ADR-121). */
	patch: (id: string, body: PatchInstance) => api.patch<Instance>(`/instances/${id}`, body),
	/** `POST /instances/{id}/worlds/import` (`11 §8.3`). Every part is sent under one field name,
	 * since the daemon keys on each part's filename; a zip of a whole save folder arrives the
	 * same way. `allow_backup_variant` carries the explicit choice `03 §4.1` rule 5 requires,
	 * which cannot be inferred from the bytes.
	 *
	 * The third argument to `append` is the part's filename, and for a folder upload it has to
	 * be `webkitRelativePath`: a 1.0 world is a directory whose name is the world's name, and
	 * `file.name` is only the leaf (`03 §4`, ADR-180). */
	importWorld: (id: string, files: File[], allowBackupVariant: boolean) => {
		const form = new FormData();
		for (const file of files) form.append('file', file, file.webkitRelativePath || file.name);
		return api.upload<Job>(
			`/instances/${id}/worlds/import?allow_backup_variant=${allowBackupVariant}`,
			form
		);
	},
	updatePreview: (id: string) => api.get<UpdatePreview>(`/instances/${id}/update-preview`),
	updateStatus: (id: string) => api.get<UpdateStatus>(`/instances/${id}/update-status`),
	/** `confirm_modded` is the operator answering for a modded server, which the daemon
	 * refuses without (`03 §8`). Replaying mods onto a new build is what makes the update
	 * risky, so the question is asked rather than inferred. */
	updateGame: (
		id: string,
		confirmModded: boolean,
		choice?: AroundStop & {
			/** Installs a build that cannot read the server's world, once confirmed. */
			allow_new_world?: true;
		}
	) => api.post<Job>(`/instances/${id}/update`, { confirm_modded: confirmModded, ...choice }),
	/** Leaves one game build alone: nothing offers or installs it unless a person asks. */
	skipUpdate: (id: string, buildId: string) =>
		api.put<void>(`/instances/${id}/update-skip`, { build_id: buildId }),
	/** Ends every game skip of the server. */
	allowUpdate: (id: string) => api.del<void>(`/instances/${id}/update-skip`),
	patchNotes: () => api.get<{ notes: PatchNote[] }>('/game/patch-notes'),
	/** The server's update-test copy, or null when it has none. */
	updateTest: async (id: string) =>
		(await api.get<{ test: UpdateTest | null }>(`/instances/${id}/update-test`)).test,
	/** Copies the server (running or not), puts the pending game build, mod updates or both on the
	 * copy and boots it. */
	startUpdateTest: (id: string, what: { game: boolean; mods: boolean }) =>
		api.post<Job>(`/instances/${id}/update-test`, what),
	/** Stops the server if it runs, installs what the copy runs, starts it again if it was
	 * running and deletes the copy. */
	applyUpdateTest: (id: string) => api.post<Job>(`/instances/${id}/update-test/apply`),
	start: (id: string) => api.post<Job>(`/instances/${id}/start`),
	/** Starts the server once although its game cannot read its world, which takes an administrator.
	 * With a backup first, the server is started only when that succeeds. */
	startAnyway: (id: string, backUpFirst: boolean) =>
		api.post<Job>(`/instances/${id}/start`, {
			allow_new_world: true,
			back_up_first: backUpFirst
		}),
	stop: (id: string, wait?: PlayerWait) => api.post<Job>(`/instances/${id}/stop`, wait),
	restart: (id: string, wait?: PlayerWait) => api.post<Job>(`/instances/${id}/restart`, wait),
	clone: (id: string, name: string, around?: AroundStop) =>
		api.post<Job>(`/instances/${id}/clone`, { name, ...around }),
	acknowledge: (id: string) => api.post<Instance>(`/instances/${id}/acknowledge`),
	/** Roll the server's world back to another world already in its savedir — the game's own
	 * rolling saves, in practice. The daemon snapshots what it replaces before it swaps. */
	restoreWorldOnDisk: (id: string, name: string, around?: AroundStop) =>
		api.post<Job>(`/instances/${id}/worlds/${encodeURIComponent(name)}/restore`, around),
	/** Goes on with the new world a server opened instead of its saved one. Ends the alert, touches no file. */
	keepWorld: (id: string) => api.post<Instance>(`/instances/${id}/worlds/keep`),
	/** Delete one world from the server's savedir. The daemon archives the savedir first, so
	 * deleting the loaded world resets the server and is still undoable. */
	deleteWorldOnDisk: (id: string, name: string) =>
		api.del<Job>(`/instances/${id}/worlds/${encodeURIComponent(name)}`),
	remove: (id: string, keepWorlds: boolean) =>
		api.del<Job>(`/instances/${id}?keep_worlds=${keepWorlds}`)
};

/** One world the panel can see in a server's savedir. A null size is a file that is not
 * there, which is not the same as an empty one. */
export interface WorldOnDisk {
	name: string;
	dir: string;
	/** `directory` is the layout Valheim 1.0 writes, `pair` the `.db`/`.fwl` of every build
	 * before it. Both exist in the field (`03 §4`). */
	layout: 'directory' | 'pair';
	/** Everything the world occupies. For a 1.0 world the `.db2` alone is a small part of it —
	 * the chunk files hold the rest — so this is what to show, never `db_bytes`. */
	bytes: number;
	db_bytes: number | null;
	fwl_bytes: number | null;
	modified_at: string;
	loaded: boolean;
	complete: boolean;
	/** One of the game's own rolling saves of a world. */
	game_backup: boolean;
}

/** The actions `allowed_actions` carries. The UI renders from these and never from a role,
 * typed so a component cannot invent one that never matches. */
export const actions = {
	view: 'instance.view',
	start: 'instance.start',
	stop: 'instance.stop',
	restart: 'instance.restart',
	create: 'instance.create',
	remove: 'instance.delete',
	clone: 'instance.clone',
	adopt: 'instance.adopt',
	settings: 'instance.settings',
	/** A server's own webhooks and the alert rules about it. */
	notificationsManage: 'notifications.manage',
	limits: 'instance.limits',
	worldImport: 'world.import',
	consoleRead: 'console.read',
	commandsSend: 'commands.send',
	statsRead: 'stats.read',
	modsList: 'mods.list',
	modsManage: 'mods.manage',
	playersManage: 'players.manage',
	configRead: 'config.read',
	configEdit: 'config.edit',
	configRaw: 'config.raw',
	backupsList: 'backups.list',
	backupsCreate: 'backups.create',
	backupsDownload: 'backups.download',
	/** Also what deletes an archive: `09 §3` names no delete action, and managing the
	 * catalogue is the capability restoring from it already implies (ADR-126). */
	backupsRestore: 'backups.restore',
	/** Saved setups capture and replace files and settings; only admins hold this action. */
	setupsManage: 'setups.manage',
	/** Never grantable: world tools send their commands over RCON unrestricted. */
	worldTools: 'world.tools',
	/** Never grantable (`09 §3.3`): an update replaces the whole server tree. */
	gameUpdate: 'instance.update',
	schedulesGlobal: 'schedules.global',
	grantsManage: 'grants.manage',
	usersManage: 'users.manage',
	invitesManage: 'invites.manage',
	auditRead: 'audit.read',
	panelSettings: 'panel.settings'
} as const;

/** An action a member may hold, as the daemon names it. */
export type Action = (typeof actions)[keyof typeof actions];

/** States in which the instance is mid-transition, so the buttons wait rather than race
 * (`12 §2.1`). */
const TRANSIENT = new Set<InstanceState>([
	'created',
	'provisioning',
	'starting',
	'stopping',
	'backing_up',
	'restoring',
	'updating',
	'deleting'
]);

export function isTransient(state: InstanceState): boolean {
	return TRANSIENT.has(state);
}

/** The sentence that says what state a server is in, to lead an explanation of what waits on it. */
export function stateSentence(state: InstanceState): string {
	if (state === 'error') return 'This server needs a check.';
	if (state === 'created') return 'This server is not set up yet.';
	return `This server is ${state.replaceAll('_', ' ')}.`;
}
