<script lang="ts" module>
	import type { ManifestLaunch } from '#lib/api/manifest.js';
	import type { SetupMod } from '#lib/api/setups.js';
	import type { ConfigSide } from '#lib/components/comparison-configs.svelte';

	/** One saved version of a comparison. */
	export interface ComparisonSide extends ConfigSide {
		build: string;
		launch: ManifestLaunch;
		mods: SetupMod[];
	}
</script>

<script lang="ts">
	import { compareMods, compareSettings, compareSetupConfigs, type Change } from '#lib/compare.js';
	import ComparisonConfigs from '#lib/components/comparison-configs.svelte';
	import ComparisonMods from '#lib/components/comparison-mods.svelte';
	import ComparisonSettings from '#lib/components/comparison-settings.svelte';

	let {
		a,
		b,
		configTree = true,
		readable = true
	}: {
		a: ComparisonSide;
		b: ComparisonSide;
		/** False when one of them was saved before setups held every config file. */
		configTree?: boolean;
		/** Whether the viewer may read config file contents; otherwise only names are shown. */
		readable?: boolean;
	} = $props();

	const differing = <T extends { change: Change }>(rows: T[]) =>
		rows.filter((row) => row.change !== 'same');
	const settings = $derived(
		differing(
			compareSettings({ build: a.build, launch: a.launch }, { build: b.build, launch: b.launch })
		)
	);
	const mods = $derived(differing(compareMods(a.mods, b.mods)));
	const configs = $derived(differing(compareSetupConfigs(a.configs, b.configs)));
</script>

<!-- What two saved versions differ in. -->
<div class="grid gap-4">
	{#if settings.length + mods.length + configs.length === 0}
		<p class="text-sm">{b.label} matches {a.label}.</p>
	{/if}
	{#if settings.length > 0}
		<section class="grid gap-1">
			<h4 class="text-sm font-medium">Game and settings</h4>
			<ComparisonSettings rows={settings} a={a.label} b={b.label} />
		</section>
	{/if}
	{#if mods.length > 0}
		<section class="grid gap-1">
			<h4 class="text-sm font-medium">Mods</h4>
			<ComparisonMods rows={mods} a={a.label} b={b.label} />
		</section>
	{/if}
	{#if configs.length > 0}
		<section class="grid gap-2">
			<h4 class="text-sm font-medium">Configuration files</h4>
			<ComparisonConfigs
				{a}
				{b}
				headings={{
					removed: `Only in ${a.label}`,
					added: `Only in ${b.label}`,
					changed: 'Different'
				}}
				{readable}
			/>
		</section>
	{/if}
	{#if !configTree}
		<p class="text-sm text-muted-foreground">
			One of them was saved before versions held every config file, so only top-level .cfg files are
			compared.
		</p>
	{/if}
</div>
