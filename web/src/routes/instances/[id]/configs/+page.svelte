<script lang="ts">
	import EmptyState from '#lib/components/empty-state.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { actions } from '#lib/api/instances.js';
	import { configs, type ConfigFile } from '#lib/api/configs.js';
	import { configFolder, filterConfigs, groupConfigs, hasSettings } from '#lib/config-files.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import Problem from '#lib/components/problem.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	const id = $derived(page.params.id ?? '');

	// The search text: seeded from the address's q, overridden by typing until the address changes.
	let query = $derived(page.url.searchParams.get('q') ?? '');

	let files = $state<ConfigFile[]>([]);
	const shown = $derived(filterConfigs(files, query));
	// Large folders, such as a mod's folder of text snippets, fold into one line each.
	const entries = $derived(groupConfigs(shown));
	const searching = $derived(query.trim() !== '');
	let note = $state('');
	let loading = $state(true);
	let failure = $state<unknown>(null);
	let deleting = $state<ConfigFile | null>(null);
	let deleteOpen = $state(false);
	let busy = $state(false);

	const allowed = $derived(session.allowed(id));
	const canEdit = $derived(allowed.includes(actions.configEdit));
	const canRaw = $derived(allowed.includes(actions.configRaw));

	// Deleting a `.cfg` needs config.edit; a text-only file needs config.raw.
	function canDelete(file: string): boolean {
		return hasSettings(file) ? canEdit : canRaw;
	}

	$effect(() => {
		void load();
	});

	async function load() {
		loading = true;
		try {
			const listed = await configs.list(id);
			files = listed.items;
			note = listed.note ?? '';
			failure = null;
		} catch (err) {
			failure = err;
		} finally {
			loading = false;
		}
	}

	function askDelete(file: ConfigFile) {
		deleting = file;
		deleteOpen = true;
	}

	async function remove() {
		const target = deleting;
		deleteOpen = false;
		if (!target) return;
		busy = true;
		try {
			await configs.remove(id, target.file, target.installed_mods.length > 0);
			files = files.filter((f) => f.file !== target.file);
			failure = null;
		} catch (err) {
			failure = err;
		} finally {
			busy = false;
		}
	}
</script>

<div class="grid gap-6">
	<PageHeader title="Mod configuration" level={2}>
		{canEdit
			? 'Configure the mods installed on this server. Edits to a running server take effect when it restarts.'
			: 'Configuration files for the mods installed on this server.'}
	</PageHeader>

	<Problem error={failure} />

	{#if loading}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else if failure}
		<Button variant="outline" class="justify-self-start" onclick={load}
			>Retry loading mod configuration</Button
		>
	{:else if files.length === 0}
		<!-- The daemon's sentence, rendered as sent. Why a mod has no file yet is Valheim
		     knowledge, and the SPA holds none of it (F2, ADR-110). -->
		<EmptyState title="Nothing to configure yet">
			{note}
		</EmptyState>
	{:else}
		<div class="grid max-w-md gap-2">
			<Label for="config-search">Search by filename or plugin</Label>
			<Input id="config-search" type="search" bind:value={query} />
			<p class="text-sm text-muted-foreground" role="status">
				{shown.length} of {files.length}
				{files.length === 1 ? 'file' : 'files'}
			</p>
		</div>
		{#if shown.length === 0}
			<EmptyState title="No files match">
				No filename or plugin name contains “{query.trim()}”.
			</EmptyState>
		{:else}
			<ul class="min-w-0 divide-y rounded-lg border">
				{#each entries as entry (entry.kind === 'file' ? entry.file.file : `${entry.folder}/`)}
					{#if entry.kind === 'file'}
						<li>{@render fileRow(entry.file, entry.file.file)}</li>
					{:else}
						<li>
							<!-- Made again for each search, so a folder holding matches opens whatever was
							     toggled before. -->
							{#key query.trim()}
								<details class="group" open={searching}>
									<summary
										class="flex cursor-pointer list-none items-center gap-2 px-4 py-2 text-sm hover:bg-muted/50 focus-visible:bg-muted/50 focus-visible:outline-none [&::-webkit-details-marker]:hidden"
									>
										<ChevronRight
											class="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90"
											aria-hidden="true"
										/>
										<span class="truncate font-mono font-medium">{entry.folder}/</span>
										<span class="shrink-0 text-muted-foreground"
											>{entry.files.length} {entry.files.length === 1 ? 'file' : 'files'}</span
										>
									</summary>
									<ul class="divide-y border-t bg-muted/20">
										{#each entry.files as file (file.file)}
											<li class="pl-6">
												{@render fileRow(
													file,
													file.file.slice(configFolder(file).length + 1),
													entry.folder
												)}
											</li>
										{/each}
									</ul>
								</details>
							{/key}
						</li>
					{/if}
				{/each}
			</ul>
		{/if}
		{#if note}
			<p class="text-sm text-muted-foreground">{note}</p>
		{/if}
	{/if}
</div>

<Dialog.Root bind:open={deleteOpen}>
	<Dialog.Content>
		{#if deleting}
			{@const used = deleting.installed_mods}
			<Dialog.Header>
				<Dialog.Title>Delete this config file?</Dialog.Title>
				<Dialog.Description>
					{#if used.length > 0}
						{used.join(', ')}
						{used.length === 1 ? 'is' : 'are'} installed and {used.length === 1 ? 'uses' : 'use'}
						this file. Its settings go back to their defaults on the next start.
					{:else}
						No installed mod uses this file. It is deleted with the copies the panel kept of it.
					{/if}
				</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (deleteOpen = false)}>Cancel</Button>
				<Button variant="destructive" onclick={remove}>Delete config file</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

{#snippet fileRow(file: ConfigFile, name: string, folder = '')}
	<div class="flex items-center">
		<a
			class="flex min-w-0 flex-1 items-center gap-3 px-4 py-2 hover:bg-muted/50 focus-visible:bg-muted/50 focus-visible:outline-none"
			href={resolve('/instances/[id]/configs/[file]', {
				id,
				file: encodeURIComponent(file.file)
			})}
		>
			<span class="min-w-0 shrink truncate font-mono text-sm font-medium"
				>{#if folder}<span class="sr-only">{folder}/</span>{/if}{name}</span
			>
			<span class="min-w-0 flex-1 truncate text-sm text-muted-foreground">
				{hasSettings(file.file) ? file.plugin || 'No plugin named in this file' : 'Edited as text'}
			</span>
			{#if file.dir === ''}
				<Badge variant="outline" class="shrink-0">Server root</Badge>
			{/if}
			{#if file.mod_replaced_edits}
				{@const by = file.mod_replaced_edits}
				<Badge variant="outline" class="max-w-40 min-w-0 truncate sm:max-w-64">
					Replaced by {by.mod}
					{by.version}
				</Badge>
			{/if}
			{#if file.installed_mods.length === 0}
				<Badge variant="outline" class="shrink-0">No installed mod</Badge>
			{/if}
		</a>
		{#if canDelete(file.file)}
			<div class="shrink-0 pr-2">
				<Button
					variant="ghost"
					size="icon-sm"
					class="hover:text-destructive focus-visible:text-destructive"
					disabled={busy}
					aria-label="Delete {file.file}"
					title="Delete"
					onclick={() => askDelete(file)}
				>
					<Trash2 />
				</Button>
			</div>
		{/if}
	</div>
{/snippet}
