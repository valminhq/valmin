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
	it('stops and restarts a running server only when something is installed', () => {
		const full = applyDescription({ parts: ['the game build', '2 mod updates'], running: true });
		expect(full).toBe(
			"The server is stopped, with its world saved. The world is backed up, then the copy's changes are installed: the game build and 2 mod updates. The server is started again. The copy is deleted. If a step fails, the server stays stopped and the copy is kept."
		);
		expect(applyDescription({ parts: [], running: true })).toBe(
			'The copy runs nothing that differs from this server. The copy is deleted.'
		);
		expect(applyDescription({ parts: ['the game build'], running: false })).toBe(
			"The world is backed up, then the copy's changes are installed: the game build. The copy is deleted."
		);
	});
});
