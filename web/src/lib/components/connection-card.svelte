<script lang="ts">
	import * as Card from '#lib/components/ui/card/index.js';
	import { Separator } from '#lib/components/ui/separator/index.js';
	import SwitchRow from '#lib/components/switch-row.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/** Whether a new server is listed publicly and allows crossplay, with the combinations the
	 * daemon reports as untested when crossplay is on. */
	let {
		isPublic = $bindable(),
		crossplay = $bindable(),
		untested
	}: { isPublic: boolean; crossplay: boolean; untested: string[] } = $props();
</script>

<Card.Root>
	<Card.Header
		><Card.Title>Player connections</Card.Title><Card.Description
			>Choose how players find and join this server.</Card.Description
		></Card.Header
	>
	<Card.Content class="grid gap-4">
		<SwitchRow id="public" label="List publicly" bind:checked={isPublic}>
			<p class="text-sm text-muted-foreground">Show this server in the community browser.</p>
		</SwitchRow>

		<Separator />

		<SwitchRow id="crossplay" label="Crossplay" bind:checked={crossplay}>
			<p class="text-sm text-muted-foreground">
				Lets players on other platforms find and join this server.
			</p>
		</SwitchRow>

		<!-- The list comes from the daemon; the join code belongs to the server's own screens. -->
		{#if crossplay && untested.length > 0}
			<div class="grid gap-2 rounded-lg border border-dashed border-muted-foreground/30 p-3">
				<p class="flex items-center gap-2 text-sm font-medium">
					<TriangleAlert class="size-4" />
					Untested combinations
				</p>
				<p class="text-sm text-muted-foreground">
					Compatibility has not been tested for these combinations:
				</p>
				<ul class="list-inside list-disc text-sm text-muted-foreground">
					{#each untested as combination (combination)}
						<li>{combination}</li>
					{/each}
				</ul>
				<p class="text-sm text-muted-foreground">
					Turning this off and restarting undoes it; it does not change how worlds are saved.
				</p>
			</div>
		{/if}
	</Card.Content>
</Card.Root>
