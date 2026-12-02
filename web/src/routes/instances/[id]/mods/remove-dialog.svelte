<script lang="ts">
	import type { InstalledMod } from '#lib/api/mods.js';
	import { preUpdateNotice } from '#lib/pre-update.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';

	/** Confirms removing a mod, with whether its config files and unused dependencies go too.
	 * savesSetup is whether the mods are saved first; queued, whether removal waits for a stop. */
	let {
		open = $bindable(),
		removing,
		configs = $bindable(),
		orphans = $bindable(),
		canEditConfig,
		savesSetup,
		queued,
		onconfirm
	}: {
		open: boolean;
		removing: InstalledMod | null;
		configs: boolean;
		orphans: boolean;
		canEditConfig: boolean;
		savesSetup: boolean;
		queued: boolean;
		onconfirm: () => void;
	} = $props();
</script>

<!-- Names the mod and what removal is bounded by; nothing is typed back. -->
<Dialog.Root bind:open>
	<Dialog.Content>
		{#if removing}
			{@const pending = removing}
			{@const deleted = pending.file_count - pending.config_file_count}
			{@const leftovers = canEditConfig ? (pending.leftover_configs ?? []) : []}
			<Dialog.Header>
				<Dialog.Title>Remove {pending.full_name}?</Dialog.Title>
				<Dialog.Description>
					The {deleted}
					{deleted === 1 ? 'file it placed is' : 'files it placed are'} deleted.
					{configs
						? 'Its config files are deleted too.'
						: 'Its config files stay, with any settings you edited.'} The world is not touched.
				</Dialog.Description>
			</Dialog.Header>
			{#if leftovers.length > 0}
				<div class="flex items-start gap-2 rounded-md border p-3">
					<input
						id="remove-configs"
						type="checkbox"
						class="mt-0.5 size-4 accent-primary"
						bind:checked={configs}
					/>
					<Label for="remove-configs" class="grid gap-1 text-sm font-normal">
						Remove its config files too
						<span class="font-mono text-xs break-all text-muted-foreground">
							{leftovers.join(', ')}
						</span>
						{#if orphans}
							<span class="text-xs text-muted-foreground">
								And those of the dependencies removed with it.
							</span>
						{/if}
					</Label>
				</div>
			{/if}
			<div class="flex items-start gap-2 rounded-md border p-3">
				<input
					id="remove-orphans"
					type="checkbox"
					class="mt-0.5 size-4 accent-primary"
					bind:checked={orphans}
				/>
				<Label for="remove-orphans" class="grid gap-1 text-sm font-normal">
					Remove unused dependencies too
					<span class="text-xs text-muted-foreground">
						Only the dependencies no other mod still needs.
					</span>
				</Label>
			</div>
			{#if savesSetup}
				<p class="text-sm text-muted-foreground">
					{preUpdateNotice({ backup: false, setup: true }, 'removal')}
				</p>
			{/if}
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
				<Button variant="destructive" onclick={onconfirm}
					>{queued ? 'Remove when stopped' : 'Remove mod'}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
