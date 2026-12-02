<script lang="ts">
	import type { Instance } from '#lib/api/instances.js';
	import { deferral } from '#lib/api/schedules.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import PlayerWaitFields from '#lib/components/player-wait-fields.svelte';

	/** Confirms a backup that stops a running server, optionally once its players leave. removal
	 * is what retention then deletes, or ''. */
	let {
		open = $bindable(),
		instance,
		wait = $bindable(),
		seconds = $bindable(),
		removal,
		canReadStats,
		onconfirm
	}: {
		open: boolean;
		instance: Instance;
		wait: boolean;
		seconds: string;
		removal: string;
		canReadStats: boolean;
		onconfirm: () => void;
	} = $props();
</script>

<DestructiveConfirm
	bind:open
	title={`Stop ${instance.name} and back up?`}
	description={`${wait ? `The server stops once every player has left, or after ${deferral(Number(seconds))} at the latest.` : 'Connected players are disconnected while the server saves the world and stops.'} It starts again once the backup is written.${removal ? ` ${removal}` : ''}`}
	confirmLabel="Stop and back up"
	{onconfirm}
>
	<PlayerWaitFields
		instanceId={instance.id}
		{open}
		{canReadStats}
		bind:enabled={wait}
		bind:seconds
	/>
</DestructiveConfirm>
