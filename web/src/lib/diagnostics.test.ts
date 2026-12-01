import { describe, expect, it } from 'vitest';
import type { DiagnosticCheck, DiagnosticInstance, DiagnosticsReport } from '#lib/api/admin.js';
import { countChecks, groupChecks, serverHasProblems, verdict } from './diagnostics';

function check(id: string, group: string, status: DiagnosticCheck['status']): DiagnosticCheck {
	return { id, group, title: id, status, source: 'live', detail: '' };
}

/** A stopped server with nothing wrong. */
function server(overrides: Partial<DiagnosticInstance> = {}): DiagnosticInstance {
	return {
		id: 'i1',
		name: 'Calm',
		state: 'stopped',
		image: 'valmin/valheim',
		base_port: 2456,
		expected_ports: [2456, 2457],
		bound_ports: null,
		mods: 0,
		exit_code: null,
		oom_killed: null,
		restart_count: null,
		restart_required: false,
		pending_restart: false,
		running: false,
		log_reader_attached: false,
		server_free_bytes: null,
		...overrides
	};
}

function report(
	checks: DiagnosticCheck[],
	instances: DiagnosticInstance[] = [],
	failed_jobs: DiagnosticsReport['failed_jobs'] = []
): DiagnosticsReport {
	return {
		generated_at: '2026-12-01T00:00:00Z',
		build: { version: 'v1', commit: 'abc', built_at: '', modified: false, go: 'go1' },
		started_at: '2026-12-01T00:00:00Z',
		checks,
		instances,
		migrations: [],
		failed_jobs
	};
}

describe('the diagnostics report', () => {
	const checks = [
		check('a', 'Docker', 'ok'),
		check('b', 'Disk', 'warn'),
		check('c', 'Docker', 'fail'),
		check('d', 'Network', 'ok')
	];

	it('groups checks in report order, problems apart from passing ones', () => {
		const ids = (list: DiagnosticCheck[]) => list.map((c) => c.id);
		const shape = (problemsOnly: boolean) =>
			groupChecks(checks, problemsOnly).map((g) => [g.name, ids(g.problems), ids(g.passing)]);
		expect(shape(false)).toEqual([
			['Docker', ['c'], ['a']],
			['Disk', ['b'], []],
			['Network', [], ['d']]
		]);
		expect(shape(true)).toEqual([
			['Docker', ['c'], ['a']],
			['Disk', ['b'], []]
		]);
	});

	it('counts each status', () => {
		expect(countChecks([...checks, check('e', 'X', 'unknown')])).toEqual({
			ok: 2,
			warn: 1,
			fail: 1,
			unknown: 1
		});
	});

	it.each<[string, Partial<DiagnosticInstance>]>([
		['in error', { state: 'error' }],
		['needing a restart', { restart_required: true }],
		['with unreadable mods', { mods_error: 'x' }],
		['that could not be inspected', { inspection_error: 'x' }],
		['with a port problem', { port_issue: 'x' }],
		['with an image problem', { image_issue: 'x' }],
		['with a runtime problem', { runtime_issue: 'x' }],
		['killed for memory', { oom_killed: true }],
		['that exited with an error', { exit_code: 1 }],
		['that restarted', { restart_count: 2 }],
		[
			'running without its log watched',
			{ running: true, log_reader_attached: false, server_free_bytes: 1 }
		],
		[
			'running without its free space measured',
			{ running: true, log_reader_attached: true, server_free_bytes: null }
		]
	])('flags a server %s', (_, overrides) => {
		expect(serverHasProblems(server(overrides))).toBe(true);
	});

	it('passes a server with nothing wrong, including a clean exit and a watched run', () => {
		expect(serverHasProblems(server({ exit_code: 0, restart_count: 0 }))).toBe(false);
		expect(
			serverHasProblems(server({ running: true, log_reader_attached: true, server_free_bytes: 1 }))
		).toBe(false);
	});

	it('flags a server whose job failed, and only that server', () => {
		const failed = [{ id: 'j1', kind: 'start', instance_id: 'i1' }];
		expect(serverHasProblems(server(), failed)).toBe(true);
		expect(serverHasProblems(server({ id: 'i2' }), failed)).toBe(false);
	});

	it.each<[string, DiagnosticsReport | null, string, string]>([
		['no report', null, 'This report holds no checks.', 'empty'],
		['an empty report', report([]), 'This report holds no checks.', 'empty'],
		['all passing', report([check('a', 'X', 'ok')]), 'Everything passing: 1 check.', 'ok'],
		[
			'only unmeasured checks',
			report([check('a', 'X', 'unknown')]),
			'1 not measured; 0 checks passing.',
			'warn'
		],
		[
			'no checks but a server with problems',
			report([], [server({ state: 'error' })]),
			'This report holds no checks.',
			'warn'
		],
		[
			'warnings and unmeasured checks',
			report([check('a', 'X', 'warn'), check('b', 'X', 'warn'), check('c', 'X', 'unknown')]),
			'2 warnings, 1 not measured; 0 checks passing.',
			'warn'
		],
		[
			'a failure above everything else',
			report(
				[check('a', 'X', 'fail'), check('b', 'X', 'warn'), check('c', 'X', 'ok')],
				[server({ state: 'error' })]
			),
			'1 failing, 1 warning, 1 server with problems; 1 check passing.',
			'fail'
		],
		[
			'a server with problems alone',
			report(
				[check('a', 'X', 'ok')],
				[server(), server({ id: 'i2' })],
				[{ id: 'j', kind: 'start', instance_id: 'i2' }]
			),
			'1 server with problems; 1 check passing.',
			'warn'
		]
	])('sums up %s', (_, read, text, level) => {
		expect(verdict(read)).toEqual({ text, level });
	});
});
