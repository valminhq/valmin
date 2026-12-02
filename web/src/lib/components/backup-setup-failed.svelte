<script lang="ts">
	import { resolve } from '$app/paths';
	import { Button } from '#lib/components/ui/button/index.js';
	import Problem from '#lib/components/problem.svelte';

	/** Says a new server's daily backup could not be added, with a link to the server when given. */
	let { failure, serverId, name }: { failure: unknown; serverId: string | null; name: string } =
		$props();
</script>

<div class="grid gap-2 border-t pt-4" data-testid="backup-failed">
	<p class="text-sm font-medium">Daily backup</p>
	<p class="text-sm text-muted-foreground">
		The daily backup could not be added. Add it under Maintenance.
	</p>
	<Problem error={failure} />
	{#if serverId}
		<Button
			variant="outline"
			size="sm"
			class="justify-self-start"
			href={resolve('/instances/[id]', { id: serverId })}
		>
			Go to {name}
		</Button>
	{/if}
</div>
