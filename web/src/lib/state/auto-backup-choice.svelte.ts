import { validKeepCount, type CreateInstance } from '#lib/api/instances.js';
import { dailyBackup, schedules, validClockTime } from '#lib/api/schedules.js';

const DEFAULT_TIME = '04:00';
const DEFAULT_KEEP = 7;

/**
 * The backups a server being created starts with, as the AutoBackup card edits them: a daily
 * backup at a time, how many consistent backups to keep, and a backup on every restart. The
 * retention travels with the create request; the schedule is added once the server exists.
 */
export class AutoBackupChoice {
	on = $state(true);
	atTime = $state(DEFAULT_TIME);
	keep = $state<number | null>(DEFAULT_KEEP);
	onRestart = $state(true);
	/** Why the daily schedule could not be added, once that is known. */
	failure = $state<unknown>(null);
	/** The schedule request, so leaving the page waits for its answer. */
	added: Promise<void> = Promise.resolve();

	/** Whether the values can be sent: off, or a whole time and a keep count the daemon takes. */
	ready = $derived(!this.on || (validClockTime(this.atTime) && validKeepCount(this.keep)));
	/** Whether anything differs from the starting values. */
	changed = $derived(
		!this.on || this.atTime !== DEFAULT_TIME || this.keep !== DEFAULT_KEEP || !this.onRestart
	);

	/** The retention fields of the create request, none when automatic backups are off. */
	retention(): Pick<CreateInstance, 'backup_keep_cold' | 'backup_on_restart'> {
		return this.on && this.keep !== null
			? { backup_keep_cold: this.keep, backup_on_restart: this.onRestart }
			: {};
	}

	/** Adds the daily schedule to the server id once it exists, when backups are on. The server
	 * exists either way, so a refusal is kept in failure rather than thrown. */
	schedule(id: string | null | undefined) {
		if (!this.on) return;
		this.added = (async () => {
			try {
				if (!id) throw new Error('the creation job names no server');
				await schedules.create(dailyBackup(id, this.atTime));
			} catch (err) {
				this.failure = err;
			}
		})();
	}
}
