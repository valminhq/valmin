import { api, apiUrl } from './client';
import type { Job } from './types';

/** Which registry a listing came from (`03 §6.1`). A package both carry appears as one row
 * per registry, each with its own versions, because they can serve different bytes under one
 * ident (B14). */
export type ModSource = 'thunderstore' | 'hexium';

/** The registries, in the order the switch offers them. `null` is "all", which is the
 * absence of a filter rather than a third registry. */
export const modSources: readonly { value: ModSource | null; label: string }[] = [
	{ value: null, label: 'All' },
	{ value: 'thunderstore', label: 'Thunderstore' },
	{ value: 'hexium', label: 'Hexium' }
];

/** What to call a registry, and how to mark it.
 *
 * Inline palette classes in the house pattern (`state-badge.svelte`): `app.css` is vendored
 * shadcn output (ADR-002) and gains no tokens of its own. Both mod screens read these rather
 * than spelling the classes out, so the two cannot drift.
 *
 * Colour is never the only signal — every screen that colours a version also renders the
 * registry's name — so the distinction survives a colour-blind operator and a greyscale
 * screenshot. A registry the daemon knows and this build does not reads as undefined, so
 * every call site falls back to unstyled rather than to `undefined` in a class list. */
export const sourceLabel: Record<ModSource, string> = {
	thunderstore: 'Thunderstore',
	hexium: 'Hexium'
};

export const sourceText: Record<ModSource, string> = {
	thunderstore: 'text-sky-700 dark:text-sky-300',
	hexium: 'text-violet-700 dark:text-violet-300'
};

export const sourceBadge: Record<ModSource, string> = {
	thunderstore: 'bg-sky-100 text-sky-700 dark:bg-sky-950 dark:text-sky-300',
	hexium: 'bg-violet-100 text-violet-700 dark:bg-violet-950 dark:text-violet-300'
};

/** One package in the cached index, as `GET /mods/search` and `GET /mods/{ns}/{name}`
 * serve it (`04 §3`). The panel searches its own copy — the browser never reaches a
 * registry — so `synced_at` on the page below is how stale this row is. */
export interface ModSummary {
	full_name: string;
	source: ModSource;
	namespace: string;
	name: string;
	description: string;
	latest_version: string;
	downloads: number;
	rating: number;
	is_deprecated: boolean;
	categories: string[];
	icon_url: string;
}

export interface RegistryStatus {
	source: ModSource;
	enabled: boolean;
	synced_at: string | null;
}

export type ModInstallTarget = Pick<
	ModSummary,
	'full_name' | 'source' | 'namespace' | 'name' | 'latest_version' | 'is_deprecated'
>;

/** One published version of a package, as `GET /mods/{ns}/{name}` lists them, newest first. */
export interface ModVersion {
	version: string;
	source: ModSource;
	dependencies: string[];
}

export interface ModDetail extends ModSummary {
	versions: ModVersion[];
}

export interface ModSearchPage {
	registries: RegistryStatus[];
	items: ModSummary[];
	next_cursor: string | null;
	/** When the index was last refreshed, or null before the first sync has ever run. */
	synced_at: string | null;
}

/** Null is a fourth state and it is deliberately absent from this union: it means the
 * panel has nothing to compare against — no load report yet, or a package that places
 * nothing loadable — which is not the same claim as `not_seen`. `failed` is a plugin the
 * loader said it could not load, with its own line in `load_error` (Q38); `not_seen` is one
 * it said nothing about. `crashed` is one that threw while loading, with the exception in
 * `load_error`; the loader counts it as loaded. `pending` is a plugin installed after the last load report, which
 * could not have loaded it. */
export type LoadStatus = 'loaded' | 'not_seen' | 'failed' | 'crashed' | 'pending';

/** The curator-supplied compatibility labels accepted by the daemon. */
export type ModSide = 'server_only' | 'client_required' | 'client_optional' | 'unknown';

