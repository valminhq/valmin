import { ApiError } from '#lib/api/errors.js';
import {
	modSources,
	sourceLabel,
	type InstalledMod,
	type KeptMember,
	type ModConflict,
	type ModInstallTarget,
	type ModSource,
	type ModSummary,
	type PackageVersion,
	type QueuedMod,
	type RegistryStatus
} from '#lib/api/mods.js';

/** The catalogue search that finds a package by its full name: the part after the namespace,
 * since the search matches mod names, not `Namespace-Name`. */
export const catalogueQuery = (fullName: string) => fullName.slice(fullName.indexOf('-') + 1);

export function modOffer(mod: ModSummary, installed: InstalledMod | undefined) {
	if (!installed) return 'install';
	if (installed.source !== mod.source) return 'other-source';
	// A sync between fetches can change the listing; hide the update until both reads
	// agree on the version this row would install.
	const newer = newerVersion(installed);
	return newer && newer === mod.latest_version ? 'update' : 'installed';
}

/** The newer version a mod can be updated to by hand, skipped or not, or an empty string. */
const newerVersion = (mod: InstalledMod) => mod.update_version || mod.skipped_version;

/** The install that updates a mod by hand, null when it has no newer version. */
export function installedUpdateTarget(mod: InstalledMod): ModInstallTarget | null {
	const newer = newerVersion(mod);
	if (!newer) return null;
	return {
		full_name: mod.full_name,
		source: mod.source,
		namespace: mod.namespace,
		name: mod.name || mod.full_name,
		latest_version: newer,
		is_deprecated: mod.is_deprecated
	};
}

export function catalogueStatus(
	registries: RegistryStatus[],
	selected: ModSource | null
): string | null {
	const rows = registries.filter((row) => selected === null || row.source === selected);
	if (selected && rows.some((row) => !row.enabled)) return `${sourceLabel[selected]} is disabled.`;
	const enabled = rows.filter((row) => row.enabled);
	const pending = enabled.filter((row) => !row.synced_at);
	if (pending.length === 0) return null;
	const names = pending.map((row) => sourceLabel[row.source]).join(' and ');
	return enabled.some((row) => row.synced_at)
		? `Partial catalogue. Waiting for ${names} to download.`
		: `Waiting for ${names} to download.`;
}

/** The registry most chosen mods come from, or '' with none. A tie goes to the registry the
 * source switch lists first, so badges do not move as mods come. */
export function mainSource(installed: readonly InstalledMod[]): string {
	const counts: Record<string, number> = {};
	for (const m of installed)
		if (m.installed_as !== 'dependency') counts[m.source] = (counts[m.source] ?? 0) + 1;
	const order = (source: string) => modSources.findIndex((s) => s.value === source);
	return (
		Object.entries(counts).sort((a, b) => b[1] - a[1] || order(a[0]) - order(b[0]))[0]?.[0] ?? ''
	);
}

/** The one thing a failed mod request knows that its generic message does not say: which
 * packages stand in the way, or which one is missing from the index. */
export function explainModError(err: unknown): string | null {
	if (!(err instanceof ApiError)) return null;
	const by = err.details.required_by;
	if (Array.isArray(by) && by.length > 0) {
		return `Still needed by ${by.join(', ')}. Remove or disable those first.`;
	}
	const off = err.details.disabled;
	if (Array.isArray(off) && off.length > 0) {
		return `${off.join(', ')} ${off.length === 1 ? 'is' : 'are'} disabled. Enable ${off.length === 1 ? 'it' : 'them'} first.`;
	}
	const locked = err.details.locked;
	if (typeof locked === 'string' && locked) {
		return `${locked} is locked. Unlock it to change its version.`;
	}
	const reason = err.details.reason;
	if (typeof reason === 'string' && reason) return reason;
	const missing = err.details.missing;
	return typeof missing === 'string' && missing ? `Not in the index: ${missing}.` : null;
}

/** Whether an installed mod did not load whole: the loader refused it or never named it, or it
 * crashed while loading. */
