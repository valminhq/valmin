<script lang="ts">
	import { sourceBadge, sourceLabel, sourceText, type UpdatePreview } from '#lib/api/mods.js';
	import { conflictText } from '#lib/mod-catalogue.js';
	import { preUpdateNotice } from '#lib/pre-update.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import ChangelogToggle from '#lib/components/changelog-toggle.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/** Confirms updating every mod to its newest version, listing each package that changes.
	 * queued is whether the updates wait for the server to stop. */
	let {
		open = $bindable(),
		preview,
		instanceId,
		queued,
		canInstall,
		onconfirm
	}: {
		open: boolean;
		preview: UpdatePreview | null;
		instanceId: string;
		queued: boolean;
		canInstall: boolean;
		onconfirm: () => void;
	} = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		{#if preview}
			{@const pending = preview}
			<Dialog.Header>
				<Dialog.Title>Update all mods?</Dialog.Title>
				<Dialog.Description>
					{pending.nodes.length === 0
						? 'Every mod is already at its newest version.'
						: pending.nodes.length === 1
							? 'One package will change.'
							: `${pending.nodes.length} packages will change.`}
				</Dialog.Description>
			</Dialog.Header>
			<ul class="grid max-h-64 gap-2 overflow-y-auto text-sm" data-testid="update-all-diff">
				{#each pending.nodes as node (`${node.full_name}:${node.source}`)}
					<li class="flex flex-wrap items-center gap-2">
						<span class="font-medium">{node.full_name}</span>
						<span class={['tabular-nums', sourceText[node.source] ?? 'text-muted-foreground']}>
							{node.from_version ? `${node.from_version} → ` : ''}{node.version}
						</span>
						<Badge variant="outline" class={sourceBadge[node.source]}>
							{sourceLabel[node.source] ?? node.source}
						</Badge>
						{#if !node.from_version}
							<Badge variant="outline">new dependency</Badge>
						{:else}
							<div class="basis-full">
								<ChangelogToggle
									{instanceId}
									fullName={node.full_name}
									version={node.version}
									source={node.source}
								/>
							</div>
						{/if}
					</li>
				{/each}
			</ul>
			{#if pending.conflicts.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>These updates would break other mods</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each pending.conflicts as conflict (`${conflict.full_name}:${conflict.dependency}`)}
							<span>{conflictText(conflict)}</span>
						{/each}
						<span>Unlock those mods, or update the mods one at a time.</span>
					</Alert.Description>
				</Alert.Root>
			{/if}
			<p class="text-sm text-muted-foreground">
				Locked mods and the mods a modpack manages are left out. Change a modpack from its own row.
			</p>
			{#if queued}
				<p class="text-sm text-muted-foreground" data-testid="update-all-queue-notice">
					This server is running, so the updates wait until it stops and then run together as one
					update. Restart the server to apply them now.
				</p>
			{/if}
			<p class="text-sm text-muted-foreground">
				{preUpdateNotice(pending, 'update') ??
					'This server has no world yet, so there is nothing to back up.'}
			</p>
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
				<Button
					disabled={pending.targets.length === 0 || pending.conflicts.length > 0 || !canInstall}
					onclick={onconfirm}>{queued ? 'Update when stopped' : 'Back up and update'}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
