<script lang="ts">
	import SourceBadge from '#lib/components/source-badge.svelte';
	import { withLive } from '#lib/state/instances.svelte.js';
	import EmptyState from '#lib/components/empty-state.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { formatInstantOr } from '#lib/format.js';
	import LastModChange from '#lib/components/last-mod-change.svelte';
	import { Tabs } from 'bits-ui';
	import {
		catalogueStatus,
		enabledAfterQueue,
		explainModError,
		followsUpdates,
		hasLogErrors,
		hasProblem,
		installedUpdateTarget,
		listedMod,
		loadedBadly,
		mainSource as mainSourceOf,
		modOffer,
		type InstalledFilter
	} from '#lib/mod-catalogue.js';
	import { codeApplyBlocked, modChangeBlocked } from '#lib/blocked.js';
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { hasCode, type ErrorCode } from '#lib/api/errors.js';
	import { getJob, isTerminal, watchJob } from '#lib/api/jobs.js';
	import { actions, instances, type Instance } from '#lib/api/instances.js';
	import {
		modSides,
		sideLabel,
		modSources,
		mods,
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
	import { topics, type ServerMessage } from '#lib/socket/messages.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { warningText } from '#lib/tone.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import CodeDialog from './code-dialog.svelte';
	import LabelReview from './label-review.svelte';
	import PlayerModpack from './player-modpack.svelte';
	import InstallDialog from './install-dialog.svelte';
	import RemoveDialog from './remove-dialog.svelte';
	import UnownedDialog from './unowned-dialog.svelte';
	import UpdateAllDialog from './update-all-dialog.svelte';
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
	import ArrowUpCircle from '@lucide/svelte/icons/arrow-up-circle';
	import Power from '@lucide/svelte/icons/power';
	import RefreshCw from '@lucide/svelte/icons/refresh-cw';
	import PowerOff from '@lucide/svelte/icons/power-off';
	import Search from '@lucide/svelte/icons/search';
	import SlidersHorizontal from '@lucide/svelte/icons/sliders-horizontal';
	import SkipForward from '@lucide/svelte/icons/skip-forward';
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
	const latestSearch = latestCall();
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
	let allowingAll = $state(false);
	let filterButtons = $state<HTMLElement>();

	let modpack = $state<PlayerModpack>();
	let labelReview = $state<LabelReview>();

	const allowed = $derived(session.allowed(id));
	const canManage = $derived(allowed.includes(actions.modsManage));
	const canReadConfig = $derived(allowed.includes(actions.configRead));
	const canReadConsole = $derived(allowed.includes(actions.consoleRead));
	const canEditConfig = $derived(allowed.includes(actions.configEdit));
	const canSyncCatalogue = $derived(session.allowedGlobally().includes(actions.panelSettings));

	/** Why every mod action is unavailable right now, or null when they are available. */
	const blocked = $derived(
		modChangeBlocked({
			running: jobRunning,
			tagging: taggingName !== null,
			toggling: togglingName !== null,
			state: instance?.state ?? null
		})
	);
	const canAct = $derived(canManage && blocked === null);
	const codeBlocked = $derived(codeApplyBlocked(blocked, instance?.state ?? null));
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
	/** How the queue names a change other than an install. */
	const queuedActions: Record<Exclude<QueuedModAction, 'install'>, string> = {
		uninstall: 'Remove',
		enable: 'Enable',
		disable: 'Disable'
	};
	/** A side label is recorded and read by nothing on disk, so it is not what `blocked`
	 * describes: the operator learns which mods their players need while the server is up,
	 * and tagging waits only on a mod change that is already in flight. */
	const canTag = $derived(
		canManage && instance !== null && !jobRunning && taggingName === null && !allowingAll
	);
	const rowActions = $derived(canManage || canReadConfig);
	// The registry most installed mods come from; only the others are marked, and the column
	// is left out when every mod comes from the same one.
	const mainSource = $derived(mainSourceOf(installed));
	const canSkip = (m: InstalledMod) => m.update_version !== '' && followsUpdates(m);
	/** Which row icons appear on some row, so the legend names only those. */
	const shownIcons = $derived({
		configure: canReadConfig && installed.some((m) => m.config_files.length),
		lock: canManage && installed.some((m) => !m.locked),
		unlock: canManage && installed.some((m) => m.locked),
		version: canManage && installed.some((m) => m.enabled && !m.locked && m.namespace),
		disable: canManage && installed.some((m) => enabledAfterQueue(m, queuedMods)),
		enable: canManage && installed.some((m) => !enabledAfterQueue(m, queuedMods)),
		remove: canManage,
		skip: canManage && installed.some(canSkip)
	});
	const mixedSources = $derived(installed.some((m) => m.source !== mainSource));
	const installedColumns = $derived(4 + (mixedSources ? 1 : 0) + (rowActions ? 1 : 0));

	const detail = $derived(explainModError(failure));

	// Chosen mods above, the packages they dragged in behind a disclosure: an operator picked
	// three things and got fourteen, and the three are what they came to manage.
	const chosen = $derived(installed.filter((m) => m.installed_as !== 'dependency'));
	const dependencies = $derived(installed.filter((m) => m.installed_as === 'dependency'));
	/** The unlabelled mods whose registry tags point to a label. */
	const suggested = $derived(installed.filter((m) => m.suggested_side !== ''));
	const withLogErrors = $derived(installed.filter(hasLogErrors));
	/** The mods whose newer version this server skips. */
	const skipped = $derived(installed.filter((m) => m.skipped_version));
	let installedFilter = $state<InstalledFilter>('all');
	let installedQuery = $state('');
	const installedFilters = $derived<{ value: InstalledFilter; label: string; count: number }[]>([
		{ value: 'all', label: 'All', count: installed.length },
		{
			value: 'updates',
			label: 'Updates',
			count: installed.filter((m) => m.update_version).length
		},
		{ value: 'skipped', label: 'Skipped', count: skipped.length },
		{ value: 'disabled', label: 'Disabled', count: installed.filter((m) => !m.enabled).length },
		{ value: 'problems', label: 'Problems', count: installed.filter(hasProblem).length },
		{ value: 'log_errors', label: 'Log errors', count: withLogErrors.length }
	]);
	const listedNow = (m: InstalledMod) => listedMod(m, installedFilter, installedQuery);
	const filtering = $derived(installedFilter !== 'all' || installedQuery.trim() !== '');
	const shownChosen = $derived(chosen.filter(listedNow));
	const shownDependencies = $derived(dependencies.filter(listedNow));
	let dependenciesOpen = $state<boolean | null>(null);
	const showDependencies = $derived(
		filtering || (dependenciesOpen ?? dependencies.some(loadedBadly))
	);
	const notLoading = $derived(installed.filter((m) => m.load_status === 'not_seen'));
	const failedToLoad = $derived(installed.filter((m) => m.load_status === 'failed'));
	const crashed = $derived(installed.filter((m) => m.load_status === 'crashed'));
	const onlyLogErrors = $derived(withLogErrors.filter((m) => m.load_status !== 'crashed'));
	const installedByName = $derived(new Map(installed.map((m) => [m.full_name, m])));
	/** Mods Update all would move. The dialog's own list comes from the daemon's resolve, which
	 * adds the dependencies those updates pull in. */
	const updatable = $derived(installed.filter((m) => canSkip(m) && !m.held_back_by));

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
			modpack?.refresh();
		} catch (err) {
			if (current()) loadFailure = err;
		} finally {
			if (current()) loading = false;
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
			instance = withLive(instance, m);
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
		const current = latestSearch();
		searching = true;
		try {
			const found = await mods.search(q, source, cursor);
			if (!current()) return;
			results = cursor ? [...results, ...found.items] : found.items;
			nextCursor = found.next_cursor;
			syncedAt = found.synced_at;
			registries = found.registries ?? [];
			catalogueFailure = null;
		} catch (err) {
			if (!current()) return;
			catalogueFailure = err;
		} finally {
			if (current()) searching = false;
		}
	}

	async function syncCatalogue() {
		syncError = null;
		try {
			syncJob = (await mods.sync()).job_id;
		} catch (err) {
			// A sync already running is the one to wait for.
			const running = hasCode(err, 'job_in_progress') ? err.details.job_id : null;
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
		if (row?.error_code === ('mod_unowned_files' satisfies ErrorCode))
			unownedMessage = row.error ?? '';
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

	/** Moves focus lost with a removed button to the one that took its place on the mod's row, or to
	 * the pressed filter when there is none. */
	async function restoreFocus(fullName = '') {
		await tick();
		if (document.activeElement !== document.body) return;
		const next =
			document.getElementById(`skip-${fullName}`) ??
			filterButtons?.querySelector<HTMLElement>('[aria-pressed="true"]');
		next?.focus();
	}

	/** Skips version of a mod, or allows its updates again when version is empty. */
	async function setSkip(mod: InstalledMod, version: string) {
		failure = null;
		taggingName = mod.full_name;
		try {
			await mods.setSkip(id, mod.full_name, version);
			await refresh();
		} catch (err) {
			failure = err;
		} finally {
			taggingName = null;
		}
		await restoreFocus(mod.full_name);
	}

	async function allowAll() {
		failure = null;
		allowingAll = true;
		try {
			await mods.allowAll(id);
			await refresh();
		} catch (err) {
			failure = err;
		} finally {
			allowingAll = false;
		}
		await restoreFocus();
	}

	function displayName(fullName: string): string {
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

	const compact = new Intl.NumberFormat(undefined, { notation: 'compact' });

	const when = (timestamp: string | null) => formatInstantOr(timestamp, '');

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
				{#if crashed.length > 0}
					<span>Crashed while loading: {crashed.map((m) => m.full_name).join(', ')}</span>
				{/if}
				{#if boot?.discrepancy}
					<span>{boot.discrepancy}.</span>
				{/if}
				<span class="text-xs">
					Checked {when(boot?.observed_at ?? null)}{#if canReadConsole}
						·
						{@render loaderLogLink('underline underline-offset-2')}{/if}
				</span>
			</Alert.Description>
		</Alert.Root>
	{:else if boot}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border bg-card p-4">
			{#if crashed.length > 0 || withLogErrors.length > 0}
				<TriangleAlert class={['size-5', warningText]} />
			{:else}
				<CircleCheck class="size-5 text-muted-foreground" />
			{/if}
			<div class="grid gap-0.5">
				<!-- No count in the headline. `boot.loaded` counts the plugin lines the loader
				     printed, which is not the number of installed packages — one package can
				     place several, and a framework or config-only package places none. The
				     number is reported as what it is, beside the claim rather than inside it. -->
				{#if crashed.length > 0}
					<span class={['font-medium', warningText]}>
						{crashed.length}
						{crashed.length === 1 ? 'mod' : 'mods'} crashed while loading
					</span>
					<span class="text-sm wrap-anywhere">{crashed.map((m) => m.full_name).join(', ')}</span>
					{#if onlyLogErrors.length > 0}
						<span class={['text-sm', warningText]}>
							{onlyLogErrors.length} more reported errors
						</span>
					{/if}
				{:else if withLogErrors.length > 0}
					<span class={['font-medium', warningText]}>
						{withLogErrors.length}
						{withLogErrors.length === 1 ? 'mod' : 'mods'} reported errors
					</span>
				{:else}
					<span class="font-medium">Everything loaded</span>
				{/if}
				<span class="text-xs text-muted-foreground">
					{boot.loaded}
					{boot.loaded === 1 ? 'plugin' : 'plugins'} loaded when this server last started, {when(
						boot.observed_at
					)}
				</span>
			</div>
			{#if canReadConsole}
				<!-- A download from the API, not a page of the app. -->
				<!-- eslint-disable svelte/no-navigation-without-resolve -->
				<Button
					variant="ghost"
					size="sm"
					class="ml-auto"
					href={instances.loaderLogUrl(id)}
					download
				>
					<Download /> Loader log
				</Button>
				<!-- eslint-enable svelte/no-navigation-without-resolve -->
			{/if}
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
				{#if canManage && suggested.length > 0}
					<div
						class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-lg border p-3"
					>
						<p class="text-sm">
							<span class="font-medium"
								>{suggested.length}
								{suggested.length === 1 ? 'mod has' : 'mods have'} a suggested label</span
							>
							<span class="block text-muted-foreground">
								Labels tell your players which mods they need.
							</span>
						</p>
						<Button
							variant="outline"
							size="sm"
							disabled={!canTag}
							onclick={() => labelReview?.review(suggested)}>Review</Button
						>
					</div>
				{/if}
				{#if canManage && skipped.length > 1}
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
						<p>{skipped.length} updates are skipped. Update all and schedules leave them out.</p>
						<Button variant="outline" size="sm" disabled={!canTag} onclick={() => void allowAll()}>
							Allow all again
						</Button>
					</div>
				{/if}
				{#if Object.values(shownIcons).some(Boolean)}
					<!-- The row actions are icons in one column, so what each means is said here once. -->
					<p
						class="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground"
						data-testid="row-action-legend"
					>
						{#each [{ on: shownIcons.configure, icon: SlidersHorizontal, label: 'Configure' }, { on: shownIcons.lock, icon: Lock, label: 'Lock version' }, { on: shownIcons.unlock, icon: LockOpen, label: 'Unlock version' }, { on: shownIcons.skip, icon: SkipForward, label: 'Skip this update' }, { on: shownIcons.version, icon: Tag, label: 'Change version' }, { on: shownIcons.disable, icon: PowerOff, label: 'Disable: its files leave the server, its settings stay' }, { on: shownIcons.enable, icon: Power, label: 'Enable' }, { on: shownIcons.remove, icon: Trash2, label: 'Remove' }].filter((entry) => entry.on) as entry (entry.label)}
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
						<div
							class="flex flex-wrap gap-1"
							role="group"
							aria-label="Show"
							bind:this={filterButtons}
						>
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
													: f.count > 0 && f.value === 'log_errors'
														? warningText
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
										<SourceBadge source={mod.source} />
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
			<PlayerModpack
				bind:this={modpack}
				instanceId={id}
				suggested={canTag ? suggested.length : 0}
				onreview={() => labelReview?.review(suggested)}
			/>
		</Tabs.Content>
	</Tabs.Root>
</div>

<!-- The loader log errors that name a mod. Native disclosures: opening one sends no request. -->
{#snippet logErrors(mod: InstalledMod)}
	<details class="group text-sm">
		<!-- The summary keeps the browser's own disclosure marker, so it reads as something to open. -->
		<summary class="cursor-pointer {warningText}">
			{mod.log_error_count}
			{mod.log_error_count === 1 ? 'error' : 'errors'} in the loader log name this mod
			<span class="block truncate font-mono text-xs text-muted-foreground group-open:hidden">
				{mod.log_errors[0]?.line}
			</span>
		</summary>
		<ul class="mt-2 grid gap-2">
			{#each mod.log_errors as error, index (index)}
				<li class="grid gap-1">
					<p class="font-mono text-xs wrap-anywhere">
						{error.line}{#if error.count > 1}
							<span class="ml-1 font-sans text-muted-foreground">×{error.count}</span>{/if}
					</p>
					{#if error.detail.length > 0}
						<details>
							<summary class="cursor-pointer text-xs text-muted-foreground">Stack trace</summary>
							<pre
								class="mt-1 max-h-48 overflow-auto rounded-md bg-muted/50 p-2 font-mono text-xs">{error.detail.join(
									'\n'
								)}</pre>
						</details>
					{/if}
				</li>
			{/each}
		</ul>
		<p class="mt-2 text-xs text-muted-foreground">
			{#if mod.log_error_count > mod.log_errors.length}
				Showing {mod.log_errors.length} of {mod.log_error_count}.
			{/if}
			Matched by the mod's name, so an error may come from another mod that calls it.
			{#if canReadConsole}
				{@render loaderLogLink('underline underline-offset-2')}
			{/if}
		</p>
	</details>
{/snippet}

<!-- The BepInEx log as a download from the API, not a page of the app. -->
{#snippet loaderLogLink(className: string)}
	<!-- eslint-disable svelte/no-navigation-without-resolve -->
	<a class="inline-flex items-center gap-1 {className}" href={instances.loaderLogUrl(id)} download>
		<Download class="size-3" />Loader log
	</a>
	<!-- eslint-enable svelte/no-navigation-without-resolve -->
{/snippet}

<!-- Holds an absent row action's place, so each action stays at one x down the table. -->
{#snippet spacer()}
	<span class="inline-block size-7 align-middle" aria-hidden="true"></span>
{/snippet}

{#snippet installedRow(mod: InstalledMod, dependency = false)}
	{@const newer = installedUpdateTarget(mod)}
	{@const notes =
		mod.load_error || mod.log_error_count > 0 || mod.not_indexed || mod.pack || mod.held_back_by}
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
						>{newer.latest_version} {mod.skipped_version ? 'skipped' : 'available'}</span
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
					{#if canManage && mod.skipped_version}
						<Button
							id="skip-{mod.full_name}"
							size="xs"
							variant="ghost"
							disabled={!canTag}
							aria-label="Allow again {mod.full_name}"
							onclick={() => void setSkip(mod, '')}
						>
							Allow again
						</Button>
					{:else if canManage && canSkip(mod)}
						<Button
							id="skip-{mod.full_name}"
							size="icon-xs"
							variant="ghost"
							disabled={!canTag}
							aria-label="Skip this update of {mod.full_name}"
							title="Skip this update"
							onclick={() => void setSkip(mod, newer.latest_version)}
						>
							<SkipForward />
						</Button>
					{/if}
				{/if}
			</div>
		</Table.Cell>
		{#if mixedSources}
			<Table.Cell>
				{#if mod.source !== mainSource}
					<SourceBadge source={mod.source} />
				{/if}
			</Table.Cell>
		{/if}
		<Table.Cell>
			<div class="flex flex-wrap items-center gap-1">
				{#if togglingName === mod.full_name}
					<span class="text-xs text-muted-foreground"
						>{enabledAfterQueue(mod, queuedMods) ? 'Disabling…' : 'Enabling…'}</span
					>
				{:else if !mod.enabled}
					<Badge variant="secondary">disabled</Badge>
				{/if}
				{#if mod.load_status === 'failed'}
					<Badge variant="destructive">failed to load</Badge>
				{:else if mod.load_status === 'crashed'}
					<Badge variant="destructive">crashed while loading</Badge>
				{:else if mod.load_status === 'not_seen'}
					<Badge variant="destructive">not loading</Badge>
				{:else if mod.load_status === 'pending'}
					<span class="text-xs text-muted-foreground">loads on next start</span>
				{/if}
				{#if mod.log_error_count > 0}
					<!-- Amber, not red: the mod may well have loaded; these are errors its name
					     appears in. -->
					<Badge variant="warning-outline">
						{mod.log_error_count}
						{mod.log_error_count === 1 ? 'error' : 'errors'}
					</Badge>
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
				{#if canReadConfig && mod.config_files.length}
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
						aria-label="{enabledAfterQueue(mod, queuedMods) ? 'Disable' : 'Enable'} {mod.full_name}"
						title={enabledAfterQueue(mod, queuedMods) ? 'Disable' : 'Enable'}
						onclick={() => void setEnabled(mod, !enabledAfterQueue(mod, queuedMods))}
					>
						{#if enabledAfterQueue(mod, queuedMods)}<PowerOff />{:else}<Power />{/if}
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
				{#if mod.load_error}
					<!-- The log's own line, verbatim: it names the missing dependency or the
					     exception, which is the next thing the operator has to go and look up. -->
					<p class="text-sm wrap-anywhere text-destructive">{mod.load_error}</p>
				{/if}
				{#if mod.log_error_count > 0}
					{@render logErrors(mod)}
				{/if}
				{#if mod.not_indexed}
					<p class="text-sm text-muted-foreground">
						{sourceLabel[mod.source] ?? mod.source} no longer lists this mod, so there is no update or
						deprecation to read for it.
					</p>
				{/if}
				{#if mod.held_back_by}
					<p class="text-sm text-muted-foreground">
						Left out of Update all: {mod.update_version} needs {displayName(
							mod.held_back_by.full_name
						)}
						{mod.held_back_by.version}, which is skipped.
					</p>
				{/if}
				{#if mod.pack}
					<p class="text-sm text-muted-foreground">
						Part of the {displayName(mod.pack)} modpack{!mod.pack_override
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
<InstallDialog
	bind:open={confirmOpen}
	pending={confirming}
	installedVersion={confirming
		? installedByName.get(confirming.target.full_name)?.version
		: undefined}
	isPack={confirming !== null && installedByName.get(confirming.target.full_name)?.is_pack === true}
	{versions}
	resolving={resolvingName !== null}
	failure={confirmFailure}
	instanceId={id}
	queued={!canAct && canQueue}
	{canInstall}
	onversion={(version) => void chooseVersion(version)}
	onconfirm={installConfirmed}
/>

<LabelReview bind:this={labelReview} instanceId={id} onlabelled={() => void refresh()} />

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
<UpdateAllDialog
	bind:open={updateAllOpen}
	preview={updatePreview}
	instanceId={id}
	queued={!canAct && canQueue}
	{canInstall}
	onconfirm={updateAllConfirmed}
/>

<UnownedDialog
	message={unownedMessage}
	oncancel={() => (unownedMessage = null)}
	onanswer={answerUnowned}
/>

<RemoveDialog
	bind:open={removeOpen}
	{removing}
	bind:configs={removeConfigs}
	bind:orphans={removeOrphans}
	{canEditConfig}
	savesSetup={!!instance && instance.setup_before_update !== 'off'}
	queued={!canAct && canQueue}
	onconfirm={removeConfirmed}
/>
