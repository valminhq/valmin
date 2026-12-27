import { describe, expect, it } from 'vitest';
import { instance } from '#lib/testing/daemon.js';
import {
	changedFields,
	DEFAULT_AUTO_STOP,
	fromRow,
	settingsProblems,
	toPatch,
	type SettingsDraft
} from './settings-form';

const row = instance({ modifiers: '{"raids":"none","combat":"hard"}', remote_keep_cold: 3 });
const limits = { minPassword: 5, minMemory: 2048, worldName: 'MyWorld' };

/** The row's form with some fields edited. */
function edited(change: Partial<SettingsDraft>): SettingsDraft {
	return { ...fromRow(row), ...change };
}

describe('the settings form', () => {
	it.each([
		instance(),
		row,
		instance({ cpu_limit: 1.5, auto_stop_minutes: 45, setup_before_update: 'light' }),
		instance({ setup_before_update: 'off', modifiers: 'not json', preset: 'hard' }),
		instance({ remote_backup_enabled: true, remote_keep_hot: 2, status_notice: 'Hi' })
	])('reads an unchanged row as no change (%#)', (saved) => {
		expect(changedFields(fromRow(saved), saved)).toEqual([]);
	});

	it('offers the default auto-stop delay while auto-stop is off', () => {
		expect(fromRow(instance({ auto_stop_minutes: 0 })).autoStopMinutes).toBe(DEFAULT_AUTO_STOP);
	});

	it.each<[string, Partial<SettingsDraft>, string[]]>([
		['padding around a name', { panelName: '  inst-a ' }, []],
		['a new name', { panelName: 'Vikings' }, ['name']],
		['a typed password', { password: 'secret' }, ['password']],
		[
			'modifiers reordered or blanked',
			{ modifiers: { combat: ' hard', raids: 'none', x: ' ' } },
			[]
		],
		[
			'a modifier added',
			{ modifiers: { combat: 'hard', raids: 'none', deathpenalty: 'casual' } },
			['modifiers']
		],
		['a remote count the row lacks, at its default', { remoteHot: 5 }, []],
		['setups turned off', { setupEnabled: false }, ['setup_before_update']],
		['packages left out of setups', { setupPackages: false }, ['setup_before_update']],
		['auto-stop turned on', { autoStopOn: true }, ['auto_stop_minutes']],
		['the auto-stop delay while auto-stop is off', { autoStopMinutes: 90 }, []],
		['a CPU limit', { cpuLimit: 2 }, ['cpu_limit']],
		['a branch password alone', { branchPassword: 'beta' }, ['game_branch']],
		['two fields', { isPublic: true, watchdog: 'restart' }, ['public', 'watchdog']]
	])('names the changed fields: %s', (_, change, fields) => {
		expect(changedFields(edited(change), row)).toEqual(fields);
	});

	it('sends only the changed fields, in the daemon terms', () => {
		const draft = edited({
			panelName: ' Vikings ',
			setupEnabled: true,
			setupPackages: false,
			autoStopOn: true,
			autoStopMinutes: 20,
			modifiers: { raids: 'none', combat: ' veryhard ', blank: '' },
			branch: ' beta ',
			branchPassword: 'pw'
		});
		expect(toPatch(draft, changedFields(draft, row))).toEqual({
			name: 'Vikings',
			modifiers: { combat: 'veryhard', raids: 'none' },
			setup_before_update: 'light',
			auto_stop_minutes: 20,
			game_branch: 'beta',
			game_branch_password: 'pw'
		});
	});

	it('clears a CPU limit with null', () => {
		const saved = instance({ cpu_limit: 2 });
		const draft = { ...fromRow(saved), cpuLimit: undefined };
		expect(toPatch(draft, changedFields(draft, saved))).toEqual({ cpu_limit: null });
	});

	it.each<[string, Partial<SettingsDraft>, Record<string, string>]>([
		['nothing wrong', {}, {}],
		['a short password', { password: 'abc' }, { password: 'At least 5 characters.' }],
		[
			'a password inside the world name',
			{ password: 'World' },
			{ password: 'Must not appear inside the server name or the world name.' }
		],
		[
			'a join host with a port',
			{ joinHost: 'play.example.com:2456' },
			{
				join_host:
					'Enter a host name or IP address without a port or http://, such as play.example.com.'
			}
		],
		[
			'blank names',
			{ panelName: ' ', serverName: '' },
			{ name: 'Give this server a name.', server_name: 'Players need a name to find.' }
		],
		['too little memory', { memLimitMB: 1024 }, { mem_limit_mb: 'Use at least 2048 MB.' }],
		['too many game backups', { gameBackups: 1000 }, { game_backups: 'Keep 1 to 50 backups.' }],
		['a blank keep count', { keepHot: undefined }, { backup_keep_hot: expect.any(String) }],
		['a negative day count', { keepDaily: -1 }, { backup_keep_daily: expect.any(String) }],
		['a blank week count', { keepWeekly: undefined }, { backup_keep_weekly: expect.any(String) }],
		['an auto-stop delay out of range while off', { autoStopMinutes: 0 }, {}],
		[
			'an auto-stop delay out of range while on',
			{ autoStopOn: true, autoStopMinutes: 0 },
			{ auto_stop_minutes: expect.stringMatching(/^Enter a whole number from/) }
		],
		['a blank branch', { branch: '  ' }, { game_branch: 'Name the branch.' }]
	])('finds problems: %s', (_, change, problems) => {
		expect(settingsProblems(edited(change), limits)).toEqual(problems);
	});
});
