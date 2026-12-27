<script lang="ts">
	import { onDestroy } from 'svelte';
	import type { Instance } from '#lib/api/instances.js';
	import { mods } from '#lib/api/mods.js';
	import { explainModError } from '#lib/mod-catalogue.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';

	// Disables one mod of a server: at once on a stopped one, at the next stop or restart on a
	// running one. A server in any other state cannot take the change yet.
	let {
		instance,
		fullName,
		running = $bindable(false),
		onchange
	}: {
		instance: Instance;
		fullName: string;
		/** Whether a change is running, for the parent to hold this open. */
		running?: boolean;
		/** Called once the mod has been disabled. */
		onchange?: () => void;
	} = $props();

	let sending = $state(false);
	let queued = $state(false);
	let jobId = $state<string | null>(null);
	let failure = $state<unknown>(null);
	const reason = $derived(explainModError(failure));
	const settled = $derived(instance.state === 'stopped' || instance.state === 'running');

	// A parent that holds itself open for this must not wait for one that is gone.
	onDestroy(() => (running = false));

	async function disable() {
		failure = null;
		sending = true;
		try {
			if (instance.state === 'running') {
				await mods.queueSetEnabled(instance.id, fullName, false);
				queued = true;
				return;
			}
			const answer = await mods.setEnabled(instance.id, fullName, false);
			if ('job_id' in answer) {
				jobId = answer.job_id;
				running = true;
			} else {
				onchange?.();
			}
		} catch (err) {
			failure = err;
		} finally {
			sending = false;
		}
	}
</script>

{#if queued}
	<p class="w-full text-sm">{fullName} is disabled when this server next stops or restarts.</p>
{:else}
	<Button
		variant="outline"
		size="sm"
		disabled={!settled || sending || running}
		onclick={() => void disable()}>Disable this mod</Button
	>
{/if}
{#if jobId}
	<div class="w-full">
		<JobProgress
			{jobId}
			onfinish={(job) => {
				running = false;
				if (job.status === 'succeeded') onchange?.();
			}}
		/>
	</div>
{/if}
{#if failure}
	<div class="grid w-full gap-1">
		<Problem error={failure} />
		{#if reason}<p class="text-sm">{reason}</p>{/if}
	</div>
{/if}
