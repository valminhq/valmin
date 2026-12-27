<script lang="ts">
	import { modSides, sourceLabel } from '#lib/api/mods.js';
	import { modChanges, type ModState, type Row } from '#lib/compare.js';
	import { Badge } from '#lib/components/ui/badge/index.js';

	let {
		rows,
		a,
		b
	}: {
		/** The mods that differ. */
		rows: Row<ModState>[];
		/** What each side is called. */
		a: string;
		b: string;
	} = $props();
</script>

<!-- The mods two servers or saved versions differ in, side by side. -->
<div class="overflow-x-auto">
	<table class="w-full min-w-lg text-left text-sm">
		<thead class="text-xs text-muted-foreground">
			<tr>
				<th scope="col" class="py-2 pr-4 font-medium">Mod</th>
				<th scope="col" class="py-2 pr-4 font-medium">{a}</th>
				<th scope="col" class="py-2 pr-4 font-medium">{b}</th>
				<th scope="col" class="py-2 font-medium">Difference</th>
			</tr>
		</thead>
		<tbody>
			{#each rows as row (row.key)}
				<tr class="border-t align-top">
					<th scope="row" class="py-2 pr-4 font-medium break-all">{row.key}</th>
					<td class="py-2 pr-4">{@render modState(row.a)}</td>
					<td class="py-2 pr-4">{@render modState(row.b)}</td>
					<td class="py-2">
						<div class="flex flex-wrap gap-1">
							{#each modChanges(row, a, b) as change (change)}
								<Badge variant="outline">{change}</Badge>
							{/each}
						</div>
					</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>

{#snippet modState(mod: ModState | null)}
	{#if mod}
		<span class="inline-flex flex-wrap items-center gap-2">
			<span class="tabular-nums">{mod.version}</span>
			<span class="text-muted-foreground">{sourceLabel[mod.source] ?? mod.source}</span>
			{#if !mod.enabled}<Badge variant="secondary">disabled</Badge>{/if}
			{#if mod.locked}<Badge variant="secondary">locked</Badge>{/if}
			{#if mod.installed_as === 'dependency'}<Badge variant="outline">dependency</Badge>{/if}
			{#if mod.side && mod.side !== 'unknown'}
				<Badge variant="outline"
					>{modSides.find((side) => side.value === mod.side)?.label ?? mod.side}</Badge
				>
			{/if}
		</span>
	{:else}
		<span class="text-muted-foreground">Not installed</span>
	{/if}
{/snippet}
