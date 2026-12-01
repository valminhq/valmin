<!-- A full-width row under the row it belongs to, with no border between them. -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	let {
		colspan,
		class: className,
		children
	}: {
		/** How many columns the table has, so the row spans all of them. */
		colspan: number;
		class?: string;
		children: Snippet;
	} = $props();
</script>

<tr data-slot="table-detail" class={cn('border-t-0', className)}>
	<td {colspan} class="pt-0 pb-2">
		{@render children()}
	</td>
</tr>
