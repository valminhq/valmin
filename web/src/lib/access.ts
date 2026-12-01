import type { GrantExtraOption, GrantPage } from './api/grants';
import type { Action } from './api/instances';

/** What an action lets a person do: a verb and the thing it acts on. */
interface Phrase {
	verb: string;
	object: string;
}

/** Every action a grant can carry, in the order a sentence lists them. */
const PHRASES: Record<string, Phrase> = {
	'instance.view': { verb: 'view', object: 'the server' },
	'console.read': { verb: 'view', object: 'the console' },
	'stats.read': { verb: 'view', object: 'stats' },
	'backups.list': { verb: 'view', object: 'backups' },
	'mods.list': { verb: 'view', object: 'mods' },
	'config.read': { verb: 'view', object: 'configuration' },
	'instance.start': { verb: 'start', object: 'the server' },
	'instance.stop': { verb: 'stop', object: 'the server' },
	'instance.restart': { verb: 'restart', object: 'the server' },
	'backups.create': { verb: 'create', object: 'backups' },
	'backups.download': { verb: 'download', object: 'backups' },
	'backups.restore': { verb: 'restore', object: 'backups' },
	'players.manage': { verb: 'manage', object: 'players' },
	'mods.manage': { verb: 'manage', object: 'mods' },
	'commands.send': { verb: 'send', object: 'console commands' },
	'config.edit': { verb: 'edit', object: 'configuration' },
	'config.raw': { verb: 'edit', object: 'raw configuration files' },
	'world.import': { verb: 'import', object: 'worlds' },
	'instance.settings': { verb: 'change', object: 'server settings' },
	'notifications.manage': { verb: 'manage', object: 'notifications' }
} satisfies Partial<Record<Action, Phrase>>;

/** The phrase for an action; a name this table does not know becomes its own words. */
function phrase(action: string): Phrase {
	if (Object.hasOwn(PHRASES, action)) return PHRASES[action];
	return { verb: action.replaceAll(/[._]+/g, ' ').trim().toLowerCase(), object: '' };
}

/** A lowercase verb phrase that reads inside a sentence, such as "restart the server". */
export function actionLabel(action: string): string {
	const { verb, object } = phrase(action);
	return object ? `${verb} ${object}` : verb;
}

/** The text with its first letter upper-cased. */
export function capitalise(text: string): string {
	return text.charAt(0).toUpperCase() + text.slice(1);
}

/** Joins items with the separator and a final "and". Two items joined by commas need no
 * separator; two joined by semicolons keep it. */
function list(items: string[], separator = ', '): string {
	if (items.length < 2) return items.join('');
	if (items.length === 2 && separator === ', ') return items.join(' and ');
	return `${items.slice(0, -1).join(separator)}${separator}and ${items[items.length - 1]}`;
}

/** The roles and extra capabilities a server's grant list offers, as the daemon defines them. */
export type GrantVocabulary = Pick<GrantPage, 'roles' | 'extra_capabilities'>;

/** A base role's display name, such as "Viewer". */
export function roleLabel(role: string): string {
	return capitalise(role);
}

/** The actions a base role carries, as the daemon lists them. */
export function roleActions(vocabulary: GrantVocabulary, role: string): string[] {
	return vocabulary.roles.find((option) => option.role === role)?.allowed_actions ?? [];
}

/** The capabilities that the held ones grant as well. */
export function impliedActions(extras: GrantExtraOption[], perms: string[]): string[] {
	return extras.filter((extra) => perms.includes(extra.action)).flatMap((extra) => extra.implies);
}

/** The extra capabilities with one added or taken off, as a new list. */
export function withPerm(perms: string[], action: string, held: boolean): string[] {
	const rest = perms.filter((item) => item !== action);
	return held ? [...rest, action] : rest;
}

/**
 * One deterministic sentence for what a set of actions allows. Neighbouring actions that share
 * a verb or an object fold into one clause, so the read-only set reads as "view the server,
 * console, stats, backups, mods, and configuration".
 */
export function describeAccess(actions: string[], extras: GrantExtraOption[] = []): string {
	const held = new Set(actions);
	// An action another held one implies would only repeat it, such as form editing under raw.
	for (const action of impliedActions(extras, [...held])) held.delete(action);
	const known = Object.keys(PHRASES).filter((action) => held.has(action));
	const unknown = [...held].filter((action) => !Object.hasOwn(PHRASES, action)).sort();

	const clauses: { verbs: string[]; objects: string[] }[] = [];
	for (const { verb, object } of [...known, ...unknown].map(phrase)) {
		const last = clauses[clauses.length - 1];
		if (last && last.verbs.length === 1 && last.verbs[0] === verb) last.objects.push(object);
		else if (last && last.objects.length === 1 && last.objects[0] === object) last.verbs.push(verb);
		else clauses.push({ verbs: [verb], objects: [object] });
	}

	const texts = clauses.map(({ verbs, objects }) =>
		[list(verbs), list(objects.map((object, i) => (i ? object.replace(/^the /, '') : object)))]
			.filter(Boolean)
			.join(' ')
	);
	if (texts.length === 0) return 'Has no access.';
	return `Can ${list(texts, texts.some((text) => text.includes(',')) ? '; ' : ', ')}.`;
}

/** The sentence for what a base role and its extra capabilities allow together. */
export function describeGrant(vocabulary: GrantVocabulary, role: string, perms: string[]): string {
	return describeAccess(
		[...roleActions(vocabulary, role), ...perms],
		vocabulary.extra_capabilities
	);
}
