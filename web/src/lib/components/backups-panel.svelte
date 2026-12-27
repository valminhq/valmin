<script lang="ts">
	import { canScheduleAny, stopsFirstFor } from '#lib/nav.js';
	import { onDestroy, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { formatInstant, formatBytes } from '#lib/format.js';
	import { followWait } from '#lib/state/player-waits.svelte.js';
	import { backups, type Backup, type BackupMode, type BackupRemoval } from '#lib/api/backups.js';
	import {
		pickTwo,
		playedOn,
		recoveryPoints,
		removalNote,
		worldCheckNote
	} from '#lib/backup-points.js';
	import { backupBusy, restoreBlocked as whyNoRestore, worldTooNew } from '#lib/blocked.js';
	import { actions, type Instance } from '#lib/api/instances.js';
	import { rollbackQuery } from '#lib/rollback-form.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import WorldsOnDisk from '#lib/components/worlds-on-disk.svelte';
	import BackupCompare from '#lib/components/backup-compare.svelte';
	import RemoteBackupsPanel from '#lib/components/remote-backups-panel.svelte';
	import WorldImport from '#lib/components/world-import.svelte';
	import WorldImportBackup from '#lib/components/world-import-backup.svelte';
	import { remoteBackups, type RemoteSummary } from '#lib/api/remote-backups.js';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import SetupRollback from '#lib/components/setup-rollback.svelte';
	import BackupAttention from '#lib/components/backup-attention.svelte';
	import RecoveryPointsSummary from '#lib/components/recovery-points.svelte';
	import RestoreBackupDialog from '#lib/components/restore-backup-dialog.svelte';
	import StopBackupDialog from '#lib/components/stop-backup-dialog.svelte';
	import Upload from '@lucide/svelte/icons/upload';
	import Download from '@lucide/svelte/icons/download';
	import History from '@lucide/svelte/icons/history';
	import Pin from '@lucide/svelte/icons/pin';
	import PinOff from '@lucide/svelte/icons/pin-off';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import GitCompare from '@lucide/svelte/icons/git-compare';
	import { latestCall } from '#lib/latest.js';
	import { warningText } from '#lib/tone.js';
	import { reveal } from '#lib/reveal.js';

	let { instance, onchange }: { instance: Instance; onchange?: () => void } = $props();

	let list = $state<Backup[]>([]);
	/** The first archive of the last older page asked for, scrolled into view when it lands. */
	let firstOlder = $state<string | null>(null);
	/** Whether older pages follow the first one in the list. */
	let olderListed = false;
	let removedByConsistent = $state<BackupRemoval[]>([]);
	let removedByBestEffort = $state<BackupRemoval[]>([]);
	let cursor = $state<string | null>(null);
	let loadingMore = $state(false);
	let moreFailure = $state<unknown>(null);
	let loading = $state(true);
	let failure = $state<unknown>(null);
	let loadFailure = $state<unknown>(null);
	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	let uploading = $state<string | null>(null);
	let remoteRefresh = $state(0);
	let remote = $state<RemoteSummary | null>(null);
	async function uploadRemote(archive: Backup) {
		uploading = archive.id;
		try {
			await remoteBackups.upload(instance.id, archive.id);
			failure = null;
			remoteRefresh++;
		} catch (err) {
			failure = err;
		} finally {
			uploading = null;
		}
	}
	// The dialog owns its own open flag and writes it back on cancel, so the archive being
	// acted on is tracked beside it rather than inferred from it.
	let restoring = $state<Backup | null>(null);
	let restoreOpen = $state(false);
	let deleting = $state<Backup | null>(null);
	let deleteOpen = $state(false);
	/** The archive whose world is being rolled back with its mods, under its own row. */
	let rollingBack = $state<{ archiveId: string; setup: { id: string; name: string } } | null>(null);
	/** Whether that rollback is running, which holds it open. */
	let rolling = $state(false);

	let comparing = $state(false);
	let pickedIds = $state<string[]>([]);
	let compareOpen = $state(false);
	/** The picked archives as the catalogue holds them now; a deleted one drops out. */
	const picked = $derived(list.filter((b) => pickedIds.includes(b.id)));
	/** Closes the comparison when a picked archive leaves the catalogue. */
	$effect(() => {
		if (picked.length < 2) compareOpen = false;
	});
	/** Ticks or unticks an archive to compare, keeping at most the two newest picks. */
	function pick(archive: Backup, on: boolean) {
		const still = pickedIds.filter((id) => picked.some((b) => b.id === id));
		pickedIds = pickTwo(still, { id: archive.id, on });
	}

	const allowed = $derived(session.allowed(instance.id));
	const canImport = $derived(allowed.includes(actions.worldImport));
	const canSchedule = $derived(canScheduleAny(allowed));
	const canList = $derived(allowed.includes(actions.backupsList));
	const canCreate = $derived(allowed.includes(actions.backupsCreate));
	const canDownload = $derived(allowed.includes(actions.backupsDownload));
	const canRestore = $derived(allowed.includes(actions.backupsRestore));
	const canStart = $derived(allowed.includes(actions.start));
	/** A restore on a running server stops it first, for a member who may stop it. */
	const stopsFirst = $derived(stopsFirstFor(instance.state, allowed));
	let startAfter = $state(true);
	/** Whether the open restore dialog stops the server, fixed when it opens so the request
	 * matches what the dialog said. */
	let restoreStops = $state(false);

	$effect(() => {
		if (canList) void load(instance.id);
	});

	/** What became of a restore link that opened nothing yet, the address it came with and, when text
	 * points at a row, the archive of that row. */
	let linkNote = $state.raw<{ url: typeof page.url; text: string; row?: string } | null>(null);
	/** The note's text while its address and its row are still there, or null. */
	const linkText = $derived.by(() => {
		if (linkNote?.url !== page.url) return null;
		const { row, text } = linkNote;
		return row === undefined || list.some((b) => b.id === row) ? text : null;
	});

	let destroyed = false;
	onDestroy(() => (destroyed = true));

	/** The address whose restore link was already acted on. Removing the link is a shallow
	 * navigation, which leaves page.url as it was, so every later read of the list would
	 * otherwise open it again; following the link again is a new address. */
	let handledUrl: typeof page.url | null = null;

	// A link naming a backup to restore, as a job's Undo does, opens that restore once the first
	// page of the list is in.
	$effect(() => {
		const wanted = page.url.searchParams.get('restore');
		if (!wanted || loading || !canRestore || page.url === handledUrl) return;
		handledUrl = page.url;
		untrack(() => {
			const url = new URL(page.url.href);
			url.searchParams.delete('restore');
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			void goto(url, { shallow: true, replace: true });
			if (!loadFailure) void openLinked(wanted, page.url);
		});
	});

	/** Opens the restore of backup id, which the link at url names, reading older pages until it is
	 * listed. Stops when the panel goes away, the address changes or a page cannot be read. A restore
	 * the row could not start, or one that would cover other work, is not opened. */
	async function openLinked(id: string, url: typeof page.url) {
		const say = (text: string, row?: string) => (linkNote = { url, text, row });
		linkNote = null;
		let archive = list.find((b) => b.id === id);
		while (!archive && cursor) {
			say('Looking for that backup among the older ones…');
			await loadOlder();
			if (destroyed || page.url !== url) return;
			if (!canRestore) {
				linkNote = null;
				return;
			}
			archive = list.find((b) => b.id === id);
			if (!archive && (moreFailure || loadFailure)) {
				say('The older backups could not be loaded, so that backup was not found.');
				return;
			}
		}
		if (!archive) {
			say('That backup is no longer kept, so it cannot be restored.');
		} else if (archive.fits_game === false) {
			say(worldTooNew, archive.id);
		} else if (restoreBlocked || occupied()) {
			say(`The backup from ${when(archive.created_at)} is in the list below.`, archive.id);
		} else {
			linkNote = null;
			askRestore(archive);
		}
	}

	/** Whether a dialog is open or a field is being filled in, anywhere on the page. */
	function occupied(): boolean {
		return (
			document.querySelector('[role$="dialog"][data-state="open"]') !== null ||
			(document.activeElement?.matches('input, textarea, select') ?? false)
		);
	}

	/** The server whose archives are listed. */
	let loadedFor = '';
	const latest = latestCall();

	/** Reads the first page of server id's archives. Only the newest of overlapping reads
	 * lands. */
	async function load(id: string) {
		const current = latest();
		// Another server's rows go at once; this server's stay while they are read again, so
		// a rollback running under one of them is not torn down by the re-read.
		if (id !== loadedFor) {
			list = [];
			rollingBack = null;
			rolling = false;
			loadedFor = id;
		}
		loading = true;
		loadFailure = null;
		moreFailure = null;
		firstOlder = null;
		olderListed = false;
		try {
			const page = await backups.list(id);
			if (!current()) return;
			list = page.items;
			removedByConsistent = page.removed_by_next_consistent;
			removedByBestEffort = page.removed_by_next_best_effort;
			cursor = page.next_cursor;
			loadFailure = null;
		} catch (err) {
			if (current()) loadFailure = err;
		} finally {
			if (current()) loading = false;
		}
	}

	/** The read of an older page still out, shared by whoever asks for one meanwhile. */
	let olderRead: Promise<string | null> | null = null;

	/** Reads the next older page, or joins the read already out. */
	function loadOlder(): Promise<string | null> {
		olderRead ??= readOlder().finally(() => (olderRead = null));
		return olderRead;
	}

	/** Loads the next older page and brings its first archive into view. */
	async function showOlder() {
		const first = await loadOlder();
		if (first) firstOlder = first;
	}

	/** Appends the next page rather than replacing it, so reaching the oldest archive never
	 * costs the operator the entries already on screen. Returns the first archive it added, null when
	 * it added none. */
	async function readOlder(): Promise<string | null> {
		if (!cursor) return null;
		const id = instance.id;
		const from = cursor;
		loadingMore = true;
		moreFailure = null;
		try {
			const page = await backups.list(id, from);
			// The first page was read again meanwhile, so this one no longer follows it.
			if (loadedFor !== id || cursor !== from) return null;
			list = [...list, ...page.items];
			olderListed = true;
			cursor = page.next_cursor;
			return page.items[0]?.id ?? null;
		} catch (err) {
			if (loadedFor === id && cursor === from) moreFailure = err;
			return null;
		} finally {
			loadingMore = false;
		}
	}

	/**
	 * Nothing here predicts an outcome (F4). A run finishing re-reads the catalogue, so what is
	 * on screen is what the daemon has, including an archive that failed verification and was
	 * never written.
	 */
	function finished() {
		jobRunning = false;
		void load(instance.id);
		onchange?.();
	}

	// True from a job's click until its submission answers; a second click in that window is dropped.
	let sending = $state(false);

	async function run(call: () => Promise<{ job_id: string }>) {
		if (sending) return;
		sending = true;
		failure = null;
		try {
			const job = await call();
			jobId = job.job_id;
			jobRunning = true;
		} catch (err) {
			failure = err;
		} finally {
			sending = false;
		}
	}

	const take = (mode: BackupMode) => run(() => backups.create(instance.id, mode));
	// A quiesced backup of a running server takes it offline, so it is confirmed like Stop, and
	// can wait for the players to leave as Stop can.
	let confirmStop = $state(false);
	let waitOn = $state(false);
	let waitSeconds = $state('300');

	/** Takes the confirmed backup of the running server, after the players leave when asked. */
	function takeRunning() {
		const id = instance.id;
		const wait = waitOn ? { wait_minutes: Number(waitSeconds) / 60 } : undefined;
		void run(async () => {
			const job = await backups.create(id, 'quiesced', wait);
			if (wait) followWait(id, job.job_id);
			return job;
		});
	}
	const consistentRemoval = $derived(removalNote(removedByConsistent));
	// A copy of a server that is not running is stored as a consistent one.
	const bestEffortRemoval = $derived(
		removalNote(instance.state === 'running' ? removedByBestEffort : removedByConsistent)
	);

	let acknowledging = $state<string | null>(null);
	/** Clears a flagged archive's findings, then re-reads the catalogue: acknowledging moves
	 * which archive retention protects, so the pending-deletion badges can change too. */
	async function acknowledge(archive: Backup) {
		acknowledging = archive.id;
		failure = null;
		try {
			await backups.acknowledge(instance.id, archive.id);
			await load(instance.id);
		} catch (err) {
			failure = err;
		} finally {
			acknowledging = null;
		}
	}

	let keeping = $state<string | null>(null);
	/** Keeps an archive or stops keeping it, then re-reads the catalogue: the change moves what
	 * retention removes next. With older pages open only the row changes, since a re-read shows the
	 * first page alone and could drop it. */
	async function keep(archive: Backup) {
		keeping = archive.id;
		failure = null;
		try {
			const kept = !archive.kept;
			await backups.keep(instance.id, archive.id, kept);
			if (!olderListed) await load(instance.id);
			else list = list.map((b) => (b.id === archive.id ? { ...b, kept, prunes_next: false } : b));
		} catch (err) {
			failure = err;
		} finally {
			keeping = null;
		}
	}

	function askRestore(archive: Backup) {
		restoring = archive;
		restoreStops = stopsFirst;
		// A world played with other mods is better checked before players join it.
		startAfter = archive.mods_match_current !== false;
		restoreOpen = true;
	}

	function askDelete(archive: Backup) {
		deleting = archive;
		deleteOpen = true;
	}

	function restore() {
		const target = restoring;
		if (!target) return;
		const around = restoreStops ? { stop: true, start: startAfter && canStart } : undefined;
		void run(() => backups.restore(instance.id, target.id, around));
	}

	async function remove() {
		const target = deleting;
		if (!target) return;
		failure = null;
		try {
			await backups.remove(instance.id, target.id);
			await load(instance.id);
			onchange?.();
		} catch (err) {
			failure = err;
		}
	}

	/** The newest archive and the newest consistent one among those loaded. */
	const points = $derived(recoveryPoints(list));

	/** The clock backup ages are measured against, refreshed every minute. */
	let now = $state(Date.now());
	$effect(() => {
		const tick = setInterval(() => (now = Date.now()), 60_000);
		return () => clearInterval(tick);
	});

	/** Why a quiesced backup or a restore cannot start right now, or null. A quiesced backup
	 * stops a running server itself; a restore does only for a member who may stop it. */
	const busy = $derived(backupBusy({ running: jobRunning || sending, state: instance.state }));
	const restoreBlocked = $derived(whyNoRestore({ busy, state: instance.state, stopsFirst }));

	function when(iso: string): string {
		return formatInstant(iso);
	}
</script>

<div class="grid min-w-0 gap-6">
	<Card.Root class="min-w-0">
		<Card.Header>
			<Card.Title>Backup history</Card.Title>
			<Card.Description>Archives of this server's world, newest first.</Card.Description>
		</Card.Header>
		<Card.Content class="grid gap-4">
			{#if !canList}
				<p class="text-sm text-muted-foreground" data-testid="backups-blocked">
					Backups are not available to you.
				</p>
			{:else}
				{#if !loading && !loadFailure}
					<!-- When the freshest backup is consistent and is the first row, the row says it all;
					     otherwise the summary names the freshest and the freshest that can be relied on. -->
					<RecoveryPointsSummary
						{points}
						firstId={list[0]?.id}
						more={cursor !== null}
						{canCreate}
						{now}
					/>
				{/if}
				{#if canCreate}
					<!-- The two are not two speeds of the same thing: stopping is what makes an archive
					     trustworthy, and a copy taken while running reads a world being written to. -->
					<div class="grid gap-2">
						<div class="flex flex-wrap gap-2">
							<Button
								size="sm"
								disabled={busy !== null}
								onclick={() =>
									instance.state === 'running' ? (confirmStop = true) : take('quiesced')}
							>
								Stop and back up
							</Button>
							<Button
								variant="outline"
								size="sm"
								disabled={busy !== null}
								onclick={() => take('hot')}
							>
								Back up without stopping
							</Button>
						</div>
						<p class="text-sm text-muted-foreground">
							{#if instance.state === 'running'}
								Without stopping, the copy can hold a half-written save that will not restore.
							{/if}
							{#if consistentRemoval && consistentRemoval === bestEffortRemoval}
								{consistentRemoval}
							{:else}
								{#if consistentRemoval}Stop and back up: {consistentRemoval}{/if}
								{#if bestEffortRemoval}Without stopping: {bestEffortRemoval}{/if}
							{/if}
						</p>
					</div>
				{/if}

				<Problem error={failure} />
				{#if linkText}
					<p class="text-sm text-muted-foreground" role="status">{linkText}</p>
				{/if}

				{#if jobId}
					<!--
					A quiesced backup is a stop, a copy of the whole world and a start, which on a large
					world is minutes with nothing else to see. A restore is the same again. F4: this is the
					daemon's own job, not a bar that runs ahead of it.
				-->
					<div class="rounded-lg border p-4">
						<JobProgress {jobId} onfinish={finished} undo={canRestore} />
					</div>
				{/if}

				{#if busy}
					<p class="text-sm text-muted-foreground">{busy}</p>
				{/if}

				<!-- A failed re-read shows above the rows rather than instead of them, so a rollback
				     running under one is not torn down. -->
				{#if loadFailure}
					<Problem error={loadFailure} />
					<Button variant="outline" class="justify-self-start" onclick={() => load(instance.id)}
						>Retry loading backups</Button
					>
				{/if}
				{#if loading && list.length === 0}
					<p class="text-sm text-muted-foreground">Loading…</p>
				{:else if list.length > 0}
					{#if restoreBlocked && canRestore && !busy}
						<p class="text-sm text-muted-foreground">{restoreBlocked}</p>
					{/if}
					<!--
						One rendering at both widths. Every field carries its own label, shown on the card at
						narrow widths and replaced by the column header above md, so a row cannot say one
						thing on a phone and another on a laptop.
					-->
					{#if list.length > 1}
						<div class="flex flex-wrap items-center gap-2">
							<Button
								variant="outline"
								size="sm"
								onclick={() => {
									comparing = !comparing;
									pickedIds = [];
								}}
							>
								<GitCompare />
								<span>{comparing ? 'Cancel comparing' : 'Compare two backups'}</span>
							</Button>
							{#if comparing}
								<Button
									size="sm"
									disabled={picked.length !== 2}
									onclick={() => (compareOpen = true)}
								>
									Show what happened between them
								</Button>
								<span class="text-sm text-muted-foreground">{picked.length} of 2 selected</span>
							{/if}
						</div>
					{/if}
					{#if canRestore && list.some((archive) => archive.kept_for_setup)}
						<p id="backups-kept-note" class="text-sm text-muted-foreground">
							A backup kept with a version can be deleted once no version in Mod history keeps it.
						</p>
					{/if}
					{#if canRestore && list.some((archive) => archive.kept)}
						<p id="backups-pinned-note" class="text-sm text-muted-foreground">
							A backup marked Kept stays on this host until you stop keeping it. Then it can be
							deleted. Remote copies follow their own limits.
						</p>
					{/if}
					<!-- Scrolls inside a capped height, with the column headers kept in view. -->
					<div
						class="grid gap-2 md:max-h-[36rem] md:grid-cols-[minmax(0,1.3fr)_8.5rem_minmax(0,1.6fr)_5.5rem] md:gap-0 md:overflow-y-auto lg:grid-cols-[11rem_8.5rem_minmax(8rem,1fr)_5.5rem_auto]"
					>
						<div
							class="hidden gap-3 bg-card px-3 pb-1 text-xs font-medium text-muted-foreground md:sticky md:top-0 md:z-10 md:col-span-full md:grid md:grid-cols-subgrid"
						>
							<span>Created</span>
							<span>Consistency</span>
							<span>Reason</span>
							<span>Size</span>
							<span class="sr-only">Actions</span>
						</div>
						<ul class="grid gap-2 md:contents">
							{#each list as archive (archive.id)}
								{@const name = `the backup from ${when(archive.created_at)}`}
								<li
									{@attach archive.id === firstOlder ? reveal : null}
									class="grid gap-3 rounded-lg border p-3 md:col-span-full md:grid-cols-subgrid md:items-baseline md:gap-y-2 md:rounded-none md:border-x-0 md:border-b-0 md:px-3 md:py-2"
								>
									<div class="grid gap-0.5">
										<span class="text-xs text-muted-foreground md:hidden">Created</span>
										{#if comparing}
											<label class="flex items-center gap-2">
												<input
													type="checkbox"
													class="size-4 accent-primary"
													checked={picked.some((b) => b.id === archive.id)}
													onchange={(e) => pick(archive, e.currentTarget.checked)}
												/>
												<span>{when(archive.created_at)}</span>
											</label>
										{:else}
											<span>{when(archive.created_at)}</span>
										{/if}
										{#if archive.world_name !== instance.world_name}
											<span class="font-mono text-xs text-muted-foreground"
												>{archive.world_name}</span
											>
										{/if}
										{#if playedOn(archive)}
											<span class="text-xs text-muted-foreground" data-testid="played-on"
												>{playedOn(archive)}</span
											>
										{/if}
										{#if archive.fits_game === false}
											<span id="too-new-{archive.id}" class={['text-xs', warningText]}
												>{worldTooNew}</span
											>
										{/if}
									</div>
									<div class="grid justify-items-start gap-0.5">
										<span class="text-xs text-muted-foreground md:hidden">Consistency</span>
										<!--
											Which of the two an archive is decides whether it can be trusted to
											restore, so it is on every row rather than only on the row that lacks it.
										-->
										{#if !archive.consistent}
											<Badge variant="warning-outline">Best-effort</Badge>
										{:else}
											<Badge variant="outline">Consistent</Badge>
										{/if}
										<!-- Findings have a box of their own below the row. -->
										{#if archive.world_check !== 'attention'}
											<span class="text-xs text-muted-foreground" data-testid="world-check"
												>{worldCheckNote(archive)}</span
											>
										{/if}
									</div>
									<div class="grid justify-items-start gap-0.5">
										<span class="text-xs text-muted-foreground md:hidden">Reason</span>
										<Badge variant="outline">{archive.trigger.replaceAll('_', ' ')}</Badge>
										{#if archive.prunes_next}
											<!-- A retention setting whose effect is invisible until it deletes
											     something is the wrong shape for world data. -->
											<Badge variant="destructive">Pending deletion</Badge>
											<span class="text-xs text-muted-foreground">removed at the next prune</span>
										{/if}
										{#if archive.kept}
											<Badge variant="outline">Kept</Badge>
										{/if}
										{#if archive.kept_for_setup}
											{@const linked = archive.linked_setups ?? []}
											<!-- The versions are listed only to those who may open Mod history. -->
											{#if linked.length > 0}
												<Badge
													variant="outline"
													href="{resolve('/instances/[id]/setups', {
														id: instance.id
													})}{linked.length === 1
														? `?setup=${encodeURIComponent(linked[0].id)}`
														: ''}"
													>{linked.length > 1
														? `Kept with ${linked.length} versions`
														: 'Kept with a version'}</Badge
												>
											{:else}
												<Badge variant="outline">Kept with a version</Badge>
											{/if}
										{/if}
										{#if archive.confirmed_at}
											<span class="text-xs text-muted-foreground" data-testid="backup-unchanged"
												>World unchanged as of {when(archive.confirmed_at)}</span
											>
										{/if}
									</div>
									<div class="grid gap-0.5">
										<span class="text-xs text-muted-foreground md:hidden">Size</span>
										<span class="whitespace-nowrap tabular-nums"
											>{formatBytes(archive.size_bytes)}</span
										>
										{#if archive.world_bytes !== null}
											<span class="text-xs whitespace-nowrap text-muted-foreground tabular-nums"
												>world {formatBytes(archive.world_bytes)}</span
											>
										{/if}
									</div>
									{#if archive.world_attention.length > 0}
										<BackupAttention
											{archive}
											instanceId={instance.id}
											{canRestore}
											{acknowledging}
											onacknowledge={acknowledge}
										/>
									{/if}
									<!-- On a wide screen, placed in the fifth column of the row's first line
									     whatever follows it in the markup; narrower, on a line of its own.
									     Restore leads; the icon actions follow at fixed places, Delete last. -->
									<div
										class="flex flex-wrap items-center gap-1 md:col-span-full md:justify-end lg:col-span-1 lg:col-start-5 lg:row-start-1"
									>
										{#if uploading === archive.id}
											<span class="text-xs text-muted-foreground" role="status"
												>Queuing upload…</span
											>
										{/if}
										{#if canRestore}
											<Button
												variant="ghost"
												size="sm"
												disabled={restoreBlocked !== null || archive.fits_game === false}
												aria-label="{stopsFirst ? 'Stop and restore' : 'Restore'} {name}"
												aria-describedby={archive.fits_game === false
													? `too-new-${archive.id}`
													: undefined}
												onclick={() => askRestore(archive)}
											>
												<History />
												<span>{stopsFirst ? 'Stop and restore' : 'Restore'}</span>
											</Button>
										{/if}
										{#if canDownload}
											<!-- A download from the API, not a page of the app. -->
											<!-- eslint-disable svelte/no-navigation-without-resolve -->
											<Button
												variant="ghost"
												size="icon-sm"
												href={backups.downloadUrl(instance.id, archive.id)}
												download={archive.filename}
												aria-label="Download {name}"
												title="Download"
											>
												<Download />
											</Button>
											<!-- eslint-enable svelte/no-navigation-without-resolve -->
										{/if}
										{#if canCreate && remote?.destination_id && remote.enabled}
											<Button
												variant="ghost"
												size="icon-sm"
												disabled={uploading !== null}
												aria-label="Upload {name} now"
												title="Upload now"
												onclick={() => uploadRemote(archive)}
											>
												<Upload />
											</Button>
										{/if}
										{#if canRestore}
											<Button
												variant="ghost"
												size="icon-sm"
												disabled={keeping !== null}
												aria-label="{archive.kept ? 'Stop keeping' : 'Keep'} {name}"
												title={archive.kept ? 'Stop keeping' : 'Keep'}
												onclick={() => keep(archive)}
											>
												{#if archive.kept}<PinOff />{:else}<Pin />{/if}
											</Button>
											<Button
												variant="ghost"
												size="icon-sm"
												class="hover:text-destructive focus-visible:text-destructive"
												disabled={jobRunning || rolling || archive.kept || archive.kept_for_setup}
												aria-describedby={archive.kept_for_setup
													? 'backups-kept-note'
													: archive.kept
														? 'backups-pinned-note'
														: undefined}
												aria-label="Delete {name}"
												title="Delete"
												onclick={() => askDelete(archive)}
											>
												<Trash2 />
											</Button>
										{/if}
									</div>
									{#if rollingBack?.archiveId === archive.id}
										{@const setup = rollingBack.setup}
										<section
											{@attach reveal}
											class="grid gap-3 rounded-lg border p-4 md:col-span-full"
											aria-label="Restore with its mods"
											data-testid="restore-with-mods"
										>
											<p class="text-sm">
												Roll back to <span class="font-medium">{setup.name}</span>, the mods this
												world was played with, and restore this world.
												<a
													class="text-muted-foreground underline"
													href="{resolve('/instances/[id]/setups', {
														id: instance.id
													})}?{rollbackQuery(setup.id, { worldBackupId: archive.id })}"
													>Compare first</a
												>
											</p>
											{#key setup.id}
												<SetupRollback
													{instance}
													setupId={setup.id}
													opensWith={{ worldBackupId: archive.id }}
													busy={jobRunning}
													bind:rolling
													onfinish={finished}
												/>
											{/key}
											<Button
												variant="ghost"
												size="sm"
												class="justify-self-start"
												disabled={rolling}
												onclick={() => (rollingBack = null)}>Close</Button
											>
										</section>
									{/if}
								</li>
							{/each}
						</ul>
					</div>
					<Problem error={moreFailure} />
					{#if cursor}
						<Button
							variant="outline"
							class="justify-self-start"
							disabled={loadingMore}
							onclick={showOlder}
						>
							{loadingMore
								? 'Loading…'
								: moreFailure
									? 'Retry loading older backups'
									: 'Load older backups'}
						</Button>
					{/if}
				{/if}
			{/if}
		</Card.Content>
	</Card.Root>
	{#if canList}
		<!-- Apart from the archives: deleting here acts on the live world, not on a backup. -->
		<Card.Root class="min-w-0">
			<Card.Content>
				<WorldsOnDisk {instance} />
			</Card.Content>
		</Card.Root>
	{/if}
	<RemoteBackupsPanel {instance} refreshKey={remoteRefresh} bind:summary={remote} />
	{#if canImport}
		<details class="group" data-testid="import-world">
			<summary
				class="flex cursor-pointer list-none flex-wrap items-center gap-x-2 gap-y-1 rounded-xl border bg-card px-6 py-4 text-sm hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden"
			>
				<ChevronRight class="size-4 transition-transform group-open:rotate-90" aria-hidden="true" />
				<span class="font-medium">Import a world</span>
				<span class="text-muted-foreground"
					>from a single-player save, a world file, or another server's backup</span
				>
			</summary>
			<div class="mt-6 grid gap-6">
				<WorldImport {instance} />
				<WorldImportBackup {instance} />
			</div>
		</details>
	{/if}
	<p class="text-sm text-muted-foreground">
		How many backups are kept, and backing up on restarts, are in
		<a class="underline" href={resolve('/instances/[id]/settings#backups', { id: instance.id })}
			>Settings</a
		>.
		{#if canSchedule}
			Automatic backups are scheduled under
			<a class="underline" href={resolve('/instances/[id]/maintenance', { id: instance.id })}
				>Maintenance</a
			>.{/if}
	</p>
</div>

{#if picked.length === 2}
	<BackupCompare
		instanceId={instance.id}
		pair={[picked[0], picked[1]]}
		{list}
		bind:open={compareOpen}
	/>
{/if}

<StopBackupDialog
	bind:open={confirmStop}
	{instance}
	bind:wait={waitOn}
	bind:seconds={waitSeconds}
	removal={consistentRemoval}
	canReadStats={allowed.includes(actions.statsRead)}
	onconfirm={takeRunning}
/>
<RestoreBackupDialog
	bind:open={restoreOpen}
	{restoring}
	stops={restoreStops}
	{canStart}
	bind:startAfter
	{rolling}
	onconfirm={restore}
	onrollback={(archiveId, setup) => (rollingBack = { archiveId, setup })}
/>

<!--
	F5 again: deleting an archive is not recoverable, so it is named in full and something is
	typed back. What is typed is the server's name, not the archive's own filename: a filename
	carries a timestamp and an id and runs past forty characters, which is friction an operator
	learns to route around rather than read. Which archive is being deleted is settled by the
	row they opened this from and by the description below; the typing is there to stop a
	reflex, and the server is the thing whose data is about to be one archive short.
-->
<DestructiveConfirm
	bind:open={deleteOpen}
	name={instance.name}
	title="Delete this backup?"
	description="{deleting?.filename ?? ''} — taken {deleting
		? when(deleting.created_at)
		: ''}. This backup is permanently deleted now. The current world is not changed."
	confirmLabel="Delete backup"
	onconfirm={remove}
/>
