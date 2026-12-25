<script lang="ts">
	import SourceBadge from '#lib/components/source-badge.svelte';
	import { sourceText, type ModInstallTarget, type ResolveResult } from '#lib/api/mods.js';
	import { conflictText, explainModError, keptText, leftVersionsText } from '#lib/mod-catalogue.js';
	import { preUpdateNotice } from '#lib/pre-update.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import Problem from '#lib/components/problem.svelte';
	import ChangelogToggle from '#lib/components/changelog-toggle.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/**
	 * Confirms installing, updating or downgrading a mod, listing every package the change moves.
	 * installedVersion is the mod's installed version, if any; versions are the ones it can move
	 * to; resolving is whether a chosen version is being resolved; queued, whether the change
	 * waits for the server to stop.
	 */
	let {
		open = $bindable(),
		pending,
		installedVersion,
		isPack,
		versions,
		resolving,
		failure,
		instanceId,
		queued,
		canInstall,
		onversion,
		onconfirm
	}: {
		open: boolean;
		pending: (ResolveResult & { target: ModInstallTarget; version: string }) | null;
		installedVersion: string | undefined;
		/** Whether the installed mod is a modpack, which Update all and schedules never move. */
		isPack: boolean;
		versions: string[];
		resolving: boolean;
		failure: unknown;
		instanceId: string;
		queued: boolean;
		canInstall: boolean;
		onversion: (version: string) => void;
		onconfirm: () => void;
	} = $props();
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		{#if pending}
			{@const updating = installedVersion !== undefined}
			{@const changes = pending.nodes.filter((node) => !node.no_op).length}
			{@const removed = pending.removals.length}
			{@const downgrading = pending.nodes.some((node) => node.change === 'downgrade')}
			{@const requested = pending.nodes.find((n) => n.full_name === pending.target.full_name)}
			{@const verb = !updating
				? 'Install'
				: requested?.change === 'downgrade'
					? 'Downgrade'
					: requested?.no_op
						? 'Apply'
						: 'Update'}
			<Dialog.Header>
				<Dialog.Title>{verb === 'Apply' ? 'Change' : verb} {pending.target.name}?</Dialog.Title>
				<Dialog.Description>
					{failure
						? ''
						: changes + removed === 0
							? 'Everything required is already installed. No changes are needed.'
							: changes === 0
								? ''
								: changes === 1
									? 'One package will be installed or changed.'
									: `${changes} packages will be installed or changed.`}
					{removed === 0
						? ''
						: removed === 1
							? 'One package will be removed.'
							: `${removed} packages will be removed.`}
				</Dialog.Description>
			</Dialog.Header>
			{#if versions.length > 1}
				<div class="grid gap-1">
					<Label for="install-version">Version</Label>
					<Select.Root
						type="single"
						value={pending.version}
						disabled={resolving}
						onValueChange={onversion}
					>
						<Select.Trigger id="install-version" class="w-48">
							{resolving ? 'Checking…' : pending.version}
						</Select.Trigger>
						<Select.Content>
							{#each versions as version (version)}
								<Select.Item value={version}>
									{version}{installedVersion === version ? ' (installed)' : ''}
								</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>
			{/if}
			<Problem error={failure} />
			{#if explainModError(failure)}
				<p class="text-sm text-muted-foreground">{explainModError(failure)}</p>
			{/if}
			<ul class="grid max-h-64 gap-2 overflow-y-auto text-sm">
				{#each pending.nodes as node (`${node.full_name}:${node.source}`)}
					{@const replaces =
						!node.no_op && node.from_version !== '' && node.from_version !== node.version}
					<li class="flex flex-wrap items-center gap-x-2 gap-y-1">
						<span class="font-medium wrap-anywhere">{node.full_name}</span>
						<span class="inline-flex flex-wrap items-center gap-2">
							<span class={['tabular-nums', sourceText[node.source] ?? 'text-muted-foreground']}>
								{replaces ? `${node.from_version} → ` : ''}{node.version}
							</span>
							<SourceBadge source={node.source} />
							{#if node.no_op}
								<Badge variant="secondary">already installed</Badge>
							{:else if node.change === 'downgrade'}
								<Badge variant="destructive">downgrade</Badge>
							{:else if replaces}
								<Badge variant="outline">update</Badge>
							{:else if node.transitive}
								<Badge variant="outline">dependency</Badge>
							{/if}
							{#if node.skipped}
								<Badge variant="warning-outline">skipped version</Badge>
							{/if}
						</span>
						{#if replaces && node.change !== 'downgrade'}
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
				{#each pending.removals as removal (removal.full_name)}
					<li class="flex flex-wrap items-center gap-2">
						<span class="font-medium">{removal.full_name}</span>
						<span class="text-muted-foreground tabular-nums">{removal.version}</span>
						<Badge variant="destructive">removed</Badge>
					</li>
				{/each}
			</ul>
			{#if pending.kept.length > 0}
				<div class="grid gap-1 text-sm" data-testid="kept-members">
					<p class="font-medium">Your changes to the modpack stay</p>
					{#each pending.kept as kept (kept.full_name)}
						<p class="text-muted-foreground">
							<span class="font-medium text-foreground">{kept.full_name}</span>
							{keptText(kept)}
						</p>
					{/each}
				</div>
			{/if}
			{#if pending.conflicts.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>This change would break other mods</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each pending.conflicts as conflict (`${conflict.full_name}:${conflict.dependency}`)}
							<span>{conflictText(conflict)}</span>
						{/each}
						<span>Pick another version, or change or unlock those mods first.</span>
					</Alert.Description>
				</Alert.Root>
			{/if}
			{#if pending.target.is_deprecated}
				<p class="text-sm text-destructive">
					The author has marked this mod deprecated. It may not work on the current game build.
				</p>
			{/if}
			{#if downgrading}
				<p class="text-sm text-muted-foreground">
					A downgrade changes mod files only. It does not restore the world or config files, and a
					world or setting a newer version changed may not load in the older one.
				</p>
			{/if}
			{#if requested?.change === 'downgrade' && !isPack}
				<p class="text-sm text-muted-foreground" data-testid="downgrade-skips">
					{leftVersionsText([{ full_name: requested.full_name, version: requested.from_version }])} To
					stay at {requested.version}, lock the mod.
				</p>
			{/if}
			{#if queued}
				<p class="text-sm text-muted-foreground" data-testid="queue-notice">
					This server is running, so the change waits until it stops. Restart the server to apply it
					now.
				</p>
			{/if}
			{@const saves = preUpdateNotice(pending, updating ? 'update' : 'install')}
			{#if saves}
				<p class="text-sm text-muted-foreground">{saves}</p>
			{/if}
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
				<Button
					disabled={changes + removed === 0 ||
						pending.conflicts.length > 0 ||
						resolving ||
						!canInstall}
					onclick={onconfirm}
					>{queued
						? 'Install when stopped'
						: pending.backup
							? `Back up and ${verb.toLowerCase()}`
							: verb === 'Apply'
								? 'Apply changes'
								: `${verb} mod`}</Button
				>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
