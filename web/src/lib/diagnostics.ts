import type { DiagnosticCheck, DiagnosticInstance, DiagnosticsReport } from '#lib/api/admin.js';

/** How many checks have each status. */
export type CheckCounts = Record<DiagnosticCheck['status'], number>;

/** A group of checks as the report shows it: its problems apart from its passing checks. */
export interface CheckGroup {
	name: string;
	problems: DiagnosticCheck[];
	passing: DiagnosticCheck[];
}

/** The checks grouped in the order the report gives them. With problemsOnly, a group whose
 * checks all pass drops out. */
export function groupChecks(
	checks: readonly DiagnosticCheck[],
	problemsOnly: boolean
): CheckGroup[] {
	const out: CheckGroup[] = [];
	for (const check of checks) {
		let bucket = out.find((group) => group.name === check.group);
		if (!bucket) out.push((bucket = { name: check.group, problems: [], passing: [] }));
		(check.status === 'ok' ? bucket.passing : bucket.problems).push(check);
	}
	return problemsOnly ? out.filter((group) => group.problems.length > 0) : out;
}

/** How many of the checks have each status. */
export function countChecks(checks: readonly DiagnosticCheck[]): CheckCounts {
	const tally = { ok: 0, warn: 0, fail: 0, unknown: 0 };
	for (const check of checks) tally[check.status]++;
	return tally;
}

/** Whether a server needs attention: it is in error or needs a restart, something about it could
 * not be read or is wrong, its container exited badly or restarted, a running server is not
 * watched, or one of its jobs failed. */
export function serverHasProblems(
	row: DiagnosticInstance,
	failedJobs: DiagnosticsReport['failed_jobs'] = []
): boolean {
	return !!(
		row.state === 'error' ||
		row.restart_required ||
		row.mods_error ||
		row.inspection_error ||
		row.port_issue ||
		row.image_issue ||
		row.runtime_issue ||
		row.oom_killed ||
		(row.exit_code != null && row.exit_code !== 0) ||
		(row.restart_count ?? 0) > 0 ||
		(row.running && (!row.log_reader_attached || row.server_free_bytes == null)) ||
		failedJobs.some((job) => job.instance_id === row.id)
	);
}

/** One line for the whole report, what needs attention first, and how serious the worst of it
 * is: a failure, a warning, all passing, or nothing checked. */
export function verdict(report: DiagnosticsReport | null): {
	text: string;
	level: 'fail' | 'warn' | 'ok' | 'empty';
} {
	const counts = countChecks(report?.checks ?? []);
	const servers = (report?.instances ?? []).filter((row) =>
		serverHasProblems(row, report?.failed_jobs)
	).length;
	const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;
	const issues = [
		counts.fail && `${counts.fail} failing`,
		counts.warn && plural(counts.warn, 'warning'),
		counts.unknown && `${counts.unknown} not measured`,
		servers && `${plural(servers, 'server')} with problems`
	].filter(Boolean);
	const level = counts.fail
		? 'fail'
		: counts.warn || counts.unknown || servers
			? 'warn'
			: report?.checks.length
				? 'ok'
				: 'empty';
	if (!report?.checks.length) return { text: 'This report holds no checks.', level };
	if (issues.length === 0)
		return { text: `Everything passing: ${plural(counts.ok, 'check')}.`, level };
	return { text: `${issues.join(', ')}; ${plural(counts.ok, 'check')} passing.`, level };
}
