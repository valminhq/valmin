<script lang="ts">
	import { withLive } from '#lib/state/instances.svelte.js';
	import { backupAge } from '#lib/backup-points.js';
	import { formatBytes } from '#lib/format.js';
	import { untrack } from 'svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import {
		actions,
		instances,
		type DiskUsage,
		type CommandCapabilities,
		type Instance,
		type StatsReading
	} from '#lib/api/instances.js';
	import { installOutstanding, operations, type Operation } from '#lib/api/operations.js';
	import type { JobEntry } from '#lib/api/types.js';
	import { jobLabel, jobsAndSteps } from '#lib/job-history.js';
	import { latestCall } from '#lib/latest.js';
	import { setups, type SetupList } from '#lib/api/setups.js';
	import { gameAlone, rollbackQuery } from '#lib/rollback-form.js';
	import { gameNameBeside, gameOf } from '#lib/versions.js';
	import { session } from '#lib/state/session.svelte.js';
	import { ConsoleBuffer } from '#lib/state/console.svelte.js';
	import { StatsWindow } from '#lib/state/stats.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics, type ServerMessage } from '#lib/socket/messages.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import Problem from '#lib/components/problem.svelte';
	import OperationNotice from '#lib/components/operation-notice.svelte';
	import RestartNotice from '#lib/components/restart-notice.svelte';
	import MaintenanceNotice from '#lib/components/maintenance-notice.svelte';
	import BackupScheduleNotice from '#lib/components/backup-schedule-notice.svelte';
	import ConnectionSummary from '#lib/components/connection-summary.svelte';
	import ConsoleView from '#lib/components/console-view.svelte';
	import StartupDiagnosis from '#lib/components/startup-diagnosis.svelte';
	import JobHistory from '#lib/components/job-history.svelte';
	import Sparkline from '#lib/components/sparkline.svelte';
	import LastRollback from '#lib/components/last-rollback.svelte';
	import UpdateNotice from '#lib/components/update-notice.svelte';
	import UpdateTestCard from '#lib/components/update-test-card.svelte';
	import WorldNotLoaded from '#lib/components/world-not-loaded.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	const id = $derived(page.params.id ?? '');

	let instance = $state<Instance | null>(null);
	let history = $state<JobEntry[]>([]);
	let historyNext = $state<string | null>(null);
	let loadingOlder = $state(false);
	let disk = $state<DiskUsage | null>(null);
	let operation = $state<Operation | null>(null);
	let capabilities = $state<CommandCapabilities | null>(null);
	/** The server's versions and its last rollback, null when they cannot be read. */
	let versions = $state<SetupList | null>(null);
	let failure = $state<unknown>(null);
	let busy = $state(false);

	const consoleBuffer = $derived(new ConsoleBuffer(id));
	const stats = $derived(new StatsWindow(id));

	const allowed = $derived(session.allowed(id));
	const canConsole = $derived(allowed.includes(actions.consoleRead));
	const canStats = $derived(allowed.includes(actions.statsRead));
	const canSendCommands = $derived(allowed.includes(actions.commandsSend));

	/** The version with the game from before an update, for someone who may bring it back. */
	const gameBefore = $derived(
		allowed.includes(actions.gameUpdate)
			? versions?.items.find((setup) => setup.id === versions?.setup_before_update)
			: undefined
	);
	const canSeeVersions = $derived(
		allowed.includes(actions.modsManage) || allowed.includes(actions.setupsManage)
	);

	const historyPage = 10;
	const beginLoad = latestCall();
	const beginHistory = latestCall();
	const beginVersions = latestCall();
	const beginRow = latestCall();

	/** Reads the newest page of operations and merges it over the list, so older pages stay open. */
	async function loadHistory() {
		const current = beginHistory();
		const page = await instances.jobPage(id, historyPage, null, { nested: true });
		if (!current()) return;
		if (history.length <= page.items.length) {
			history = page.items;
			historyNext = page.next_cursor;
			return;
		}
		const fresh = new Set(page.items.map((job) => job.job_id));
		history = [...page.items, ...history.filter((job) => !fresh.has(job.job_id))];
	}

	/** Appends the next page of older operations to the list. */
	async function loadOlder() {
		if (!historyNext || loadingOlder) return;
		loadingOlder = true;
		try {
			const page = await instances.jobPage(id, historyPage, historyNext, { nested: true });
			history = [...history, ...page.items];
			historyNext = page.next_cursor;
		} catch (err) {
			failure = err;
		} finally {
			loadingOlder = false;
		}
	}

	/** Reads the versions for the ways back. The page stays usable without them. */
	async function loadVersions() {
		const current = beginVersions();
		const list = canSeeVersions ? await setups.list(id).catch(() => null) : null;
		if (current()) versions = list;
	}

	/** Reads the server's row and, once the page shows one, puts it there. An answer that a later read overtook,
	 * as newest says, is left out. */
	async function readRow(newest = beginRow()) {
		const row = await instances.get(id);
		if (newest() && instance) instance = row;
		return row;
	}

	/** Reads the row again, for what a message about the server does not carry. */
	function reloadRow() {
		readRow().catch(() => {
			// The next message or load reads it again.
		});
	}

	async function load() {
		const current = beginLoad();
		const newest = beginRow();
		try {
			// The permission set is fetched at sign-in and on a topic error, neither of
			// which fires when an instance is created, so an instance missing from it would hide
			// every control on this page. Re-read once per page load when that happens.
			if (session.allowed(id).length === 0) await session.refreshPermissions();
			// An instance whose definition chain never finished is stopped with a free lock, so
			// nothing else on this page would say its mods or configuration are missing (Q52).
			// The reads are independent and run together. The disk figure is read with the page,
			// not on the stats cadence: it is a directory walk, and it only moves when something
			// is installed or deleted.
			const [nextOperation, nextCapabilities, nextInstance, nextDisk] = await Promise.all([
				operations.get(id),
				instances.capabilities(id),
				readRow(newest),
				canStats ? instances.disk(id) : null,
				loadHistory()
			]);
			if (!current()) return;
			operation = nextOperation;
			capabilities = nextCapabilities;
			disk = nextDisk;
			failure = null;
			// The page's first row waits for the rest.
			instance ??= nextInstance;
			if (!newest()) reloadRow();
		} catch (err) {
			if (current()) failure = err;
		}
		void loadVersions();
	}

	// Subscribe, then fetch (G3, `14 §7.2`), and again on every reconnect: the socket cannot say
	// what changed while it was gone, and its subscriptions did not survive the close
	// (ADR-041). Waits for the permissions; only the server id re-runs it.
	$effect(() => {
		if (!session.ready) return;
		const off = socket.subscribe(topics.state(id), (m: ServerMessage) => {
			if (m.type === 'state' || m.type === 'join_code') reloadRow();
			if (!instance) return;
			// The join code is latched from the log seconds after the server reaches running, so
			// nothing the page fetched on load carries it.
			instance = withLive(instance, m);
			if (m.type !== 'state') return;
			// A transition finished; the job that drove it is what carries the warning.
			loadHistory().catch((err) => (failure = err));
			void loadVersions();
		});
		untrack(() => void load());
		return off;
	});

	$effect(() => socket.onConnected(() => void load()));

	$effect(() => (canConsole ? consoleBuffer.open() : undefined));
	$effect(() => (canStats ? stats.open() : undefined));

	const ran = $derived(jobsAndSteps(history));
	const lastJob = $derived(ran[0] ?? null);
	/** The newest stop that reported whether it was clean, and only when it was not: the server
	 * stopped without the panel seeing the world save finish. Older stops that the history
	 * lists further down do not count. */
	const uncleanStop = $derived.by(() => {
		const stop = ran.find((j) => j.clean !== undefined);
		return stop?.clean === false ? stop : null;
	});
	const parked = $derived(instance?.state === 'error' && !installOutstanding(operation));
	const failedJob = $derived(lastJob?.status === 'failed' ? lastJob : null);

	/** Sends one request for this server and shows its error. */
	async function run(action: () => Promise<unknown>) {
		busy = true;
		failure = null;
		try {
			await action();
		} catch (err) {
			failure = err;
		} finally {
			busy = false;
		}
	}

	function bytes(n: number | null | undefined): string | null {
		if (n === null || n === undefined) return null;
		return formatBytes(n);
	}

	const primary = 'var(--color-primary, currentColor)';

	/** Received and sent as rates, or null while either is unknown. */
	function traffic(r: StatsReading | null): string | null {
		const rx = bytes(r?.rx_bytes_per_second);
		const tx = bytes(r?.tx_bytes_per_second);
		return rx === null || tx === null ? null : `↓ ${rx}/s ↑ ${tx}/s`;
	}

	/** How long ago the server finished a world save, or a dash while nothing is sampled. Before the first
	 * save, a world that loaded says so. */
	function lastSaved(r: StatsReading | null): string {
		if (!r?.ts) return '—';
		if (r.last_saved_at) return backupAge(r.last_saved_at, Date.parse(r.ts));
		return r.world_loaded ? 'World loaded, not saved yet' : 'No save since it started';
	}

	/** Whether the server runs and a sample from after instant says that it loaded its saved world. */
	function loadedSince(instant: string): boolean {
		const r = stats.latest;
		if (instance?.state !== 'running' || !r?.ts) return false;
		return r.world_loaded === true && Date.parse(r.ts) > Date.parse(instant);
	}

	function pct(n: number | null | undefined): string | null {
		return n === null || n === undefined ? null : `${n.toFixed(1)}%`;
	}