export const modSides: readonly { value: ModSide; label: string }[] = [
	{ value: 'unknown', label: 'Unknown' },
	{ value: 'server_only', label: 'Server only' },
	{ value: 'client_required', label: 'Client required' },
	{ value: 'client_optional', label: 'Client optional' }
];

/** How a label reads on screen. */
export const sideLabel = (side: ModSide) => modSides.find((s) => s.value === side)?.label ?? side;

/** One installed mod and the label it gets, or got. */
export interface ModLabel {
	full_name: string;
	side: ModSide;
}

/** What labelling several mods did beyond the labels asked for: `raised` got a label, or a
 * stronger one, because a labelled mod needs them; `skipped` have a label already or are no
 * longer installed. */
export interface LabelResult {
	raised: ModLabel[];
	skipped: string[];
}

/** One version of a package. */
export interface PackageVersion {
	full_name: string;
	version: string;
}

export interface InstalledMod {
	full_name: string;
	/** The registry the installed files came from. Recorded at install and never re-derived,
	 * so an update is compared against the same registry the files are already from. */
	source: ModSource;
	/** Author and display name, from the daemon's catalogue. Empty when it holds no row for
	 * the package — never synced, or removed upstream — in which case `full_name` is all
	 * there is to show. The panel does not split the ident here; a hyphen is legal inside
	 * either half, so only the daemon knows where the boundary is. */
	namespace: string;
	name: string;
	version: string;
	/** `explicit` if somebody asked for it, `dependency` if a closure pulled it in. */
	installed_as: string;
	/** A newer version from the enabled, installed registry, or an empty string, also while the
	 * server skips it: `skipped_version` names it then. */
	update_version: string;
	skipped_version: string;
	/** The skipped version of another mod that this update needs, so Update all leaves it out;
	 * null when it needs none. */
	held_back_by: PackageVersion | null;
	is_deprecated: boolean;
	/** True for a mod its registry's last complete listing did not carry. Nothing about it can
	 * be read any more, so the absence is stated rather than shown as a row with nothing to
	 * say, and `update_version` is empty (Q39). */
	not_indexed: boolean;
	side: ModSide;
	/** The label the mod's registry tags point to, empty once it is labelled or when they say
	 * nothing. */
	suggested_side: ModSide | '';
	/** False once the mod is disabled: its files are moved out of the server, so it does not
	 * load, and its load status is null (Q37). */
	enabled: boolean;
	/** Held at `version`: Update all skips it and no install moves it. */
	locked: boolean;
	/** A modpack: a package whose dependencies are the mods it bundles. */
	is_pack: boolean;
	/** The installed modpack that names this mod and the version that pack pins, or empty. */
	pack: string;
	pack_version: string;
	/** The mod no longer follows its pack: it is locked, installed by hand, or at another
	 * version. A pack update keeps a locked or hand-installed one where it is, and raises any
	 * other only when the new pack version pins a higher one. */
	pack_override: boolean;
	installed_at: string;
	file_count: number;
	/** How many of `file_count` are config files: an uninstall leaves these in place. */
	config_file_count: number;
	/** The config files this package placed that the config screens open, by the name the
	 * config list gives them, sorted. A file a plugin writes on first launch is not listed. */
	config_files: string[];
	/** The config files on disk that belong to this mod alone, including the ones its plugin
	 * wrote. An uninstall leaves them unless asked to remove them. */
	leftover_configs?: string[];
	load_status: LoadStatus | null;
	/** The log line naming the failure, set only when `load_status` is `failed` or `crashed`.
	 * Rendered as sent: the wording is the loader's or the mod's, not the panel's. */
	load_error: string | null;
	/** The first few distinct errors in the loader log's last run that name this mod. They are
	 * matched by name, so a likely link, not a certain one; empty for a disabled mod or one
	 * installed after that run. */
	log_errors: LoaderError[];
	/** How many distinct errors named this mod; `log_errors` holds at most the first five. */
	log_error_count: number;
}

/** One error from the loader log: the line that opened it, the lines after it, such as its
 * stack trace, and how often it repeated. Rendered as sent. */
