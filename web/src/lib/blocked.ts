import {
	stateSentence,
	type CommandCapabilities,
	type InstanceState,
	type WorldToolRequest
} from '#lib/api/instances.js';
import type { SetupPreview } from '#lib/api/setups.js';
import { catalogueQuery } from '#lib/mod-catalogue.js';

/** Why a world import cannot start, or null when it can. busy is an import running or being
 * sent. */
export function importBlocked(o: { state: InstanceState; busy: boolean }): string | null {
	if (o.busy) return 'An import is running. Wait for it to finish.';
	if (o.state === 'running') return 'This server is running. Stop it to import a world.';
	if (o.state !== 'stopped') {
		return `${stateSentence(o.state)} A world is imported into a stopped server.`;
	}
	return null;
}

/** Why a backup that stops the server, or a restore, cannot start, or null. running is a job
 * the backups panel started still running or being sent. */
export function backupBusy(o: { running: boolean; state: InstanceState }): string | null {
	if (o.running) return 'A job is running on this server. Wait for it to finish.';
	if (o.state !== 'running' && o.state !== 'stopped') return stateSentence(o.state);
	return null;
}

/** Why a backup cannot be restored whatever the server is doing: its world was saved by a newer game
 * than the installed one, which would start an empty world in its place. */
export const worldTooNew = 'Saved by a newer game than this server runs. Update the game first.';

/** Why a restore cannot start, or null. A running server is stopped first only when stopsFirst. */
export function restoreBlocked(o: {
	busy: string | null;
	state: InstanceState;
	stopsFirst: boolean;
}): string | null {
	if (o.busy) return o.busy;
	if (o.state !== 'stopped' && !o.stopsFirst) return 'Stop this server to restore a world into it.';
	return null;
}

/**
 * Why every mod change is unavailable right now, or null. Mods change on a stopped server; a
 * running one takes changes as queued. state is null while the server is still loading.
 */
export function modChangeBlocked(o: {
	running: boolean;
	tagging: boolean;
	toggling: boolean;
	state: InstanceState | null;
}): string | null {
	if (o.running) return 'A mod change is running. Wait for it to finish.';
	if (o.tagging) return 'A mod label is being saved.';
	if (o.toggling) return 'A mod is being turned on or off.';
	if (!o.state) return 'Loading this server.';
	if (o.state === 'running') {
		return 'This server is running. Mod changes wait until it stops or restarts.';
	}
	if (o.state !== 'stopped')
		return `${stateSentence(o.state)} Mods change only on a stopped server.`;
	return null;
}

/** Why a code cannot be applied, given why mod changes are blocked: a code is never queued, so a
 * running server must be stopped first. */
export function codeApplyBlocked(
	blocked: string | null,
	state: InstanceState | null
): string | null {
	return blocked !== null && state === 'running'
		? 'This server is running. Stop it to apply a code.'
		: blocked;
}

/** Why a rollback to a saved version cannot start, or null when it can. */
export function rollbackBlocked(o: {
	busy: boolean;
	state: InstanceState;
	canStop: boolean;
	preview: SetupPreview | null;
}): string | null {
	if (o.busy) return 'Wait for the current task to finish.';
	if (o.state !== 'stopped' && o.state !== 'running') {
		return o.state === 'error'
			? 'This server needs a check first; open its overview.'
			: 'Wait for this server to finish starting or stopping.';
	}
	if (o.state === 'running' && !o.canStop)
		return "You can't stop this server, so it can't be rolled back while it runs.";
	if (!o.preview) return 'Load a current preview before rolling back.';
	if (!o.preview.ready) return 'Resolve the preview problems before rolling back.';
	return null;
}

/** What a rollback does, as its confirmation says it. world is the backup restored with it,
 * if any. */
export function rollbackDescription(o: {
	modsOnly: boolean;
	world: { at: string; modsMatch: boolean | undefined } | null;
	running: boolean;
}): string {
	return (
		"This replaces the server's managed mods and configuration files" +
		(o.modsOnly ? '' : ', and its launch and backup settings,') +
		' with this version, after saving the current one as an automatic version, so the rollback can be undone.' +
		(o.world
			? ` It also replaces the current world with the backup taken ${o.world.at}, after archiving it. Everything played since then is lost.` +
				(o.world.modsMatch === false ? ' That world was played with other mods.' : '')
			: ' World files are unchanged.') +
		(o.running ? ' The server is stopped first.' : '') +
		' Valmin rolls the change back if it fails to apply.'
	);
}

type WorldTool = WorldToolRequest['tool'];

/** A mod to install, and the catalogue search that finds it: its name without the author. */
function install(fullName: string) {
	return { name: fullName, query: catalogueQuery(fullName) };
}

/** Why a world tool cannot run, with the mod to install when that is the reason, or null when
 * it can. caps is null until the server's capabilities are read. */
export function worldToolBlocked(
	tool: WorldTool,
	o: {
		caps: CommandCapabilities | null;
		busy: boolean;
		state: InstanceState;
		stopsFirst: boolean;
	}
): { text: string; install?: { name: string; query: string } } | null {
	const { caps } = o;
	if (!caps) return { text: 'Checking which mods this server has.' };
	if (!caps.world_tools[tool]) {
		const mod = caps.packages[tool];
		return { text: `Install ${mod} to use these actions.`, install: install(mod) };
	}
	if (caps.command_channel !== 'rcon') {
		return {
			text: `Install ${caps.packages.rcon}: Valmin sends the command over RCON.`,
			install: install(caps.packages.rcon)
		};
	}
	if (o.busy) return { text: 'A world tool is running. Wait for it to finish.' };
	if (o.state !== 'stopped' && !o.stopsFirst) {
		const now = o.state === 'running' ? '' : `${stateSentence(o.state)} `;
		return {
			text: `${now}Stop the server first: Valmin backs up the world, starts the server, and runs the command.`
		};
	}
	return null;
}