</script>

<div class="grid gap-4">
	<Problem error={failure} />

	{#if instance}
		{@const inst = instance}

		{#if parked}
			<!--
				`error` is a parking state and its only exit is a human's (`12 §2.4`). Acknowledging
				re-runs reconciliation rather than clearing a flag, so the copy promises what that
				actually does: the row lands on whatever Docker supports now.
			-->
			<Alert.Root variant="destructive">
				<TriangleAlert />
				<Alert.Title>This server needs a check</Alert.Title>
				<Alert.Description class="grid justify-items-start gap-3">
					<span>
						The last {lastJob ? jobLabel(lastJob.kind, lastJob.changes).toLowerCase() : 'operation'} failed,
						so Valmin parked this server and held its controls. Checking compares it with Docker and sets
						it back to stopped or running, whichever is true now.
					</span>
					{#if failedJob?.error}
						<span class="font-mono text-xs break-words">{failedJob.error}</span>
					{/if}
					{#if allowed.includes(actions.start)}
						<Button
							variant="outline"
							size="sm"
							disabled={busy}
							onclick={() =>
								run(async () => {
									await instances.acknowledge(inst.id);
									await load();
								})}
						>
							Check this server
						</Button>
					{/if}
				</Alert.Description>
			</Alert.Root>
		{/if}

		<WorldNotLoaded instance={inst} onchange={load} />

		{#if canConsole}
			<StartupDiagnosis instance={inst} {versions} onchange={load} />
		{/if}

		{#if versions?.last_rollback}
			<LastRollback
				instanceId={id}
				last={versions.last_rollback}
				worldLoaded={loadedSince(versions.last_rollback.finished_at)}
			/>
		{/if}

		<OperationNotice
			instance={inst}
			{operation}
			muted={parked}
			reason={parked ? undefined : failedJob?.error}
			onchange={load}
		/>

		<RestartNotice instance={inst} allowed={session.allowed(id)} />

		<MaintenanceNotice instanceId={inst.id} />

		<BackupScheduleNotice instance={inst} />

		<!-- On a test copy, the note that it is one and how it ends. -->
		{#if !installOutstanding(operation) && inst.test_of}
			<UpdateTestCard instance={inst} onchange={load} />
		{/if}

		{#if uncleanStop && !parked && operation?.state !== 'interrupted'}
			<!--
				A stop is clean only when the panel saw the anchored save-complete line (`12 §3.4`,
				`03 §3.2.1`). Not seeing it does not mean the world is damaged, only that nobody can
				say it is not.
			-->
			<Alert.Root variant="destructive">
				<TriangleAlert />
				<Alert.Title>The last stop was not confirmed</Alert.Title>
				<Alert.Description>
					The server exited without the panel seeing the world save finish. The world is probably
					intact, but this stop cannot be confirmed as clean.
				</Alert.Description>
			</Alert.Root>
		{/if}

		<div class="grid items-start gap-4 md:grid-cols-2">
			<ConnectionSummary instance={inst} />
			<Card.Root>
				<Card.Header>
					<Card.Title>Resources</Card.Title>
					<Card.Description>
						{#if inst.state === 'running'}
							Sampled every 2 seconds.
						{:else}
							CPU, memory, network and players show here while the server runs.
						{/if}
					</Card.Description>
				</Card.Header>
				<Card.Content class="grid gap-3">
					{#if !canStats}
						<p class="text-sm text-muted-foreground">Not available to you.</p>
					{:else}
						{#if inst.state === 'running'}
							<Sparkline
								samples={stats.samples}
								series={[{ key: 'cpu', label: 'CPU', color: primary, pick: (s) => s.cpu }]}
								label="CPU"
								value={pct(stats.latest?.cpu_pct)}
								max={100}
							/>
							<Sparkline
								samples={stats.samples}
								series={[{ key: 'mem', label: 'Memory', color: primary, pick: (s) => s.mem }]}
								label="Memory"
								value={bytes(stats.latest?.mem_bytes)}
							/>
							<Sparkline
								samples={stats.samples}
								series={[
									{
										key: 'rx',
										label: 'Received',
										color: 'var(--color-chart-rx)',
										pick: (s) => s.rx
									},
									{ key: 'tx', label: 'Sent', color: 'var(--color-chart-tx)', pick: (s) => s.tx }
								]}
								label="Network"
								value={traffic(stats.latest)}
							/>
							<!--
								Null reads as a muted dash, never 0: the daemon sends null when it cannot tell, and
								drawing that as an empty server is the failure the null exists to prevent (E7).
								No memory alarm either: the cache term has not been measured (`14 §4.3`).
							-->
							<div class="flex items-baseline justify-between">
								<span class="text-xs text-muted-foreground">Players</span>
								<span
									class={[
										'text-lg tabular-nums',
										stats.latest?.players == null ? 'text-muted-foreground' : 'font-semibold'
									]}>{stats.latest?.players ?? '—'}</span
								>
							</div>
							<div class="flex items-baseline justify-between">
								<span class="text-xs text-muted-foreground">Last saved</span>
								<span class={['text-sm', !stats.latest?.last_saved_at && 'text-muted-foreground']}
									>{lastSaved(stats.latest)}</span
								>
							</div>
						{/if}
						{#if disk}
							<div class="grid gap-1 border-t pt-3 first:border-t-0 first:pt-0">
								<div class="flex items-baseline justify-between">
									<span class="text-xs text-muted-foreground">Disk</span>
									<span class="text-lg font-semibold tabular-nums">{bytes(disk.total_bytes)}</span>
								</div>
								<!--
									Free space, next to footprint rather than instead of it. The server stops
									persisting the world below its own floor without crashing or logging an
									error, so this is the figure that moves before a world is lost and
									total_bytes is the one that does not (`03 §3.4`). `low` is the panel's
									decision, not this component's, so every surface agrees.
								-->
								<div class="flex items-baseline justify-between">
									<span class="text-xs text-muted-foreground">Free</span>
									<span
										class="text-sm font-medium tabular-nums {disk.low ? 'text-destructive' : ''}"
										>{bytes(disk.free_bytes)}</span
									>
								</div>
								{#if disk.low}
									<p class="text-xs text-destructive">
										Below {bytes(disk.alarm_bytes)} free. The server stops saving the world when the disk
										fills, and it does that silently — free space here before playing further.
										{#if session.allowedGlobally().includes(actions.panelSettings)}
											Older game versions take about 2 GB each: see
											<a class="underline" href={resolve('/admin/cache')}>Cache</a>.
										{/if}
									</p>
								{/if}
								<!--
									Split by category because only one of the three is unrecoverable (`02 §5`).
								-->
								<dl class="grid grid-cols-3 gap-2 text-xs text-muted-foreground">
									<div>
										<dt>world</dt>
										<dd class="tabular-nums">{bytes(disk.worlds_bytes)}</dd>
									</div>
									<div>
										<dt>server</dt>
										<dd class="tabular-nums">{bytes(disk.server_bytes)}</dd>
									</div>
									<div>
										<dt>backups</dt>
										<dd class="tabular-nums">{bytes(disk.backups_bytes)}</dd>
									</div>
								</dl>
							</div>
						{/if}
					{/if}
				</Card.Content>
			</Card.Root>
		</div>

		<!-- What runs now and what ran: the update and its test on a copy above the history. -->
		{#snippet updateTest()}
			<UpdateTestCard instance={inst} onchange={load} />
		{/snippet}
		<JobHistory
			instanceId={inst.id}
			jobs={history}
			fold={5}
			more={historyNext !== null}
			loadingMore={loadingOlder}
			onmore={loadOlder}
		>
			{#snippet actions()}
				{#if !installOutstanding(operation)}
					<UpdateNotice
						instance={inst}
						onchange={load}
						test={inst.test_of ? undefined : updateTest}
					/>
					{#if versions && gameBefore}
						<a
							class="justify-self-start text-sm underline"
							href="{resolve('/instances/[id]/setups', { id })}?{rollbackQuery(
								gameBefore.id,
								gameAlone
							)}"
							>Go back to {gameNameBeside(gameOf(gameBefore), {
								build: versions.current_game.build,
								version: versions.current_game.game_version
							})}</a
						>
					{/if}
				{/if}
			{/snippet}
		</JobHistory>

		<Card.Root id="console">
			<Card.Header>
				<Card.Title>Console</Card.Title>
			</Card.Header>
			<Card.Content class="grid gap-4">
				{#if canConsole}
					<ConsoleView
						buffer={consoleBuffer}
						commandChannel={capabilities?.command_channel ?? 'none'}
						commandPackage={capabilities?.packages.rcon}
						canSend={canSendCommands}
						running={inst.state === 'running'}
						downloadUrl={instances.logDownloadUrl(inst.id)}
					/>
				{:else}
					<p class="text-sm text-muted-foreground">Not available to you.</p>
				{/if}
			</Card.Content>
		</Card.Root>
	{:else if !failure}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{/if}
</div>
