import { describe, expect, it } from 'vitest';
import { applyDescription, preUpdateNotice } from './pre-update.js';

describe('preUpdateNotice', () => {
	it('names what the change saves first', () => {
		expect(preUpdateNotice({ backup: true, setup: true }, 'update')).toBe(
			'The world and the current setup are saved first. Both are kept even if the update fails.'
		);
		expect(preUpdateNotice({ backup: true, setup: false }, 'install')).toBe(
			'The world is backed up first. The backup is kept even if the install fails.'
		);
		expect(preUpdateNotice({ backup: false, setup: true }, 'install')).toBe(
			'The current setup is saved first, so the install can be undone from Mod history.'
		);
		expect(preUpdateNotice({ backup: false, setup: false }, 'update')).toBeNull();
	});
});

describe('applyDescription', () => {
	it('starts with what speaks against the test', () => {
		const doubted = applyDescription({
			parts: ['the game build'],
			game: true,
			running: false,
			problems: ['1 failed: Broken', 'the loader said nothing about A-Mod']
		});
		expect(doubted).toBe(
			"The test did not pass: 1 failed: Broken; the loader said nothing about A-Mod. The world, mods and settings are saved, then the copy's changes are installed: the game build. The copy is deleted."
		);
	});

	it('stops and restarts a running server only when something is installed', () => {
		const full = applyDescription({
			parts: ['the game build', '2 mod updates'],
			game: true,
			running: true,
			problems: []
		});
		expect(full).toBe(
			"The server is stopped, with its world saved. The world, mods and settings are saved, then the copy's changes are installed: the game build and 2 mod updates. The server is started again. The copy is deleted. If a step fails, the server stays stopped and the copy is kept."
		);
		expect(applyDescription({ parts: [], game: false, running: true, problems: [] })).toBe(
			'The copy runs nothing that differs from this server. The copy is deleted.'
		);
		expect(
			applyDescription({ parts: ['1 mod update'], game: false, running: false, problems: [] })
		).toBe(
			"The world is backed up, then the copy's changes are installed: 1 mod update. The copy is deleted."
		);
	});
});
