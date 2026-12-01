<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Instance } from '#lib/api/instances.js';
	import type { InstalledMod } from '#lib/api/mods.js';
	import { formatInstant } from '#lib/format.js';
	import { setups, type SavedSetup } from '#lib/api/setups.js';
	import { changeSummary } from '#lib/compare.js';
	import { latestCall } from '#lib/latest.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import SetupRollback from '#lib/components/setup-rollback.svelte';

	// What changed in a server's mods since the version saved before its last mod change, with an
	// Undo that rolls back to that version right here. That version is the newest one that is
	// automatic or holds other mods than installed, which stands in when an automatic one was not
	// saved because it matched it. Shows nothing when there is none or nothing changed since.
	let {
		instance,
		installed,
		busy = false,
		onchange
	}: {
		instance: Instance;
		installed: InstalledMod[];
		/** Whether another mod change the page runs blocks an undo. */
		busy?: boolean;
		/** Called once an undo has finished, so the page reads the mods again. */
		onchange?: () => void;
	} = $props();

	// The server's versions, newest first; null until read or when the read failed.
	let items = $state<SavedSetup[] | null>(null);
	/** The version an undo opened for; it stays open while the mods change under it. */
	let undoing = $state<SavedSetup | null>(null);
	/** Whether the undo's rollback is running, which holds the panel open. */
	let rolling = $state(false);
	const latest = latestCall();

	const instanceId = $derived(instance.id);
	// Reloads each time the installed list is read again, which every mod change does.
	$effect(() => {
		void installed;
		void load(instanceId);
	});

	/** Reads the versions of server id, newest first. */
	async function load(id: string) {
		const current = latest();
		try {
			const list = await setups.list(id);
			if (current()) items = list.items;
		} catch {
			if (current()) items = null;
		}
	}

	const newest = $derived(
		items?.find((setup) => setup.automatic || changeSummary(setup.mods, installed) !== '') ?? null
	);
	const since = $derived(newest ? changeSummary(newest.mods, installed) : '');
</script>

{#if newest && since}
	<div class="grid gap-0.5 text-sm" data-testid="last-mod-change">
		<p class="flex flex-wrap items-baseline gap-x-2">
			<span class="font-medium"
				>{newest.automatic ? 'Last mod change' : `Since ${newest.name}`}</span
			>
			<span class="text-muted-foreground"
				>{formatInstant(newest.created_at)}{newest.created_by
					? ` by ${newest.created_by}`
					: ''}</span
			>
			<Button
				variant="link"
				size="sm"
				class="h-auto p-0 font-medium underline"
				aria-expanded={undoing?.id === newest.id}
				disabled={rolling}
				onclick={() => (undoing = undoing?.id === newest.id ? null : newest)}>Undo</Button
			>
			<a
				class="text-muted-foreground underline"
				href="{resolve('/instances/[id]/setups', { id: instanceId })}?setup={encodeURIComponent(
					newest.id
				)}">Compare first</a
			>
		</p>
		<p class="break-words text-muted-foreground">{since}</p>
	</div>
{/if}
{#if undoing}
	<section
		class="grid gap-3 rounded-lg border p-4"
		aria-label="Undo the last mod change"
		data-testid="undo-mod-change"
	>
		<p class="text-sm">
			Roll back to <span class="font-medium">{undoing.name}</span>, saved {formatInstant(
				undoing.created_at
			)}.
		</p>
		{#key undoing.id}
			<SetupRollback
				{instance}
				setupId={undoing.id}
				{busy}
				bind:rolling
				onfinish={() => onchange?.()}
			/>
		{/key}
		<Button
			variant="ghost"
			size="sm"
			class="justify-self-start"
			disabled={rolling}
			onclick={() => (undoing = null)}>Close</Button
		>
	</section>
{/if}
