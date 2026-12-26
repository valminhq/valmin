<script lang="ts">
	import { resolve } from '$app/paths';
	import { cancelJob, isTerminal, watchJob } from '#lib/api/jobs.js';
	import type { Job } from '#lib/api/types.js';
	import { jobMessage } from '#lib/job-history.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Progress } from '#lib/components/ui/progress/index.js';
	import Problem from '#lib/components/problem.svelte';

	let {
		jobId,
		onfinish,
		undo = false,
		cancel = false
	}: {
		jobId: string;
		onfinish?: (job: Job) => void;
		/** Offer to restore the backup the job took of the world first, once it has succeeded. The
		 * caller passes it only to someone who may restore backups. */
		undo?: boolean;
		/** Offer to cancel the job while it can be. The caller passes it only to someone who may. */
		cancel?: boolean;
	} = $props();

	let job = $state<Job | null>(null);
	let done = $state(false);
	/** Whether a cancel was sent, until the job ends or refuses it. */
	let cancelling = $state(false);
	let cancelFailure = $state<unknown>(null);

	$effect(() => {
		done = false;
		job = null;
		cancelling = false;
		cancelFailure = null;
		// subscribe-then-fetch is watchJob's, not this component's (`14 §7.2`, `06 §4`): it is
		// written once in the API client so a second screen cannot get the ordering wrong.
		return watchJob(socket, jobId, (next) => {
			job = next;
			if (!done && isTerminal(next.status)) {
				done = true;
				onfinish?.(next);
			}
		});
	});

	/** Asks the job to stop; the job's own end says what became of it. */
	async function requestCancel() {
		const asked = jobId;
		cancelling = true;
		cancelFailure = null;
		try {
			await cancelJob(asked);
		} catch (err) {
			if (jobId !== asked) return;
			cancelling = false;
			cancelFailure = err;
		}
	}
</script>

<!--
	Optimistic UI is forbidden for anything touching world data. This renders the job
	the daemon actually reports — including the long flat stretch while a ~1 GB clone runs on
	ext4, where `--reflink=auto` degrades silently to a full copy (`08 §3`). A bar that
	animated ahead of the work would be a lie precisely when the operator is deciding whether
	something has hung.
-->
{#if job}
	<div class="grid gap-2">
		{#if !isTerminal(job.status)}
			<Progress value={job.progress} max={100} />
		{/if}
		<p class="text-sm text-muted-foreground">
			{job.message ? jobMessage(job.message) : job.status}
			{#if job.status === 'running'}<span class="tabular-nums"> · {job.progress}%</span>{/if}
		</p>
		{#if cancel && !isTerminal(job.status) && (job.cancellable || cancelling)}
			<Button
				variant="outline"
				size="sm"
				class="justify-self-start"
				disabled={cancelling}
				onclick={requestCancel}>{cancelling ? 'Cancelling…' : 'Cancel'}</Button
			>
		{/if}
		{#if !isTerminal(job.status)}<Problem error={cancelFailure} />{/if}
		{#if job.error}
			<p class="text-sm text-destructive">{job.error}</p>
		{/if}
		{#if undo && job.status === 'succeeded' && job.snapshot_backup_id && job.instance_id}
			<p class="text-sm" data-testid="job-undo">
				The world from before was backed up.
				<a
					class="font-medium underline underline-offset-4 hover:text-foreground"
					href="{resolve('/instances/[id]/backups', {
						id: job.instance_id
					})}?restore={encodeURIComponent(job.snapshot_backup_id)}">Undo</a
				>
			</p>
		{/if}
	</div>
{:else}
	<p class="text-sm text-muted-foreground">Loading task progress…</p>
{/if}
