<script lang="ts">
	import { actions, type Instance } from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import { warningText } from '#lib/tone.js';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/** Warns beside a join code that the server logged without an address, for a member who may
	 * restart the server; renders nothing otherwise. */
	let { instance }: { instance: Instance } = $props();

	const shown = $derived(
		instance.crossplay_join_code !== null &&
			instance.crossplay_address_missing &&
			session.can(instance.id, actions.restart)
	);
</script>

{#if shown}
	<p class={['flex items-start gap-2 text-sm', warningText]}>
		<TriangleAlert class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
		<span>
			This code may not work: the server registered without a public address. Other server owners
			report that friends cannot join then. If yours cannot, restart the server.
		</span>
	</p>
{/if}
