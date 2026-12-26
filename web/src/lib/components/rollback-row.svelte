<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { RollbackNotice } from '#lib/api/setups.js';
	import { warningText } from '#lib/tone.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';

	let {
		label,
		checked = $bindable(false),
		locked = false,
		summary,
		notices = [],
		choice,
		details,
		children
	}: {
		/** The part of the server this row is about. */
		label: string;
		/** Whether the part goes back to the saved version. */
		checked?: boolean;
		/** Whether there is nothing to choose, which summary explains. The row then has no tick box. */
		locked?: boolean;
		/** What going back changes, or how the part stays. */
		summary: string;
		notices?: RollbackNotice[];
		/** What there is to choose beside the summary, which then leads up to it. */
		choice?: Snippet;
		/** What the arrow opens. */
		details?: Snippet;
		/** What else there is to choose about the part. */
		children?: Snippet;
	} = $props();

	const id = $props.id();
	let open = $state(false);
	const tones = {
		note: 'text-muted-foreground',
		confirm: warningText,
		block: 'text-destructive'
	} satisfies Record<RollbackNotice['level'], string>;
</script>

<!-- One part of a rollback: ticked goes back, unticked stays. Its consequences are always in view. -->
<div class="grid gap-2 px-3 py-2.5" role="group" aria-labelledby="{id}-label">
	<div class="flex items-start gap-3">
		<span class="flex h-5 w-4 shrink-0 items-center">
			{#if !locked}
				<input
					id="{id}-tick"
					type="checkbox"
					class="size-4 accent-primary"
					aria-describedby="{id}-summary"
					bind:checked
				/>
			{/if}
		</span>
		<div class="flex min-w-0 flex-1 flex-wrap gap-x-4 text-sm sm:flex-nowrap">
			<label
				id="{id}-label"
				for={locked ? undefined : `${id}-tick`}
				class="w-16 shrink-0 font-medium">{label}</label
			>
			<span id="{id}-summary" class={['wrap-anywhere', !checked && 'text-muted-foreground']}
				>{summary}</span
			>
			{#if choice}<div class="min-w-0 basis-full sm:-my-1.5 sm:flex-1">{@render choice()}</div>{/if}
		</div>
		{#if details}
			<Button
				variant="ghost"
				size="icon-sm"
				class="-my-1 shrink-0"
				aria-expanded={open}
				aria-controls={open ? `${id}-details` : undefined}
				aria-label="Details of {label}"
				onclick={() => (open = !open)}
			>
				<ChevronDown class={['transition-transform', open && 'rotate-180']} />
			</Button>
		{/if}
	</div>
	{#if notices.length > 0}
		<ul class="grid gap-1 pl-7 text-sm">
			{#each notices as notice (notice.text)}
				<li class={['wrap-anywhere', tones[notice.level]]}>{notice.text}</li>
			{/each}
		</ul>
	{/if}
	{#if children}<div class="pl-7">{@render children()}</div>{/if}
	{#if details && open}
		<div id="{id}-details" class="pl-7">{@render details()}</div>
	{/if}
</div>
