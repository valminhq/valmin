<script lang="ts">
	import { instances } from '#lib/api/instances.js';
	import { inZone, kindLabel, viewerZone } from '#lib/api/schedules.js';
	import type { Job } from '#lib/api/types.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import Problem from '#lib/components/problem.svelte';

	let { instanceId }: { instanceId: string } = $props();

	const recent = 50;
	const viewer = $derived(viewerZone());

	let runs = $state<Job[]>([]);
	let loading = $state(true);
	let failure = $state<unknown>(null);

	const missed = $derived(runs.filter((j) => j.status === 'failed' || j.status === 'cancelled'));
	// Runs of one kind that ended the same way for the same reason, as one row: the newest run,
	// how many there were, and the earliest time among them. Newest group first.
	const groups = $derived.by(() => {
		const byReason: Record<string, { run: Job; count: number; since: string }> = {};
		for (const run of missed) {
			const key = [run.kind, outcome(run).text, run.error ?? ''].join('\u0000');
			const at = run.finished_at ?? run.created_at;
			const group = byReason[key];
			if (group) {
				group.count++;
				if (at < group.since) group.since = at;
			} else byReason[key] = { run, count: 1, since: at };
		}
		return Object.values(byReason);
	});

	$effect(() => {
		const id = instanceId;
		const visible = () => {
			if (!document.hidden) void load(id);
		};
		const unhook = socket.onConnected(() => void load(id));
		const tick = setInterval(visible, 60_000);
		document.addEventListener('visibilitychange', visible);
		void load(id);
		return () => {
			unhook();
			clearInterval(tick);
			document.removeEventListener('visibilitychange', visible);
		};
	});

	/** Reads the latest scheduled runs of this instance, newest first. A reply for an instance
	 * no longer shown is dropped. */
	async function load(id: string) {
		try {
			const rows = await instances.jobs(id, recent, true);
			if (id !== instanceId) return;
			runs = rows;
			failure = null;
		} catch (err) {
			if (id === instanceId) failure = err;
		} finally {
			if (id === instanceId) loading = false;
		}
	}

	/** A cancelled run carrying an error code was skipped by the clock; without one, a person
	 * or a daemon shutdown cancelled it. */
	function outcome(j: Job): { text: string; variant: 'destructive' | 'secondary' | 'outline' } {
		if (j.status === 'failed') return { text: 'Failed', variant: 'destructive' };
		if (j.error_code) return { text: 'Skipped', variant: 'secondary' };
		return { text: 'Cancelled', variant: 'outline' };
	}
</script>

<Card.Root>
	<Card.Header>
		<Card.Title>Skipped and failed runs</Card.Title>
		<Card.Description>
			Scheduled runs that did not complete, newest first. Times are shown in {viewer}.
		</Card.Description>
	</Card.Header>
	<Card.Content class="grid gap-4">
		<Problem error={failure} />
		{#if loading}
			<p class="text-sm text-muted-foreground">Loading…</p>
		{:else if !failure && missed.length === 0}
			<p class="text-sm text-muted-foreground">
				No skipped or failed runs among the last {recent} scheduled runs.
			</p>
		{:else}
			<ul class="max-h-72 divide-y overflow-y-auto rounded-lg border">
				{#each groups as { run, count, since } (run.job_id)}
					{@const result = outcome(run)}
					{@const at = run.finished_at ?? run.created_at}
					<li class="grid gap-0.5 px-3 py-1.5 text-sm">
						<div class="flex flex-wrap items-center gap-x-2">
							<span class="font-medium">{kindLabel(run.kind)}</span>
							<Badge variant={result.variant}>{result.text}</Badge>
							{#if count > 1}
								<span class="text-muted-foreground">{count}× since {inZone(since, viewer)}</span>
							{/if}
							<span class="ml-auto text-muted-foreground">{inZone(at, viewer)} {viewer}</span>
						</div>
						{#if run.error}<p class="text-xs text-muted-foreground">{run.error}</p>{/if}
					</li>
				{/each}
			</ul>
		{/if}
	</Card.Content>
</Card.Root>
