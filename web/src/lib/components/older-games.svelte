<script lang="ts">
	import type { CacheEntry } from '#lib/api/admin.js';
	import { heldUntil, itemName, keptFor, versionNames } from '#lib/cache-entries.js';
	import { formatBytes, formatInstant } from '#lib/format.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	// The game builds no server runs: who keeps each, the versions saved on it, and a delete button.
	// ondelete asks for the confirmation.
	let {
		games,
		busy = false,
		ondelete
	}: {
		games: CacheEntry[];
		/** Whether a prune runs, during which nothing else can be deleted. */
		busy?: boolean;
		ondelete: (game: CacheEntry) => void;
	} = $props();
</script>

<Card.Root>
	<Card.Header>
		<Card.Title>Older game versions</Card.Title>
		<Card.Description>
			Game versions no server runs now. Pruning leaves those a server or a kept version still needs;
			here you can delete any of them. Steam usually offers only the newest version, so an older one
			cannot be downloaded again.
		</Card.Description>
	</Card.Header>
	<Card.Content>
		<Table.Root>
			<Table.Header>
				<Table.Row>
					<Table.Head>Game</Table.Head>
					<Table.Head class="text-right">On disk</Table.Head>
					<Table.Head><span class="sr-only">Actions</span></Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each games as game (game.name)}
					{@const until = heldUntil(game)}
					<Table.Row class="align-top">
						<Table.Cell class="whitespace-normal">
							<span class="font-medium">{itemName(game)}</span>
							<span class="block text-xs wrap-anywhere text-muted-foreground"
								>{keptFor(game) ||
									(game.prunable
										? 'Nothing needs it, so Prune cache deletes it'
										: 'Nothing needs it')}</span
							>
							{#if game.versions.length > 0}
								<span class="block text-xs wrap-anywhere text-muted-foreground"
									>Saved versions: {versionNames(game)}</span
								>
							{/if}
							{#if until}
								<span class="block text-xs text-muted-foreground"
									>Recently used, can be deleted after {formatInstant(until)}</span
								>
							{/if}
						</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap tabular-nums">
							{formatBytes(game.size_bytes)}
						</Table.Cell>
						<Table.Cell class="text-right">
							<Button
								variant="outline"
								size="sm"
								aria-label="Delete {itemName(game)}"
								disabled={busy || until !== null}
								onclick={() => ondelete(game)}
							>
								<Trash2 /> Delete
							</Button>
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
	</Card.Content>
</Card.Root>
