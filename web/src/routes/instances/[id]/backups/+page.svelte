<script lang="ts">
	import PageHeader from '#lib/components/page-header.svelte';
	import { page } from '$app/state';
	import { LiveInstance } from '#lib/state/live-instance.svelte.js';
	import BackupsPanel from '#lib/components/backups-panel.svelte';
	import Problem from '#lib/components/problem.svelte';

	const id = $derived(page.params.id ?? '');

	const live = new LiveInstance();
	$effect(() => live.open(id));
</script>

<div class="grid gap-6">
	<PageHeader title="Backups" level={2}>
		World backups of this server: take one, restore one, or bring in a world.
	</PageHeader>

	<Problem error={live.failure} />

	{#if live.loading}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else if !live.instance}
		<!-- A failed read is explained by the problem above. -->
		{#if !live.failure}
			<p class="text-sm text-muted-foreground">This server is not here.</p>
		{/if}
	{:else}
		<BackupsPanel instance={live.instance} onchange={() => live.load(id)} />
	{/if}
</div>
