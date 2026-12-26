import { api, request } from './client';
import type { Job } from './types';
import type { ManifestLaunch } from './manifest';
import type { InstalledMod, PackageVersion } from './mods';

export interface LinkedWorldBackup {
	id: string;
	world_name: string;
	created_at: string;
	consistent: boolean;
	available?: boolean;
	size_bytes?: number;
	/** Why the backup was taken: `manual`, `scheduled`, `pre_update`, ... */
	trigger?: string;
	/** In `world_backups`, marks the backup the setup links. */
	linked?: boolean;
	/** In `world_backups`, whether the world was played with the setup's mods; absent when the
	 * backup or the setup recorded none. */
	mods_match?: boolean;
	/** In `world_backups`, whether the installed game reads the world; absent when that is not
	 * known. */
	fits_game?: boolean;
}

/** What became of a game build's files: a copy the panel keeps, one the next cache prune can delete, or none. */
export type GameFiles = 'held' | 'unheld' | 'missing';

/** The game a server runs, as the list of its setups gives it. */
export interface SetupGame {
	build: string;
	game_version: string | null;
	game_files: GameFiles | null;
}

export interface SavedSetup {
	id: string;
	name: string;
	created_at: string;
	/** Who saved it, or whose change an automatic one comes before; null for the panel's own. */
	created_by: string | null;
	game_build_id: string;
	/** The game version of that build, null for one the panel has not read. */
	game_version: string | null;
	/** What became of that build, null when it is not known. */
	game_files: GameFiles | null;
	world_name: string;
	world_backup?: LinkedWorldBackup | null;
	/** How many backups a rollback to the setup can restore: those taken with its mods, and the
	 * linked one. */
	world_backups_count: number;
	/** When the newest of them was taken; null when there is none. */
	world_backups_newest_at: string | null;
	/** Every backup a rollback can restore: all of the server's, newest first. The setup list
	 * leaves them out. */
	world_backups?: LinkedWorldBackup[];
	/** False for a setup saved before setups held the whole config tree: it restores only
	 * the `.cfg` files directly in `BepInEx/config`. */
	config_tree: boolean;
	/** The config tree held files past the listing limits, which the setup left out. */
	configs_truncated: boolean;
	/** Saved by the panel before a restore or a mod change. */
	automatic: boolean;
	/** Keeps only the packages their registry archives cannot reproduce; the rest are
	 * downloaded on restore. */
	light: boolean;
	/** Waiting to be linked to the world backup the next mod change takes, if its mods are
	 * still the server's then. */
	world_pending: boolean;
	/** Kept by the operator: nothing removes it, and its game build stays with it. */
	kept: boolean;
	/** The setup's mods, listed with it so versions can be compared without loading each one. */
	mods: SetupMod[];
	/** A hash over the setup's config files, equal for two setups holding the same files. */
	configs_digest: string;
}

/** How a setup is saved: which world backup to link, to take one now, or to wait for the one
 * the next mod change takes, whether to keep every package, and whether to keep the setup's game
 * build with it. */
export interface SetupSaveOptions {
	worldBackupId?: string;
	backUpWorld?: boolean;
	linkNextWorld?: boolean;
	light?: boolean;
	kept?: boolean;
}

/** One config file of a setup or of the current server, by path under `BepInEx/config`.
 * `content` is sent for a top-level `.cfg` file only. */
export interface SetupConfig {
	file: string;
	content?: string;
	sha256: string;
	size_bytes: number;
}

export type SetupMod = Pick<
	InstalledMod,
	'full_name' | 'source' | 'version' | 'side' | 'enabled' | 'locked' | 'installed_as'
>;

export interface SetupDetail extends SavedSetup {
	instance: ManifestLaunch;
	mods: SetupMod[];
	configs: SetupConfig[];
}

/** The part of a rollback a notice is about; `server` is the server as a whole, and `undo` going back afterwards. */
export type NoticePart = 'server' | 'mods' | 'configs' | 'settings' | 'game' | 'world' | 'undo';

/** One thing to know before a rollback runs: a `note`, a consequence to `confirm`, or what keeps it from running. */
export interface RollbackNotice {
	part: NoticePart;
	level: 'note' | 'confirm' | 'block';
	text: string;
}

/** What a rollback brings back from a setup. Everything else stays as the server has it. */
export interface RollbackChoice {
	mods: boolean;
	configs: boolean;
	/** Launch and backup settings, which only a caller who may manage setups can bring back. */
	settings: boolean;
	game: boolean;
	/** The world backup restored with it, '' to keep the current world. */
	worldBackupId: string;
	/** Start the server when done. */
	start: boolean;
}

