import { api } from './client';
import type { Page } from './types';

/** One open operational condition. The daemon sends the facts; the copy is written here. */
export interface InboxItem {
	kind: InboxKind;
	severity: 'critical' | 'warning';
	instance_id: string | null;
	instance_name?: string;
	since_at: string;
	detail?: Record<string, string>;
}

export type InboxKind =
	| 'job_failed'
	| 'low_disk'
	| 'stale_backup'
	| 'unclean_stop'
	| 'restart_required'
	| 'update_available'
	| 'instance_error'
	| 'crash_loop'
	| 'job_stuck'
	| 'backup_attention'
	| 'mods_failed'
	| 'mod_updates'
	| 'save_overdue'
	| 'world_not_loaded';

export const inbox = () => api.get<Page<InboxItem>>('/instances/inbox').then((p) => p.items);
