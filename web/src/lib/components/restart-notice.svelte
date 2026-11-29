<script lang="ts">
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { actions, type Instance } from '#lib/api/instances.js';
	import Problem from '#lib/components/problem.svelte';
	import ServerControls from '#lib/components/server-controls.svelte';
	import Info from '@lucide/svelte/icons/info';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	let {
		instance,
		allowed
	}: {
		instance: Instance;
		/** The viewer's actions on the server; the notice is for someone who may restart it. */
		allowed: string[];
	} = $props();

	// A stopped server applies its changes on its next start anyway, which needs no notice.
	const shown = $derived(allowed.includes(actions.restart) && instance.state === 'running');
	let failure = $state<unknown>(null);
</script>

<!--
	`restart_required`, shown wherever it can be set, and `pending_restart`, the operator's own
	config or mod change, which is information rather than a warning. The rebuild is stated
	conditionally because it happens conditionally: a launch field that drifts from the container
	is rebuilt on the next start, a mod install is not. Each carries the Restart it asks for.
-->
{#snippet restart()}
	<div class="mt-3 grid gap-2">
		<ServerControls {instance} {allowed} only="restart" onfailure={(error) => (failure = error)} />
		<Problem error={failure} />
	</div>
{/snippet}

{#if shown && instance.restart_required}
	<Alert.Root>
		<TriangleAlert />
		<Alert.Title>Restart to apply settings</Alert.Title>
		<Alert.Description>
			The running server is using the previous settings. Restart the server to apply your changes.
			Players will be disconnected during the restart. If launch settings changed, Valmin rebuilds
			the container before starting the server.
			{@render restart()}
		</Alert.Description>
	</Alert.Root>
{:else if shown && instance.pending_restart}
	<Alert.Root>
		<Info />
		<Alert.Title>Changes apply on next start</Alert.Title>
		<Alert.Description>
			Mod or config changes apply the next time this server starts. Players are disconnected during
			a restart.
			{@render restart()}
		</Alert.Description>
	</Alert.Root>
{/if}
