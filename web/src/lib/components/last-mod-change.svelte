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
	// Undo that rolls back to that version right here. That version is the newest one that holds
	// other mods than installed, whoever saved it; newer ones may hold other config files. Shows
	// nothing when there is none.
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
	/** The version an undo opened for, and whether it was the newest then; it stays open while the
	 * mods change under it. */
	let undoing = $state<{ setup: SavedSetup; isNewest: boolean } | null>(null);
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

	const versions = $derived(items ?? []);
	const before = $derived(
		versions.find((setup) => changeSummary(setup.mods, installed) !== '') ?? null
	);
	/** The versions saved after it, which all hold the installed mods. */
	const newer = $derived(before ? versions.slice(0, versions.indexOf(before)) : []);
	const configsChanged = $derived(
		newer.some((setup) => setup.configs_digest !== before?.configs_digest)
	);
	const since = $derived(before ? changeSummary(before.mods, installed, configsChanged) : '');

	/** Opens the undo to setup, or closes it when it is open. */
	function toggle(setup: SavedSetup) {
		undoing = undoing?.setup.id === setup.id ? null : { setup, isNewest: newer.length === 0 };
	}
</script>

{#if before}
	<div class="grid gap-0.5 text-sm" data-testid="last-mod-change">
		<p class="flex flex-wrap items-baseline gap-x-2">
			<span class="font-medium"
				>{before.automatic ? 'Last mod change' : `Since ${before.name}`}</span
			>
			<span class="text-muted-foreground"
				>{formatInstant(before.created_at)}{before.created_by
					? ` by ${before.created_by}`
					: ''}</span
			>
			<Button
				variant="link"
				size="sm"
				class="h-auto p-0 font-medium underline"
				aria-expanded={undoing?.setup.id === before.id}
				disabled={rolling}
				onclick={() => toggle(before)}>Undo</Button
			>
			<a
				class="text-muted-foreground underline"
				href="{resolve('/instances/[id]/setups', { id: instanceId })}?setup={encodeURIComponent(
					before.id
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
			Roll back to <span class="font-medium">{undoing.setup.name}</span>, saved {formatInstant(
				undoing.setup.created_at
			)}.
		</p>
		{#key undoing.setup.id}
			<SetupRollback
				{instance}
				setupId={undoing.setup.id}
				restoreSettings={undoing.isNewest}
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
