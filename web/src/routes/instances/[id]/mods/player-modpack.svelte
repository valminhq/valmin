<script lang="ts">
	import { latestCall } from '#lib/latest.js';
	import { mods, sourceLabel, type ExportCode, type ExportPreview } from '#lib/api/mods.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import CopyButton from '#lib/components/copy-button.svelte';
	import Problem from '#lib/components/problem.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Download from '@lucide/svelte/icons/download';
	import Upload from '@lucide/svelte/icons/upload';

	/** The mods a server's players need, as a client list to download or a profile code. Nothing
	 * is read until the page calls refresh, once it has read the installed mods. suggested is how
	 * many unlabelled mods have a suggested label, which onreview opens. */
	let {
		instanceId,
		suggested,
		onreview
	}: { instanceId: string; suggested: number; onreview: () => void } = $props();

	let clientExport = $state<ExportPreview | null>(null);
	let exportFailure = $state<unknown>(null);
	let exportLoading = $state(false);
	let profileCode = $state<ExportCode | null>(null);
	let profileCodeFailure = $state<unknown>(null);
	let creatingProfileCode = $state(false);

	const beginExport = latestCall();

	/** Reads the player modpack again; the page calls it after each read of the installed mods. */
	export function refresh() {
		void readClientExport();
	}

	/** Reads what players need. A profile code made earlier stays until that list changes;
	 * keepCode reads the list a code was just made from. */
	async function readClientExport(keepCode = false) {
		const current = beginExport();
		exportLoading = true;
		exportFailure = null;
		try {
			const read = await mods.exportPreview(instanceId);
			if (!current()) return;
			if (!keepCode && JSON.stringify(read) !== JSON.stringify(clientExport)) profileCode = null;
			clientExport = read;
		} catch (err) {
			if (!current()) return;
			exportFailure = err;
			clientExport = null;
			profileCode = null;
		} finally {
			if (current()) exportLoading = false;
		}
	}

	/** Uploads the player modpack to a registry and shows the code a mod manager imports, then
	 * reads the list the code was made from. A read already out predates the code and is
	 * dropped. */
	async function createProfileCode() {
		beginExport();
		creatingProfileCode = true;
		profileCodeFailure = null;
		let made = false;
		try {
			profileCode = await mods.exportCode(instanceId);
			made = true;
		} catch (err) {
			profileCodeFailure = err;
		} finally {
			creatingProfileCode = false;
			void readClientExport(made);
		}
	}
</script>

{#if exportLoading}
	<p class="text-sm text-muted-foreground">Loading player modpack…</p>
{:else if exportFailure}
	<Problem error={exportFailure} />
	<Button variant="outline" class="justify-self-start" onclick={() => readClientExport()}
		>Retry loading player modpack</Button
	>
{:else if clientExport}
	{@const untagged = clientExport.excluded.filter((e) => e.side === 'unknown')}
	<section class="grid gap-3">
		<div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
			<h2 class="font-medium">Mods your players need</h2>
			<span class="text-sm text-muted-foreground">
				{clientExport.mods.length}
				{clientExport.mods.length === 1 ? 'package' : 'packages'}, pinned to the versions this
				server runs
			</span>
		</div>

		<div class="grid gap-3 rounded-lg border p-4">
			{#if clientExport.mods.length === 0}
				<p class="text-sm text-muted-foreground">
					Nothing is labelled for clients yet. Label a mod "Client required" or "Client optional" on
					the Installed tab and it appears here, together with everything it depends on.
				</p>
			{:else}
				<ul class="grid gap-1 text-sm">
					{#each clientExport.mods as entry (entry.full_name)}
						<li class="flex flex-wrap items-center gap-2">
							<span class="font-mono text-xs">{entry.full_name}</span>
							<span class="text-xs text-muted-foreground">{entry.version}</span>
							{#if entry.reason === 'dependency'}
								<Badge variant="secondary">dependency</Badge>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}

			{#if untagged.length > 0}
				<Alert.Root>
					<TriangleAlert />
					<Alert.Title>
						{untagged.length}
						{untagged.length === 1 ? 'mod is' : 'mods are'} unlabelled and left out
					</Alert.Title>
					<Alert.Description class="grid justify-items-start gap-2">
						<span>
							{untagged.map((e) => e.full_name).join(', ')} — nobody has said whether players need these,
							so the export leaves them out rather than guessing.
						</span>
						{#if suggested > 0}
							<Button variant="outline" size="sm" onclick={onreview}>
								Review {suggested} suggested {suggested === 1 ? 'label' : 'labels'}
							</Button>
						{/if}
					</Alert.Description>
				</Alert.Root>
			{/if}

			{#if clientExport.conflicts.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>This list cannot be exported yet</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each clientExport.conflicts as conflict (conflict.full_name + conflict.required_by)}
							<span>
								{conflict.required_by} needs {conflict.full_name}, which is
								{conflict.side === 'server_only' ? 'labelled server only' : 'not in the catalogue'}.
							</span>
						{/each}
					</Alert.Description>
				</Alert.Root>
			{/if}

			<div class="flex flex-wrap items-center gap-3">
				<Button
					variant="outline"
					size="sm"
					href={mods.exportUrl(instanceId)}
					download
					disabled={clientExport.mods.length === 0 || clientExport.conflicts.length > 0}
				>
					<Download />
					Download client list
				</Button>
				<span class="text-xs text-muted-foreground">
					A profile file for r2modman, Gale, or Thunderstore Mod Manager. It carries package names
					and versions only.
				</span>
			</div>

			<div class="grid gap-2">
				<div class="flex flex-wrap items-center gap-3">
					<Button
						variant="outline"
						size="sm"
						disabled={clientExport.mods.length === 0 ||
							clientExport.conflicts.length > 0 ||
							creatingProfileCode}
						onclick={createProfileCode}
					>
						<Upload />
						{creatingProfileCode ? 'Uploading…' : 'Create profile code'}
					</Button>
					<span class="text-xs text-muted-foreground">
						Uploads the package names and versions to the mod registry, so players can paste a code
						into r2modman or Gale instead of importing a file.
					</span>
				</div>
				<Problem error={profileCodeFailure} />
				{#if profileCode}
					<input
						readonly
						aria-label="Profile code"
						value={profileCode.code}
						class="w-full rounded-md border border-input bg-transparent px-3 py-2 font-mono text-xs outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50"
						onfocus={(e) => e.currentTarget.select()}
					/>
					<div class="flex flex-wrap items-center gap-3">
						<CopyButton value={profileCode.code} label="Copy code" size="sm" />
						<span class="text-xs text-muted-foreground">
							Stored on {sourceLabel[profileCode.registry]}.
							{profileCode.registry === 'hexium'
								? 'Gale reads it; r2modman reads Thunderstore codes only.'
								: 'r2modman and Gale both read it.'}
							A registry may stop serving a code after a while.
						</span>
					</div>
				{/if}
			</div>
		</div>
	</section>
{/if}
