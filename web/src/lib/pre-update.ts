/** What a mod change saves before it touches any file, as the daemon's preview reports it. */
export interface PreUpdateSaves {
	/** The world is archived first. */
	backup: boolean;
	/** The current setup is saved first as an automatic one. */
	setup: boolean;
}

/**
 * The sentence telling the operator what a mod change saves first, naming the change as
 * `change` ("update", "install"…), or null when it saves nothing.
 */
export function preUpdateNotice(saves: PreUpdateSaves, change: string): string | null {
	if (saves.backup && saves.setup) {
		return `The world and the current setup are saved first. Both are kept even if the ${change} fails.`;
	}
	if (saves.backup) {
		return `The world is backed up first. The backup is kept even if the ${change} fails.`;
	}
	if (saves.setup) {
		return `The current setup is saved first, so the ${change} can be undone from Mod history.`;
	}
	return null;
}

/** What applying a tested update does, as its confirmation says it. parts names what the copy
 * installs; a server running when there is something to install is stopped and started again.
 * problems is what speaks against the test, which comes first. */
export function applyDescription(o: {
	parts: readonly string[];
	/** Whether parts holds a game build, before which the whole server is saved. */
	game: boolean;
	running: boolean;
	problems: readonly string[];
}): string {
	const running = o.running && o.parts.length > 0;
	return [
		o.problems.length > 0 ? `The test did not pass: ${o.problems.join('; ')}.` : '',
		running ? 'The server is stopped, with its world saved.' : '',
		o.parts.length > 0
			? `${o.game ? 'The world, mods and settings are saved' : 'The world is backed up'}, then the copy's changes are installed: ${o.parts.join(' and ')}.`
			: 'The copy runs nothing that differs from this server.',
		running ? 'The server is started again.' : '',
		'The copy is deleted.',
		running ? 'If a step fails, the server stays stopped and the copy is kept.' : ''
	]
		.filter(Boolean)
		.join(' ');
}
