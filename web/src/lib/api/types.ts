// The wire shapes the shell needs. No Valheim in here (F2, `02 §2.1`): if the frontend
// ever needs to know what a `Single` is, the backend failed to send a `widget` field.

export type Role = 'admin' | 'member';

/** The role that reaches every server without a grant. Used to describe listed accounts, never to gate the UI. */
export const adminRole: Role = 'admin';

export interface User {
	id: string;
	username: string;
	role: Role;
	disabled: boolean;
	/** The bootstrap account (`09 §2`). The panel refuses to demote, disable or delete it. */
	owner: boolean;
	created_at: string;
	last_login_at: string | null;
	/** The IANA zone the user reads times in, or '' to follow their browser. */
	timezone: string;
	/** How the user reads hours, or '' to follow their browser. */
	hour_cycle: '' | 'h12' | 'h23';
	/** How the user reads dates, or '' to follow their browser. */
	date_order: '' | 'mdy' | 'dmy' | 'ymd';
	/** True while the password was chosen or issued by an administrator and not yet replaced. */
	password_change_required: boolean;
}

export interface InstancePermissions {
	instance_id: string;
	/** The UI renders from this, never from `role` (F3, `09 §4.2`). */
	allowed_actions: string[];
}

export interface MyPermissions {
	user_id: string;
	/** Reported so an operator can see it, never so the UI can branch on it (F3). */
	role: Role;
	/** Global capabilities — `09 §3.3`'s never-grantable set for an admin, empty otherwise.
	 * This is what a "New server" button renders from: it belongs to no instance, so the
	 * per-instance list below cannot answer for it. */
	allowed_actions: string[];
	instances: InstancePermissions[];
}

export type JobStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled';

/** Lets an action that needs a stopped server stop a running one first, and start it again
 * once done when `start` is set. Ignored on a stopped server. */
export interface AroundStop {
	stop?: boolean;
	start?: boolean;
}

/** Lets a stop, restart or consistent backup of a running server warn its players and wait up
 * to `wait_minutes` (1 to 60) for them to leave first, as one cancellable sequence job. */
export interface PlayerWait {
	wait_minutes: number;
}

/**
 * A job, as a 202 stub and as the resource `GET /jobs/{id}` returns: the same shape, grown.
 * The identifier is `job_id` here and `id` on the socket's `job` message; jobs.ts reconciles
 * the two.
 */
export interface Job {
	job_id: string;
	kind: string;
	status: JobStatus;
	instance_id?: string | null;
	progress: number;
	message?: string;
	error_code?: string;
	error?: string;
	clean?: boolean;
	created_at: string;
	started_at?: string;
	finished_at?: string;
	/** The username of the person who started the job. Absent for system work and for a user
	 * who has since been deleted. */
	requested_by_name?: string;
	/** True when a schedule started the job. */
	scheduled: boolean;
	/** The packages a mod job was asked to change, where its stored arguments say so. */
	changes?: JobChange[];
	/** The backup the job took of the world before changing it. Restoring it undoes the job's
	 * change to the world. */
	snapshot_backup_id?: string;
	/** The job this one was a step of. The history may no longer hold it. */
	parent_job_id?: string;
	/** True while the job can still be cancelled. Only the job's own row and live events say it. */
	cancellable?: boolean;
}

/** A job in a nested history, with the jobs it ran on the same server, oldest first. */
export interface JobEntry extends Job {
	steps?: Job[];
}

export type JobChangeAction = 'install' | 'update' | 'uninstall' | 'enable' | 'disable';

/** One package a mod job installs, updates, removes, enables or disables. The versions are
 * present only where the job recorded them. */
export interface JobChange {
	action: JobChangeAction;
	full_name: string;
	from_version?: string;
	to_version?: string;
}

/** One page of a paginated list: its items and the cursor of the next page, or null at the end. */
export interface Page<T> {
	items: T[];
	next_cursor: string | null;
}
