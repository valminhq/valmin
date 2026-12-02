<script lang="ts">
	import type { ConfigValue } from '#lib/api/configs.js';
	import { valueText } from '#lib/config-files.js';

	/** Lists settings by field, each with its value before struck through and its value after. */
	let {
		fields,
		before,
		after,
		class: className
	}: {
		fields: string[];
		before: Record<string, ConfigValue>;
		after: Record<string, ConfigValue>;
		class: string;
	} = $props();
</script>

<ul class={className}>
	{#each fields as field (field)}
		<li class="grid gap-0.5">
			<span class="font-mono text-xs text-muted-foreground">{field}</span>
			<span class="flex flex-wrap items-baseline gap-2">
				<span class="text-muted-foreground line-through">{valueText(before[field])}</span>
				<span class="font-medium">{valueText(after[field])}</span>
			</span>
		</li>
	{/each}
</ul>
