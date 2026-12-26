<script lang="ts">
	import type { LinkedWorldBackup } from '#lib/api/setups.js';
	import { backupAge } from '#lib/backup-points.js';
	import { formatBytes, formatInstant } from '#lib/format.js';
	import { restorable } from '#lib/rollback-form.js';
	import { warningText } from '#lib/tone.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';

	let {
		backups,
		game,
		value = $bindable('')
	}: {
		backups: LinkedWorldBackup[];
		/** The game the server has after the rollback, as a sentence names it. */
		game: string;
		/** The chosen backup, '' while none is. */
		value?: string;
	} = $props();

	const id = $props.id();
	/** How many are listed before "Show more". */
	const listed = 5;
	/** How much of the list is in view: the backup this opened with, the newest ones, or all. */
	let view = $state<'chosen' | 'newest' | 'all'>(value ? 'chosen' : 'newest');

	const shown = $derived(
		view === 'all'
			? backups
			: view === 'newest'
				? backups.slice(0, listed)
				: backups.filter((backup) => backup.id === value)
	);
	const chosen = $derived(backups.find((backup) => backup.id === value) ?? null);
</script>

<!-- The world backups a rollback can restore, newest first, and what choosing one loses. -->
<fieldset class="grid gap-1" data-testid="rollback-worlds">
	<legend class="sr-only">World backup to restore</legend>
	{#each shown as backup (backup.id)}
		<label class={['flex items-start gap-2 py-0.5 text-sm', !restorable(backup) && 'opacity-60']}>
			<input
				type="radio"
				name="{id}-world"
				value={backup.id}
				class="mt-1 accent-primary"
				disabled={!restorable(backup)}
				bind:group={value}
			/>
			<span class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
				<span
					>{formatInstant(backup.created_at)}
					<span class="text-muted-foreground">· {backupAge(backup.created_at, Date.now())}</span
					></span
				>
				<span class="text-xs text-muted-foreground"
					>{[
						backup.trigger?.replaceAll('_', ' '),
						backup.world_name,
						backup.size_bytes ? formatBytes(backup.size_bytes) : ''
					]
						.filter(Boolean)
						.join(' · ')}</span
				>
				{#if backup.linked}<Badge variant="outline">Saved with this version</Badge>{/if}
				{#if backup.mods_match === false}
					<Badge variant="secondary">Played with other mods</Badge>
				{/if}
				{#if !backup.consistent}<Badge variant="secondary">Best-effort</Badge>{/if}
				{#if backup.available === false}<Badge variant="destructive">Unavailable</Badge>{/if}
				{#if backup.fits_game === false}
					<span class={['basis-full text-xs', warningText]}
						>Saved by a newer game. {game || 'The game'} cannot read this world.</span
					>
				{/if}
			</span>
		</label>
	{/each}
	{#if view === 'chosen' && backups.length > 1}
		<Button
			variant="link"
			size="sm"
			class="h-auto justify-self-start p-0 underline"
			onclick={() => (view = backups.findIndex((b) => b.id === value) < listed ? 'newest' : 'all')}
			>Choose another backup</Button
		>
	{:else if backups.length > shown.length}
		<Button variant="ghost" size="sm" class="justify-self-start" onclick={() => (view = 'all')}
			>Show {backups.length - shown.length} more</Button
		>
	{/if}
	{#if chosen}
		<p class="text-sm" data-testid="rollback-world-loss">
			Play after {formatInstant(chosen.created_at)} is lost. The current world is backed up first.
		</p>
		{#if chosen.mods_match === false}
			<p class={['text-sm', warningText]} data-testid="rollback-world-mods-warning">
				This world was played with other mods than this version holds.
			</p>
		{/if}
	{/if}
</fieldset>
