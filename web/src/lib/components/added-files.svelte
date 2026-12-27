<script lang="ts">
	import type { AddedFilesGroup, UpdatePreview } from '#lib/api/instances.js';
	import { addedGroupLabel, addedSummary } from '#lib/added-files.js';

	// What a game update does with the files somebody added to the server: one line for what is kept
	// and one for what is removed, with the files folded away. Shows nothing when there are none.
	let { preview }: { preview: UpdatePreview } = $props();

	const kept = $derived(addedSummary(preview.kept));
	const removed = $derived(addedSummary(preview.removed));
</script>

{#snippet files(title: string, groups: AddedFilesGroup[])}
	{#if groups.length > 0}
		<p class="font-medium">{title}</p>
		<ul class="grid gap-1">
			{#each groups as group (`${group.kind} ${group.name}`)}
				<li>
					{addedGroupLabel(group)}
					<span class="block font-mono text-xs break-all text-muted-foreground">
						{group.files.join(', ')}{group.file_count > group.files.length ? ', …' : ''}
					</span>
				</li>
			{/each}
		</ul>
	{/if}
{/snippet}

{#if kept || removed || !preview.removed_known}
	<div class="grid gap-2 text-sm" data-testid="added-files">
		{#if kept}
			<p>Kept: {kept}.</p>
		{/if}
		{#if removed}
			<p class="text-destructive">Removed: {removed}. Copy them somewhere else first.</p>
		{/if}
		{#if !preview.removed_known}
			<p class="text-muted-foreground">
				Files you added outside the mods folder are removed. The panel cannot list them, because the
				build this server runs is no longer in the cache.
			</p>
		{/if}
		{#if kept || removed}
			<details>
				<summary class="cursor-pointer underline">Show files</summary>
				<div class="mt-2 grid max-h-60 gap-2 overflow-y-auto">
					{@render files('Kept', preview.kept)}
					{@render files('Removed', preview.removed)}
				</div>
			</details>
		{/if}
	</div>
{/if}
