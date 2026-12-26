<script lang="ts">
	import type { SettingRow } from '#lib/compare.js';

	let {
		rows,
		a,
		b
	}: {
		/** The settings that differ. */
		rows: SettingRow[];
		/** What each side is called. */
		a: string;
		b: string;
	} = $props();
</script>

<!-- The settings two servers or saved versions differ in, side by side. -->
<div class="overflow-x-auto">
	<table class="w-full min-w-lg text-left text-sm">
		<thead class="text-xs text-muted-foreground">
			<tr>
				<th scope="col" class="py-2 pr-4 font-medium">Setting</th>
				<th scope="col" class="py-2 pr-4 font-medium">{a}</th>
				<th scope="col" class="py-2 font-medium">{b}</th>
			</tr>
		</thead>
		<tbody>
			{#each rows as row (row.key)}
				<tr class="border-t align-top">
					<th scope="row" class="py-2 pr-4 font-medium">{row.label}</th>
					<td class="py-2 pr-4 break-all">{row.a}</td>
					<td class="py-2 break-all">{row.b}</td>
				</tr>
			{/each}
		</tbody>
	</table>
</div>