export const loadedBadly = (m: InstalledMod) =>
	m.load_status === 'failed' || m.load_status === 'not_seen' || m.load_status === 'crashed';

/** Whether an installed mod needs a look: it did not load whole, or its registry deprecated or
 * no longer lists it. */
export const hasProblem = (m: InstalledMod) => loadedBadly(m) || m.is_deprecated || m.not_indexed;

/** Whether errors in the loader log name a mod. It may still work, so this is no problem yet. */
export const hasLogErrors = (m: InstalledMod) => m.log_error_count > 0;

/** Whether Update all may move a mod when a newer version comes: it is enabled, unlocked, and
 * neither a modpack nor a mod following one. */
export const followsUpdates = (m: InstalledMod) =>
	m.enabled && !m.locked && !m.is_pack && !(m.pack && !m.pack_override);

/** What the installed list shows: every mod, those with a newer version, those whose newer
 * version is skipped, disabled ones, those that need a look, or those that errors in the loader
 * log name. */
export type InstalledFilter =
	'all' | 'updates' | 'skipped' | 'disabled' | 'problems' | 'log_errors';

/** The mods each filter lists. */
const filters: Record<InstalledFilter, (m: InstalledMod) => boolean> = {
	all: () => true,
	updates: (m) => m.update_version !== '',
	skipped: (m) => m.skipped_version !== '',
	disabled: (m) => !m.enabled,
	problems: hasProblem,
	log_errors: hasLogErrors
};

/** Whether a mod passes filter and the query typed, matched against its name and package name,
 * which carries the author. */
export function listedMod(m: InstalledMod, filter: InstalledFilter, query: string): boolean {
	const q = query.trim().toLowerCase();
	return filters[filter](m) && (!q || `${m.name} ${m.full_name}`.toLowerCase().includes(q));
}

const keptReasons: Record<KeptMember['reason'], string> = {
	locked: 'it is locked',
	manual: 'you installed this version yourself',
	newer: 'it is already newer',
	changed: 'it changed since the modpack installed it',
	disabled: 'it is disabled',
	required: 'another mod still needs it'
};

/** Why a modpack member stays at another version than the pack's, as one sentence. */
export function keptText(kept: KeptMember): string {
	const where = kept.pack_version
		? `stays at ${kept.version}, not the modpack's ${kept.pack_version}`
		: `${kept.version} stays although the modpack no longer includes it`;
	return `${where}: ${keptReasons[kept.reason]}.`;
}

/** A dependency a change would leave unmet, as one sentence. */
export function conflictText(conflict: ModConflict): string {
	const left = conflict.have ? `leaves it at ${conflict.have}` : 'removes it';
	const lock = conflict.locked ? ` ${conflict.dependency} is locked.` : '';
	return `${conflict.full_name} ${conflict.version} needs ${conflict.dependency} ${conflict.requires} or newer, and this change ${left}.${lock}`;
}

/** The enabled state a mod has once the queue runs: its queued switch, or as installed. */
export function enabledAfterQueue(mod: InstalledMod, queue: readonly QueuedMod[]): boolean {
	const queued = queue.find(
		(q) => q.full_name === mod.full_name && (q.action === 'enable' || q.action === 'disable')
	);
	return queued ? queued.action === 'enable' : mod.enabled;
}

/** How many of the versions a change lowers are named before only their number is given. */
const namedVersions = 3;

/** What Update all and schedules do about the mod versions a change moves away from, '' when there are none. */
export function leftVersionsText(left: readonly PackageVersion[]): string {
	if (left.length === 0) return '';
	const names = left.map((mod) => `${mod.full_name} ${mod.version}`);
	const last = names.pop();
	const skipped =
		left.length > namedVersions
			? `the versions of ${left.length} mods this moves away from`
			: names.length > 0
				? `${names.join(', ')} and ${last}`
				: last;
	return `Update all and schedules will skip ${skipped}, but still install newer versions.`;
}
