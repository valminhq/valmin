<script lang="ts">
	import { formatBytes } from '#lib/format.js';
	import { actions, instances, type Instance, type WorldOnDisk } from '#lib/api/instances.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { session } from '#lib/state/session.svelte.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import History from '@lucide/svelte/icons/history';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	let { instance, onchange }: { instance: Instance; onchange?: () => void } = $props();

	let worlds = $state<WorldOnDisk[]>([]);
	let loaded = $state(false);
	let picked = $state<WorldOnDisk | null>(null);
	let confirming = $state(false);
	let doomed = $state<WorldOnDisk | null>(null);
	let confirmingDelete = $state(false);
	let failure = $state<unknown>(null);
	/** The replace or delete job last started here, shown until another starts. */
	let jobId = $state<string | null>(null);
	let loadFailure = $state<unknown>(null);

	const allowed = $derived(session.allowed(instance.id));
	/** Replacing the live world is the same capability as importing one, because it is the
	 * same job. It needs the server stopped, which it does first for a member who may stop it. */
	const mayRestore = $derived(allowed.includes(actions.worldImport));
	const canStart = $derived(allowed.includes(actions.start));
	const stopsFirst = $derived(instance.state === 'running' && allowed.includes(actions.stop));
	const canRestore = $derived(mayRestore && (instance.state === 'stopped' || stopsFirst));
	let startAfter = $state(true);
	/** Whether the open replace dialog stops the server, fixed when it opens. */
	let pickedStops = $state(false);
	/** Deleting a world is the same capability as replacing one, on a stopped server only. */
	const canDelete = $derived(mayRestore && instance.state === 'stopped');

	/** True from a confirmed restore or delete until the list is read again, so neither can be
	 * sent twice. */
	let sending = $state(false);

	async function remove(world: WorldOnDisk) {
		if (sending) return;
		sending = true;
		failure = null;
		try {
			jobId = (await instances.deleteWorldOnDisk(instance.id, world.name)).job_id;
			await load(instance.id);
			onchange?.();
		} catch (err) {
			failure = err;
		} finally {
			sending = false;
		}
	}

	async function restore(world: WorldOnDisk) {
		if (sending) return;
		sending = true;
		failure = null;
		try {
			const around = pickedStops ? { stop: true, start: startAfter && canStart } : undefined;
			jobId = (await instances.restoreWorldOnDisk(instance.id, world.name, around)).job_id;
			await load(instance.id);
			onchange?.();
		} catch (err) {
			failure = err;
		} finally {
			sending = false;
		}
	}

	$effect(() => {
		void load(instance.id);
	});

	/** A listing that cannot be read is kept as a failure, never as an empty savedir: both the
	 * empty sentence and the missing-world alert below are claims about the disk that a
	 * transport error does not license. */
	async function load(id: string) {
		loadFailure = null;
		try {
			worlds = await instances.worlds(id);
		} catch (err) {
			worlds = [];
			loadFailure = err;
		} finally {
			loaded = true;
		}
	}

	const configured = $derived(worlds.find((w) => w.loaded));
	const savedWorlds = $derived(worlds.filter((w) => !w.game_backup));
	/** What a world's restore button says: loading another world, or restoring a game backup,
	 * stopping the server first when it runs. */
	function restoreLabel(world: WorldOnDisk): string {
		if (stopsFirst)
			return world.game_backup ? 'Stop and restore this backup' : 'Stop and load this one';
		return world.game_backup ? 'Restore' : 'Load this one instead';
	}

	/** Newest first, since the newest is the one usually wanted. */
	const gameBackups = $derived(
		worlds.filter((w) => w.game_backup).sort((a, b) => b.modified_at.localeCompare(a.modified_at))
	);
</script>

