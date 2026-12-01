/** World modifiers as the game reads them: a key per modifier, a value per setting. */
export type Modifiers = Record<string, string>;

/** Reads the modifiers column, a JSON object. Anything unparseable reads as no modifiers. */
export function decodeModifiers(raw: string | undefined): Modifiers {
	if (!raw) return {};
	try {
		const parsed: unknown = JSON.parse(raw);
		return parsed && typeof parsed === 'object' ? (parsed as Modifiers) : {};
	} catch {
		return {};
	}
}

/** The modifiers actually set: values trimmed, blank ones dropped, keys sorted so that two
 * equal sets compare equal as JSON. */
export function setModifiers(modifiers: Modifiers): Modifiers {
	return Object.fromEntries(
		Object.entries(modifiers)
			.map(([key, value]) => [key, value.trim()] as const)
			.filter(([, value]) => value !== '')
			.sort(([a], [b]) => a.localeCompare(b))
	);
}