export interface LoaderError {
	line: string;
	detail: string[];
	/** How many times the run logged this error, the same line and stack. */
	count: number;
}

/** The longest text every name starts with, or an empty string when they share none. As a
 * config-list search it keeps every one of the names. */
export function sharedPrefix(names: string[]): string {
	let prefix = names[0] ?? '';
	for (const name of names) {
		while (!name.startsWith(prefix)) prefix = prefix.slice(0, -1);
	}
	// A cut between the halves of a surrogate pair would make the prefix unencodable in a URL.
	return prefix.replace(/[\uD800-\uDBFF]$/, '');
}

/** What the mod loader reported the last time this server started (`04 §3`). Null when
 * there is no report to read. */
export interface PluginLoad {
	observed_at: string;
	/** The count the loader announced, null when it announced none. */
	declared: number | null;
	loaded: number;
	/** How many plugins the loader said it could not load. */
	failed: number;
	/** Whether the loader logged that it finished; until then the counts are partial. */
	complete: boolean;
	/** The panel's own sentence when the two numbers disagree, rendered as sent. The
	 * gap is reported, never resolved, and the wording belongs to the daemon — a frontend
	 * that composed it would be holding a piece of game knowledge (F2, `02 §2.1`). */
	discrepancy: string | null;
}

export interface InstalledMods {
	mods: InstalledMod[];
	plugin_load: PluginLoad | null;
}

/** What a queued mod change does to its package. */
export type QueuedModAction = 'install' | 'uninstall' | 'enable' | 'disable';

/** A mod change requested while the server ran. It runs once the server stops, and a restart
 * stops the server, runs it, then starts the server again. `version` and `source` are an
 * install's; the removal options an uninstall's. */
export interface QueuedMod {
	full_name: string;
	action: QueuedModAction;
	version: string;
	source: ModSource | '';
	remove_orphans?: boolean;
	remove_configs?: boolean;
	created_at: string;
}

/** What a change does to one package's installed version. */
export type ModChange = 'none' | 'install' | 'upgrade' | 'downgrade';

/** Keep files no installed mod owns, or let the mod replace and own them. */
export type UnownedChoice = 'keep' | 'replace';

/** One package in the closure a resolve previews. `transitive` came in as somebody else's
 * dependency; `no_op` is already installed at the version the change needs. */
export interface ResolvedNode {
	full_name: string;
	/** Which registry this exact version resolved from. A dependency ident names no
	 * registry, so a closure can span both (ADR-213). */
	source: ModSource;
	/** The installed version, empty when the package is not installed. */
	from_version: string;
	version: string;
	change: ModChange;
	transitive: boolean;
	no_op: boolean;
	/** Whether the change raises the package to a version this server skips. */
	skipped: boolean;
}

/** An installed package a change uninstalls: a member a modpack's new version drops. */
export interface ModRemoval {
	full_name: string;
	source: ModSource;
	version: string;
}

/** A modpack member a change leaves at a version other than the pack's. `pack_version` is
 * empty for a member the new pack version drops. */
export interface KeptMember {
	full_name: string;
	version: string;
	pack_version: string;
	reason: 'locked' | 'manual' | 'newer' | 'changed' | 'disabled' | 'required';
}

/** A dependency a change would leave unmet: `full_name` needs `dependency` at `requires` or
 * newer, and the change leaves it at `have`, or removes it when `have` is empty. */
export interface ModConflict {
	full_name: string;
	version: string;
	dependency: string;
	requires: string;
	have: string;
	locked: boolean;
}

export interface ResolveResult {
	nodes: ResolvedNode[];
	removals: ModRemoval[];
	kept: KeptMember[];
	/** The change is refused while any remain. */
	conflicts: ModConflict[];
	/** Whether the world is archived first: the install replaces an installed version on a
	 * server with a world. */
	backup: boolean;
	/** Whether the current setup is saved first as an automatic one, which it is unless the
	 * server turns that off. */
	setup: boolean;
}

