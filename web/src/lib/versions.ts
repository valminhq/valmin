import type { SavedSetup, SetupPreview } from '#lib/api/setups.js';
import { compareMods, compareSettings, compareSetupConfigs, type Change } from '#lib/compare.js';
import { formatInstant, upperFirst } from '#lib/format.js';

/** A game build and its version, null for one the panel has not read. */
export interface Game {
	build: string;
	version: string | null;
}

/** The game a saved version was made on. */
export const gameOf = (setup: Pick<SavedSetup, 'game_build_id' | 'game_version'>): Game => ({
	build: setup.game_build_id,
	version: setup.game_version
});

/** A game as a sentence names it: "game 1.0.21", or "game build 21981591" while its version is not known.
 * Empty when there is no build. */
export function gameName(game: Game): string {
	if (!game.build) return '';
	return game.version ? `game ${game.version}` : `game build ${game.build}`;
}

/** Two games by the shortest names that tell them apart: their versions, or "build 21981591" when those do
 * not. Null when they are the same or one is not known. */
export function gamesApart(from: Game, to: Game): [from: string, to: string] | null {
	if (!from.build || !to.build || from.build === to.build) return null;
	return from.version && to.version && from.version !== to.version
		? [from.version, to.version]
		: [`build ${from.build}`, `build ${to.build}`];
}

/** A game's name where running, another one, is known to the reader: by its build when both have one version. */
export function gameNameBeside(game: Game, running: Game): string {
	const names = gamesApart(game, running);
	return names ? `game ${names[0]}` : gameName(game);
}

/** The change from one game to another, for one line: "game 1.0.21 → 1.0.32". Empty when there is none. */
export function gameChange(from: Game, to: Game): string {
	const names = gamesApart(from, to);
	return names ? `game ${names[0]} → ${names[1]}` : '';
}

/** Whether the panel has a copy of the game a saved version was made on. */
export const hasGameCopy = (setup: Pick<SavedSetup, 'game_files'>): boolean =>
	setup.game_files === 'held' || setup.game_files === 'unheld';

/** Whether a saved version holds a copy of its server's world that can be restored. */
export const holdsWorld = (setup: Pick<SavedSetup, 'world_backup'>): boolean =>
	Boolean(setup.world_backup && setup.world_backup.available !== false);

/** What a saved version keeps, in one line, and what a reader may expect of it that is not so. running is
 * the game its server runs, and canKeep whether the reader may keep the version. */
export function versionKeeps(
	setup: SavedSetup,
	o: { running: Game; canKeep: boolean }
): { keeps: string; notes: string[] } {
	const name = gameNameBeside(gameOf(setup), o.running);
	const keeps = [
		setup.game_files === 'held' ? name : '',
		setup.mods.length > 0 ? 'mods' : 'settings',
		setup.world_backup && holdsWorld(setup)
			? `world from ${formatInstant(setup.world_backup.created_at, { dateStyle: 'medium' })}`
			: ''
	];
	const notes: string[] = [];
	if (setup.game_files === 'unheld') {
		notes.push(
			`${upperFirst(name)} is still on this host, but Prune cache can delete it.` +
				(o.canKeep ? ' Keep this version to hold it.' : '')
		);
	} else if (setup.game_files === 'missing') {
		notes.push(
			setup.game_build_id === o.running.build
				? `Valmin has no copy of ${name}, which this server runs.`
				: `${upperFirst(name)} is no longer on this host.`
		);
	}
	if (setup.light && setup.mods.length > 0) {
		notes.push('Light: a rollback downloads the mods this version does not keep.');
	}
	if (setup.world_pending) {
		notes.push('The world is added at the next update, if the mods stay the same.');
	} else if (setup.world_backup && !holdsWorld(setup)) {
		notes.push('The world backup saved with it is unavailable.');
	}
	return { keeps: `Keeps: ${keeps.filter(Boolean).join(' · ')}`, notes };
}

/** What keeping a saved version does, or did, to it and its game. */
export function keepNote(setup: SavedSetup): string {
	const name = gameName(gameOf(setup));
	const copy = hasGameCopy(setup);
	if (setup.kept) {
		return (
			`Kept${copy ? `, and ${name} with it` : ''}. Stop keeping it before you delete it.` +
			(setup.automatic ? ' Once you do, the next mod or game change can remove it.' : '')
		);
	}
	return (
		'A version you keep stays until you stop keeping it or delete the server.' +
		(copy ? ` ${upperFirst(name)} stays too, about 2 GB.` : '')
	);
}

/** Whether a server already has the mods and config files of a saved version, and with withSettings its launch
 * and backup settings too. The world name does not count: no rollback changes it. The files of the mods are
 * not compared. */
export function alreadyApplied(preview: SetupPreview, withSettings: boolean): boolean {
	const { current, setup } = preview;
	const same = (rows: { change: Change }[]) => rows.every((row) => row.change === 'same');
	const settings = compareSettings({ launch: current.launch }, { launch: setup.instance });
	return (
		same(compareMods(current.mods, setup.mods)) &&
		same(compareSetupConfigs(current.configs, setup.configs)) &&
		(!withSettings || same(settings.filter((row) => row.key !== 'world_name')))
	);
}
