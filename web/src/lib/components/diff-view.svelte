<script lang="ts">
	import type { DiffLine } from '#lib/diff.js';
	import { addedLine } from '#lib/tone.js';

	/** A line diff as `hunks()` groups it, with the old and new line numbers beside each line. */
	let { groups }: { groups: DiffLine[][] } = $props();
</script>

<!-- Sized by its container, never by its longest line: on a phone the lines scroll inside it,
     and the inner block gives every row the width of the longest one. -->
<div class="max-h-96 overflow-auto rounded-md border font-mono text-xs contain-inline-size">
	<div class="w-max min-w-full sm:w-auto">
		{#each groups as group, i (i)}
			{#if i > 0}
				<div class="border-y bg-muted px-3 py-1 text-muted-foreground">⋯</div>
			{/if}
			{#each group as line (`${line.before}:${line.after}`)}
				<div
					class="flex gap-3 px-3 py-0.5 {line.kind === 'added'
						? addedLine
						: line.kind === 'removed'
							? 'bg-destructive/10'
							: ''}"
				>
					<span class="w-10 shrink-0 text-right text-muted-foreground tabular-nums select-none">
						{line.before || ''}
					</span>
					<span class="w-10 shrink-0 text-right text-muted-foreground tabular-nums select-none">
						{line.after || ''}
					</span>
					<span class="w-3 shrink-0 select-none">
						{line.kind === 'added' ? '+' : line.kind === 'removed' ? '−' : ''}
					</span>
					<span class="whitespace-pre sm:break-all sm:whitespace-pre-wrap">{line.text}</span>
				</div>
			{/each}
		{/each}
	</div>
</div>
