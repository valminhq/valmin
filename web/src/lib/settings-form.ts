import {
	AUTO_STOP_MAX,
	AUTO_STOP_MIN,
	GAME_BACKUPS_MAX,
	GAME_BACKUPS_MIN,
	GAME_BUILDS_KEPT_MAX,
	keepCountError,
	SETUP_KEPT_MAX,
	SETUP_KEPT_MIN,
	validKeepCount,
	type Instance,
	type PatchInstance,
	type WatchdogMode
} from '#lib/api/instances.js';
import { passwordProblem, validJoinHost } from '#lib/launch-rules.js';
import { cpuProblem, memoryProblem } from '#lib/limits.js';
import { decodeModifiers, setModifiers, type Modifiers } from '#lib/modifiers.js';

/** The auto-stop delay offered when auto-stop is turned on. */
export const DEFAULT_AUTO_STOP = 30;

/** The server settings form as the operator edits it. Numbers are undefined while a field is
 * blank; a password left blank keeps the current one. */
export interface SettingsDraft {
	panelName: string;
	serverName: string;
	password: string;
	isPublic: boolean;
	statusPublished: boolean;
	statusNotice: string;
	statusConnectInfo: string;
	statusShowJoin: boolean;
	statusShowModpack: boolean;
	joinHost: string;
	crossplay: boolean;
	preset: string;
	gameBackups: number | undefined;
	modifiers: Modifiers;
	memLimitMB: number | undefined;
	cpuLimit: number | undefined;
	keepCold: number | undefined;
	keepHot: number | undefined;
	keepDaily: number | undefined;
	keepWeekly: number | undefined;
	onRestart: boolean;
	remoteEnabled: boolean;
	remoteCold: number | undefined;
	remoteHot: number | undefined;
	remoteSnapshots: number | undefined;
	setupEnabled: boolean;
	setupPackages: boolean;
	setupVersions: number | undefined;
	setupWorlds: number | undefined;
	gameBuilds: number | undefined;
	autoStopOn: boolean;
	autoStopMinutes: number | undefined;
	watchdog: WatchdogMode;
	branch: string;
	branchPassword: string;
}

/** A field of the PATCH body, as the form names its changes. */
export type SettingsField = Exclude<keyof PatchInstance, 'game_branch_password'>;

/** The form filled from the daemon's row. */
export function fromRow(row: Instance): SettingsDraft {
	return {
		panelName: row.name,
		serverName: row.server_name,
		password: '',
		isPublic: row.public,
		statusPublished: row.status_published,
		statusNotice: row.status_notice,
		statusConnectInfo: row.status_connect_info,
		statusShowJoin: row.status_show_join,
		statusShowModpack: row.status_show_modpack,
		joinHost: row.join_host,
		crossplay: row.crossplay,
		preset: row.preset ?? '',
		gameBackups: row.game_backups,
		modifiers: decodeModifiers(row.modifiers),
		memLimitMB: row.mem_limit_mb,
		cpuLimit: row.cpu_limit ?? undefined,
		keepCold: row.backup_keep_cold,
		keepHot: row.backup_keep_hot,
		keepDaily: row.backup_keep_daily,
		keepWeekly: row.backup_keep_weekly,
		onRestart: row.backup_on_restart,
		remoteEnabled: row.remote_backup_enabled,
		remoteCold: row.remote_keep_cold,
		remoteHot: row.remote_keep_hot,
		remoteSnapshots: row.remote_keep_snapshots,
		setupEnabled: row.setup_before_update !== 'off',
		setupPackages: row.setup_before_update !== 'light',
		setupVersions: row.setup_versions_kept,
		setupWorlds: row.setup_worlds_kept,
		gameBuilds: row.game_builds_kept,
		autoStopOn: row.auto_stop_minutes > 0,
		autoStopMinutes: row.auto_stop_minutes > 0 ? row.auto_stop_minutes : DEFAULT_AUTO_STOP,
		watchdog: row.watchdog,
		branch: row.game_branch,
		branchPassword: ''
	};
}

/** What the form would send for every field: text trimmed, switches folded into the values
 * the daemon stores. */
function values(d: SettingsDraft): { [K in SettingsField]: PatchInstance[K] } {
	return {
		name: d.panelName.trim(),
		server_name: d.serverName.trim(),
		password: d.password,
		public: d.isPublic,
		status_published: d.statusPublished,
		status_notice: d.statusNotice.trim(),
		status_connect_info: d.statusConnectInfo.trim(),
		status_show_join: d.statusShowJoin,
		status_show_modpack: d.statusShowModpack,
		join_host: d.joinHost.trim(),
		crossplay: d.crossplay,
		preset: d.preset,
		game_backups: d.gameBackups,
		modifiers: setModifiers(d.modifiers),
		mem_limit_mb: d.memLimitMB,
		cpu_limit: d.cpuLimit ?? null,
		backup_keep_cold: d.keepCold,
		backup_keep_hot: d.keepHot,
		backup_keep_daily: d.keepDaily,
		backup_keep_weekly: d.keepWeekly,
		backup_on_restart: d.onRestart,
		remote_backup_enabled: d.remoteEnabled,
		remote_keep_cold: d.remoteCold,
		remote_keep_hot: d.remoteHot,
		remote_keep_snapshots: d.remoteSnapshots,
		setup_before_update: !d.setupEnabled ? 'off' : d.setupPackages ? 'full' : 'light',
		setup_versions_kept: d.setupVersions,
		setup_worlds_kept: d.setupWorlds,
		game_builds_kept: d.gameBuilds,
		auto_stop_minutes: d.autoStopOn ? d.autoStopMinutes : 0,
		watchdog: d.watchdog,
		game_branch: d.branch.trim()
	};
}

