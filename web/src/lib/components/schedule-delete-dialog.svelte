<script lang="ts">
	import { kindLabel, type Schedule } from '#lib/api/schedules.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';

	/** Confirms deleting a schedule; runs it already started are kept. */
	let {
		open = $bindable(),
		deleting,
		onconfirm
	}: { open: boolean; deleting: Schedule | null; onconfirm: () => void } = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Delete this schedule?</Dialog.Title>
			<Dialog.Description>
				{deleting ? kindLabel(deleting.kind) : ''}
				<span class="font-mono">({deleting?.cron})</span> stops running on its own. Runs already listed
				under Operations are kept.
			</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>

			<Button variant="destructive" onclick={onconfirm}>Delete schedule</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