{#snippet row(world: WorldOnDisk)}
	<li class="flex flex-wrap items-baseline gap-x-2">
		{#if world.game_backup}
			<span class="text-xs">{formatInstant(world.modified_at)}</span>
			<span class="font-mono text-xs text-muted-foreground">{world.name}</span>
		{:else}
			<span class="font-mono text-xs">{world.name}</span>
		{/if}
		{#if world.loaded}
			<span class="text-xs text-muted-foreground">· loaded by this server</span>
		{/if}
		<span class="text-xs text-muted-foreground">
			· {formatBytes(world.bytes)}
			{#if !world.complete}· incomplete: its {world.db_bytes === null ? 'world data' : 'header'} is missing{/if}
		</span>
		<span class="ml-auto flex items-center gap-1">
			{#if canRestore && !world.loaded && world.complete}
				<Button
					variant="ghost"
					size="sm"
					class="h-6 px-2 text-xs"
					disabled={sending}
					aria-label="{restoreLabel(world)} ({world.name})"
					onclick={() => ((picked = world), (pickedStops = stopsFirst), (confirming = true))}
				>
					<History />
					{restoreLabel(world)}
				</Button>
			{/if}
			{#if canDelete}
				<Button
					variant="ghost"
					size="sm"
					class="h-6 px-2 text-xs hover:text-destructive focus-visible:text-destructive"
					disabled={sending}
					aria-label="Delete {world.name}"
					onclick={() => ((doomed = world), (confirmingDelete = true))}
				>
					<Trash2 />
					Delete
				</Button>
			{/if}
		</span>
	</li>
{/snippet}

<!--
	A backup verifies that the archive carries this server's world, and refuses otherwise
	(`02 §4.4` step 5). From the operator's side that refusal names two files that are not
	there and nothing about what is — so this says what the savedir actually holds, beside the
	catalogue where the refusal is read.
-->
{#if loaded}
	<div class="grid gap-2">
		<h3 class="text-sm font-medium">Worlds on disk</h3>
		{#if loadFailure}
			<Problem error={loadFailure} />
			<Button
				variant="outline"
				size="sm"
				class="justify-self-start"
				onclick={() => load(instance.id)}
			>
				Retry reading the save directory
			</Button>
		{:else if worlds.length === 0}
			<p class="text-sm text-muted-foreground">
				Nothing in this server’s save directory yet. A world appears here once the server has
				started and saved one, or once you import one.
			</p>
		{:else}
			<ul class="grid gap-1 text-sm">
				{#each savedWorlds as world (world.dir + '/' + world.name)}
					{@render row(world)}
				{/each}
			</ul>
			{#if gameBackups.length > 0}
				<h4 class="mt-2 text-xs font-medium text-muted-foreground">Game backups</h4>
				{#if mayRestore && !canRestore}
					<p class="text-xs text-muted-foreground">Stop the server to restore one of these.</p>
				{/if}
				<ul class="grid gap-1 text-sm">
					{#each gameBackups as world (world.dir + '/' + world.name)}
						{@render row(world)}
					{/each}
				</ul>
			{/if}
		{/if}

		<Problem error={failure} />
		{#if jobId}
			<div class="rounded-lg border p-4">
				<JobProgress
					{jobId}
					onfinish={() => {
						void load(instance.id);
						onchange?.();
					}}
					undo={allowed.includes(actions.backupsRestore)}
				/>
			</div>
		{/if}

		<!--
			The game keeps rolling saves beside the live world, and until now going back to one
			meant fetching it off the host and uploading it again. It is the same job an upload
			runs, so the world being replaced is archived first.
		-->
		{#if picked}
			{@const world = picked}
			<DestructiveConfirm
				bind:open={confirming}
				title="Replace this server's world?"
				description={`${pickedStops ? `Connected players are disconnected while ${instance.name} saves its world and stops. Then it` : instance.name} will load ${world.name} in place of its current ${instance.world_name}. The world it is replacing is backed up first, so this can be undone.`}
				confirmLabel={pickedStops ? 'Stop and replace the world' : 'Replace the world'}
				onconfirm={() => {
					confirming = false;
					void restore(world);
				}}
			>
				{#if pickedStops && canStart}
					<div class="flex items-center gap-2">
						<Switch id="world-restore-start" bind:checked={startAfter} />
						<Label for="world-restore-start" class="font-normal">
							Start the server again when done
						</Label>
					</div>
				{/if}
			</DestructiveConfirm>
		{/if}

		<!--
			Deleting the world a server loads is how it is reset: the next start generates a fresh
			one. The savedir is archived first, so the result offers Undo.
		-->
		{#if doomed}
			{@const world = doomed}
			<DestructiveConfirm
				bind:open={confirmingDelete}
				title={world.loaded ? "Reset this server's world?" : 'Delete this world?'}
				description={`${world.name} is removed from ${instance.name}'s save directory. Everything in the directory is backed up first, so this can be undone.${world.loaded ? ` ${instance.name} loads this world, so it will generate a new one the next time it starts.` : ''}`}
				confirmLabel={world.loaded ? 'Reset the world' : 'Delete the world'}
				onconfirm={() => {
					confirmingDelete = false;
					void remove(world);
				}}
			/>
		{/if}

		<!-- An empty save directory is a server that has not started yet, said above. -->
		{#if !loadFailure && worlds.length > 0 && !configured}
			<Alert.Root variant="destructive">
				<TriangleAlert />
				<Alert.Title>This server’s world is not here</Alert.Title>
				<Alert.Description>
					It is set to load <span class="font-mono">{instance.world_name}</span>, and no world by
					that name is in its save directory. Backups will refuse, because there is nothing to
					archive. Start the server so it creates one, or import a world under that name.
				</Alert.Description>
			</Alert.Root>
		{/if}
	</div>
{/if}
