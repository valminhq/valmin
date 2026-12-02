<script lang="ts">
	import type { UnownedChoice } from '#lib/api/mods.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';

	/** Asks whether a mod may replace files no installed mod owns; open while message, the
	 * daemon's list of those files, is set. */
	let {
		message,
		oncancel,
		onanswer
	}: {
		message: string | null;
		oncancel: () => void;
		onanswer: (choice: UnownedChoice) => void;
	} = $props();
</script>

<Dialog.Root
	open={message !== null}
	onOpenChange={(open) => {
		if (!open) oncancel();
	}}
>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Replace files no mod owns?</Dialog.Title>
			<Dialog.Description>
				Nothing was installed. The mod would overwrite files already on the server that no installed
				mod owns, such as ones placed by hand. Keep them and install the mod without them, or let
				the mod replace them; replaced files are deleted when the mod is removed.
			</Dialog.Description>
		</Dialog.Header>
		<p class="text-sm break-words text-muted-foreground" data-testid="unowned-files">
			{message}
		</p>
		<Dialog.Footer>
			<Button variant="outline" onclick={oncancel}>Cancel</Button>
			<Button variant="outline" onclick={() => onanswer('keep')}>Keep existing files</Button>
			<Button variant="destructive" onclick={() => onanswer('replace')}>Replace them</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