export interface SetupPreview {
	etag: string;
	ready: boolean;
	/** The server is not stopped: a restore refuses it, and a rollback stops a running one. */
	stop_required: boolean;
	problems: string[];
	/** The mod versions the rollback lowers, which Update all and schedules then skip. */
	skips: PackageVersion[];
	/** Everything to know before the rollback runs, the problems included. */
	notices: RollbackNotice[];
	current: {
		build: string;
		game_version: string | null;
		launch: ManifestLaunch;
		mods: SetupMod[];
		configs: SetupConfig[];
	};
	setup: SetupDetail;
}

const path = (instanceId: string, setupId?: string) =>
	`/instances/${encodeURIComponent(instanceId)}/setups${setupId ? `/${encodeURIComponent(setupId)}` : ''}`;

/** A choice as a rollback and its preview take it, without what they do anyway. */
const choiceFields = (choice: RollbackChoice): Record<string, string | boolean> => ({
	...(choice.mods ? {} : { mods: false }),
	...(choice.configs ? {} : { configs: false }),
	...(choice.settings ? {} : { mods_only: true }),
	...(choice.game ? { game: true } : {}),
	...(choice.worldBackupId ? { world_backup_id: choice.worldBackupId } : {}),
	...(choice.start ? { start: true } : {})
});

/** `GET /instances/{id}/setups`: the versions, newest first, and what the server runs now. */
export interface SetupList {
	items: SavedSetup[];
	current_game: SetupGame;
	/** The version saved before the newest game update, null once another was saved, after a rollback, and when the
	 * panel has no copy of its game. */
	setup_before_update: string | null;
	/** Null when there was none, or when something else has changed the server since. */
	last_rollback: LastRollback | null;
}

/** The newest rollback of a server, and the ways on from it. */
export interface LastRollback {
	/** The version the server went back to, null when it has been deleted since. */
	setup_id: string | null;
	name: string;
	finished_at: string;
	/** Whether the newest start since then failed. */
	start_failed: boolean;
	/** What brings the server back to how it was, null when there is none. */
	undo: RollbackUndo | null;
	/** The parts it changed that `undo` cannot bring back, all of them without an undo. */
	lost: NoticePart[];
	/** The version's game, when the server runs another one and the panel has a copy of it. */
	game: SetupGame | null;
}

/** A rollback to the version `setup_id` of the parts named here. */
export interface RollbackUndo {
	setup_id: string;
	mods: boolean;
	configs: boolean;
	settings: boolean;
	game: boolean;
	world: boolean;
	/** The world to restore with it, null when the world stays. */
	world_backup_id: string | null;
}

export const setups = {
	list: (instanceId: string) => api.get<SetupList>(path(instanceId)),
	save: (instanceId: string, name: string, options: SetupSaveOptions = {}) =>
		api.post<Job>(path(instanceId), {
			name,
			...(options.worldBackupId ? { world_backup_id: options.worldBackupId } : {}),
			...(options.backUpWorld ? { back_up_world: true } : {}),
			...(options.linkNextWorld ? { link_next_world_backup: true } : {}),
			...(options.light ? { light: true } : {}),
			...(options.kept ? { kept: true } : {})
		}),
	get: (instanceId: string, setupId: string) => api.get<SetupDetail>(path(instanceId, setupId)),
	/** The saved text of one config file of a setup. */
	config: (instanceId: string, setupId: string, file: string) =>
		api
			.getText(`${path(instanceId, setupId)}/configs/${encodeURIComponent(file)}`)
			.then((res) => res.text),
	/** Compares the setup with the server and says what a rollback of `choice` would mean. */
	preview: (instanceId: string, setupId: string, choice: RollbackChoice) => {
		const query = new URLSearchParams(
			Object.entries(choiceFields(choice)).map(([name, value]) => [name, String(value)])
		);
		return api.get<SetupPreview>(`${path(instanceId, setupId)}/preview?${query}`);
	},
	/** Brings `choice` back from the setup in one job, which stops the server if it runs. `allowNewWorld` accepts
	 * that its game may start a new, empty world. The fingerprint is sent only for a stopped server. */
	rollback: (
		instanceId: string,
		setupId: string,
		choice: RollbackChoice,
		options: { allowNewWorld?: boolean; etag?: string } = {}
	) =>
		request<Job>(`${path(instanceId, setupId)}/rollback`, {
			method: 'POST',
			headers: options.etag ? { 'If-Match': options.etag } : {},
			body: {
				...choiceFields(choice),
				...(options.allowNewWorld ? { allow_new_world: true } : {})
			}
		}),
	/** Keeps a setup and its game build, or stops keeping them. */
	keep: (instanceId: string, setupId: string, kept: boolean) =>
		api.patch<void>(path(instanceId, setupId), { kept }),
	remove: (instanceId: string, setupId: string) =>
		request<Job>(path(instanceId, setupId), { method: 'DELETE' })
};
