<script lang="ts">
	import type { Snippet } from 'svelte';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';

	/** A labelled switch at the end of a row, with any hint under the label. */
	let {
		id,
		label,
		checked = $bindable(false),
		disabled = false,
		describedby = undefined,
		onCheckedChange = undefined,
		children = undefined
	}: {
		id: string;
		label: string;
		checked?: boolean;
		disabled?: boolean;
		describedby?: string;
		onCheckedChange?: (on: boolean) => void;
		children?: Snippet;
	} = $props();
</script>

<div class="flex items-center justify-between gap-4">
	{#if children}
		<div class="grid gap-1">
			<Label for={id}>{label}</Label>
			{@render children()}
		</div>
	{:else}
		<Label for={id}>{label}</Label>
	{/if}
	<Switch {id} {disabled} aria-describedby={describedby} bind:checked {onCheckedChange} />
</div>
