import type { InstanceState } from '#lib/api/instances.js';
import type {
	LinkedWorldBackup,
	NoticePart,
	RollbackChoice,
	RollbackNotice,
	RollbackUndo,
	SetupPreview
} from '#lib/api/setups.js';
import {
	changeSummary,
	compareMods,
	compareSettings,
	compareSetupConfigs,
	type Row,
	type SettingRow
} from '#lib/compare.js';
import { formatInstant, plural } from '#lib/format.js';
import { gameOf, gamesApart, type Game } from '#lib/versions.js';

// What the rollback form says and allows, worked out from a preview. What a choice means is worded by the daemon.

/** Settings a rollback never changes: the game has a part of its own, and the world keeps its name. */
const keptSettings = ['game_build', 'world_name'];
/** Most settings a line names before it counts the rest. */
const namedSettings = 3;

/** How a saved version differs from the server now. */
export interface Differences {
	/** The mod changes in one line, '' for none. */
	mods: string;
	/** How many config files differ. */
	configs: number;
	settings: SettingRow[];
	/** The game the server runs and the version's, null when they are the same or the version's is not known. */
	game: [now: string, saved: string] | null;
}

const differs = <T>(row: Row<T>) => row.change !== 'same';

/** Names the game that runs and the saved one, null when they are the same or the saved one is not known. */
function gameDifference(now: Game, saved: Game): Differences['game'] {
	if (!saved.build || now.build === saved.build) return null;
	return gamesApart(now, saved) ?? ['an unknown game', saved.version ?? `build ${saved.build}`];
}

/** Compares the version of preview with the server. */
export function differences({ current, setup }: SetupPreview): Differences {
	const mods = compareMods(current.mods, setup.mods).filter(differs);
	return {
		mods:
			changeSummary(current.mods, setup.mods) ||
			(mods.length > 0 ? `Locks or tags of ${plural(mods.length, 'mod')}` : ''),
		configs: compareSetupConfigs(current.configs, setup.configs).filter(differs).length,
		settings: compareSettings({ launch: current.launch }, { launch: setup.instance }).filter(
			(row) => row.change !== 'same' && !keptSettings.includes(row.key)
		),
		game: gameDifference({ build: current.build, version: current.game_version }, gameOf(setup))
	};
}

/** The settings that differ, by name: "Server name, Crossplay". */
export function settingsSummary(rows: readonly SettingRow[]): string {
	const names = rows.slice(0, namedSettings).map((row) => row.label);
	const more = rows.length - names.length;
	return names.join(', ') + (more > 0 ? ` and ${more} more` : '');
}

/** Whether a rollback of choice changes nothing but writes the same files again. */
export function changesNothing(found: Differences, choice: RollbackChoice): boolean {
	return !(
		(choice.mods && found.mods) ||
		(choice.configs && found.configs > 0) ||
		(choice.settings && found.settings.length > 0) ||
		(choice.game && found.game) ||
		choice.worldBackupId
	);
}

/** Whether choice brings nothing back, which the daemon refuses. */
export const isEmpty = (choice: RollbackChoice): boolean =>
	!(choice.mods || choice.configs || choice.settings || choice.game || choice.worldBackupId);

/** The notices about part. */
export const noticesFor = (
	notices: readonly RollbackNotice[],
	part: NoticePart
): RollbackNotice[] => notices.filter((notice) => notice.part === part);

/** Whether a rollback can restore the backup: its archive is there and the game it then runs reads its world. */
export const restorable = (backup: LinkedWorldBackup): boolean =>
	backup.available !== false && backup.fits_game !== false;

/** The world backup to offer first: the one saved with the version, '' when it cannot be restored. */
export const savedWorld = (backups: readonly LinkedWorldBackup[]): string =>
	backups.find((backup) => backup.linked && restorable(backup))?.id ?? '';

/** World backups a person picks from under one heading. */
export interface WorldGroup {
	label: string;
	backups: LinkedWorldBackup[];
}

