<script lang="ts">
	import { resolve } from '$app/paths';
	import { actions } from '#lib/api/instances.js';
	import type { LastRollback, RollbackChoice } from '#lib/api/setups.js';
	import { formatInstant } from '#lib/format.js';
	import { gameAlone, rollbackQuery, undoChoice } from '#lib/rollback-form.js';
	import { session } from '#lib/state/session.svelte.js';
	import { gameName } from '#lib/versions.js';

	// The last rollback of a server and the ways on from it: undoing it, and bringing back the game it left alone.
	// Each opens the rollback form with just those parts ticked.
	let {
		instanceId,
		last,
		worldLoaded = false,
		onopen
	}: {
		instanceId: string;
		last: LastRollback;
		/** Whether the server is known to have loaded its world since. */
		worldLoaded?: boolean;
		/** Opens the form on this page. Without it the links lead to Mod history. */
		onopen?: (setupId: string, choice: Partial<RollbackChoice>) => void;
	} = $props();

	const allowed = $derived(session.allowed(instanceId));
	const mayUpdate = $derived(allowed.includes(actions.gameUpdate));
	/** Whether the person may bring back at least one part of what the undo is of. */
	const mayUndo = $derived.by(() => {
		const undo = last.undo;
		if (!undo) return false;
		return (
			undo.mods ||
			undo.configs ||
			(undo.settings && allowed.includes(actions.setupsManage)) ||
			(undo.game && mayUpdate) ||
			(undo.world_backup_id !== null && allowed.includes(actions.backupsRestore))
		);
	});
	const game = $derived(
		last.game && gameName({ build: last.game.build, version: last.game.game_version })
	);
</script>

{#snippet way(setupId: string, choice: Partial<RollbackChoice>, label: string)}
	<a
		class="font-medium underline"
		href="{resolve('/instances/[id]/setups', { id: instanceId })}?{rollbackQuery(setupId, choice)}"
		onclick={(event) => {
			if (!onopen) return;
			event.preventDefault();
			onopen(setupId, choice);
		}}>{label}</a
	>
{/snippet}

<div class="grid gap-1 rounded-lg border bg-card p-4 text-sm" data-testid="last-rollback">
	<p class="break-words">
		Rolled back to <span class="font-medium">“{last.name}”</span>
		{formatInstant(last.finished_at)}{last.start_failed ? ', but the server did not start' : ''}.
		{#if worldLoaded && !last.start_failed}The world loaded.{/if}
	</p>
	{#if !last.undo && last.lost.length > 0}
		<p class="text-muted-foreground">
			This cannot be undone: Valmin cannot bring back what it replaced.
		</p>
	{:else if last.lost.length > 0}
		<p class="text-muted-foreground">
			Valmin cannot bring back the {last.lost.join(' and the ')} from before, so undoing this leaves
			{last.lost.length > 1 ? 'them' : 'it'} as {last.lost.length > 1 ? 'they are' : 'it is'}.
		</p>
	{/if}
	{#if last.undo || game}
		<p class="flex flex-wrap gap-x-4 gap-y-1">
			{#if last.undo && mayUndo}
				{@render way(last.undo.setup_id, undoChoice(last.undo), 'Undo this')}
			{:else if last.undo}
				<span class="text-muted-foreground">Only an administrator can undo this.</span>
			{/if}
			{#if game && last.setup_id && mayUpdate}
				{@render way(last.setup_id, gameAlone, `Also go back to ${game}`)}
			{:else if game}
				<span class="text-muted-foreground">Ask an administrator to go back to {game}.</span>
			{/if}
		</p>
	{/if}
</div>
