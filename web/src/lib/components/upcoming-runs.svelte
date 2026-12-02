<script lang="ts">
	import { kindLabel } from '#lib/api/schedules.js';
	import { inZone } from '#lib/format.js';
	import type { upcomingRuns } from '#lib/schedule-form.js';

	/** The next runs of this server's schedules, a held one first, in the viewer's zone. */
	let { upcoming, viewer }: { upcoming: ReturnType<typeof upcomingRuns>; viewer: string } =
		$props();
</script>

<section class="grid gap-2" aria-labelledby="upcoming-runs">
	<h3 id="upcoming-runs" class="text-sm font-medium">Upcoming runs</h3>
	<ul class="grid gap-2">
		{#each upcoming as run (`${run.s.id} ${run.at} ${run.held}`)}
			<li class="grid gap-0.5 rounded-lg border px-3 py-2 text-sm">
				<span class="font-medium">{kindLabel(run.s.kind)}</span>
				{#if run.held}
					<span>
						Waiting for players to leave. Runs at {inZone(run.at, viewer)}
						{viewer} at the latest.
					</span>
				{:else}
					<span>{inZone(run.at, viewer)} {viewer}</span>
				{/if}
				{#if run.later.length > 0}
					<span class="text-muted-foreground">
						Then {run.later.map((t) => inZone(t, viewer)).join(', ')}
					</span>
				{/if}
			</li>
		{/each}
	</ul>
</section>
