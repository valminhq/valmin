<script lang="ts">
	import EmptyState from '#lib/components/empty-state.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { formatInstant } from '#lib/api/schedules.js';
	import LastModChange from '#lib/components/last-mod-change.svelte';
	import { Tabs } from 'bits-ui';
	import { modOffer, catalogueStatus, installedUpdateTarget } from '#lib/mod-catalogue.js';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { ApiError } from '#lib/api/errors.js';
	import { getJob, isTerminal, watchJob } from '#lib/api/jobs.js';
	import { actions, instances, stateSentence, type Instance } from '#lib/api/instances.js';
	import {
		modSides,
		modSources,
		mods,
		sourceBadge,
		sourceLabel,
		sourceText,
		sharedPrefix,
		type InstalledMod,
		type KeptMember,
		type ModConflict,
		type ModInstallTarget,
		type ModRemoval,
		type ModSide,
		type ModSource,
		type RegistryStatus,
		type ExportCode,
		type ExportPreview,
		type ModSummary,
		type PluginLoad,
		type QueuedMod,
		type QueuedModAction,
		type ResolvedNode,
		type UnownedChoice,
		type UpdatePreview,
		type UpdateTarget
	} from '#lib/api/mods.js';
	import { session } from '#lib/state/session.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { latestCall } from '#lib/latest.js';
	import { preUpdateNotice } from '#lib/pre-update.js';
	import { topics, type ServerMessage } from '#lib/socket/messages.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import CodeDialog from './code-dialog.svelte';
	import ChangelogToggle from '#lib/components/changelog-toggle.svelte';
	import CopyButton from '#lib/components/copy-button.svelte';
	import Problem from '#lib/components/problem.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import RestartNotice from '#lib/components/restart-notice.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import CircleCheck from '@lucide/svelte/icons/circle-check';
	import Lock from '@lucide/svelte/icons/lock';
	import LockOpen from '@lucide/svelte/icons/lock-open';
	import Tag from '@lucide/svelte/icons/tag';
	import Download from '@lucide/svelte/icons/download';
	import ClipboardPaste from '@lucide/svelte/icons/clipboard-paste';
	import Upload from '@lucide/svelte/icons/upload';
	import ArrowUpCircle from '@lucide/svelte/icons/arrow-up-circle';
	import Power from '@lucide/svelte/icons/power';
	import RefreshCw from '@lucide/svelte/icons/refresh-cw';
	import PowerOff from '@lucide/svelte/icons/power-off';
	import Search from '@lucide/svelte/icons/search';
	import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	const id = $derived(page.params.id ?? '');

	// The address names the open tab. A q without one opens the browse tab with that search,
	// as an install hint links it.
	let activeTab = $derived.by(() => {
		// A tab opened here lives in the shallow address, which Back restores without page.url.
		const tab = (page.shallow?.url ?? page.url).searchParams.get('tab');
		if (tab === 'installed' || tab === 'browse' || tab === 'players') return tab;
		return page.url.searchParams.get('q') ? 'browse' : 'installed';
	});

	/** Opens a tab and writes it to the address, so a reload or a shared link lands on it. */
	function showTab(tab: string) {
		activeTab = tab;
		const rest = query ? '&q=' + encodeURIComponent(query) : '';
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${resolve('/instances/[id]/mods', { id })}?tab=${tab}${rest}`, {
			shallow: true,
			replace: true
		});
	}
	let instance = $state<Instance | null>(null);
	let installed = $state<InstalledMod[]>([]);
	/** Installs waiting for the server to stop. */
	let queuedMods = $state<QueuedMod[]>([]);
	let unqueueing = $state<string | null>(null);
	let boot = $state<PluginLoad | null>(null);
	let loading = $state(true);
	/** A refused change, kept until the next one: reads below never clear it. */
	let failure = $state<unknown>(null);
	/** Why the server's mod list could not be read. */
	let loadFailure = $state<unknown>(null);
	/** Why the catalogue could not be searched. */
	let catalogueFailure = $state<unknown>(null);

	let query = $derived(page.url.searchParams.get('q') ?? '');
	/** Which registry the browse list is narrowed to, or null for every one of them. */
	let registry = $state<ModSource | null>(null);
	let registries = $state<RegistryStatus[]>([]);
	const catalogueMessage = $derived(catalogueStatus(registries, registry));
	let results = $state<ModSummary[]>([]);
	let nextCursor = $state<string | null>(null);
	let syncedAt = $state<string | null>(null);
	let searching = $state(false);
	let searchRequest = 0;
	/** The catalogue refresh being waited on, and why the last one failed. */
	let syncJob = $state<string | null>(null);
	let syncError = $state<string | null>(null);

	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	let resolvingName = $state<string | null>(null);
	let confirming = $state<{
		target: ModInstallTarget;
		version: string;
		nodes: ResolvedNode[];
		removals: ModRemoval[];
		kept: KeptMember[];
		conflicts: ModConflict[];
		backup: boolean;
		setup: boolean;
	} | null>(null);
	let confirmOpen = $state(false);
	let confirmFailure = $state<unknown>(null);
	/** The versions the open dialog's package can move to, newest first. */
	let versions = $state<string[]>([]);
	let updatePreview = $state<UpdatePreview | null>(null);
	let updateAllOpen = $state(false);
	let previewingUpdates = $state(false);
	let removing = $state<InstalledMod | null>(null);
	let removeOpen = $state(false);
	let removeOrphans = $state(false);
	let removeConfigs = $state(false);
	let taggingName = $state<string | null>(null);
	let togglingName = $state<string | null>(null);
	let clientExport = $state<ExportPreview | null>(null);
	let exportFailure = $state<unknown>(null);
	let exportLoading = $state(false);
	let profileCode = $state<ExportCode | null>(null);
	let profileCodeFailure = $state<unknown>(null);
	let creatingProfileCode = $state(false);

	const allowed = $derived(session.allowed(id));
	const canManage = $derived(allowed.includes(actions.modsManage));
	const canReadConfig = $derived(allowed.includes(actions.configRead));
	const canEditConfig = $derived(allowed.includes(actions.configEdit));
	const canSyncCatalogue = $derived(session.allowedGlobally().includes(actions.panelSettings));

	/**
	 * Why every mod action is unavailable right now, or null when they are available.
	 *
	 * B11 / C19: mods are applied to a stopped server, and no job here will stop one for
	 * the operator. The server refuses independently — this exists so the refusal is legible
	 * before the click rather than after it.
	 */
	const blocked = $derived.by(() => {
		if (jobRunning) return 'A mod change is running. Wait for it to finish.';
		if (taggingName !== null) return 'A mod label is being saved.';
		if (togglingName !== null) return 'A mod is being turned on or off.';
		if (!instance) return 'Loading this server.';
		if (instance.state === 'running') {
			return 'This server is running. Mod changes wait until it stops or restarts.';
		}
		if (instance.state !== 'stopped') {
			return `${stateSentence(instance.state)} Mods change only on a stopped server.`;
		}
		return null;
	});
	const canAct = $derived(canManage && blocked === null);
	/** A code is never queued: it applies to a stopped server or not at all. */
	const codeBlocked = $derived(
		blocked !== null && instance?.state === 'running'
			? 'This server is running. Stop it to apply a code.'
			: blocked
	);
	let codeOpen = $state(false);
	/** A running server takes a mod change as a queued one: it runs when the server stops, and a
	 * restart stops it, applies the change, and starts it again. */
	const canQueue = $derived(
		canManage &&
			instance?.state === 'running' &&
			!jobRunning &&
			taggingName === null &&
			togglingName === null
	);
	const canInstall = $derived(canAct || canQueue);
	/** The enabled state a mod will have once the queue runs: its queued switch, or as installed. */
	function enabledAfterQueue(mod: InstalledMod): boolean {
		const queued = queuedMods.find(
			(q) => q.full_name === mod.full_name && (q.action === 'enable' || q.action === 'disable')
		);
		return queued ? queued.action === 'enable' : mod.enabled;
	}
	/** How the queue names a change other than an install. */
	const queuedActions: Record<Exclude<QueuedModAction, 'install'>, string> = {
		uninstall: 'Remove',
		enable: 'Enable',
		disable: 'Disable'
	};
	/** A side label is recorded and read by nothing on disk, so it is not what `blocked`
	 * describes: the operator learns which mods their players need while the server is up,
	 * and tagging waits only on a mod change that is already in flight. */
	const canTag = $derived(canManage && instance !== null && !jobRunning && taggingName === null);
	const rowActions = $derived(canManage || canReadConfig);
	// The registry most installed mods come from; only the others are marked, and the column
	// is left out when every mod comes from the same one.
	const mainSource = $derived.by(() => {
		const counts: Record<string, number> = {};
		for (const m of installed)
			if (m.installed_as !== 'dependency') counts[m.source] = (counts[m.source] ?? 0) + 1;
		// A tie goes to the registry the switch lists first, so badges do not move as mods come.
		const order = (source: string) => modSources.findIndex((s) => s.value === source);
		return (
			Object.entries(counts).sort((a, b) => b[1] - a[1] || order(a[0]) - order(b[0]))[0]?.[0] ?? ''
		);
	});
	/** Which row icons appear on some row, so the legend names only those. */
	const shownIcons = $derived({
		configure: canReadConfig && installed.some((m) => m.config_files?.length),
		lock: canManage && installed.some((m) => !m.locked),
		unlock: canManage && installed.some((m) => m.locked),
		version: canManage && installed.some((m) => m.enabled && !m.locked && m.namespace),
		disable: canManage && installed.some((m) => enabledAfterQueue(m)),
		enable: canManage && installed.some((m) => !enabledAfterQueue(m)),
		remove: canManage
	});
	const mixedSources = $derived(installed.some((m) => m.source !== mainSource));
	const installedColumns = $derived(4 + (mixedSources ? 1 : 0) + (rowActions ? 1 : 0));

	/** The one thing a failed request knows that its generic message does not say:
	 * which packages stand in the way, or which one is missing from the index. */
	function explain(err: unknown): string | null {
		if (!(err instanceof ApiError)) return null;
		const by = err.details.required_by;
		if (Array.isArray(by) && by.length > 0) {
			return `Still needed by ${by.join(', ')}. Remove or disable those first.`;
		}
		const off = err.details.disabled;
		if (Array.isArray(off) && off.length > 0) {
			return `${off.join(', ')} ${off.length === 1 ? 'is' : 'are'} disabled. Enable ${off.length === 1 ? 'it' : 'them'} first.`;
		}
		const locked = err.details.locked;
		if (typeof locked === 'string' && locked) {
			return `${locked} is locked. Unlock it to change its version.`;
		}
		const reason = err.details.reason;
		if (typeof reason === 'string' && reason) return reason;
		const missing = err.details.missing;
		return typeof missing === 'string' && missing ? `Not in the index: ${missing}.` : null;
	}
	const detail = $derived(explain(failure));

	// Chosen mods above, the packages they dragged in behind a disclosure: an operator picked
	// three things and got fourteen, and the three are what they came to manage.
	const chosen = $derived(installed.filter((m) => m.installed_as !== 'dependency'));
	const dependencies = $derived(installed.filter((m) => m.installed_as === 'dependency'));
	/** What the installed list shows: every mod, those with a newer version, disabled ones, or
	 * those that need a look. */
	type InstalledFilter = 'all' | 'updates' | 'disabled' | 'problems';
	let installedFilter = $state<InstalledFilter>('all');
	let installedQuery = $state('');
	const hasProblem = (m: InstalledMod) =>
		m.load_status === 'failed' || m.load_status === 'not_seen' || m.is_deprecated || m.not_indexed;
	const installedFilters = $derived<{ value: InstalledFilter; label: string; count: number }[]>([
		{ value: 'all', label: 'All', count: installed.length },
		{
			value: 'updates',
			label: 'Updates',
			count: installed.filter((m) => installedUpdateTarget(m)).length
		},
		{ value: 'disabled', label: 'Disabled', count: installed.filter((m) => !m.enabled).length },
		{ value: 'problems', label: 'Problems', count: installed.filter(hasProblem).length }
	]);
	/** Whether a mod passes the chosen filter and the name typed, matched against its name,
	 * package name and author. */
	function listedNow(m: InstalledMod): boolean {
		const passes =
			installedFilter === 'updates'
				? Boolean(installedUpdateTarget(m))
				: installedFilter === 'disabled'
					? !m.enabled
					: installedFilter === 'problems'
						? hasProblem(m)
						: true;
		const q = installedQuery.trim().toLowerCase();
		return passes && (!q || `${m.name} ${m.full_name}`.toLowerCase().includes(q));
	}
	const filtering = $derived(installedFilter !== 'all' || installedQuery.trim() !== '');
	const shownChosen = $derived(chosen.filter(listedNow));
	const shownDependencies = $derived(dependencies.filter(listedNow));
	let dependenciesOpen = $state<boolean | null>(null);
	const showDependencies = $derived(
		filtering ||
			(dependenciesOpen ??
				dependencies.some((m) => m.load_status === 'not_seen' || m.load_status === 'failed'))
	);
	const notLoading = $derived(installed.filter((m) => m.load_status === 'not_seen'));
	const failedToLoad = $derived(installed.filter((m) => m.load_status === 'failed'));
	const installedNames = $derived(new Set(installed.map((m) => m.full_name)));
	const installedByName = $derived(new Map(installed.map((m) => [m.full_name, m])));
	/** Mods Update all would move: a newer version known, enabled, unlocked, and neither a
	 * modpack nor a mod following one. The dialog's own list comes from the daemon's resolve,
	 * which adds the dependencies those updates pull in. */
	const updatable = $derived(
		installed.filter(
			(m) =>
				m.update_version && m.enabled && !m.locked && !m.is_pack && !(m.pack && !m.pack_override)
		)
	);

	const beginRefresh = latestCall();

	async function refresh() {
		const current = beginRefresh();
		try {
			const [nextInstance, listed, queue] = await Promise.all([
				instances.get(id),
				mods.installed(id),
				mods.queued(id)
			]);
			if (!current()) return;
			instance = nextInstance;
			installed = listed.mods;
			queuedMods = queue.queued;
			boot = listed.plugin_load;
			loadFailure = null;
			void readClientExport();
		} catch (err) {
			if (current()) loadFailure = err;
		} finally {
			if (current()) loading = false;
		}
	}

	const beginExport = latestCall();

	/** Reads what players need. A profile code made earlier stays until that list changes;
	 * keepCode reads the list a code was just made from. */
	async function readClientExport(keepCode = false) {
		const current = beginExport();
		exportLoading = true;
		exportFailure = null;
		try {
			const read = await mods.exportPreview(id);
			if (!current()) return;
			if (!keepCode && JSON.stringify(read) !== JSON.stringify(clientExport)) profileCode = null;
			clientExport = read;
		} catch (err) {
			if (!current()) return;
			exportFailure = err;
			clientExport = null;
			profileCode = null;
		} finally {
			if (current()) exportLoading = false;
		}
	}

	/** Uploads the player modpack to a registry and shows the code a mod manager imports, then
	 * reads the list the code was made from. A read already out predates the code and is
	 * dropped. */
	async function createProfileCode() {
		beginExport();
		creatingProfileCode = true;
		profileCodeFailure = null;
		let made = false;
		try {
			profileCode = await mods.exportCode(id);
			made = true;
		} catch (err) {
			profileCodeFailure = err;
		} finally {
			creatingProfileCode = false;
			void readClientExport(made);
		}
	}

	// Subscribe, then fetch (G3, `14 §7.2`). The state topic is what tells this page the
	// server was started from another tab, which is the difference between a disabled
	// install button and a 409 the operator has to read.
	$effect(() => {
		const off = socket.subscribe(topics.state(id), (m: ServerMessage) => {
			if (m.type === 'mods') {
				void refresh();
				return;
			}
			if (m.type !== 'state' || !instance) return;
			const changed = m.state !== instance.state;
			instance = {
				...instance,
				state: m.state,
				restart_required: m.restart_required,
				pending_restart: m.pending_restart
			};
			// A stop is when the queue runs, and each install it runs changes this list.
			if (changed) void refresh();
		});
		void refresh();
		return off;
	});

	$effect(() => socket.onConnected(() => void refresh()));

	// The index is the panel's own copy (`04 §3`), so an empty query is a browse of what is
	// there rather than a wasted round trip to Thunderstore.
	$effect(() => {
		const q = query;
		const source = registry;
		const timer = setTimeout(() => void search(q, source, null), 250);
		return () => clearTimeout(timer);
	});

	async function search(q: string, source: ModSource | null, cursor: string | null) {
		const request = ++searchRequest;
		searching = true;
		try {
			const found = await mods.search(q, source, cursor);
			if (request !== searchRequest) return;
			results = cursor ? [...results, ...found.items] : found.items;
			nextCursor = found.next_cursor;
			syncedAt = found.synced_at;
			registries = found.registries ?? [];
			catalogueFailure = null;
		} catch (err) {
			if (request !== searchRequest) return;
			catalogueFailure = err;
		} finally {
			if (request === searchRequest) searching = false;
		}
	}

	async function syncCatalogue() {
		syncError = null;
		try {
			syncJob = (await mods.sync()).job_id;
		} catch (err) {
			// A sync already running is the one to wait for.
			const running =
				err instanceof ApiError && err.code === 'job_in_progress' ? err.details.job_id : null;
			if (typeof running === 'string') syncJob = running;
			else failure = err;
		}
	}

	$effect(() => {
		if (!syncJob) return;
		return watchJob(socket, syncJob, (job) => {
			if (!isTerminal(job.status)) return;
			syncJob = null;
			if (job.status !== 'succeeded') syncError = job.error || 'Catalogue refresh failed.';
			void search(query, registry, null);
		});
	});

	/** The dry run for one package at one version. The dialog shows the whole change before
	 * anything downloads, and lets the operator pick another version, older ones included. */
	async function preview(target: ModInstallTarget, version: string) {
		const closure = await mods.resolve(id, target.full_name, version, target.source);
		return {
			target,
			version,
			nodes: closure.nodes,
			removals: closure.removals,
			kept: closure.kept,
			conflicts: closure.conflicts,
			backup: closure.backup,
			setup: closure.setup
		};
	}

	async function askToInstall(target: ModInstallTarget, version = target.latest_version) {
		failure = null;
		confirmFailure = null;
		resolvingName = target.full_name;
		try {
			confirming = await preview(target, version);
			confirmOpen = true;
			void loadVersions(target);
		} catch (err) {
			failure = err;
		} finally {
			resolvingName = null;
		}
	}

	async function chooseVersion(version: string) {
		const pending = confirming;
		if (!pending || version === pending.version) return;
		confirmFailure = null;
		resolvingName = pending.target.full_name;
		try {
			confirming = await preview(pending.target, version);
		} catch (err) {
			// Nothing previewed for this version, so nothing can be confirmed for it.
			confirming = {
				...pending,
				version,
				nodes: [],
				removals: [],
				kept: [],
				conflicts: [],
				backup: false,
				setup: false
			};
			confirmFailure = err;
		} finally {
			resolvingName = null;
		}
	}

	async function loadVersions(target: ModInstallTarget) {
		versions = [];
		if (!target.namespace) return;
		try {
			const detail = await mods.detail(target.namespace, target.name, target.source);
			const open = confirming?.target;
			if (open?.full_name === target.full_name && open.source === target.source) {
				versions = detail.versions.map((v) => v.version);
			}
		} catch {
			// Without the list the dialog still offers the version it opened with.
		}
	}

	/** An installed row as a target, opened at its own version so the dialog starts from what
	 * is there and the operator picks where to move it. */
	function versionTarget(mod: InstalledMod): ModInstallTarget {
		return {
			full_name: mod.full_name,
			source: mod.source,
			namespace: mod.namespace,
			name: mod.name || mod.full_name,
			latest_version: mod.update_version || mod.version,
			is_deprecated: mod.is_deprecated
		};
	}

	/** One resolve for every update at once (Q39), so the operator confirms a single
	 * combined diff rather than one dialog per mod. */
	async function askToUpdateAll() {
		failure = null;
		previewingUpdates = true;
		try {
			updatePreview = await mods.previewUpdates(id);
			updateAllOpen = true;
		} catch (err) {
			failure = err;
		} finally {
			previewingUpdates = false;
		}
	}

	function updateAllConfirmed() {
		const pending = updatePreview;
		updateAllOpen = false;
		if (!pending || pending.targets.length === 0) return;
		if (!canAct && canQueue) {
			void queueUpdates(pending.targets);
			return;
		}
		void start((unowned) => mods.applyUpdates(id, pending.targets, unowned), true);
	}

	/** Queues the updates together; they run as one update once the server stops. */
	async function queueUpdates(targets: UpdateTarget[]) {
		failure = null;
		try {
			queuedMods = (await mods.queueUpdates(id, targets)).queued;
		} catch (err) {
			failure = err;
		}
	}

	function askToRemove(mod: InstalledMod) {
		failure = null;
		removeOrphans = false;
		removeConfigs = false;
		removing = mod;
		removeOpen = true;
	}

	/** The last change started, to run again with the operator's answer when it stopped on
	 * files no installed mod owns. */
	let retry = $state<((unowned: UnownedChoice) => Promise<{ job_id: string }>) | null>(null);
	let unownedMessage = $state<string | null>(null);

	async function start(
		action: (unowned?: UnownedChoice) => Promise<{ job_id: string }>,
		retryable = false
	) {
		retry = retryable ? action : null;
		failure = null;
		try {
			const job = await action();
			jobId = job.job_id;
			jobRunning = true;
		} catch (err) {
			failure = err;
		}
	}

	/** Reads the failed job's row, since a socket event carries no error code, and asks about
	 * the files when that is why it stopped. */
	async function askAboutUnowned(jobID: string) {
		const row = await getJob(jobID).catch(() => null);
		if (row?.error_code === 'mod_unowned_files') unownedMessage = row.error ?? '';
	}

	function answerUnowned(choice: UnownedChoice) {
		const again = retry;
		unownedMessage = null;
		if (again) void start(() => again(choice));
	}

	function installConfirmed() {
		const pending = confirming;
		confirmOpen = false;
		if (!pending || pending.conflicts.length > 0) return;
		if (!pending.nodes.some((node) => !node.no_op) && pending.removals.length === 0) return;
		if (!canAct && canQueue) {
			void queueInstall(pending.target.full_name, pending.version, pending.target.source);
			return;
		}
		void start(
			(unowned) =>
				mods.install(id, pending.target.full_name, pending.version, pending.target.source, unowned),
			true
		);
	}

	async function queueInstall(fullName: string, version: string, source: ModSource) {
		failure = null;
		try {
			await mods.queue(id, fullName, version, source);
			queuedMods = (await mods.queued(id)).queued;
		} catch (err) {
			failure = err;
		}
	}

	async function unqueue(fullName: string) {
		failure = null;
		unqueueing = fullName;
		try {
			await mods.unqueue(id, fullName);
			queuedMods = queuedMods.filter((q) => q.full_name !== fullName);
		} catch (err) {
			failure = err;
		} finally {
			unqueueing = null;
		}
	}

	function removeConfirmed() {
		const pending = removing;
		const orphans = removeOrphans;
		const configs = removeConfigs;
		removeOpen = false;
		if (!pending) return;
		if (!canAct && canQueue) {
			void queueChange(() => mods.queueUninstall(id, pending.full_name, orphans, configs));
			return;
		}
		void start(() => mods.uninstall(id, pending.full_name, orphans, configs));
	}

	/** Queues a removal or a switch for the next stop or restart and shows the queue again. */
	async function queueChange(send: () => Promise<unknown>) {
		failure = null;
		try {
			await send();
			queuedMods = (await mods.queued(id)).queued;
		} catch (err) {
			failure = err;
		}
	}

	/** Q37: a real switch, so it is a job like any other change to the server's files, and
	 * the list is re-read when that job finishes (F4) rather than flipped here. */
	async function setEnabled(mod: InstalledMod, enabled: boolean) {
		if (!canAct && canQueue) {
			void queueChange(() => mods.queueSetEnabled(id, mod.full_name, enabled));
			return;
		}
		failure = null;
		togglingName = mod.full_name;
		try {
			const answer = await mods.setEnabled(id, mod.full_name, enabled);
			if ('job_id' in answer) {
				jobId = answer.job_id;
				jobRunning = true;
			} else {
				await refresh();
			}
		} catch (err) {
			failure = err;
		} finally {
			togglingName = null;
		}
	}

	async function setLocked(mod: InstalledMod, locked: boolean) {
		failure = null;
		taggingName = mod.full_name;
		try {
			await mods.setLocked(id, mod.full_name, locked);
			await refresh();
		} catch (err) {
			failure = err;
		} finally {
			taggingName = null;
		}
	}

	const keptReasons: Record<KeptMember['reason'], string> = {
		locked: 'it is locked',
		manual: 'you installed this version yourself',
		newer: 'it is already newer',
		changed: 'it changed since the modpack installed it',
		disabled: 'it is disabled',
		required: 'another mod still needs it'
	};

	function keptText(kept: KeptMember): string {
		const where = kept.pack_version
			? `stays at ${kept.version}, not the modpack's ${kept.pack_version}`
			: `${kept.version} stays although the modpack no longer includes it`;
		return `${where}: ${keptReasons[kept.reason] ?? kept.reason}.`;
	}

	function conflictText(conflict: ModConflict): string {
		const left = conflict.have ? `leaves it at ${conflict.have}` : 'removes it';
		const lock = conflict.locked ? ` ${conflict.dependency} is locked.` : '';
		return `${conflict.full_name} ${conflict.version} needs ${conflict.dependency} ${conflict.requires} or newer, and this change ${left}.${lock}`;
	}

	function packName(fullName: string): string {
		return installedByName.get(fullName)?.name || fullName;
	}

	async function setSide(mod: InstalledMod, side: ModSide) {
		if (side === mod.side) return;
		failure = null;
		taggingName = mod.full_name;
		try {
			await mods.setSide(id, mod.full_name, side);
			await refresh();
		} catch (err) {
			failure = err;
		} finally {
			taggingName = null;
		}
	}

	/** Where a mod's config files open: the editor for a single file, otherwise the config list
	 * searched for the text every file name starts with, which keeps all of them. */
	function configHref(files: string[]): string {
		const [only] = files;
		if (files.length === 1)
			return resolve('/instances/[id]/configs/[file]', { id, file: encodeURIComponent(only) });
		const q = sharedPrefix(files);
		return q
			? resolve(`/instances/[id]/configs?q=${encodeURIComponent(q)}`, { id })
			: resolve('/instances/[id]/configs', { id });
	}

	function sideLabel(side: ModSide): string {
		return modSides.find((option) => option.value === side)?.label ?? side;
	}

	const compact = new Intl.NumberFormat(undefined, { notation: 'compact' });

	function when(timestamp: string | null): string {
		if (!timestamp) return '';
		const date = new Date(timestamp);
		return Number.isNaN(date.getTime()) ? '' : formatInstant(date);
	}

	function hideBrokenIcon(event: Event) {
		(event.currentTarget as HTMLImageElement).hidden = true;
	}