/** One package in the client manifest, or one the export left behind. `reason` is `tagged`
 * or `dependency` for a member, and the side tag itself for an exclusion. */
export interface ExportEntry {
	full_name: string;
	version: string;
	source: ModSource | '';
	side: ModSide;
	reason: string;
}

/** Something a client needs that the export cannot supply: a dependency the admin marked
 * server-only, or one the catalogue cannot describe. */
export interface ExportConflict {
	full_name: string;
	version: string;
	required_by: string;
	side: ModSide;
}

/** `GET /instances/{id}/mods/export` (`04 §3`). The preview exists so what is missing from
 * the manifest is visible before the file is downloaded. */
export interface ExportPreview {
	profile_name: string;
	mods: ExportEntry[];
	excluded: ExportEntry[];
	conflicts: ExportConflict[];
}

/** A profile code r2modman and Gale import, the registry it was uploaded to, and when. */
export interface ExportCode {
	code: string;
	registry: ModSource;
	created_at: string;
}

/** One installed package and the version "Update all" moves it to. The preview lists these
 * and the apply request sends them back unchanged, so the job installs what was confirmed. */
export interface UpdateTarget {
	full_name: string;
	source: ModSource;
	from_version?: string;
	version: string;
}

/** One row of the combined diff. `from_version` is empty for a package the updates newly
 * pull in as a dependency. */
export interface UpdateNode {
	full_name: string;
	source: ModSource;
	from_version: string;
	version: string;
	change: ModChange;
	transitive: boolean;
	/** Whether the change raises the package to a version this server skips. */
	skipped: boolean;
}

/** `GET /instances/{id}/mods/{full_name}/changelog`. `registry_url` is empty where the registry's
 * page address is not known. */
export interface Changelog {
	version: string;
	text: string;
	truncated: boolean;
	registry_url: string;
}

/** `POST /instances/{id}/mods/updates/resolve`: everything "Update all" would change.
 * Locked mods, skipped versions, modpacks and the members following a modpack are never
 * targets. */
export interface UpdatePreview {
	targets: UpdateTarget[];
	nodes: UpdateNode[];
	/** The apply is refused while any remain. */
	conflicts: ModConflict[];
	/** Whether the world is archived before any file changes. False only for a server with
	 * no world yet. */
	backup: boolean; /** Whether the current setup is saved first as an automatic one. */
	setup: boolean;
}

/** Why a package in a profile code is left alone. */
export type CodeSkip =
	| 'locked'
	| 'disabled'
	| 'modpack'
	| 'framework'
	| 'other_registry'
	| 'not_in_registry'
	| 'registry_disabled'
	| 'unknown_registry'
	| 'unavailable';

/** One package of a profile code. `change` is empty for a package that is left alone. */
export interface CodeRow {
	full_name: string;
	/** Empty when the package is not installed. */
	installed_version: string;
	version: string;
	/** The registry it comes from; the installed one when it is installed. */
	source: ModSource | '';
	change?: 'install' | 'upgrade' | 'downgrade';
	skip?: CodeSkip;
	/** Whether this server skips the version, which is then not selected by itself. */
	skipped: boolean;
	selected: boolean;
}

/** `POST /instances/{id}/mods/code/preview`: what applying a profile code would do. `targets`
 * are the chosen changes and go back to the apply; `problems` stop it. */
export interface CodePreview {
	profile_name: string;
	/** The registry that served the code. */
	registry: ModSource;
	/** How many packages already match the code. */
	matching: number;
	rows: CodeRow[];
	targets: UpdateTarget[];
	nodes: UpdateNode[];
	conflicts: ModConflict[];
	problems: string[];
	backup: boolean;
	/** Whether the current setup is saved first as an automatic one. */
	setup: boolean;
}

