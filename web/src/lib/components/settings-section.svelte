<script lang="ts">
	import type { Snippet } from 'svelte';
	import * as Card from '#lib/components/ui/card/index.js';

	/** One titled card of the settings page, with the section id its contents list links to. */
	let {
		id,
		title,
		description,
		class: className,
		testid = undefined,
		children
	}: {
		id: string;
		title: string;
		description: string;
		class: string;
		testid?: string;
		children: Snippet;
	} = $props();
</script>

<Card.Root {id} class="scroll-mt-16 lg:scroll-mt-6">
	<Card.Header>
		<Card.Title>{title}</Card.Title>
		<Card.Description>{description}</Card.Description>
	</Card.Header>
	<Card.Content class={className} data-testid={testid}>
		{@render children()}
	</Card.Content>
</Card.Root>
