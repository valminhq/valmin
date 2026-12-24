<script lang="ts">
	import PageHeader from '#lib/components/page-header.svelte';
	import * as Table from '#lib/components/ui/table/index.js';
	import { pageWide } from '#lib/layout.js';
	import {
		caches,
		leftovers,
		type CacheEntry,
		type CacheInventory,
		type CacheKind,
		type Leftover
	} from '#lib/api/admin.js';
	import {
		heldUntil,
		isOlderGame,
		itemName,
		keptFor,
		status,
		versionNames
	} from '#lib/cache-entries.js';
	import { formatInstant, formatBytes } from '#lib/format.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import EmptyState from '#lib/components/empty-state.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import OlderGames from '#lib/components/older-games.svelte';
	import Problem from '#lib/components/problem.svelte';
	import Eraser from '@lucide/svelte/icons/eraser';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	const KIND_LABELS: Record<CacheKind, string> = {
		mod_archive: 'Mod archives',
		game_build: 'Game builds',
		setup_blob: 'Saved setup files',
		partial_download: 'Unfinished downloads'
	};

	let inventory = $state<CacheInventory | null>(null);
	let unusedOnly = $state(true);
	let confirming = $state(false);
	let jobId = $state<string | null>(null);
	let running = $state(false);
	let failure = $state<unknown>(null);
	let deleted = $state<Leftover[]>([]);
	let removing = $state<Leftover | null>(null);
	let removeOpen = $state(false);

	const totalBytes = $derived(inventory?.summary.reduce((n, s) => n + s.size_bytes, 0) ?? 0);
	const reclaimableBytes = $derived(
		inventory?.summary.reduce((n, s) => n + s.reclaimable_bytes, 0) ?? 0
	);
	const anyPrunable = $derived(inventory?.items.some((e) => e.prunable) ?? false);
	const graceMinutes = $derived(Math.round((inventory?.grace_seconds ?? 3600) / 60));
	// What a prune would free first, then the largest of the rest.
	const rows = $derived(
		(inventory?.items ?? [])
			.filter((e) => !isOlderGame(e) && (!unusedOnly || !e.in_use))
			.sort((a, b) => b.reclaimable_bytes - a.reclaimable_bytes || b.size_bytes - a.size_bytes)
	);

	// Each half lands on its own, so a leftover scan that fails (Docker unreachable) still shows
	// the cache, and clears rows that may already be gone.
	async function load() {
		await Promise.all([
			caches.inventory().then((v) => (inventory = v)),
			leftovers.list().then(
				(v) => (deleted = v),
				(err: unknown) => {
					deleted = [];
					throw err;
				}
			)
		]).catch((err: unknown) => (failure = err));
	}

	/** What deleting a leftover removes: its data directory, naming the worlds and archives it
	 * holds. */
	function removedParts(l: Leftover): string {
		const worlds = l.worlds.length === 1 ? 'its world' : 'its worlds';
		const parts = [
			l.worlds.length > 0 ? `its data directory with ${worlds}` : 'its data directory'
		];
		if (l.backups > 0)
			parts.push(l.backups === 1 ? '1 backup archive' : `${l.backups} backup archives`);
		return parts.join(' and ');
	}

	/** The name to type back before a leftover goes: the server's, or its id when unrecorded. */
	function leftoverName(l: Leftover): string {
		return l.name || l.instance_id;
	}

	async function removeLeftover() {
		if (!removing) return;
		failure = null;
		try {
			await leftovers.remove(removing.instance_id);
		} catch (err) {
			failure = err;
		}
		void load();
	}

	$effect(() => {
		void load();
	});

	/** Reads the cache again, so the confirmation names what goes now, and opens it when anything does. */
	async function askToPrune() {
		failure = null;
		try {
			inventory = await caches.inventory();
			confirming = anyPrunable;
		} catch (err) {
			failure = err;
		}
	}

	function finished() {
		running = false;
		void load();
	}

	/** The game builds a prune now deletes, each with the saved versions that lose it. */
	const lostGames = $derived(
		(inventory?.items ?? [])
			.filter((e) => e.kind === 'game_build' && e.prunable)
			.map((e) => ({ build: e.name, game: itemName(e), versions: versionNames(e) }))
	);

	/** The game versions no server runs, listed on a card of their own, newest build first. */
	const olderGames = $derived(
		(inventory?.items ?? []).filter(isOlderGame).sort((a, b) => Number(b.name) - Number(a.name))
	);
	/** The older game the open confirmation is about. */
	let deletingGame = $state<CacheEntry | null>(null);
	let deleteGameOpen = $state(false);

	/** Reads the cache again, so the confirmation says who needs game now, and opens it if it can still go. */
	async function askToDeleteGame(game: CacheEntry) {
		failure = null;
		try {
			inventory = await caches.inventory();
			deletingGame = olderGames.find((e) => e.name === game.name && !heldUntil(e)) ?? null;
			deleteGameOpen = deletingGame !== null;
		} catch (err) {
			failure = err;
		}
	}

	/** Runs start, which answers with a prune job, and follows that job. */
	async function run(start: () => Promise<{ job_id: string }>) {
		failure = null;
		running = true;
		try {
			jobId = (await start()).job_id;
		} catch (err) {
			failure = err;
			running = false;
		}
	}
	const prune = () => run(() => caches.prune());
	const deleteGame = () => {
		const game = deletingGame;
		if (game) void run(() => caches.deleteBuilds([game.name]));
	};
