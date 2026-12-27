<script lang="ts">
	import { resolve } from '$app/paths';
	import { actions, instances, type Instance } from '#lib/api/instances.js';
	import { CONDITION_SENTENCE } from '#lib/conditions.js';
	import { formatInstant } from '#lib/format.js';
	import { stopsFirstFor } from '#lib/nav.js';
	import { session } from '#lib/state/session.svelte.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Problem from '#lib/components/problem.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	// The alert about a server that opened a new world instead of its saved one, with the two ways on:
	// restoring a backup, or going on with the new world. A copy made to test an update has no use for either.
	let {
		instance,
		onchange
	}: {
		instance: Pick<Instance, 'id' | 'state' | 'test_of' | 'world_not_loaded_at'>;
		/** Called once someone kept the new world. */
		onchange?: () => void;
	} = $props();

	const id = $derived(instance.id);
	const allowed = $derived(session.allowed(id));
	const mayRestore = $derived(allowed.includes(actions.backupsRestore));
	const mayKeep = $derived(allowed.includes(actions.worldImport));
	/** What to do now, as far as the person may do it, and what to ask an administrator for. */
	const advice = $derived.by(() => {
		const backup = 'the newest backup from before that.';
		const stopsFirst = stopsFirstFor(instance.state, allowed);
		if (instance.state === 'running' && !stopsFirst)
			return `Ask an administrator to stop the server and restore ${backup}`;
		const restore = `${mayRestore ? 'Restore' : 'Ask an administrator to restore'} ${backup}`;
		return stopsFirst ? `Stop the server so nobody plays in it. ${restore}` : restore;
	});

	let busy = $state(false);
	let failure = $state<unknown>(null);

	/** Ends the alert and leaves the new world in place. */
	async function keep() {
		busy = true;
		failure = null;
		try {
			await instances.keepWorld(id);
			onchange?.();
		} catch (err) {
			failure = err;
		} finally {
			busy = false;
		}
	}
</script>

{#if instance.world_not_loaded_at && !instance.test_of}
	<Alert.Root variant="destructive" data-testid="world-not-loaded">
		<TriangleAlert />
		<Alert.Title>{CONDITION_SENTENCE.world_not_loaded}</Alert.Title>
		<Alert.Description class="grid gap-3">
			<span>
				New world since {formatInstant(instance.world_not_loaded_at)}.
				{advice} Another start can delete what was played since.
			</span>
			<Problem error={failure} />
			{#if mayRestore || mayKeep}
				<div class="flex flex-wrap items-center gap-3">
					{#if mayRestore}
						<Button size="sm" href={resolve('/instances/[id]/backups', { id })}>
							Restore a backup
						</Button>
					{/if}
					{#if mayKeep}
						<Button variant="outline" size="sm" disabled={busy} onclick={keep}>
							Keep this world
						</Button>
						<span>Keeping it only ends this warning.</span>
					{/if}
				</div>
			{/if}
		</Alert.Description>
	</Alert.Root>
{/if}
