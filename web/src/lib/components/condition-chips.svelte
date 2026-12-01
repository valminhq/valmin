<script lang="ts">
	import type { InboxItem } from '#lib/api/inbox.js';
	import { CONDITION_LABEL, ROUTINE } from '#lib/conditions.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Info from '@lucide/svelte/icons/info';

	// Already filtered and ordered by chipsFor: this renders, it does not decide.
	let {
		items,
		open = $bindable(false),
		controls
	}: {
		items: InboxItem[];
		/** Whether the explanation, rendered by ConditionDetails elsewhere, is shown. */
		open?: boolean;
		/** The id of the element holding that explanation. */
		controls: string;
	} = $props();
</script>

<!--
	The chips are one toggle for the explanation rather than bare badges: what each one means,
	its numbers and its age need room the chip's cell does not have, so the page shows them
	inside the server's card. One tab stop per server, not one per chip.
-->
{#if items.length > 0}
	<button
		type="button"
		class="flex cursor-pointer flex-wrap items-center gap-2 rounded-md text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring sm:flex-nowrap"
		aria-expanded={open}
		aria-controls={controls}
		onclick={() => (open = !open)}
	>
		{#each items as item (item.kind)}
			<Badge
				variant={item.severity === 'critical'
					? 'destructive'
					: ROUTINE.includes(item.kind)
						? 'outline'
						: 'warning-outline'}
			>
				{#if item.severity === 'critical'}
					<TriangleAlert aria-hidden="true" />
				{/if}
				{CONDITION_LABEL[item.kind]}
			</Badge>
		{/each}
		<Info class="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
		<span class="sr-only">{items.length === 1 ? 'What this means' : 'What these mean'}</span>
	</button>
{/if}
