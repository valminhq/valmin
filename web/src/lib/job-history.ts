import type { OperationStep } from '#lib/api/operations.js';
import type { AuditOutcome } from '#lib/api/admin.js';
import { actions, type Action } from '#lib/api/instances.js';
import { upperFirst } from '#lib/format.js';
import type { Job, JobChange, JobEntry, JobChangeAction, JobStatus } from '#lib/api/types.js';

/** A job's own message as a sentence, whatever case the step that wrote it used. */
export const jobMessage = (message: string) => upperFirst(message.trim());

/** The jobs of a nested history and the steps they ran, newest first. A step can be newer than a job listed above
 * the one it belongs to. */
export function jobsAndSteps(entries: readonly JobEntry[]): Job[] {
	return entries
		.flatMap((entry) => [entry, ...(entry.steps ?? [])].reverse())
		.sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
}

/** Kinds whose own name is not what the panel calls them. */
export const KIND_NAMES: Record<string, string> = { chain: 'Sequence' };

/**
 * A readable name for a job kind: the kind in words, so a kind this build does not know still
 * reads tidily. A mod install that only moves installed packages to newer versions is an
 * update, and says so.
 */
export function jobLabel(kind: string, changes?: JobChange[]): string {
	if (kind === 'mod_install' && changes?.length && changes.every((c) => c.action === 'update')) {
		return 'Mod update';
	}
	if (Object.hasOwn(KIND_NAMES, kind)) return KIND_NAMES[kind];
	const words = kind.replaceAll('_', ' ').trim();
	return words ? upperFirst(words) : 'Operation';
}

/** Who started a job: the schedule clock, a person running a schedule by hand, the person, or
 * the panel itself. */
export function jobActor(job: Pick<Job, 'requested_by_name' | 'scheduled'>): string {
	if (job.scheduled)
		return job.requested_by_name ? `Schedule, run by ${job.requested_by_name}` : 'Schedule';
	return job.requested_by_name || 'Panel';
}

/** The audit outcome a job status reads as, so the history and the audit log word it alike. */
export function jobOutcome(status: JobStatus): AuditOutcome {
	return status === 'queued' || status === 'running' ? 'requested' : status;
}

/** A span of milliseconds as "8s", "2m 5s", "1h 3m" or "2d 4h". */
export function formatDuration(ms: number): string {
	const total = Math.round(ms / 1000);
	if (total < 1) return 'under 1s';
	const days = Math.floor(total / 86400);
	if (days) {
		const rest = Math.floor((total % 86400) / 3600);
		return rest ? `${days}d ${rest}h` : `${days}d`;
	}
	const hours = Math.floor(total / 3600);
	const minutes = Math.floor((total % 3600) / 60);
	const seconds = total % 60;
	if (hours) return minutes ? `${hours}h ${minutes}m` : `${hours}h`;
	if (minutes) return seconds ? `${minutes}m ${seconds}s` : `${minutes}m`;
	return `${seconds}s`;
}

/** How long a job ran, or null while it has not both started and finished. */
export function jobDuration(job: Pick<Job, 'started_at' | 'finished_at'>): string | null {
	if (!job.started_at || !job.finished_at) return null;
	const ms = Date.parse(job.finished_at) - Date.parse(job.started_at);
	return Number.isNaN(ms) || ms < 0 ? null : formatDuration(ms);
}

const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });
const units: [unit: Intl.RelativeTimeFormatUnit, seconds: number][] = [
	['day', 86400],
	['hour', 3600],
	['minute', 60]
];

/** How long before `now` (epoch milliseconds) a time was, in whole units: "yesterday", "3 hours ago". */
export function ago(iso: string, now: number): string {
	const seconds = Math.floor((now - Date.parse(iso)) / 1000);
	if (Number.isNaN(seconds)) return '';
	for (const [unit, size] of units) {
		if (seconds >= size) return relative.format(-Math.floor(seconds / size), unit);
	}
	return 'just now';
}

const verbs: Record<JobChangeAction, [asked: string, done: string]> = {
	install: ['Install', 'Installed'],
	update: ['Update', 'Updated'],
	uninstall: ['Uninstall', 'Uninstalled'],
	enable: ['Enable', 'Enabled'],
	disable: ['Disable', 'Disabled']
};

