import type { CacheEntry, CacheVersion } from '#lib/api/admin.js';
import { formatBytes, formatInstant, gameBuildLabel, upperFirst } from '#lib/format.js';

/** An entry as listed: a game build by its version once that is known. */
export function itemName(e: CacheEntry): string {
	return e.kind === 'game_build' ? gameBuildLabel(e.game_version, e.name) : e.name;
}

/** Whether an entry is a game build no server runs, which can be deleted on its own. */
export const isOlderGame = (e: CacheEntry): boolean => e.deletable_at !== null;

/** Until when a game is too recently used to delete, null once it can go. */
export function heldUntil(e: CacheEntry): string | null {
	return e.deletable_at && Date.parse(e.deletable_at) > Date.now() ? e.deletable_at : null;
}

/** Most saved versions named for one game build. */
const namedVersions = 3;

/** A saved version with its server, whose names can repeat. */
const versionName = (v: CacheVersion): string => `“${v.name}” (${v.server.name})`;

/** The saved versions made on a game build, for one line: the newest three by name and how many more. */
export function versionNames(e: CacheEntry): string {
	const named = e.versions.slice(0, namedVersions).map(versionName);
	const more = e.versions.length - named.length;
	return [...named, ...(more > 0 ? [`${more} more`] : [])].join(', ');
}

/** Why an entry in use is kept, as a sentence without its full stop. Empty when nothing uses it. */
export function keptFor(e: CacheEntry): string {
	const users = e.servers.map((s) => s.name);
	if (e.setups > 0) users.push(e.setups === 1 ? '1 saved setup' : `${e.setups} saved setups`);
	const kept = e.versions.filter((v) => v.kept && e.held_for.some((s) => s.id === v.server.id));
	const older = e.held_for.filter((s) => !kept.some((v) => v.server.id === s.id));
	const reasons: string[] = [];
	if (users.length > 0) reasons.push(`used by ${users.join(', ')}`);
	if (older.length > 0)
		reasons.push(`kept as an older game of ${older.map((s) => s.name).join(', ')}`);
	if (kept.length > 0)
		reasons.push(`kept with ${kept.map(versionName).join(', ')}, which is marked Kept`);
	return upperFirst(reasons.join('; '));
}

/** Who keeps an entry, or why an unused one is still here. */
export function status(e: CacheEntry): string {
	if (e.in_use) return keptFor(e);
	if (!e.prunable) return `Recently used, can go after ${formatInstant(e.prunable_at ?? '')}`;
	if (e.reclaimable_bytes > 0) return `Unused, frees ${formatBytes(e.reclaimable_bytes)}`;
	return 'Unused; its bytes are shared with another item and counted there';
}