/** Groups the world backups by how well they suit a version, best first, and leaves out groups without any. */
export function worldGroups(backups: readonly LinkedWorldBackup[]): WorldGroup[] {
	const label = (backup: LinkedWorldBackup): string => {
		if (!restorable(backup)) return worldGroupLabels.none;
		if (backup.linked) return worldGroupLabels.linked;
		if (backup.mods_match === undefined) return worldGroupLabels.unknown;
		return backup.mods_match ? worldGroupLabels.same : worldGroupLabels.other;
	};
	return Object.values(worldGroupLabels)
		.map((name) => ({ label: name, backups: backups.filter((backup) => label(backup) === name) }))
		.filter((group) => group.backups.length > 0);
}

/** The headings of worldGroups, in the order they are listed. */
export const worldGroupLabels = {
	linked: 'Saved with this version',
	same: 'Played with the same mods',
	other: 'Played with other mods',
	unknown: 'Mods not known',
	none: 'Cannot be restored'
} as const;

/** What the world part still needs from a person, null for nothing. */
export type WorldAnswer = 'backup' | 'question' | null;

/** Why the rollback cannot start yet, or null when it can. A server in error is said elsewhere, with its way out. */
export function rollbackBlocked(o: {
	busy: boolean;
	state: InstanceState;
	canStop: boolean;
	/** Whether the preview shown is of the choice as it is now. */
	checked: boolean;
	empty: boolean;
	world: WorldAnswer;
	ready: boolean;
}): string | null {
	if (o.busy) return 'Wait for the current task to finish.';
	if (o.state === 'error') return 'This server needs a check first.';
	if (o.state !== 'stopped' && o.state !== 'running')
		return 'Wait for this server to finish starting or stopping.';
	if (o.state === 'running' && !o.canStop)
		return "You can't stop this server, so it can't be rolled back while it runs.";
	if (o.world === 'backup') return 'Choose a world backup.';
	if (o.empty) return 'Tick at least one part to go back.';
	if (!o.checked) return 'Checking this version against the server…';
	if (o.world === 'question') return 'Choose what happens to the world.';
	if (!o.ready) return 'Solve the problems shown in red first.';
	return null;
}

/** What a rollback does, one line for each part that goes back, for its confirmation. */
export function confirmationLines(
	found: Differences,
	choice: RollbackChoice,
	world: { backup: LinkedWorldBackup | null; mayBeNew: boolean }
): string[] {
	const same = 'the same files are written again';
	const lines: string[] = [];
	if (choice.mods) lines.push(`Mods: ${found.mods || same}`);
	if (choice.configs)
		lines.push(`Configs: ${found.configs > 0 ? `${plural(found.configs, 'file')} changed` : same}`);
	if (choice.settings && found.settings.length > 0)
		lines.push(`Settings: ${settingsSummary(found.settings)}`);
	if (choice.game && found.game) lines.push(`Game: ${found.game.join(' → ')}`);
	if (world.backup) {
		const at = formatInstant(world.backup.created_at);
		lines.push(`World: the backup from ${at}. Everything played since then is lost.`);
	}
	if (world.mayBeNew) lines.push('World: the server may start a new, empty one.');
	return lines;
}

/** The parts a page address can name; the world is named by its backup. */
const linkedParts = ['mods', 'configs', 'settings', 'game'] as const;

/** The choice that brings back only the game. */
export const gameAlone = { mods: false, configs: false, settings: false, game: true };

/** The choice that undo stands for. */
export const undoChoice = (undo: RollbackUndo): Partial<RollbackChoice> => ({
	mods: undo.mods,
	configs: undo.configs,
	settings: undo.settings,
	game: undo.game,
	worldBackupId: undo.world_backup_id ?? ''
});

/** The query of a Mod history address that opens the version setupId with choice. */
export function rollbackQuery(setupId: string, choice: Partial<RollbackChoice>): string {
	const query = new URLSearchParams({ setup: setupId });
	if (linkedParts.some((part) => choice[part] !== undefined))
		query.set('parts', linkedParts.filter((part) => choice[part]).join(','));
	if (choice.worldBackupId) query.set('world', choice.worldBackupId);
	return query.toString();
}

/** The choice a Mod history address names, where a part it leaves open keeps the form's own default. */
export function linkedChoice(query: Pick<URLSearchParams, 'get'>): Partial<RollbackChoice> {
	const world = query.get('world');
	const choice: Partial<RollbackChoice> = world ? { worldBackupId: world } : {};
	const named = query.get('parts')?.split(',');
	if (named) for (const part of linkedParts) choice[part] = named.includes(part);
	return choice;
}
