<script lang="ts">
	import type { ConfigValue } from '#lib/api/configs.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import ValueChanges from '#lib/components/value-changes.svelte';

	/** The changed settings, before anything is written. Nothing sends a patch except onsave. */
	let {
		open = $bindable(),
		changed,
		original,
		edits,
		onsave
	}: {
		open: boolean;
		changed: string[];
		original: Record<string, ConfigValue>;
		edits: Record<string, ConfigValue>;
		onsave: () => void;
	} = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title
				>Save {changed.length} {changed.length === 1 ? 'change' : 'changes'}?</Dialog.Title
			>
			<Dialog.Description>
				The rest of the file is untouched, and the version before this save is kept in its history.
			</Dialog.Description>
		</Dialog.Header>
		<ValueChanges
			fields={changed}
			before={original}
			after={edits}
			class="grid max-h-64 gap-3 overflow-y-auto text-sm"
		/>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
			<Button onclick={onsave}>Save changes</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