/** The fields whose value differs from the row's, in form order. A typed branch password
 * counts as a branch change. */
export function changedFields(d: SettingsDraft, row: Instance): SettingsField[] {
	const now = values(d);
	const saved = values(fromRow(row));
	const fields = (Object.keys(now) as SettingsField[]).filter(
		(field) => JSON.stringify(now[field]) !== JSON.stringify(saved[field])
	);
	if (d.branchPassword !== '' && !fields.includes('game_branch')) fields.push('game_branch');
	return fields;
}

/** The PATCH body: each changed field and nothing else. */
export function toPatch(d: SettingsDraft, changed: readonly SettingsField[]): PatchInstance {
	const now = values(d);
	const patch: PatchInstance = Object.fromEntries(changed.map((field) => [field, now[field]]));
	if (changed.includes('game_branch') && d.branchPassword !== '') {
		patch.game_branch_password = d.branchPassword;
	}
	return patch;
}

/** Whether n is a whole number from min to max. */
function within(n: number | undefined, min: number, max: number): boolean {
	return n !== undefined && Number.isInteger(n) && n >= min && n <= max;
}

/** What the form knows of the server that its own rules depend on. */
export interface SettingsLimits {
	minPassword: number;
	minMemory: number | undefined;
	worldName: string;
}

/** The problems the form can find before the daemon does, by field. The daemon checks every
 * rule again; these are the ones it serves or that are cheap to copy. */
export function settingsProblems(
	d: SettingsDraft,
	limits: SettingsLimits
): Partial<Record<SettingsField, string>> {
	const problems: Partial<Record<SettingsField, string>> = {};
	const password = passwordProblem({
		password: d.password,
		min: limits.minPassword,
		serverName: d.serverName.trim(),
		worldName: limits.worldName
	});
	if (password) problems.password = password;
	if (d.joinHost.trim() !== '' && !validJoinHost(d.joinHost.trim())) {
		problems.join_host =
			'Enter a host name or IP address without a port or http://, such as play.example.com.';
	}
	if (d.serverName.trim() === '') problems.server_name = 'Players need a name to find.';
	if (d.panelName.trim() === '') problems.name = 'Give this server a name.';
	const memory = memoryProblem(d.memLimitMB, limits.minMemory);
	if (memory) problems.mem_limit_mb = memory;
	if (!within(d.gameBackups, GAME_BACKUPS_MIN, GAME_BACKUPS_MAX)) {
		problems.game_backups = `Keep ${GAME_BACKUPS_MIN} to ${GAME_BACKUPS_MAX} backups.`;
	}
	const cpu = cpuProblem(d.cpuLimit);
	if (cpu) problems.cpu_limit = cpu;
	const counts: [SettingsField, number | null | undefined][] = [
		['backup_keep_cold', d.keepCold],
		['backup_keep_hot', d.keepHot],
		['backup_keep_daily', d.keepDaily],
		['backup_keep_weekly', d.keepWeekly],
		['remote_keep_cold', d.remoteCold],
		['remote_keep_hot', d.remoteHot],
		['remote_keep_snapshots', d.remoteSnapshots]
	];
	for (const [field, count] of counts) {
		if (!validKeepCount(count ?? null)) problems[field] = keepCountError;
	}
	if (!within(d.setupVersions, SETUP_KEPT_MIN, SETUP_KEPT_MAX)) {
		problems.setup_versions_kept = `Enter a whole number from ${SETUP_KEPT_MIN} to ${SETUP_KEPT_MAX}.`;
	}
	if (!within(d.setupWorlds, 0, SETUP_KEPT_MAX)) {
		problems.setup_worlds_kept = `Enter a whole number from 0 to ${SETUP_KEPT_MAX}.`;
	}
	if (!within(d.gameBuilds, 0, GAME_BUILDS_KEPT_MAX)) {
		problems.game_builds_kept = `Enter a whole number from 0 to ${GAME_BUILDS_KEPT_MAX}.`;
	}
	if (d.autoStopOn && !within(d.autoStopMinutes, AUTO_STOP_MIN, AUTO_STOP_MAX)) {
		problems.auto_stop_minutes = `Enter a whole number from ${AUTO_STOP_MIN} to ${AUTO_STOP_MAX}.`;
	}
	if (d.branch.trim() === '') problems.game_branch = 'Name the branch.';
	return problems;
}