export const mods = {
	/** `source` null searches every registry; naming one narrows to its listing. */
	search: (q: string, source: ModSource | null = null, cursor: string | null = null) => {
		const params = new URLSearchParams();
		if (q) params.set('q', q);
		if (source) params.set('source', source);
		if (cursor) params.set('cursor', cursor);
		const query = params.toString();
		return api.get<ModSearchPage>(`/mods/search${query ? `?${query}` : ''}`);
	},
	/** Refreshes every enabled registry's index now. Needs `panel.settings`. */
	sync: () => api.post<Job>('/mods/sync'),
	installed: (id: string) => api.get<InstalledMods>(`/instances/${id}/mods`),
	setSide: (id: string, fullName: string, side: ModSide) =>
		api.patch<InstalledMod>(`/instances/${id}/mods/${encodeURIComponent(fullName)}`, { side }),
	/** Labels several unlabelled mods together, and the mods they need. */
	label: (id: string, sides: ModLabel[]) =>
		api.post<LabelResult>(`/instances/${id}/mods/sides`, { sides }),
	/** Disabling moves the mod's files out of the server and enabling puts them back (Q37), so
	 * it answers a job and needs a stopped server. A mod already in the asked-for state answers
	 * its row instead. */
	setEnabled: (id: string, fullName: string, enabled: boolean) =>
		api.patch<Job | InstalledMod>(`/instances/${id}/mods/${encodeURIComponent(fullName)}`, {
			enabled
		}),
	setLocked: (id: string, fullName: string, locked: boolean) =>
		api.patch<InstalledMod>(`/instances/${id}/mods/${encodeURIComponent(fullName)}`, { locked }),
	/** Leaves one version of a mod, and any older one, out of Update all and schedules. An empty
	 * version allows the mod's updates again. */
	setSkip: (id: string, fullName: string, version: string) =>
		api.patch<InstalledMod>(`/instances/${id}/mods/${encodeURIComponent(fullName)}`, {
			skip_version: version
		}),
	/** Allows every skipped mod version again. */
	allowAll: (id: string) => api.del<void>(`/instances/${id}/mods/skips`),

	/**
	 * One package's catalogue row — what the index knows about a mod: its current version,
	 * whether its author has deprecated it, and its full version history. The installed list
	 * already carries the first two for installed mods (Q39), so no installed row calls this.
	 *
	 * The path splits `Namespace-Name` at the first hyphen, mirroring the route the
	 * daemon serves and `03 §6.2`'s own notation. This is package-index addressing, not game
	 * knowledge — and a wrong split resolves to a 404, never to another package, because
	 * `full_name` is the primary key on the other side.
	 */
	/** Takes the two halves, never a `Namespace-Name` ident to split. A hyphen is legal
	 * inside either half (`03 §6.2`), so the boundary is not recoverable from the joined
	 * string — the daemon carries both halves on every row that needs them. */
	detail: (namespace: string, name: string, source: ModSource | null = null) =>
		api.get<ModDetail>(
			`/mods/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}` +
				(source ? `?source=${source}` : '')
		),

	/** The dry run, and it is not an optimisation — `04 §3` puts it before install on
	 * purpose so the closure is confirmed before anything downloads or is written. */
	resolve: (id: string, fullName: string, version: string, source: ModSource) =>
		api.post<ResolveResult>(`/instances/${id}/mods/resolve`, {
			full_name: fullName,
			version,
			source
		}),

	// Both of these answer a job, never the resource (ADR-028, `11 §3`). `unowned` answers what
	// to do with files no installed mod owns that the change would overwrite; without it such a
	// job fails with `mod_unowned_files`, naming them.
	install: (
		id: string,
		fullName: string,
		version: string,
		source: ModSource,
		unowned?: UnownedChoice
	) => api.post<Job>(`/instances/${id}/mods`, { full_name: fullName, version, source, unowned }),
	/** The CHANGELOG.md a package version ships, read from its zip. Rejects with a 404 when the
	 * version ships none. */
	changelog: (id: string, fullName: string, version: string, source?: ModSource) => {
		const params = new URLSearchParams({ version });
		if (source) params.set('source', source);
		return api.get<Changelog>(
			`/instances/${id}/mods/${encodeURIComponent(fullName)}/changelog?${params}`
		);
	},
	/** The combined diff of every available update: a dry run, like `resolve`. */
	previewUpdates: (id: string) => api.post<UpdatePreview>(`/instances/${id}/mods/updates/resolve`),
	/** One job: archive the world, then apply the confirmed targets together. */
	applyUpdates: (id: string, targets: UpdateTarget[], unowned?: UnownedChoice) =>
		api.post<Job>(`/instances/${id}/mods/updates`, { targets, unowned }),
	/** Dry run of a r2modman or Gale profile code on this server. `select` names exactly the
	 * packages to apply; left out, installs and raised versions are chosen. */
	previewCode: (id: string, code: string, select?: string[]) =>
		api.post<CodePreview>(`/instances/${id}/mods/code/preview`, { code, select }),
	/** One job: archive the world, then apply the confirmed targets together. */
	applyCode: (id: string, targets: UpdateTarget[], registry: ModSource, unowned?: UnownedChoice) =>
		api.post<Job>(`/instances/${id}/mods/code/apply`, { targets, registry, unowned }),
	uninstall: (id: string, fullName: string, removeOrphans: boolean, removeConfigs: boolean) =>
		api.del<Job>(
			`/instances/${id}/mods/${encodeURIComponent(fullName)}` +
				`?remove_orphans=${removeOrphans}&remove_configs=${removeConfigs}`
		),

	/** Installs waiting for the server to stop, in the order they will run. */
	queued: (id: string) => api.get<{ queued: QueuedMod[] }>(`/instances/${id}/mods/queue`),
	/** Queue an install for when the server stops. Queueing a package again replaces it. */
	queue: (id: string, fullName: string, version: string, source: ModSource) =>
		api.post<QueuedMod>(`/instances/${id}/mods/queue`, { full_name: fullName, version, source }),
	/** Queue an uninstall for when the server stops. It is planned again when it runs. */
	queueUninstall: (id: string, fullName: string, removeOrphans: boolean, removeConfigs: boolean) =>
		api.post<QueuedMod>(`/instances/${id}/mods/queue`, {
			action: 'uninstall',
			full_name: fullName,
			remove_orphans: removeOrphans,
			remove_configs: removeConfigs
		}),
	/** Queue an enable or disable for when the server stops. Asking for the state the mod is
	 * already in cancels its queued one and answers nothing. */
	queueSetEnabled: (id: string, fullName: string, enabled: boolean) =>
		api.post<QueuedMod | undefined>(`/instances/${id}/mods/queue`, {
			action: enabled ? 'enable' : 'disable',
			full_name: fullName
		}),
	/** Queue the confirmed update targets together, all or none, leaving a mod with a removal or
	 * switch queued as it is. Answers with the whole queue. */
	queueUpdates: (id: string, targets: UpdateTarget[]) =>
		api.post<{ queued: QueuedMod[] }>(`/instances/${id}/mods/updates/queue`, { targets }),
	unqueue: (id: string, fullName: string) =>
		api.del<void>(`/instances/${id}/mods/queue/${encodeURIComponent(fullName)}`),

	/** What a client-side manifest would contain, and what it would leave out. */
	exportPreview: (id: string) => api.get<ExportPreview>(`/instances/${id}/mods/export`),
	/** The archive itself, followed as a link so the browser saves it. Refused with
	 * `409 mod_conflict` while the preview reports a conflict. */
	exportUrl: (id: string) => apiUrl(`/instances/${id}/mods/export?format=r2z`),
	/** Uploads the same list to a registry and answers with the code a mod manager imports. */
	exportCode: (id: string) => api.post<ExportCode>(`/instances/${id}/mods/export/code`),
	/** The last uploaded code while the server's mods still match it, else null. Never uploads. */
	currentCode: (id: string) =>
		api.get<{ current: ExportCode | null }>(`/instances/${id}/mods/export/code`)
};