</script>

<main class={pageWide}>
	<PageHeader title="Cache">
		Mod archives, game builds and saved setup files the panel keeps on disk, and what deleted
		servers left. Pruning removes what nothing keeps. Mods are usually downloaded again when they
		are needed; an old game version usually cannot be. What deleted servers left goes only when you
		delete it.
	</PageHeader>

	<Problem error={failure} />

	{#if inventory}
		<Card.Root>
			<Card.Header>
				<Card.Title>{formatBytes(totalBytes)} cached</Card.Title>
				<Card.Description>
					{#if reclaimableBytes > 0}
						Pruning now frees {formatBytes(reclaimableBytes)}.
					{:else if anyPrunable}
						Pruning now removes unused items, but frees no space: their bytes are shared with items
						still kept.
					{:else}
						Nothing to free: everything cached is used, kept, or was used in the last {graceMinutes} minutes.
					{/if}
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-4">
				<Table.Root>
					<Table.Header>
						<Table.Row>
							<Table.Head>What</Table.Head>
							<Table.Head class="text-right">Items</Table.Head>
							<Table.Head class="text-right">On disk</Table.Head>
							<Table.Head class="text-right">Pruning frees</Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each inventory.summary as s (s.kind)}
							<Table.Row>
								<Table.Cell>{KIND_LABELS[s.kind]}</Table.Cell>
								<Table.Cell class="text-right tabular-nums">{s.count}</Table.Cell>
								<Table.Cell class="text-right tabular-nums">{formatBytes(s.size_bytes)}</Table.Cell>
								<Table.Cell class="text-right tabular-nums"
									>{formatBytes(s.reclaimable_bytes)}</Table.Cell
								>
							</Table.Row>
						{/each}
					</Table.Body>
				</Table.Root>
				<p class="text-sm text-muted-foreground">
					Jobs on servers are refused while the prune runs, which takes seconds. Anything used in
					the last {graceMinutes} minutes is kept, so a server being created keeps its game build.
				</p>
				<Button
					class="justify-self-start"
					variant="destructive"
					onclick={askToPrune}
					disabled={running || !anyPrunable}
				>
					<Eraser /> Prune cache
				</Button>
				{#if jobId}
					<div class="rounded-lg border p-4">
						<JobProgress {jobId} onfinish={finished} />
					</div>
				{/if}
			</Card.Content>
		</Card.Root>

		{#if olderGames.length > 0}
			<OlderGames games={olderGames} busy={running} ondelete={askToDeleteGame} />
		{/if}

		<Card.Root>
			<Card.Header>
				<Card.Title>Cached items</Card.Title>
				<Card.Description>
					A game build is kept while a server runs it. A mod archive is kept while a server has the
					mod installed or a saved setup holds that version.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-4">
				<div class="flex items-center gap-3">
					<Switch id="cache-unused-only" bind:checked={unusedOnly} />
					<Label for="cache-unused-only">Only unused items</Label>
				</div>
				{#if rows.length === 0}
					<EmptyState>
						{#if unusedOnly}
							{olderGames.length > 0
								? 'Every other cached item is used.'
								: 'Every cached item is used or kept.'}
						{:else}
							{olderGames.length > 0 ? 'Nothing else is cached.' : 'The cache is empty.'}
						{/if}
					</EmptyState>
				{:else}
					<Table.Root>
						<Table.Header>
							<Table.Row>
								<Table.Head>Item</Table.Head>
								<Table.Head class="text-right">On disk</Table.Head>
								<Table.Head>Status</Table.Head>
							</Table.Row>
						</Table.Header>
						<Table.Body>
							{#each rows as e (`${e.kind}/${e.registry ?? ''}/${e.name}`)}
								<Table.Row class="align-top">
									<Table.Cell>
										<span class="font-medium break-all">{itemName(e)}</span>
										<span class="block text-xs text-muted-foreground">
											{KIND_LABELS[e.kind]}{e.registry ? `, ${e.registry}` : ''}
										</span>
									</Table.Cell>
									<Table.Cell class="text-right whitespace-nowrap tabular-nums">
										{formatBytes(e.size_bytes)}
									</Table.Cell>
									<Table.Cell class={e.prunable ? '' : 'text-muted-foreground'}>
										{status(e)}
									</Table.Cell>
								</Table.Row>
							{/each}
						</Table.Body>
					</Table.Root>
				{/if}
			</Card.Content>
		</Card.Root>
	{/if}

	{#if deleted.length > 0}
		<Card.Root>
			<Card.Header>
				<Card.Title>Deleted servers</Card.Title>
				<Card.Description>
					Worlds and backup archives kept when a server was deleted. Pruning never removes them;
					delete each one here once you no longer need it. Copies on a remote backup destination are
					not touched.
				</Card.Description>
			</Card.Header>
			<Card.Content>
				<Table.Root>
					<Table.Header>
						<Table.Row>
							<Table.Head>Server</Table.Head>
							<Table.Head>Worlds</Table.Head>
							<Table.Head class="text-right">Backups</Table.Head>
							<Table.Head class="text-right">On disk</Table.Head>
							<Table.Head><span class="sr-only">Actions</span></Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each deleted as l (l.instance_id)}
							<Table.Row class="align-top">
								<Table.Cell>
									<span class="font-medium break-all">{leftoverName(l)}</span>
									{#if l.deleted_at}
										<span class="block text-xs text-muted-foreground">
											Deleted {formatInstant(l.deleted_at)}
										</span>
									{/if}
								</Table.Cell>
								<Table.Cell>
									{l.worlds.length > 0 ? l.worlds.join(', ') : 'None'}
									{#if l.worlds_bytes > 0}
										<span class="block text-xs text-muted-foreground">
											{formatBytes(l.worlds_bytes)}
										</span>
									{/if}
								</Table.Cell>
								<Table.Cell class="text-right tabular-nums">
									{l.backups}
									{#if l.backups_bytes > 0}
										<span class="block text-xs text-muted-foreground">
											{formatBytes(l.backups_bytes)}
										</span>
									{/if}
								</Table.Cell>
								<Table.Cell class="text-right whitespace-nowrap tabular-nums">
									{formatBytes(l.size_bytes)}
								</Table.Cell>
								<Table.Cell class="text-right">
									<Button
										variant="outline"
										size="sm"
										aria-label="Delete what {leftoverName(l)} left"
										onclick={() => ((removing = l), (removeOpen = true))}
									>
										<Trash2 /> Delete
									</Button>
								</Table.Cell>
							</Table.Row>
						{/each}
					</Table.Body>
				</Table.Root>
			</Card.Content>
		</Card.Root>
	{/if}
</main>

<DestructiveConfirm
	bind:open={confirming}
	title="Prune the cache?"
	description={`This removes the mod archives, game builds and saved setup files nothing keeps, freeing ${formatBytes(reclaimableBytes)}. A mod version its registry no longer lists cannot be downloaded again.`}
	confirmLabel="Prune cache"
	onconfirm={prune}
>
	{#if lostGames.length > 0}
		<div class="grid gap-1 text-sm">
			<p class="font-medium">
				These game versions go too. Steam offers only the current ones, so an older one cannot be
				downloaded again:
			</p>
			<ul class="grid list-disc gap-1 pl-5">
				{#each lostGames as lost (lost.build)}
					<li class="wrap-anywhere">
						{lost.game}{#if lost.versions}<span class="text-muted-foreground"
								>, which these saved versions were made on: {lost.versions}</span
							>{/if}
					</li>
				{/each}
			</ul>
		</div>
	{/if}
</DestructiveConfirm>

{#if deletingGame}
	<DestructiveConfirm
		bind:open={deleteGameOpen}
		title="Delete {itemName(deletingGame)}?"
		description={`This frees ${formatBytes(deletingGame.size_bytes)}. Steam usually offers only the newest version, so an older one cannot be downloaded again.`}
		confirmLabel="Delete"
		onconfirm={deleteGame}
	>
		{#if keptFor(deletingGame)}
			<p class="text-sm wrap-anywhere">{keptFor(deletingGame)}.</p>
		{/if}
		{#if deletingGame.versions.length > 0}
			<p class="text-sm wrap-anywhere">
				These saved versions stay but lose their game: {versionNames(deletingGame)}.
			</p>
		{/if}
	</DestructiveConfirm>
{/if}

{#if removing}
	<DestructiveConfirm
		bind:open={removeOpen}
		name={leftoverName(removing)}
		title="Delete what {leftoverName(removing)} left?"
		description={`This removes ${removedParts(removing)} from disk for good, freeing ${formatBytes(removing.size_bytes)}. Copies on a remote backup destination are not touched.`}
		confirmLabel="Delete"
		onconfirm={removeLeftover}
	/>
{/if}
