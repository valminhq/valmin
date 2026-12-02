<script lang="ts">
	import type { Backup } from '#lib/api/backups.js';
	import { formatInstant } from '#lib/format.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import { warningBox } from '#lib/tone.js';

	/** Confirms restoring an archive. stops is whether the server is stopped first, fixed when the
	 * dialog opened; onrollback switches to rolling back to the archive's mods with it instead. */
	let {
		open = $bindable(),
		restoring,
		stops,
		canStart,
		startAfter = $bindable(),
		rolling,
		onconfirm,
		onrollback
	}: {
		open: boolean;
		restoring: Backup | null;
		stops: boolean;
		canStart: boolean;
		startAfter: boolean;
		rolling: boolean;
		onconfirm: () => void;
		onrollback: (archiveId: string, setup: { id: string; name: string }) => void;
	} = $props();
</script>

<!--
	A restore replaces the entire world-save directory; what is there is archived first and the
	result offers Undo. A running server is stopped first for a member who may stop it, and started
	again when they leave the switch on.
-->
<DestructiveConfirm
	bind:open
	title="Restore the backup from {restoring ? formatInstant(restoring.created_at) : ''}?"
	description="{stops
		? 'Players are disconnected while the server stops. '
		: ''}Every world on this server is replaced by this backup; mods and player lists are not. What is there now is backed up first.{stops &&
	canStart
		? ''
		: ' The server stays stopped.'}"
	confirmLabel={stops ? 'Stop and restore' : 'Restore backup'}
	{onconfirm}
>
	{#if stops && canStart}
		<div class="flex items-center gap-2">
			<Switch id="restore-start" bind:checked={startAfter} />
			<Label for="restore-start" class="font-normal">Start the server again when done</Label>
		</div>
	{/if}
	{#if restoring?.mods_match_current === false}
		{@const setup = restoring.matching_setups?.[0]}
		<div
			class={['grid justify-items-start gap-2 rounded-md border p-3 text-sm', warningBox]}
			data-testid="restore-mods-warning"
		>
			<span>This world was played with other mods than are installed now.</span>
			{#if setup}
				<Button
					variant="outline"
					size="sm"
					disabled={rolling}
					onclick={() => {
						if (!restoring) return;
						open = false;
						onrollback(restoring.id, setup);
					}}>Roll back to {setup.name} with this world instead</Button
				>
			{/if}
		</div>
	{/if}
</DestructiveConfirm>
