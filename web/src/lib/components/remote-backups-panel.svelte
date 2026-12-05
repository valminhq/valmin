<script lang="ts">
	import { formatInstant } from '#lib/format.js';
	import { backupAge } from '#lib/backup-points.js';
	import { resolve } from '$app/paths';
	import { remoteBackups, type RemoteCopy, type RemoteSummary } from '#lib/api/remote-backups.js';
	import { actions, type Instance } from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics, type ServerMessage } from '#lib/socket/messages.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import Problem from '#lib/components/problem.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import { reveal } from '#lib/reveal.js';

	// Off-host copies of this server's backups: where they stand, and retrying or cancelling one.
	// How many are kept and whether new backups upload is set in Settings.
	let {
		instance,
		refreshKey = 0,
		summary = $bindable(null)
	}: {
		instance: Instance;
		refreshKey?: number;
		/** What the daemon last said about off-host copies, for the parent to read. */
		summary?: RemoteSummary | null;
	} = $props();
	const allowed = $derived(session.allowed(instance.id));
	const canList = $derived(allowed.includes(actions.backupsList));
	const canUpload = $derived(allowed.includes(actions.backupsCreate));
	const canAdmin = $derived(session.allowedGlobally().includes(actions.panelSettings));
	const inFlight = new Set<RemoteCopy['status']>(['pending', 'retry_wait', 'uploading']);
	let copies = $state<RemoteCopy[]>([]);
	/** How many listed copies are on the current destination rather than an earlier one. */
	const current = $derived(
		copies.filter((copy) => copy.destination_id === summary?.destination_id).length
	);
	let cursor = $state<string | null>(null);
	/** The first copy of the last older page loaded, scrolled into view when it lands. */
	let firstOlder = $state<string | null>(null);
	let failure = $state<unknown>(null);
	let loading = $state(true);
	let busy = $state<string | null>(null);
	// Re-read on each state message of the server and on a timer: every 5 s while a copy is
	// waiting or uploading, otherwise every minute.
	$effect(() => {
		const id = instance.id;
		void refreshKey;
		if (!canList) {
			firstOlder = null;
			return;
		}
		let disposed = false;
		let fetching = false;
		let readAt = 0;
		async function refresh() {
			if (fetching) return;
			fetching = true;
			readAt = Date.now();
			try {
				const page = await remoteBackups.list(id);
				if (disposed) return;
				summary = page.summary;
				const freshIds = new Set(page.items.map((copy) => copy.id));
				const older = copies.filter((copy) => !freshIds.has(copy.id));
				copies = [...page.items, ...older];
				if (older.length === 0) cursor = page.next_cursor;
				failure = null;
			} catch (err) {
				if (!disposed) failure = err;
			} finally {
				fetching = false;
				if (!disposed) loading = false;
			}
		}
		void refresh();
		const off = socket.subscribe(topics.state(id), (m: ServerMessage) => {
			if (m.type === 'state') void refresh();
		});
		const unhook = socket.onConnected(() => void refresh());
		const timer = setInterval(() => {
			if (document.hidden) return;
			if (copies.some((copy) => inFlight.has(copy.status)) || Date.now() - readAt >= 60_000) {
				void refresh();
			}
		}, 5000);
		return () => {
			disposed = true;
			off();
			unhook();
			clearInterval(timer);
		};
	});
	async function change(copy: RemoteCopy, operation: 'retry' | 'cancel') {
		busy = copy.id;
		try {
			await remoteBackups[operation](instance.id, copy.id);
			const page = await remoteBackups.list(instance.id);
			copies = page.items;
			firstOlder = null;
			cursor = page.next_cursor;
			summary = page.summary;
			failure = null;
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}
	async function more() {
		if (!cursor) return;
		busy = 'more';
		try {
			const page = await remoteBackups.list(instance.id, cursor);
			const ids = new Set(copies.map((copy) => copy.id));
			const added = page.items.filter((copy) => !ids.has(copy.id));
			copies = [...copies, ...added];
			firstOlder = added[0]?.id ?? null;
			cursor = page.next_cursor;
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}
	const when = (value: string | null | undefined) => (value ? formatInstant(value) : 'Never');
	/** How a copy is named in its row, and in the names of its row's buttons. */
	const copyName = (copy: RemoteCopy) => `${copy.world_name} · ${when(copy.archive_created_at)}`;
	/** The clock the archive age reads, moved on each minute so the age stays current. */
	let now = $state(Date.now());
	$effect(() => {
		const timer = setInterval(() => (now = Date.now()), 60_000);
		return () => clearInterval(timer);
	});
	const pending = (copy: RemoteCopy) =>
		['pending', 'uploading', 'retry_wait'].includes(copy.status);
</script>

{#if canList}
	<Card.Root>
		<Card.Header
			><Card.Title>Remote backups</Card.Title><Card.Description
				>Remote copies survive loss of this host. Local and remote retention are independent.</Card.Description
			></Card.Header
		>
		<Card.Content class="grid gap-5">
			<Problem error={failure} />
			{#if loading}<p class="text-sm text-muted-foreground">Loading remote copies…</p>{/if}
			{#if summary}
				{#if !summary.destination_id}
					<p class="text-sm">
						Remote storage is not configured. {#if canAdmin}<a
								class="underline"
								href={resolve('admin/remote-backups')}>Configure destination</a
							>
						{:else}
							Ask an administrator to configure it.
						{/if}
					</p>
				{:else}
					{#if current > 0}
						<div class="grid gap-2 text-sm sm:grid-cols-2">
							<p>Last successful copy: {when(summary.last_success_at)}</p>
							<p>
								Last copied archive: {when(summary.last_archive_at)}{#if summary.last_archive_at}
									· {backupAge(summary.last_archive_at, now)}{/if}
							</p>
							<p>Latest consistent remote backup: {when(summary.last_consistent_archive_at)}</p>
							<p>{summary.pending} pending · {summary.failed} failed</p>
						</div>
					{/if}
					{#if !summary.enabled}
						<p class="text-sm">
							Remote storage is disabled. Pending uploads expire after 24 hours.
						</p>
					{:else if current === 0}
						<p class="text-sm text-muted-foreground">
							No remote copies yet. Use Upload now beside a local backup.
						</p>
					{/if}
				{/if}
			{/if}
			{#if copies.length > 0}
				<ul class="grid gap-3 md:max-h-[36rem] md:overflow-y-auto">
					{#each copies as copy (copy.id)}
						<li
							{@attach copy.id === firstOlder ? reveal : null}
							class="grid gap-2 rounded-lg border p-3 text-sm sm:grid-cols-[1fr_auto]"
						>
							<div class="grid gap-1">
								<p class="font-medium">{copyName(copy)}</p>
								<p>
									{copy.consistent ? 'Consistent' : 'Best-effort'} · {copy.status.replaceAll(
										'_',
										' '
									)} · {copy.attempts} attempts
								</p>
								{#if summary?.destination_id && copy.destination_id !== summary.destination_id}<p
										class="text-xs text-muted-foreground"
									>
										Previous destination
									</p>{/if}
								<p class="text-xs text-muted-foreground">
									{copy.source_available
										? 'Local archive available'
										: 'Local archive no longer available'}
								</p>
								{#if copy.status === 'retry_wait'}<p>
										Next retry: {when(copy.next_attempt_at)}
									</p>{/if}
								{#if copy.last_error}<p class="text-destructive">{copy.last_error}</p>{/if}
								{#if copy.cleanup_pending}<p>Remote cleanup pending. {copy.cleanup_error}</p>{/if}
								{#if copy.job_id && copy.status === 'uploading'}<JobProgress
										jobId={copy.job_id}
									/>{/if}
								{#if copy.job_id}<p class="text-xs text-muted-foreground">
										Attempt job: {copy.job_id}
									</p>{/if}
							</div>
							{#if canUpload}
								<div class="flex items-start gap-2">
									{#if pending(copy)}<Button
											variant="outline"
											size="sm"
											disabled={busy !== null}
											aria-label="Cancel upload of {copyName(copy)}"
											onclick={() => change(copy, 'cancel')}>Cancel upload</Button
										>
									{:else if ['failed', 'cancelled'].includes(copy.status) && copy.source_available}
										<Button
											variant="outline"
											size="sm"
											disabled={busy !== null ||
												!summary?.enabled ||
												copy.destination_id !== summary.destination_id}
											aria-label="Retry upload of {copyName(copy)}"
											onclick={() => change(copy, 'retry')}>Retry upload</Button
										>
									{/if}
								</div>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
			{#if cursor}<Button
					variant="outline"
					class="justify-self-start"
					disabled={busy !== null}
					onclick={more}>Load older remote copies</Button
				>{/if}
			<p class="text-xs text-muted-foreground">
				To recover on another host, download the archive and manifest, verify SHA-256, extract the
				archive, then use world import.
			</p>
		</Card.Content>
	</Card.Root>
{/if}
