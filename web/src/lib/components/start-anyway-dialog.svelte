<script lang="ts">
	import { resolve } from '$app/paths';
	import type { WorldTooNew } from '#lib/api/instances.js';
	import { formatInstant } from '#lib/format.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';

	/** Explains why the installed game cannot read a server's world and, for someone who may, confirms
	 * starting it anyway. onstart gets the choice made; the dialog starts nothing itself. */
	let {
		open = $bindable(),
		instance,
		refusal,
		canForce,
		canRestore,
		canUpdate,
		onstart
	}: {
		open: boolean;
		instance: { id: string; name: string };
		refusal: WorldTooNew;
		canForce: boolean;
		canRestore: boolean;
		canUpdate: boolean;
		onstart: (choice: { backUpFirst: boolean }) => void;
	} = $props();

	let backUpFirst = $state(true);
	// Closing leaves the choice alone, since it is read after the dialog has closed.
	$effect(() => {
		if (open) backUpFirst = true;
	});

	const restorable = $derived(canRestore ? refusal.backup : null);

	/** What the game would do with the world, by game versions when both are known and by world
	 * versions otherwise. */
	const explanation = $derived.by(() => {
		const { world_version, reads_up_to, game_version, world_game_version } = refusal;
		const outcome = 'would start a new, empty world instead.';
		if (game_version && world_game_version) {
			return `This world was saved by Valheim ${world_game_version}. The server runs ${game_version}, which ${outcome}`;
		}
		const saved = world_game_version ? `was saved by Valheim ${world_game_version} and ` : '';
		const game = game_version ? `The server runs ${game_version}, which` : "The server's game";
		return `This world ${saved}has world version ${world_version}. ${game} reads worlds up to version ${reads_up_to} and ${outcome}`;
	});
</script>

{#snippet waysOut()}
	{#if restorable || canUpdate}
		<div class="grid gap-1">
			<p>Better:</p>
			<ul class="list-disc space-y-1 pl-5">
				{#if restorable}
					<li>
						<a
							class="underline"
							href="{resolve('/instances/[id]/backups', {
								id: instance.id
							})}?restore={encodeURIComponent(restorable.id)}"
							onclick={() => (open = false)}
							>Restore the backup from {formatInstant(restorable.created_at)}</a
						>
					</li>
				{/if}
				{#if canUpdate}
					<li>
						<a
							class="underline"
							href={resolve('/instances/[id]', { id: instance.id })}
							onclick={() => (open = false)}>Install a newer game version</a
						>
					</li>
				{/if}
			</ul>
		</div>
	{/if}
{/snippet}

{#if canForce}
	<DestructiveConfirm
		bind:open
		name={instance.name}
		title={`Start "${instance.name}" with a world this game cannot read?`}
		description={explanation}
		confirmLabel="Start anyway"
		onconfirm={() => onstart({ backUpFirst })}
	>
		{@render waysOut()}
		<div class="flex items-start gap-2">
			<Switch
				id="start-anyway-backup"
				aria-describedby="start-anyway-backup-hint"
				bind:checked={backUpFirst}
			/>
			<div class="grid gap-1">
				<Label for="start-anyway-backup" class="font-normal">Back up the world first</Label>
				<p id="start-anyway-backup-hint" class="text-muted-foreground">
					Valmin keeps this backup until you delete it.
				</p>
			</div>
		</div>
		<p class="text-muted-foreground">
			What is played in the new world can be lost at its next start, so Valmin asks again every
			time.
		</p>
	</DestructiveConfirm>
{:else}
	<Dialog.Root bind:open>
		<Dialog.Content showCloseButton={false}>
			<Dialog.Header>
				<Dialog.Title class="leading-snug"
					>This game cannot read the world of "{instance.name}"</Dialog.Title
				>
				<Dialog.Description>{explanation}</Dialog.Description>
			</Dialog.Header>
			{@render waysOut()}
			<p>Ask an administrator to start it anyway.</p>
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>Close</Button>
			</Dialog.Footer>
		</Dialog.Content>
	</Dialog.Root>
{/if}
