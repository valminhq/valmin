<script lang="ts">
	import type { Snippet } from 'svelte';
	import { formatInstant } from '#lib/format.js';
	import { resolve } from '$app/paths';
	import { actions } from '#lib/api/instances.js';
	import type { JobEntry } from '#lib/api/types.js';
	import { outcomeLabel, outcomeVariant } from '#lib/audit.js';
	import { ago, jobDuration, jobLabel, jobOutcome } from '#lib/job-history.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import JobDetail from '#lib/components/job-detail.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	let {
		instanceId,
		jobs,
		more = false,
		loadingMore = false,
		onmore,
		fold,
		empty = 'Nothing has run yet.',
		actions: offered
	}: {
		instanceId: string;
		/** Newest first. */
		jobs: JobEntry[];
		/** Whether older operations are left to fetch. */
		more?: boolean;
		loadingMore?: boolean;
		onmore?: () => void;
		/** Show only this many until the list is opened; all of them when unset. */
		fold?: number;
		/** What the card says when there are no jobs. */
		empty?: string;
		/** What can be run now, shown above the list. */
		actions?: Snippet;
	} = $props();

	const canAudit = $derived(session.allowedGlobally().includes(actions.auditRead));
	let unfolded = $state(false);
	const shown = $derived(fold && !unfolded ? jobs.slice(0, fold) : jobs);
	const folded = $derived(shown.length < jobs.length);
	const auditHref = $derived(resolve(`admin/audit?instance_id=${encodeURIComponent(instanceId)}`));
</script>

<Card.Root>
	<Card.Header>
		<Card.Title>Operations</Card.Title>
		<Card.Description>
			{jobs.length ? 'Newest first. Open one for its details.' : empty}
		</Card.Description>
	</Card.Header>
	<Card.Content class="grid gap-3">
		{#if offered}
			<!-- What is offered may turn out to be nothing, or a row without anything in it. -->
			<div class="hidden gap-4 border-b pb-4 has-[>*>*,>a]:grid">{@render offered()}</div>
		{/if}
		{#if jobs.length}
			<ul class="divide-y rounded-md border">
				{#each shown as job (job.job_id)}
					{@render entry(job)}
				{/each}
			</ul>
		{/if}

		{#if folded || more || canAudit}
			<div class="flex flex-wrap items-center gap-3">
				{#if folded || more}
					<!-- One button for both steps, so focus stays on it after the fold opens. -->
					<Button
						variant="outline"
						size="sm"
						disabled={!folded && loadingMore}
						onclick={folded ? () => (unfolded = true) : onmore}
					>
						{!folded && loadingMore ? 'Loading…' : 'Show older operations'}
					</Button>
				{/if}
				{#if canAudit}
					<a class="text-sm underline" href={auditHref}>View in the audit log</a>
				{/if}
			</div>
		{/if}
	</Card.Content>
</Card.Root>

<!-- One operation, which opens to its details and to the steps it ran. A step says how long it took. -->
{#snippet entry(job: JobEntry, took: string | null = null)}
	{@const failed = job.status === 'failed'}
	{@const outcome = jobOutcome(job.status)}
	<li class={failed ? 'border-l-2 border-l-destructive bg-destructive/5' : ''}>
		<details>
			<summary class="flex cursor-pointer flex-wrap items-center gap-2 px-3 py-2">
				<ChevronRight
					class="size-4 shrink-0 text-muted-foreground transition-transform in-[details[open]>summary]:rotate-90"
					aria-hidden="true"
				/>
				{#if failed}
					<TriangleAlert class="size-4 text-destructive" aria-hidden="true" />
				{/if}
				<span class="font-medium {failed ? 'text-destructive' : ''}">
					{jobLabel(job.kind, job.changes)}
				</span>
				{#if outcome !== 'succeeded'}
					<Badge variant={outcomeVariant(outcome)}>{outcomeLabel(outcome)}</Badge>
				{:else if job.steps?.some((step) => step.status === 'failed')}
					<Badge variant={outcomeVariant('failed')}>A step failed</Badge>
				{/if}
				<span class="ml-auto text-xs text-muted-foreground" title={formatInstant(job.created_at)}>
					{took ?? ago(job.created_at, Date.now())}
				</span>
			</summary>

			<div class="grid gap-3 border-t px-3 py-3">
				<JobDetail {job} />
				{#if job.steps?.length}
					<div class="grid gap-1 text-sm">
						<p class="text-muted-foreground">Steps</p>
						<ol
							class="divide-y rounded-md border"
							aria-label="Steps of {jobLabel(job.kind, job.changes)}"
						>
							{#each job.steps as step (step.job_id)}
								{@render entry(step, jobDuration(step))}
							{/each}
						</ol>
					</div>
				{/if}
			</div>
		</details>
	</li>
{/snippet}
