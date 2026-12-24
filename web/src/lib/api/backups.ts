import { api, apiUrl } from './client';
import type { AroundStop, Job, Page, PlayerWait } from './types';

/**
 * One archive in the catalogue (`04 §3`). No path: the daemon keeps a filesystem path out of
 * every response (`11 §8.3`), so an archive is addressed by id and downloaded by id.
 */
export interface Backup {
	id: string;
	instance_id: string;
	size_bytes: number;
	sha256: string;
	world_name: string;
	/** Why the archive exists — `manual`, `scheduled`, `pre_restore`, `pre_update`,
	 * `pre_import`. Rendered as the daemon spells it; the SPA invents no trigger of its own. */
	trigger: string;
	/** False for a hot copy: the world was live while it was read, so it is best-effort and
	 * must never be presented as the safe one (B12). */
	consistent: boolean;
	created_at: string;
	/** When a later backup found the world unchanged and kept this one instead; null until one
	 * did. */
	confirmed_at: string | null;
	filename: string;
	/** True when retention would remove this archive on its next run. The daemon decides it
	 * over the whole catalogue — a count kept here would be a second copy of one policy. */
	prunes_next: boolean;
	/** Size of the world inside the archive; null when it was never measured. */
	world_bytes: number | null;
	/** The save version of the world inside; null when it is not known. */
	world_version: number | null;
	/** The version of the game the world was last played with, such as 1.0.32; null when it is not
	 * known. */
	game_version: string | null;
	/** Whether the installed game reads that world; null when that is not known. */
	fits_game: boolean | null;
	/** What the world check asks the operator to look at; empty when nothing. The daemon writes
	 * the messages, so the SPA holds no knowledge of world files. */
	world_attention: WorldAttention[];
	world_check: WorldCheck;
	/** Why nobody read the world files, in a few words; null when they were read. */
	world_unchecked: string | null;
	/** True while a saved setup links the archive, which keeps it out of retention and blocks
	 * deleting it. */
	kept_for_setup: boolean;
	/** The operator keeps it: retention passes it over and it cannot be deleted. */
	kept: boolean;
	/** The setups linking it, sent only to someone who may manage setups. */
	linked_setups?: { id: string; name: string }[];
	/** Whether the archive was taken with the mods installed now; null when it recorded none. */
	mods_match_current: boolean | null;
	/** The saved setups holding the mods the archive was taken with, newest first, sent only to
	 * someone who may see setups. */
	matching_setups?: { id: string; name: string }[];
}

/** An archive that retention deletes once the next backup of a kind is taken. */
export interface BackupRemoval {
	id: string;
	created_at: string;
}

/** The catalogue page, with what the next consistent and the next best-effort backup would
 * remove. The daemon computes both from the whole catalogue. */
export interface BackupList extends Page<Backup> {
	removed_by_next_consistent: BackupRemoval[];
	removed_by_next_best_effort: BackupRemoval[];
}

/** What the world check says about an archive: nothing to look at, findings nobody acknowledged
 * yet, or world files nobody read. */
export type WorldCheck = 'passed' | 'attention' | 'unchecked';

/** One finding of the world check. A finding flags an archive; it never refuses one. */
export interface WorldAttention {
	code: string;
	message: string;
}

/** A world archive a deleted server left in the data root. The daemon keeps the path to itself;
 * the pair of server id and filename names the archive. */
export interface OrphanedBackup {
	instance_id: string;
	filename: string;
	size_bytes: number;
	modified_at: string;
}

/** Where `POST /instances/{id}/worlds/import-backup` takes a world from: a backup of a server
 * (`backup_id`) or a leftover archive (`filename`), and the world to take when the archive
 * holds several. */
export interface ImportFromBackup {
	source_instance_id: string;
	backup_id?: string;
	filename?: string;
	world?: string;
}

/**
 * How an archive is taken. `quiesced` stops the server, waits for the save to finish and
 * archives a world nothing is writing to; `hot` copies a running server's world and is
 * best-effort (`12 §3.2`, B12). Absent means quiesced on the daemon too — the safe archive is
 * what someone who did not choose gets.
 */
export type BackupMode = 'quiesced' | 'hot';

export const backups = {
	/** Administrator-only: the archives of servers that no longer exist, newest first. */
	orphaned: () => api.get<Page<OrphanedBackup>>('/backups/orphaned').then((p) => p.items),
	/** Installs one world out of an archive on the host as the target server's world. Returns a
	 * job. An archive with several worlds and no `world` answers 422 with `details.worlds`. */
	importWorld: (targetId: string, body: ImportFromBackup) =>
		api.post<Job>(`/instances/${targetId}/worlds/import-backup`, body),
	/** Returns the page, cursor included: retention can hold more archives than one page, and
	 * an older recovery point that the panel cannot reach is a recovery point the operator does
	 * not have (`11 §4`). */
	list: (instanceId: string, cursor: string | null = null, limit = 50) => {
		const params = new URLSearchParams({ limit: String(limit) });
		if (cursor) params.set('cursor', cursor);
		return api.get<BackupList>(`/instances/${instanceId}/backups?${params}`);
	},
	/** Returns a job, never the archive (ADR-028): a quiesced backup stops a server and can
	 * run for minutes. */
	create: (instanceId: string, mode: BackupMode, wait?: PlayerWait) =>
		api.post<Job>(`/instances/${instanceId}/backups?mode=${mode}`, wait),
	restore: (instanceId: string, backupId: string, around?: AroundStop) =>
		api.post<Job>(`/instances/${instanceId}/backups/${backupId}/restore`, around),
	remove: (instanceId: string, backupId: string) =>
		api.del<void>(`/instances/${instanceId}/backups/${backupId}`),
	/** Keeps an archive out of retention and deletion, or stops keeping it. */
	keep: (instanceId: string, backupId: string, kept: boolean) =>
		api.patch<void>(`/instances/${instanceId}/backups/${backupId}`, { kept }),
	/** Accepts a flagged archive's world after the operator has checked it. */
	acknowledge: (instanceId: string, backupId: string) =>
		api.post<void>(`/instances/${instanceId}/backups/${backupId}/acknowledge`),
	/** A plain link rather than a fetch: the archive is served on the streaming router with no
	 * write deadline (`11 §8.1`), and the browser's own download handles a multi-gigabyte body
	 * without the SPA holding it in memory. */
	downloadUrl: (instanceId: string, backupId: string) =>
		apiUrl(`/instances/${instanceId}/backups/${backupId}/download`)
};
