import type { TemplateCode, TemplateConfig, TemplateSetting } from '#lib/api/manifest.js';
import { plural } from '#lib/format.js';
import {
	fieldOf,
	type ConfigFile,
	type ConfigRevision,
	type ConfigSchema,
	type ConfigSection,
	type ConfigValue
} from '#lib/api/configs.js';

/** Whether the daemon serves settings for this file. Only a `.cfg` has them; any other config
 * file is edited as text. */
export function hasSettings(file: string): boolean {
	return file.endsWith('.cfg');
}

/**
 * The files whose name or plugin name contains the query, ignoring case and surrounding
 * whitespace. A blank query keeps every file, and the order given is the order returned.
 */
export function filterConfigs(files: ConfigFile[], query: string): ConfigFile[] {
	const needle = query.trim().toLowerCase();
	if (!needle) return files;
	return files.filter(
		(f) => f.file.toLowerCase().includes(needle) || f.plugin.toLowerCase().includes(needle)
	);
}

/** One entry of the grouped list: a file on its own, or a folder holding several. */
export type ConfigEntry =
	{ kind: 'file'; file: ConfigFile } | { kind: 'folder'; folder: string; files: ConfigFile[] };

/** The folder a file's path names, or '' for a file at the top of its directory. */
export function configFolder(file: ConfigFile): string {
	const slash = file.file.lastIndexOf('/');
	return slash < 0 ? '' : file.file.slice(0, slash);
}

/**
 * Groups files by the folder their path names. A folder holding at least `min` files becomes
 * one entry, placed where its first file was; files at the top level or in smaller folders stay
 * entries of their own. The order of files within the list is kept.
 */
export function groupConfigs(files: ConfigFile[], min = 4): ConfigEntry[] {
	const counts = new Map<string, number>();
	for (const f of files) counts.set(configFolder(f), (counts.get(configFolder(f)) ?? 0) + 1);
	const entries: ConfigEntry[] = [];
	const folders = new Map<string, ConfigFile[]>();
	for (const f of files) {
		const folder = configFolder(f);
		if (!folder || (counts.get(folder) ?? 0) < min) {
			entries.push({ kind: 'file', file: f });
			continue;
		}
		let held = folders.get(folder);
		if (!held) {
			held = [];
			folders.set(folder, held);
			entries.push({ kind: 'folder', folder, files: held });
		}
		held.push(f);
	}
	return entries;
}

/** What produced a kept version, in words. */
export function revisionLabel(rev: ConfigRevision): string {
	switch (rev.source) {
		case 'found':
			return 'As first found';
		case 'outside':
			return 'Changed outside the panel';
		case 'edit':
			return rev.user ? `Saved by ${rev.user}` : 'Saved in the panel';
		case 'setup':
			return 'Written by a setup restore or import';
		case 'mod':
			return rev.from_version
				? `${rev.mod} ${rev.from_version} → ${rev.to_version}`
				: `Installed with ${rev.mod} ${rev.to_version}`;
	}
}

/**
 * The newest mod-written version when the version `id` is older than it, so loading `id` may
 * give the mod a file it no longer expects; null otherwise. `history` is newest first.
 */
export function newerModVersion(history: ConfigRevision[], id: string): ConfigRevision | null {
	const at = history.findIndex((rev) => rev.id === id);
	const mod = history.findIndex((rev) => rev.source === 'mod');
	return at >= 0 && mod >= 0 && at > mod ? history[mod] : null;
}

/**
 * What to compare against after a load: the current choice while it still applies, otherwise
 * the version a mod update replaced, otherwise the baseline. A file with no history compares
 * against nothing until one is chosen.
 */
export function pickCompare(items: ConfigRevision[], current: string, textFile: boolean): string {
	if (current === 'off' || items.some((rev) => rev.id === current)) return current;
	if (current === 'defaults' && !textFile) return current;
	if (items[0]?.source === 'mod' && items[0].replaced_edits && items[1]) return items[1].id;
	return items.find((rev) => rev.baseline)?.id ?? 'off';
}

/** Each setting's declared default, keyed like the form. A setting the file declared no
 * metadata for has no known default and is left out. */
export function defaultsOf(read: ConfigSchema | null): Record<string, ConfigValue> {
	const values: Record<string, ConfigValue> = {};
	for (const section of read?.sections ?? []) {
		for (const setting of section.settings) {
			if (setting.type !== '') values[fieldOf(section.name, setting.key)] = setting.default;
		}
	}
	return values;
}

/** Each setting's value, keyed like the form. A withheld value is left out, so it is never
 * compared, listed as a difference or sent back. */
export function valuesOf(read: ConfigSchema): Record<string, ConfigValue> {
	const values: Record<string, ConfigValue> = {};
	for (const section of read.sections) {
		for (const setting of section.settings) {
			if (setting.current !== null) values[fieldOf(section.name, setting.key)] = setting.current;
		}
	}
	return values;
}

/** The fields whose reference value differs from the file's. A field the file no longer has is
 * left out, since restoring it would patch nothing. */
export function differingFields(
	reference: Record<string, ConfigValue>,
	file: Record<string, ConfigValue>
): string[] {
	return Object.keys(reference).filter(
		(field) => field in file && String(reference[field]) !== String(file[field])
	);
}

/** A setting's value as a change list shows it: a switch as on or off, an empty value as empty. */
export function valueText(value: ConfigValue): string {
	if (typeof value === 'boolean') return value ? 'on' : 'off';
	return String(value) || 'empty';
}

/** The sections as the filter shows them: a setting matches on its key, its description or its
 * section's name, ignoring case; sections keep their order, and one left empty drops out. */
export function filterSections(sections: ConfigSection[], query: string): ConfigSection[] {
	const needle = query.trim().toLowerCase();
	return sections
		.map((section) => ({
			...section,
			settings: section.settings.filter(
				(s) =>
					!needle ||
					s.key.toLowerCase().includes(needle) ||
					s.description.toLowerCase().includes(needle) ||
					section.name.toLowerCase().includes(needle)
			)
		}))
		.filter((section) => section.settings.length > 0);
}

/** Whether a share code carries a setting: secret-named ones only when their file opts in. */
export function carried(config: TemplateConfig, setting: TemplateSetting): boolean {
	return !config.excluded && (!setting.secret || config.secrets_included);
}

/** One line on what a share code holds and leaves out. */
export function codeSummary(t: TemplateCode): string {
	const parts = [
		`${t.code.length} characters`,
		plural(t.mods, 'mod'),
		plural(t.settings, 'changed setting')
	];
	const left = t.configs.filter((c) => c.excluded).length;
	if (left > 0) parts.push(`${plural(left, 'config file')} left out`);
	if (t.secrets_left_out > 0)
		parts.push(`${plural(t.secrets_left_out, 'secret-looking setting')} left out`);
	if (t.disabled_left_out > 0)
		parts.push(`${plural(t.disabled_left_out, 'disabled mod')} left out`);
	return parts.join(' · ');
}
