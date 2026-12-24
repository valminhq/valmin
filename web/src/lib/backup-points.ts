import type { Backup, BackupRemoval, WorldCheck } from '#lib/api/backups.js';
import { formatInstant } from '#lib/format.js';

/** The archives an operator would recover from. Either is null when the list holds none. */
export interface RecoveryPoints {
	newest: Backup | null;
	newestConsistent: Backup | null;
}

/** When the archive last held the server's world: when a later backup confirmed it, or when it
 * was taken. */
export function freshAt(archive: Backup): string {
	return archive.confirmed_at ?? archive.created_at;
}

/**
 * Picks the freshest archive of any kind and the freshest consistent one, by freshAt, whatever
 * order the list arrives in. On equal times the earlier entry wins.
 */
export function recoveryPoints(list: Backup[]): RecoveryPoints {
	let newest: Backup | null = null;
	let newestConsistent: Backup | null = null;
	for (const archive of list) {
		const at = Date.parse(freshAt(archive));
		if (!newest || at > Date.parse(freshAt(newest))) newest = archive;
		if (archive.consistent && (!newestConsistent || at > Date.parse(freshAt(newestConsistent)))) {
			newestConsistent = archive;
		}
	}
	return { newest, newestConsistent };
}

const CHECK_LABEL: Record<WorldCheck, string> = {
	passed: 'Checked',
	attention: 'Needs a look',
	unchecked: 'Not checked'
};

/** What the world check says about an archive, with why when nobody read its world. */
export function worldCheckNote(archive: Pick<Backup, 'world_check' | 'world_unchecked'>): string {
	const label = CHECK_LABEL[archive.world_check];
	return archive.world_check === 'unchecked' && archive.world_unchecked
		? `${label}: ${archive.world_unchecked}`
		: label;
}

/** The game an archived world was last played with and its save version, as much as is known, or ''. */
export function playedOn(archive: Pick<Backup, 'game_version' | 'world_version'>): string {
	const { game_version: game, world_version: world } = archive;
	if (game === null) return world === null ? '' : `World version ${world}`;
	return world === null ? `Valheim ${game}` : `Valheim ${game} (world ${world})`;
}

const units: [unit: Intl.RelativeTimeFormatUnit, seconds: number][] = [
	['day', 86400],
	['hour', 3600],
	['minute', 60]
];
const relative = new Intl.RelativeTimeFormat('en', { numeric: 'always' });

/** How long before `now` (epoch milliseconds) an archive was taken, in whole units: "3 hours ago". */
export function backupAge(createdAt: string, now: number): string {
	const seconds = Math.max(0, Math.floor((now - Date.parse(createdAt)) / 1000));
	for (const [unit, size] of units) {
		if (seconds >= size) return relative.format(-Math.floor(seconds / size), unit);
	}
	return 'just now';
}

/** What retention deletes when the next backup is taken, said in one sentence, or ''. */
export function removalNote(removals: BackupRemoval[]): string {
	if (removals.length === 0) return '';
	const newest = formatInstant(removals[0].created_at);
	return removals.length === 1
		? `Retention then removes the backup from ${newest}.`
		: `Retention then removes ${removals.length} backups, the newest from ${newest}.`;
}

/** The backups picked to compare once id is ticked or unticked: at most the two most recently
 * ticked, so a third tick replaces the oldest. picks are the earlier picks still listed. */
export function pickTwo(picks: string[], change: { id: string; on: boolean }): string[] {
	const rest = picks.filter((id) => id !== change.id);
	return change.on ? [...rest, change.id].slice(-2) : rest;
}

/** Why a backup a restore link named is not shown: older than the pages loaded, or gone. */
export function missingRestore(more: boolean): string {
	return more
		? 'That backup is older than the ones shown. Load more to find it.'
		: 'That backup is no longer kept, so it cannot be restored.';
}
