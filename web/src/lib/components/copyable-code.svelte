<script lang="ts">
	import CopyButton from '#lib/components/copy-button.svelte';

	/**
	 * A value shown as code with a copy button beside it. A long value wraps anywhere, a join code
	 * is set bold and spaced, and a plain value is neither.
	 */
	let {
		value,
		look,
		ariaLabel = undefined
	}: { value: string; look: 'wrap' | 'code' | 'plain'; ariaLabel?: string } = $props();

	const looks = {
		wrap: 'rounded-md bg-muted px-2 py-0.5 font-mono text-sm break-all select-all',
		code: 'rounded-md bg-muted px-2 py-0.5 font-mono text-sm font-semibold tracking-wider select-all',
		plain: 'rounded-md bg-muted px-2 py-0.5 font-mono text-sm select-all'
	} as const satisfies Record<typeof look, string>;
</script>

<code class={looks[look]}>{value}</code>
<CopyButton {value} {ariaLabel} variant="ghost" size="sm" />
