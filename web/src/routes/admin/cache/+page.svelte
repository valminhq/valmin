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
	import { actions } from '#lib/api/instances.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { formatBytes } from '#lib/format.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import EmptyState from '#lib/components/empty-state.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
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

	// Rendered from allowed_actions, never from a role name. The daemon answers 404 to a caller
	// without it, so hiding the page's controls matches what the endpoint reports.
	const allowed = $derived(session.allowedGlobally().includes(actions.panelSettings));
	const totalBytes = $derived(inventory?.summary.reduce((n, s) => n + s.size_bytes, 0) ?? 0);
	const reclaimableBytes = $derived(
		inventory?.summary.reduce((n, s) => n + s.reclaimable_bytes, 0) ?? 0
	);
	const anyPrunable = $derived(inventory?.items.some((e) => e.prunable) ?? false);
	const graceMinutes = $derived(Math.round((inventory?.grace_seconds ?? 3600) / 60));
	// What a prune would free first, then the largest of the rest.
	const rows = $derived(
		(inventory?.items ?? [])
			.filter((e) => !unusedOnly || !e.in_use)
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
		if (allowed) void load();
	});

	async function prune() {
		failure = null;
		running = true;
		try {
			jobId = (await caches.prune()).job_id;
		} catch (err) {
			failure = err;
			running = false;
		}
	}

	function finished() {
		running = false;
		void load();
	}

	/** Who keeps an entry, or why an unused one is still here. */
	function status(e: CacheEntry): string {
		if (e.in_use) {
			const users = e.servers.map((s) => s.name);
			if (e.setups > 0) users.push(e.setups === 1 ? '1 saved setup' : `${e.setups} saved setups`);
			return `Used by ${users.join(', ')}`;
		}
		if (!e.prunable) {
			return `Recently used, can go after ${formatInstant(e.prunable_at ?? '')}`;
		}
		if (e.reclaimable_bytes > 0) return `Unused, frees ${formatBytes(e.reclaimable_bytes)}`;
		return 'Unused; its bytes are shared with another item and counted there';
	}
</script>

<main class={pageWide}>
	<PageHeader title="Cache">
		Mod archives, game builds and saved setup files the panel keeps on disk, and what deleted
		servers left. Pruning removes what no server and no saved setup uses; it is downloaded again if
		it is ever needed. What deleted servers left goes only when you delete it.
	</PageHeader>

	<Problem error={failure} />

	{#if allowed && inventory}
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
						Nothing to free: everything cached is in use or was used in the last {graceMinutes} minutes.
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
					onclick={() => (confirming = true)}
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

		<Card.Root>
			<Card.Header>
				<Card.Title>Cached items</Card.Title>
				<Card.Description>
					A game build is in use while a server runs it; a mod archive while a server has the mod
					installed or a saved setup holds that version.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-4">
				<div class="flex items-center gap-3">
					<Switch id="cache-unused-only" bind:checked={unusedOnly} />
					<Label for="cache-unused-only">Only unused items</Label>
				</div>
				{#if rows.length === 0}
					<EmptyState>
						{unusedOnly ? 'Every cached item is in use.' : 'The cache is empty.'}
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
										<span class="font-medium break-all">{e.name}</span>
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

	{#if allowed && deleted.length > 0}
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
	description={`This removes the mod archives, game builds and saved setup files nothing uses, freeing ${formatBytes(reclaimableBytes)}. A mod version its registry no longer lists cannot be downloaded again.`}
	confirmLabel="Prune cache"
	onconfirm={prune}
/>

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