/** One package change as a sentence: "Updated Foo 1.2.0 to 1.3.0". `done` picks the past tense. */
export function changeLine(change: JobChange, done: boolean): string {
	const [asked, finished] = verbs[change.action] ?? [change.action, change.action];
	const verb = done ? finished : asked;
	if (change.action === 'update') {
		const from = change.from_version ? ` ${change.from_version}` : '';
		const to = change.to_version ? ` to ${change.to_version}` : '';
		return `${verb} ${change.full_name}${from}${to}`;
	}
	return `${verb} ${change.full_name}${change.to_version ? ` ${change.to_version}` : ''}`;
}

/** The part of the overview or the server's other screens a failed job points to. */
export type Section = 'console' | 'mods' | 'backups' | 'setups' | 'update';

export interface NextAction {
	label: string;
	section: Section;
	/** The action a person needs on the server for the section to be of use to them. */
	requires: Action;
}

const failedStart: NextAction = {
	label: 'Check the console',
	section: 'console',
	requires: actions.consoleRead
};
const failedMods: NextAction = { label: 'Open mods', section: 'mods', requires: actions.modsList };
const failedBackups: NextAction = {
	label: 'Open backups',
	section: 'backups',
	requires: actions.backupsList
};
const failedSetups: NextAction = {
	label: 'Open mod history',
	section: 'setups',
	requires: actions.setupsManage
};
/** A rollback also runs for members who manage mods, who see the mod history too. */
const failedRollback: NextAction = { ...failedSetups, requires: actions.modsManage };
const failedUpdate: NextAction = {
	label: 'See the update notice',
	section: 'update',
	requires: actions.gameUpdate
};

export const nextActions: Record<string, NextAction> = {
	start: failedStart,
	restart: failedStart,
	mod_install: failedMods,
	mod_uninstall: failedMods,
	mod_toggle: failedMods,
	backup: failedBackups,
	restore: failedBackups,
	setup_save: failedSetups,
	setup_restore: failedSetups,
	setup_rollback: failedRollback,
	setup_delete: failedSetups,
	game_update: failedUpdate,
	stop_and_restore: failedBackups,
	stop_and_update: failedUpdate
};

/** Where to go after a failure, or null when the kind has no screen that helps. */
export function nextAction(job: Pick<Job, 'kind' | 'status'>): NextAction | null {
	if (job.status !== 'failed') return null;
	return Object.hasOwn(nextActions, job.kind) ? nextActions[job.kind] : null;
}

/** How a scheduled run that did not complete ended. A cancelled run carrying an error code was
 * skipped by the clock; without one, a person or a daemon shutdown cancelled it. */
export function missedOutcome(job: Pick<Job, 'status' | 'error_code'>): {
	text: string;
	variant: 'destructive' | 'secondary' | 'outline';
} {
	if (job.status === 'failed') return { text: 'Failed', variant: 'destructive' };
	if (job.error_code) return { text: 'Skipped', variant: 'secondary' };
	return { text: 'Cancelled', variant: 'outline' };
}

/** Runs of one kind that ended the same way for the same reason, as one group: the first run
 * listed, how many there were, and the earliest time among them, in the order first seen. */
export function groupMissedRuns(runs: Job[]): { run: Job; count: number; since: string }[] {
	const byReason = new Map<string, { run: Job; count: number; since: string }>();
	for (const run of runs) {
		const key = [run.kind, missedOutcome(run).text, run.error ?? ''].join('\u0000');
		const at = run.finished_at ?? run.created_at;
		const group = byReason.get(key);
		if (group) {
			group.count++;
			if (at < group.since) group.since = at;
		} else byReason.set(key, { run, count: 1, since: at });
	}
	return [...byReason.values()];
}

/** What an operation step does, in the words the operator chose it in. `mod_install` is the
 * only kind that appears more than once, which is what `ref` tells apart. */
export function stepLabel(step: Pick<OperationStep, 'kind' | 'ref'>): string {
	switch (step.kind) {
		case 'provision':
			return 'Install the server files';
		case 'mod_install':
			return `Install ${step.ref ?? 'a mod'}`;
		case 'config_apply':
			return 'Apply the imported configuration';
		case 'start':
			return 'Start the server';
		default:
			return step.kind;
	}
}
