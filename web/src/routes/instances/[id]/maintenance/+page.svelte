<script lang="ts">
	import PageHeader from '#lib/components/page-header.svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { LiveInstance } from '#lib/state/live-instance.svelte.js';
	import ScheduledRuns from '#lib/components/scheduled-runs.svelte';
	import SchedulesEditor from '#lib/components/schedules-editor.svelte';
	import Problem from '#lib/components/problem.svelte';
	import WorldToolsPanel from '#lib/components/world-tools-panel.svelte';

	const id = $derived(page.params.id ?? '');

	const live = new LiveInstance();
	$effect(() => live.open(id));
</script>

<div class="grid gap-6">
	<PageHeader title="Maintenance" level={2}>
		Scheduled backups, restarts and game updates, runs that did not complete, and world tools.
		Auto-stop, the watchdog and the game version are in
		<a class="underline" href={resolve('/instances/[id]/settings#power', { id })}>Settings</a>.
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
		<div class="grid items-start gap-6 lg:grid-cols-2">
			<SchedulesEditor instance={live.instance} />
			<div class="grid gap-6">
				<ScheduledRuns instanceId={live.instance.id} />
				<WorldToolsPanel instance={live.instance} onchange={() => void live.load(id)} />
			</div>
		</div>
	{/if}
</div>
