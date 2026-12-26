<script lang="ts" module>
	import type { SetupConfig } from '#lib/api/setups.js';

	/** The config files of a server or a saved version. */
	export interface ConfigSide {
		label: string;
		configs: SetupConfig[];
		/** Reads the text of one config file of this side. */
		read: (file: string) => Promise<string>;
	}
</script>

<script lang="ts">
	import { compareSetupConfigs, type Row } from '#lib/compare.js';
	import { diffLines, hunks } from '#lib/diff.js';
	import DiffView from '#lib/components/diff-view.svelte';
	import Problem from '#lib/components/problem.svelte';

	let {
		a,
		b,
		headings,
		readable = true
	}: {
		a: ConfigSide;
		b: ConfigSide;
		/** What the files only in a, only in b and in both but different are listed under. */
		headings: { removed: string; added: string; changed: string };
		/** Whether the viewer may read config file contents; otherwise only names are shown. */
		readable?: boolean;
	} = $props();
	let opened = $state<Record<string, boolean>>({});
	/** Both texts of each changed file opened so far, or why they could not be read. */
	let texts = $state<Record<string, { a: string; b: string } | { failure: unknown }>>({});

	/** Which pair of sides the opened files and loaded texts belong to. */
	let pair = 0;

	// What a side holds, so that reading the same files again keeps the opened ones open.
	const held = $derived(
		[a, b].map((side) => side.configs.map((file) => file.file + file.sha256).join()).join('|')
	);
	$effect(() => {
		void held;
		pair++;
		opened = {};
		texts = {};
	});

	const rows = $derived(
		compareSetupConfigs(a.configs, b.configs).filter((row) => row.change !== 'same')
	);
	const changed = $derived(rows.filter((row) => row.change === 'changed'));

	/** Loads both texts of a changed file the first time it is opened. */
	async function loadTexts(row: Row<SetupConfig>) {
		if (texts[row.key] || !row.a || !row.b) return;
		const { a: left, b: right } = row;
		const mine = pair;
		try {
			const [first, second] = await Promise.all([
				left.content ?? a.read(row.key),
				right.content ?? b.read(row.key)
			]);
			const lf = (text: string) => text.replaceAll('\r\n', '\n');
			if (mine === pair) texts[row.key] = { a: lf(first), b: lf(second) };
		} catch (err) {
			if (mine === pair) texts[row.key] = { failure: err };
		}
	}
</script>

<!-- The config files two servers or saved versions differ in; a changed one opens to its lines. -->
<div class="grid gap-3">
	{@render fileList(
		headings.removed,
		rows.filter((row) => row.change === 'only-a')
	)}
	{@render fileList(
		headings.added,
		rows.filter((row) => row.change === 'only-b')
	)}
	{#if changed.length > 0 && !readable}
		{@render fileList(headings.changed, changed)}
	{:else if changed.length > 0}
		<div class="grid gap-1">
			<h4 class="text-sm font-medium">{headings.changed} ({changed.length})</h4>
			<p class="text-sm text-muted-foreground">
				Lines marked − are from {a.label}; lines marked + are from {b.label}.
			</p>
		</div>
		{#each changed as row (row.key)}
			<details
				class="rounded-md border"
				bind:open={opened[row.key]}
				ontoggle={(e) => {
					if (e.currentTarget.open) void loadTexts(row);
				}}
			>
				<summary class="cursor-pointer px-3 py-2 font-mono text-sm break-all">{row.key}</summary>
				{#if opened[row.key]}
					{@const loaded = texts[row.key]}
					<div class="px-3 pb-3">
						{#if !loaded}
							<p class="text-sm text-muted-foreground">Loading…</p>
						{:else if 'failure' in loaded}
							<Problem error={loaded.failure} />
						{:else}
							{@const groups = hunks(diffLines(loaded.a, loaded.b), 2)}
							{#if groups.length > 0}
								<DiffView {groups} />
							{:else}
								<p class="text-sm text-muted-foreground">
									The files differ only in a final line break.
								</p>
							{/if}
						{/if}
					</div>
				{/if}
			</details>
		{/each}
	{/if}
</div>

{#snippet fileList(title: string, files: Row<SetupConfig>[])}
	{#if files.length > 0}
		<div class="grid gap-1">
			<h4 class="text-sm font-medium">{title} ({files.length})</h4>
			<ul class="grid max-h-64 gap-1 overflow-y-auto font-mono text-sm">
				{#each files as row (row.key)}
					<li class="break-all">{row.key}</li>
				{/each}
			</ul>
		</div>
	{/if}
{/snippet}