</script>

<div class="grid gap-6">
	<PageHeader title="Mods" level={2}>
		What this server loads, and the catalogue to add from.
	</PageHeader>

	<Problem error={loadFailure} />
	<Problem error={catalogueFailure} />
	<Problem error={failure} />
	{#if detail}
		<p class="-mt-4 text-sm text-muted-foreground">{detail}</p>
	{/if}

	<!--
		The page opens on the answer to the question that brings an operator here — did
		the mods actually load — rather than on a catalogue. `03 §5.2`'s failure mode is a
		server that boots perfectly and loads nothing, so a screen that led with a browse grid
		would make the one thing worth knowing the one thing you have to go looking for.
	-->
	{#if installed.length === 0}
		<!-- Nothing installed: the verdict has nothing to be about, and the empty state below
		     is the whole message. -->
	{:else if failedToLoad.length > 0 || notLoading.length > 0 || boot?.discrepancy}
		<Alert.Root variant="destructive">
			<TriangleAlert />
			<Alert.Title>
				{#if failedToLoad.length > 0}
					{failedToLoad.length} of {installed.length}
					{installed.length === 1 ? 'mod' : 'mods'} failed to load
				{:else if notLoading.length > 0}
					{notLoading.length} of {installed.length} mods did not load
				{:else}
					Fewer mods loaded than this server announced
				{/if}
			</Alert.Title>
			<Alert.Description class="grid gap-1">
				{#each failedToLoad as mod (mod.full_name)}
					<span><span class="font-medium">{mod.full_name}</span>: {mod.load_error}</span>
				{/each}
				{#if notLoading.length > 0}
					<span>
						{#if failedToLoad.length > 0}Not seen loading:{/if}
						{notLoading.map((m) => m.full_name).join(', ')}
					</span>
				{/if}
				{#if boot?.discrepancy}
					<span>{boot.discrepancy}.</span>
				{/if}
				<span class="text-xs">Checked {when(boot?.observed_at ?? null)}</span>
			</Alert.Description>
		</Alert.Root>
	{:else if boot}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border bg-card p-4">
			<CircleCheck class="size-5 text-muted-foreground" />
			<div class="grid gap-0.5">
				<!-- No count in the headline. `boot.loaded` counts the plugin lines the loader
				     printed, which is not the number of installed packages — one package can
				     place several, and a framework or config-only package places none. The
				     number is reported as what it is, beside the claim rather than inside it. -->
				<span class="font-medium">Everything loaded</span>
				<span class="text-xs text-muted-foreground">
					{boot.loaded}
					{boot.loaded === 1 ? 'plugin' : 'plugins'} loaded when this server last started, {when(
						boot.observed_at
					)}
				</span>
			</div>
		</div>
	{:else}
		<div class="rounded-lg border border-dashed p-4 text-sm text-muted-foreground">
			No load report yet. Start this server to find out which of its mods load.
		</div>
	{/if}

	{#if instance}
		<!-- ADR-012: the mods on disk and the mods in memory have diverged, and only a restart
		     closes that. Said here as well as on the server page because this is the screen
		     that just caused it. -->
		<RestartNotice {instance} allowed={session.allowed(id)} />
	{/if}

	{#if jobId}
		<!-- F4: no optimistic UI. This is the job the daemon reports, including the flat
		     stretch while a package downloads. -->
		<div class="rounded-lg border p-4">
			<JobProgress
				{jobId}
				onfinish={(job) => {
					jobRunning = false;
					if (job.status === 'failed' && retry) void askAboutUnowned(job.job_id);
					void refresh();
				}}
			/>
		</div>
	{/if}

	{#if canManage && blocked}
		<p class="text-sm text-muted-foreground" data-testid="mod-actions-blocked">{blocked}</p>
	{/if}
	{#if queuedMods.length > 0}
		<section class="grid gap-2" data-testid="mod-queue">
			{#if instance?.state === 'stopped'}
				<h2 class="font-medium">Applying queued mod changes</h2>
				<p class="text-sm text-muted-foreground">
					The server is stopped, so these are running now. Updates install together.
				</p>
			{:else}
				<h2 class="font-medium">Waiting for the server to stop</h2>
				<p class="text-sm text-muted-foreground">
					These run once the server stops, updates together. A restart stops the server, applies
					them, and starts it again. One change per mod; a newer one replaces the last.
				</p>
			{/if}
			<ul class="divide-y rounded-lg border">
				{#each queuedMods as q (q.full_name)}
					<li class="flex flex-wrap items-center gap-x-3 gap-y-1 p-3">
						<span class="font-medium">{q.full_name}</span>
						<Badge variant="outline"
							>{q.action === 'install' ? q.version : queuedActions[q.action]}</Badge
						>
						{#if canManage}
							<Button
								class="ml-auto"
								variant="ghost"
								size="sm"
								disabled={unqueueing !== null}
								onclick={() => void unqueue(q.full_name)}
								aria-label="Remove {q.full_name} from the queue"
							>
								<Trash2 />
								Remove
							</Button>
						{/if}
					</li>
				{/each}
			</ul>
		</section>
	{/if}
	<Tabs.Root value={activeTab} onValueChange={showTab} class="grid gap-5">
		<Tabs.List aria-label="Mod tasks" class="flex w-fit flex-wrap gap-1 rounded-lg bg-muted p-1">
			<Tabs.Trigger
				value="installed"
				class="rounded-md px-2 py-2 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring data-[state=active]:bg-background data-[state=active]:text-foreground data-[state=active]:shadow-sm sm:px-4"
				>Installed {#if !loading}<span class="ml-1 tabular-nums">{installed.length}</span
					>{/if}</Tabs.Trigger
			>
			<Tabs.Trigger
				value="browse"
				class="rounded-md px-2 py-2 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring data-[state=active]:bg-background data-[state=active]:text-foreground data-[state=active]:shadow-sm sm:px-4"
				>Browse mods</Tabs.Trigger
			>
			<Tabs.Trigger
				value="players"
				class="rounded-md px-2 py-2 text-sm font-medium text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring data-[state=active]:bg-background data-[state=active]:text-foreground data-[state=active]:shadow-sm sm:px-4"
				>Player modpack</Tabs.Trigger
			>
		</Tabs.List>
		<Tabs.Content value="installed" class="grid gap-3 data-[state=inactive]:hidden">
			<section class="grid gap-3">
				<div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
					<h2 class="font-medium">Installed</h2>
					<div class="flex flex-wrap items-center gap-2">
						{#if canManage}
							<Button variant="outline" size="sm" onclick={() => (codeOpen = true)}>
								<ClipboardPaste />
								Update from code
							</Button>
						{/if}
						{#if canManage && updatable.length > 0}
							<Button
								size="sm"
								disabled={!canInstall || previewingUpdates}
								onclick={() => void askToUpdateAll()}
							>
								<ArrowUpCircle />
								{previewingUpdates ? 'Checking…' : `Update all mods (${updatable.length})`}
							</Button>
						{/if}
					</div>
				</div>
				{#if canManage && instance && instance.id === id}
					<LastModChange {instance} {installed} busy={jobRunning} onchange={() => void refresh()} />
				{/if}
				{#if Object.values(shownIcons).some(Boolean)}
					<!-- The row actions are icons in one column, so what each means is said here once. -->
					<p
						class="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground"
						data-testid="row-action-legend"
					>
						{#each [{ on: shownIcons.configure, icon: SlidersHorizontal, label: 'Configure' }, { on: shownIcons.lock, icon: Lock, label: 'Lock version' }, { on: shownIcons.unlock, icon: LockOpen, label: 'Unlock version' }, { on: shownIcons.version, icon: Tag, label: 'Change version' }, { on: shownIcons.disable, icon: PowerOff, label: 'Disable: its files leave the server, its settings stay' }, { on: shownIcons.enable, icon: Power, label: 'Enable' }, { on: shownIcons.remove, icon: Trash2, label: 'Remove' }].filter((entry) => entry.on) as entry (entry.label)}
							<span class="inline-flex items-center gap-1"
								><entry.icon class="size-3.5" /> {entry.label}</span
							>
						{/each}
					</p>
				{/if}

				{#if loading}
					<p class="text-sm text-muted-foreground">Loading…</p>
				{:else if installed.length === 0}
					<EmptyState title="No mods yet">
						Browse the catalogue to find mods for this server.
						{#snippet actions()}
							<Button variant="outline" onclick={() => showTab('browse')}>Browse mods</Button>
						{/snippet}
					</EmptyState>
				{:else}
					<div class="flex flex-wrap items-center gap-2">
						<div class="flex flex-wrap gap-1" role="group" aria-label="Show">
							{#each installedFilters as f (f.value)}
								{#if f.value === 'all' || f.count > 0 || f.value === installedFilter}
									<Button
										size="sm"
										variant={installedFilter === f.value ? 'secondary' : 'ghost'}
										aria-pressed={installedFilter === f.value}
										onclick={() => (installedFilter = f.value)}
									>
										{f.label}
										<span
											class={[
												'tabular-nums',
												f.count > 0 && f.value === 'problems'
													? 'text-destructive'
													: 'text-muted-foreground'
											]}>{f.count}</span
										>
									</Button>
								{/if}
							{/each}
						</div>
						<Input
							type="search"
							bind:value={installedQuery}
							placeholder="Filter by name"
							aria-label="Filter installed mods by name"
							class="w-full sm:ml-auto sm:w-56"
						/>
					</div>
					{#if shownChosen.length === 0 && shownDependencies.length === 0}
						<p class="text-sm text-muted-foreground">No installed mod matches.</p>
					{:else}
						<div class="min-w-0 rounded-lg border px-4">
							<Table.Root>
								<Table.Header>
									<Table.Row>
										<Table.Head>Mod</Table.Head>
										<Table.Head>Version</Table.Head>
										{#if mixedSources}<Table.Head>Source</Table.Head>{/if}
										<Table.Head>Status</Table.Head>
										<Table.Head>Client requirement</Table.Head>
										{#if rowActions}
											<Table.Head class="right-0 bg-background sm:sticky"
												><span class="sr-only">Actions</span></Table.Head
											>
										{/if}
									</Table.Row>
								</Table.Header>
								<Table.Body>
									{#each shownChosen as mod (mod.full_name)}
										{@render installedRow(mod)}
									{/each}
								</Table.Body>
								{#if dependencies.length > 0}
									<!-- Open by default when something among them needs attention, and
									     while a filter is on, so a match is never hidden. -->
									<Table.Body>
										<Table.Row>
											<Table.Cell colspan={installedColumns}>
												<button
													type="button"
													class="flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground disabled:hover:text-muted-foreground"
													aria-expanded={showDependencies}
													disabled={filtering}
													onclick={() => (dependenciesOpen = !showDependencies)}
												>
													<ChevronRight
														class={[
															'size-4 transition-transform motion-reduce:transition-none',
															showDependencies && 'rotate-90'
														]}
														aria-hidden="true"
													/>
													{dependencies.length}
													{dependencies.length === 1 ? 'dependency' : 'dependencies'} came with
													{chosen.length === 1 ? 'it' : 'them'}
												</button>
											</Table.Cell>
										</Table.Row>
										{#if showDependencies}
											{#each shownDependencies as mod (mod.full_name)}
												{@render installedRow(mod, true)}
											{/each}
										{/if}
									</Table.Body>
								{/if}
							</Table.Root>
						</div>
					{/if}
				{/if}
			</section>
		</Tabs.Content>
		<Tabs.Content value="browse" class="grid gap-3 data-[state=inactive]:hidden">
			<section class="grid gap-3">
				<div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
					<h2 class="font-medium">{canManage ? 'Add a mod' : 'Catalogue'}</h2>
					<div class="flex items-center gap-2">
						<span class={['text-sm', syncError ? 'text-destructive' : 'text-muted-foreground']}>
							{syncJob
								? 'Refreshing catalogue…'
								: (syncError ??
									catalogueMessage ??
									(syncedAt
										? `Catalogue updated ${when(syncedAt)}`
										: 'Catalogue sync status unavailable.'))}
						</span>
						{#if canSyncCatalogue}
							<Button
								variant="ghost"
								size="icon-sm"
								aria-label="Refresh catalogue"
								title="Refresh catalogue"
								disabled={syncJob !== null}
								onclick={syncCatalogue}
							>
								<RefreshCw class={syncJob ? 'animate-spin' : ''} />
							</Button>
						{/if}
					</div>
				</div>

				<!-- Which registry to browse. A row of buttons rather than a dropdown: there are
				     three choices and the current one should be readable without opening
				     anything. Styled to the tab pill above it. -->
				<div
					class="flex w-fit flex-wrap gap-1 rounded-lg bg-muted p-1"
					role="group"
					aria-label="Mod registry"
				>
					{#each modSources as choice (choice.label)}
						<Button
							variant="ghost"
							size="sm"
							aria-pressed={registry === choice.value}
							class={[
								'rounded-md px-3 font-medium',
								registry === choice.value
									? 'bg-background text-foreground shadow-sm'
									: 'text-muted-foreground'
							]}
							onclick={() => (registry = choice.value)}
						>
							{choice.label}
						</Button>
					{/each}
				</div>

				<div class="relative">
					<Search
						class="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
					/>
					<Input
						bind:value={query}
						class="pl-9"
						placeholder="Search by name or description"
						aria-label="Search mods"
					/>
				</div>

				{#if results.length === 0}
					<p class="text-sm text-muted-foreground">
						{#if searching}
							Searching…
						{:else if query}
							Nothing matches “{query}”. Try a shorter word.
						{:else}
							{catalogueMessage ?? 'No packages in this catalogue.'}
						{/if}
					</p>
				{:else}
					<ul class="divide-y rounded-lg border">
						{#each results as mod (`${mod.full_name}:${mod.source}`)}
							{@const installedMod = installedByName.get(mod.full_name)}
							{@const state = modOffer(mod, installedMod)}
							<li class="flex items-start gap-3 p-4">
								<!-- The package's own icon, from the catalogue row the sync derived. It is
						     fetched from the mod host, so a broken or blocked one leaves the initial
						     behind it rather than a broken-image glyph. -->
								<span
									class="grid size-10 shrink-0 place-items-center rounded-md border bg-muted text-sm font-medium text-muted-foreground"
								>
									<span class="col-start-1 row-start-1">{mod.name.slice(0, 1).toUpperCase()}</span>
									{#if mod.icon_url}
										<img
											src={mod.icon_url}
											alt=""
											loading="lazy"
											referrerpolicy="no-referrer"
											onerror={hideBrokenIcon}
											class="col-start-1 row-start-1 size-10 rounded-md"
										/>
									{/if}
								</span>

								<div class="grid min-w-0 flex-1 gap-1">
									<div class="flex flex-wrap items-center gap-x-2 gap-y-1">
										<span class="font-medium wrap-anywhere">{mod.name}</span>
										<span class="text-sm wrap-anywhere text-muted-foreground"
											>by {mod.namespace}</span
										>
										<Badge variant="outline" class={sourceBadge[mod.source]}>
											{sourceLabel[mod.source] ?? mod.source}
										</Badge>
										<span class="text-xs text-muted-foreground tabular-nums">
											<span class={sourceText[mod.source]}>{mod.latest_version}</span>
											· {compact.format(mod.downloads)} downloads
										</span>
										{#if mod.is_deprecated}
											<Badge variant="destructive">deprecated</Badge>
										{/if}
										{#if installedMod}
											<Badge variant="outline" class="h-auto max-w-full whitespace-normal"
												>{state === 'other-source'
													? `Installed from ${sourceLabel[installedMod.source]}`
													: 'installed'}</Badge
											>
										{/if}
									</div>
									{#if mod.description}
										<p class="line-clamp-2 max-w-prose text-sm wrap-anywhere text-muted-foreground">
											{mod.description}
										</p>
									{/if}
								</div>

								{#if canManage}
									<Button
										class="shrink-0"
										variant={state === 'update' ? 'default' : 'outline'}
										size="sm"
										disabled={!canInstall ||
											state === 'installed' ||
											state === 'other-source' ||
											resolvingName !== null}
										onclick={() => askToInstall(mod)}
									>
										{#if resolvingName === mod.full_name}
											Checking…
										{:else if state === 'installed' || state === 'other-source'}
											Installed
										{:else if state === 'update'}
											Update
										{:else}
											<Download />
											Install
										{/if}
									</Button>
								{/if}
							</li>
						{/each}
					</ul>
					{#if nextCursor}
						<Button
							variant="outline"
							size="sm"
							class="justify-self-start"
							disabled={searching}
							onclick={() => void search(query, registry, nextCursor)}
						>
							Show more
						</Button>
					{/if}
				{/if}
			</section>
		</Tabs.Content>
		<Tabs.Content value="players" class="grid gap-3 data-[state=inactive]:hidden">
			{#if exportLoading}
				<p class="text-sm text-muted-foreground">Loading player modpack…</p>
			{:else if exportFailure}
				<Problem error={exportFailure} />
				<Button variant="outline" class="justify-self-start" onclick={() => readClientExport()}
					>Retry loading player modpack</Button
				>
			{:else if clientExport}
				{@const untagged = clientExport.excluded.filter((e) => e.side === 'unknown')}
				<section class="grid gap-3">
					<div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
						<h2 class="font-medium">Mods your players need</h2>
						<span class="text-sm text-muted-foreground">
							{clientExport.mods.length}
							{clientExport.mods.length === 1 ? 'package' : 'packages'}, pinned to the versions this
							server runs
						</span>
					</div>

					<div class="grid gap-3 rounded-lg border p-4">
						{#if clientExport.mods.length === 0}
							<p class="text-sm text-muted-foreground">
								Nothing is labelled for clients yet. Label a mod "Client required" or "Client
								optional" on the Installed tab and it appears here, together with everything it
								depends on.
							</p>
						{:else}
							<ul class="grid gap-1 text-sm">
								{#each clientExport.mods as entry (entry.full_name)}
									<li class="flex flex-wrap items-center gap-2">
										<span class="font-mono text-xs">{entry.full_name}</span>
										<span class="text-xs text-muted-foreground">{entry.version}</span>
										{#if entry.reason === 'dependency'}
											<Badge variant="secondary">dependency</Badge>
										{/if}
									</li>
								{/each}
							</ul>
						{/if}

						{#if untagged.length > 0}
							<Alert.Root>
								<TriangleAlert />
								<Alert.Title>
									{untagged.length}
									{untagged.length === 1 ? 'mod is' : 'mods are'} unlabelled and left out
								</Alert.Title>
								<Alert.Description>
									{untagged.map((e) => e.full_name).join(', ')} — nobody has said whether players need
									these, so the export leaves them out rather than guessing.
								</Alert.Description>
							</Alert.Root>
						{/if}

						{#if clientExport.conflicts.length > 0}
							<Alert.Root variant="destructive">
								<TriangleAlert />
								<Alert.Title>This list cannot be exported yet</Alert.Title>
								<Alert.Description class="grid gap-1">
									{#each clientExport.conflicts as conflict (conflict.full_name + conflict.required_by)}
										<span>
											{conflict.required_by} needs {conflict.full_name}, which is
											{conflict.side === 'server_only'
												? 'labelled server only'
												: 'not in the catalogue'}.
										</span>
									{/each}
								</Alert.Description>
							</Alert.Root>
						{/if}

						<div class="flex flex-wrap items-center gap-3">
							<Button
								variant="outline"
								size="sm"
								href={mods.exportUrl(id)}
								download
								disabled={clientExport.mods.length === 0 || clientExport.conflicts.length > 0}
							>
								<Download />
								Download client list
							</Button>
							<span class="text-xs text-muted-foreground">
								A profile file for r2modman, Gale, or Thunderstore Mod Manager. It carries package
								names and versions only.
							</span>
						</div>

						<div class="grid gap-2">
							<div class="flex flex-wrap items-center gap-3">
								<Button
									variant="outline"
									size="sm"
									disabled={clientExport.mods.length === 0 ||
										clientExport.conflicts.length > 0 ||
										creatingProfileCode}
									onclick={createProfileCode}
								>
									<Upload />
									{creatingProfileCode ? 'Uploading…' : 'Create profile code'}
								</Button>
								<span class="text-xs text-muted-foreground">
									Uploads the package names and versions to the mod registry, so players can paste a
									code into r2modman or Gale instead of importing a file.
								</span>
							</div>
							<Problem error={profileCodeFailure} />
							{#if profileCode}
								<input
									readonly
									aria-label="Profile code"
									value={profileCode.code}
									class="w-full rounded-md border border-input bg-transparent px-3 py-2 font-mono text-xs outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50"
									onfocus={(e) => e.currentTarget.select()}
								/>
								<div class="flex flex-wrap items-center gap-3">
									<CopyButton value={profileCode.code} label="Copy code" size="sm" />
									<span class="text-xs text-muted-foreground">
										Stored on {sourceLabel[profileCode.registry]}.
										{profileCode.registry === 'hexium'
											? 'Gale reads it; r2modman reads Thunderstore codes only.'
											: 'r2modman and Gale both read it.'}
										A registry may stop serving a code after a while.
									</span>
								</div>
							{/if}
						</div>
					</div>
				</section>
			{/if}
		</Tabs.Content>
	</Tabs.Root>
</div>

<!-- Holds an absent row action's place, so each action stays at one x down the table. -->
{#snippet spacer()}
	<span class="inline-block size-7 align-middle" aria-hidden="true"></span>
{/snippet}

{#snippet installedRow(mod: InstalledMod, dependency = false)}
	{@const newer = installedUpdateTarget(mod)}
	{@const notes = (mod.load_status === 'failed' && mod.load_error) || mod.not_indexed || mod.pack}
	<Table.Row class={dependency ? 'bg-muted/30' : ''}>
		<Table.Cell class="min-w-48">
			<div class="flex flex-wrap items-baseline gap-x-2">
				<span
					class={[
						'font-medium wrap-anywhere',
						mod.load_status === 'failed' && 'text-destructive',
						!mod.enabled && 'text-muted-foreground'
					]}
				>
					{mod.name || mod.full_name}
				</span>
				{#if mod.is_pack}
					<Badge variant="secondary">modpack</Badge>
				{/if}
			</div>
			<p class="text-xs wrap-anywhere text-muted-foreground">
				{#if mod.namespace}by {mod.namespace} ·{/if}
				{mod.file_count}
				{mod.file_count === 1 ? 'file' : 'files'} · added {when(mod.installed_at)}
			</p>
		</Table.Cell>
		<Table.Cell class="whitespace-nowrap">
			<div class="flex items-center gap-1.5">
				<span class="tabular-nums">{mod.version}</span>
				{#if mod.locked}
					<Badge variant="outline"><Lock class="size-3" /> locked</Badge>
				{/if}
				{#if newer}
					<span class="text-xs text-muted-foreground tabular-nums"
						>{newer.latest_version} available</span
					>
					{#if canManage && mod.enabled && !mod.locked}
						<Button
							size="xs"
							variant="outline"
							disabled={!canInstall || resolvingName !== null}
							onclick={() => askToInstall(newer)}
						>
							<ArrowUpCircle />
							{resolvingName === newer.full_name ? 'Checking…' : 'Update'}
						</Button>
					{/if}
				{/if}
			</div>
		</Table.Cell>
		{#if mixedSources}
			<Table.Cell>
				{#if mod.source !== mainSource}
					<Badge variant="outline" class={sourceBadge[mod.source]}>
						{sourceLabel[mod.source] ?? mod.source}
					</Badge>
				{/if}
			</Table.Cell>
		{/if}
		<Table.Cell>
			<div class="flex flex-wrap items-center gap-1">
				{#if togglingName === mod.full_name}
					<span class="text-xs text-muted-foreground"
						>{enabledAfterQueue(mod) ? 'Disabling…' : 'Enabling…'}</span
					>
				{:else if !mod.enabled}
					<Badge variant="secondary">disabled</Badge>
				{/if}
				{#if mod.load_status === 'failed'}
					<Badge variant="destructive">failed to load</Badge>
				{:else if mod.load_status === 'not_seen'}
					<Badge variant="destructive">not loading</Badge>
				{:else if mod.load_status === 'pending'}
					<span class="text-xs text-muted-foreground">loads on next start</span>
				{/if}
				{#if mod.is_deprecated}
					<Badge variant="destructive">deprecated</Badge>
				{/if}
				{#if mod.not_indexed}
					<Badge variant="destructive">not in the index</Badge>
				{/if}
			</div>
		</Table.Cell>
		<Table.Cell>
			{#if canManage}
				<Select.Root
					type="single"
					value={mod.side}
					disabled={!canTag}
					onValueChange={(side) => void setSide(mod, side as ModSide)}
				>
					<Select.Trigger
						size="sm"
						class="w-36 border-transparent hover:border-input"
						aria-label="Client requirement for {mod.name || mod.full_name}"
					>
						{taggingName === mod.full_name ? 'Saving…' : sideLabel(mod.side)}
					</Select.Trigger>
					<Select.Content>
						{#each modSides as option (option.value)}
							<Select.Item value={option.value}>{option.label}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
			{:else}
				<Badge variant="secondary">{sideLabel(mod.side)}</Badge>
			{/if}
		</Table.Cell>
		{#if rowActions}
			<!-- Pinned to the right edge from sm up, so the row's actions stay in reach while the
			     table scrolls sideways; on a phone they would cover most of it. -->
			<Table.Cell
				class={[
					'right-0 pl-2 text-right whitespace-nowrap sm:sticky',
					dependency
						? 'bg-[color-mix(in_oklab,var(--muted)_30%,var(--background))]'
						: 'bg-background'
				].join(' ')}
			>
				{#if canReadConfig && mod.config_files?.length}
					<Button
						variant="ghost"
						size="icon-sm"
						href={configHref(mod.config_files)}
						aria-label="Configure {mod.full_name}"
						title="Configure"
					>
						<SlidersHorizontal />
					</Button>
				{:else if canReadConfig}
					{@render spacer()}
				{/if}
				{#if canManage}
					<!-- Lock is a label like the side tag: it changes no file, so it waits only on
					     a change already in flight. Disable or Enable offers the opposite of the
					     state the mod will have once the queue runs, so it also withdraws a queued
					     switch. -->
					<Button
						variant="ghost"
						size="icon-sm"
						disabled={!canTag}
						aria-label="{mod.locked
							? 'Unlock the version of'
							: 'Lock the version of'} {mod.full_name}"
						title={mod.locked ? 'Unlock version' : 'Lock version'}
						onclick={() => void setLocked(mod, !mod.locked)}
					>
						{#if mod.locked}<LockOpen />{:else}<Lock />{/if}
					</Button>
					{#if mod.enabled && !mod.locked && mod.namespace}
						<Button
							variant="ghost"
							size="icon-sm"
							disabled={!canInstall || resolvingName !== null}
							aria-label="Change version of {mod.full_name}"
							title="Change version"
							onclick={() => void askToInstall(versionTarget(mod), mod.version)}
						>
							<Tag />
						</Button>
					{:else}
						{@render spacer()}
					{/if}
					<Button
						variant="ghost"
						size="icon-sm"
						disabled={!canInstall}
						aria-label="{enabledAfterQueue(mod) ? 'Disable' : 'Enable'} {mod.full_name}"
						title={enabledAfterQueue(mod) ? 'Disable' : 'Enable'}
						onclick={() => void setEnabled(mod, !enabledAfterQueue(mod))}
					>
						{#if enabledAfterQueue(mod)}<PowerOff />{:else}<Power />{/if}
					</Button>
					<Button
						variant="ghost"
						size="icon-sm"
						class="hover:text-destructive focus-visible:text-destructive"
						disabled={!canInstall}
						aria-label="Remove {mod.full_name}"
						title="Remove"
						onclick={() => askToRemove(mod)}
					>
						<Trash2 />
					</Button>
				{/if}
			</Table.Cell>
		{/if}
	</Table.Row>
	{#if notes}
		<Table.Detail colspan={installedColumns} class={dependency ? 'bg-muted/30' : undefined}>
			<div class="grid gap-1">
				{#if mod.load_status === 'failed' && mod.load_error}
					<!-- The loader's own line, verbatim: it names the missing dependency or the
					     exception, which is the next thing the operator has to go and look up. -->
					<p class="text-sm wrap-anywhere text-destructive">{mod.load_error}</p>
				{/if}
				{#if mod.not_indexed}
					<p class="text-sm text-muted-foreground">
						{sourceLabel[mod.source] ?? mod.source} no longer lists this mod, so there is no update or
						deprecation to read for it.
					</p>
				{/if}
				{#if mod.pack}
					<p class="text-sm text-muted-foreground">
						Part of the {packName(mod.pack)} modpack{!mod.pack_override
							? '.'
							: !mod.locked && mod.installed_as !== 'explicit'
								? `, which has ${mod.pack_version}.`
								: mod.version === mod.pack_version
									? '. Kept as it is when the modpack changes.'
									: `, which has ${mod.pack_version}. Kept at ${mod.version} when the modpack changes.`}
					</p>
				{/if}
			</div>
		</Table.Detail>
	{/if}
{/snippet}

<!--
	The closure, before anything downloads. `04 §3` puts resolve ahead of install for
	exactly this: installing one mod can place four packages, and the operator agrees to the
	list rather than discovering it afterwards in a file manifest.
-->
<Dialog.Root bind:open={confirmOpen}>
	<Dialog.Content>
		{#if confirming}
			{@const pending = confirming}
			{@const updating = installedNames.has(pending.target.full_name)}
			{@const changes = pending.nodes.filter((node) => !node.no_op).length}
			{@const removed = pending.removals.length}
			{@const downgrading = pending.nodes.some((node) => node.change === 'downgrade')}
			{@const requested = pending.nodes.find((n) => n.full_name === pending.target.full_name)}
			{@const verb = !updating
				? 'Install'
				: requested?.change === 'downgrade'
					? 'Downgrade'
					: requested?.no_op
						? 'Apply'
						: 'Update'}
			<Dialog.Header>
				<Dialog.Title>{verb === 'Apply' ? 'Change' : verb} {pending.target.name}?</Dialog.Title>
				<Dialog.Description>
					{confirmFailure
						? ''
						: changes + removed === 0
							? 'Everything required is already installed. No changes are needed.'
							: changes === 0
								? ''
								: changes === 1
									? 'One package will be installed or changed.'
									: `${changes} packages will be installed or changed.`}
					{removed === 0
						? ''
						: removed === 1
							? 'One package will be removed.'
							: `${removed} packages will be removed.`}
				</Dialog.Description>
			</Dialog.Header>
			{#if versions.length > 1}
				<div class="grid gap-1">
					<Label for="install-version">Version</Label>
					<Select.Root
						type="single"
						value={pending.version}
						disabled={resolvingName !== null}
						onValueChange={(version) => void chooseVersion(version)}
					>
						<Select.Trigger id="install-version" class="w-48">
							{resolvingName !== null ? 'Checking…' : pending.version}
						</Select.Trigger>
						<Select.Content>
							{#each versions as version (version)}
								<Select.Item value={version}>
									{version}{installedByName.get(pending.target.full_name)?.version === version
										? ' (installed)'
										: ''}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>
			{/if}
			<Problem error={confirmFailure} />
			{#if explain(confirmFailure)}
				<p class="text-sm text-muted-foreground">{explain(confirmFailure)}</p>
			{/if}
			<ul class="grid max-h-64 gap-2 overflow-y-auto text-sm">
				{#each pending.nodes as node (`${node.full_name}:${node.source}`)}
					{@const replaces =
						!node.no_op && node.from_version !== '' && node.from_version !== node.version}
					<li class="flex flex-wrap items-center gap-x-2 gap-y-1">
						<span class="font-medium wrap-anywhere">{node.full_name}</span>
						<span class="inline-flex flex-wrap items-center gap-2">
							<span class={['tabular-nums', sourceText[node.source] ?? 'text-muted-foreground']}>
								{replaces ? `${node.from_version} → ` : ''}{node.version}
							</span>
							<Badge variant="outline" class={sourceBadge[node.source]}>
								{sourceLabel[node.source] ?? node.source}
							</Badge>
							{#if node.no_op}
								<Badge variant="secondary">already installed</Badge>
							{:else if node.change === 'downgrade'}
								<Badge variant="destructive">downgrade</Badge>
							{:else if replaces}
								<Badge variant="outline">update</Badge>
							{:else if node.transitive}
								<Badge variant="outline">dependency</Badge>
							{/if}
						</span>
						{#if replaces && node.change !== 'downgrade'}
							<div class="basis-full">
								<ChangelogToggle
									instanceId={id}
									fullName={node.full_name}
									version={node.version}
									source={node.source}
								/>
							</div>
						{/if}
					</li>
				{/each}
				{#each pending.removals as removal (removal.full_name)}
					<li class="flex flex-wrap items-center gap-2">
						<span class="font-medium">{removal.full_name}</span>
						<span class="text-muted-foreground tabular-nums">{removal.version}</span>
						<Badge variant="destructive">removed</Badge>
					</li>
				{/each}
			</ul>
			{#if pending.kept.length > 0}
				<div class="grid gap-1 text-sm" data-testid="kept-members">
					<p class="font-medium">Your changes to the modpack stay</p>
					{#each pending.kept as kept (kept.full_name)}
						<p class="text-muted-foreground">
							<span class="font-medium text-foreground">{kept.full_name}</span>
							{keptText(kept)}
						</p>
					{/each}
				</div>
			{/if}
			{#if pending.conflicts.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>This change would break other mods</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each pending.conflicts as conflict (`${conflict.full_name}:${conflict.dependency}`)}
							<span>{conflictText(conflict)}</span>
						{/each}
						<span>Pick another version, or change or unlock those mods first.</span>
					</Alert.Description>
				</Alert.Root>
			{/if}
			{#if pending.target.is_deprecated}
				<p class="text-sm text-destructive">
					The author has marked this mod deprecated. It may not work on the current game build.
				</p>
			{/if}
			{#if downgrading}
				<p class="text-sm text-muted-foreground">
					A downgrade changes mod files only. It does not restore the world or config files, and a
					world or setting a newer version changed may not load in the older one.
				</p>
			{/if}
			{#if !canAct && canQueue}
				<p class="text-sm text-muted-foreground" data-testid="queue-notice">
					This server is running, so the change waits until it stops. Restart the server to apply it
					now.
				</p>
			{/if}
			{@const saves = preUpdateNotice(pending, updating ? 'update' : 'install')}
			{#if saves}
				<p class="text-sm text-muted-foreground">{saves}</p>
			{/if}
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (confirmOpen = false)}>Cancel</Button>
				<Button
					disabled={changes + removed === 0 ||
						pending.conflicts.length > 0 ||
						resolvingName !== null ||
						!canInstall}
					onclick={installConfirmed}
					>{!canAct && canQueue
						? 'Install when stopped'
						: pending.backup
							? `Back up and ${verb.toLowerCase()}`
							: verb === 'Apply'
								? 'Apply changes'
								: `${verb} mod`}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<CodeDialog
	{id}
	bind:open={codeOpen}
	blocked={codeBlocked}
	onapply={(targets, registry) =>
		void start((unowned) => mods.applyCode(id, targets, registry, unowned), true)}
/>

<!--
	"Update all" (Q39): one combined diff, confirmed once, applied by one job that archives
	the world before it changes a file. The list is the daemon's resolve, not the badges
	above: it includes the dependencies the updates pull in, and those are part of what the
	operator agrees to.
-->
<Dialog.Root bind:open={updateAllOpen}>
	<Dialog.Content>
		{#if updatePreview}
			{@const pending = updatePreview}
			<Dialog.Header>
				<Dialog.Title>Update all mods?</Dialog.Title>
				<Dialog.Description>
					{pending.nodes.length === 0
						? 'Every mod is already at its newest version.'
						: pending.nodes.length === 1
							? 'One package will change.'
							: `${pending.nodes.length} packages will change.`}
				</Dialog.Description>
			</Dialog.Header>
			<ul class="grid max-h-64 gap-2 overflow-y-auto text-sm" data-testid="update-all-diff">
				{#each pending.nodes as node (`${node.full_name}:${node.source}`)}
					<li class="flex flex-wrap items-center gap-2">
						<span class="font-medium">{node.full_name}</span>
						<span class={['tabular-nums', sourceText[node.source] ?? 'text-muted-foreground']}>
							{node.from_version ? `${node.from_version} → ` : ''}{node.version}
						</span>
						<Badge variant="outline" class={sourceBadge[node.source]}>
							{sourceLabel[node.source] ?? node.source}
						</Badge>
						{#if !node.from_version}
							<Badge variant="outline">new dependency</Badge>
						{:else}
							<div class="basis-full">
								<ChangelogToggle
									instanceId={id}
									fullName={node.full_name}
									version={node.version}
									source={node.source}
								/>
							</div>
						{/if}
					</li>
				{/each}
			</ul>
			{#if pending.conflicts.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>These updates would break other mods</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each pending.conflicts as conflict (`${conflict.full_name}:${conflict.dependency}`)}
							<span>{conflictText(conflict)}</span>
						{/each}
						<span>Unlock those mods, or update the mods one at a time.</span>
					</Alert.Description>
				</Alert.Root>
			{/if}
			<p class="text-sm text-muted-foreground">
				Locked mods and the mods a modpack manages are left out. Change a modpack from its own row.
			</p>
			{#if !canAct && canQueue}
				<p class="text-sm text-muted-foreground" data-testid="update-all-queue-notice">
					This server is running, so the updates wait until it stops and then run together as one
					update. Restart the server to apply them now.
				</p>
			{/if}
			<p class="text-sm text-muted-foreground">
				{preUpdateNotice(pending, 'update') ??
					'This server has no world yet, so there is nothing to back up.'}
			</p>
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (updateAllOpen = false)}>Cancel</Button>
				<Button
					disabled={pending.targets.length === 0 || pending.conflicts.length > 0 || !canInstall}
					onclick={updateAllConfirmed}
					>{!canAct && canQueue ? 'Update when stopped' : 'Back up and update'}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<!--
	The confirmation names the mod being removed and says what removal is bounded by.
	It does not make the operator type the name back the way deleting a server does — that
	dialog guards a world, this one guards files the panel can fetch again.
-->
<Dialog.Root
	open={unownedMessage !== null}
	onOpenChange={(open) => {
		if (!open) unownedMessage = null;
	}}
>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Replace files no mod owns?</Dialog.Title>
			<Dialog.Description>
				Nothing was installed. The mod would overwrite files already on the server that no installed
				mod owns, such as ones placed by hand. Keep them and install the mod without them, or let
				the mod replace them; replaced files are deleted when the mod is removed.
			</Dialog.Description>
		</Dialog.Header>
		<p class="text-sm break-words text-muted-foreground" data-testid="unowned-files">
			{unownedMessage}
		</p>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (unownedMessage = null)}>Cancel</Button>
			<Button variant="outline" onclick={() => answerUnowned('keep')}>Keep existing files</Button>
			<Button variant="destructive" onclick={() => answerUnowned('replace')}>Replace them</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root bind:open={removeOpen}>
	<Dialog.Content>
		{#if removing}
			{@const pending = removing}
			{@const deleted = pending.file_count - pending.config_file_count}
			{@const leftovers = canEditConfig ? (pending.leftover_configs ?? []) : []}
			<Dialog.Header>
				<Dialog.Title>Remove {pending.full_name}?</Dialog.Title>
				<Dialog.Description>
					The {deleted}
					{deleted === 1 ? 'file it placed is' : 'files it placed are'} deleted.
					{removeConfigs
						? 'Its config files are deleted too.'
						: 'Its config files stay, with any settings you edited.'} The world is not touched.
				</Dialog.Description>
			</Dialog.Header>
			{#if leftovers.length > 0}
				<div class="flex items-start gap-2 rounded-md border p-3">
					<input
						id="remove-configs"
						type="checkbox"
						class="mt-0.5 size-4 accent-primary"
						bind:checked={removeConfigs}
					/>
					<Label for="remove-configs" class="grid gap-1 text-sm font-normal">
						Remove its config files too
						<span class="font-mono text-xs break-all text-muted-foreground">
							{leftovers.join(', ')}
						</span>
						{#if removeOrphans}
							<span class="text-xs text-muted-foreground">
								And those of the dependencies removed with it.
							</span>
						{/if}
					</Label>
				</div>
			{/if}
			<div class="flex items-start gap-2 rounded-md border p-3">
				<input
					id="remove-orphans"
					type="checkbox"
					class="mt-0.5 size-4 accent-primary"
					bind:checked={removeOrphans}
				/>
				<Label for="remove-orphans" class="grid gap-1 text-sm font-normal">
					Remove unused dependencies too
					<span class="text-xs text-muted-foreground">
						Only the dependencies no other mod still needs.
					</span>
				</Label>
			</div>
			{#if instance && instance.setup_before_update !== 'off'}
				<p class="text-sm text-muted-foreground">
					{preUpdateNotice({ backup: false, setup: true }, 'removal')}
				</p>
			{/if}
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (removeOpen = false)}>Cancel</Button>
				<Button variant="destructive" onclick={removeConfirmed}
					>{!canAct && canQueue ? 'Remove when stopped' : 'Remove mod'}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
