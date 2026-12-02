<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Backup } from '#lib/api/backups.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { warningBox } from '#lib/tone.js';

	/** What the log said about an archive's world when it was taken, with a way to acknowledge it.
	 * acknowledging is the archive being acknowledged, if any. */
	let {
		archive,
		instanceId,
		canRestore,
		acknowledging,
		onacknowledge
	}: {
		archive: Backup;
		instanceId: string;
		canRestore: boolean;
		acknowledging: string | null;
		onacknowledge: (archive: Backup) => void;
	} = $props();
</script>

<div
	class={[
		'grid justify-items-start gap-1 rounded-md border p-3 text-sm md:col-span-full',
		warningBox
	]}
>
	<span class="font-medium">Attention required</span>
	<ul class="list-disc pl-5">
		{#each archive.world_attention as finding (finding.code)}
			<li>{finding.message}</li>
		{/each}
	</ul>
	<span>
		Check the server log around this time before relying on this backup.
		<a class="underline" href={resolve('/instances/[id]#console', { id: instanceId })}
			>Open the console</a
		>
	</span>
	{#if canRestore}
		<Button
			variant="outline"
			size="sm"
			disabled={acknowledging !== null}
			onclick={() => onacknowledge(archive)}
		>
			{acknowledging === archive.id ? 'Acknowledging…' : 'Acknowledge'}
		</Button>
	{/if}
</div>
