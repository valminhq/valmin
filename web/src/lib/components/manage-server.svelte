<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { actions, instances, isTransient, type Instance } from '#lib/api/instances.js';
	import {
		manifest,
		type TemplateCode,
		type TemplateConfig,
		type TemplateSetting
	} from '#lib/api/manifest.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import ConfigLeftOut from '#lib/components/config-left-out.svelte';
	import CopyButton from '#lib/components/copy-button.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import Problem from '#lib/components/problem.svelte';
	import { warningText } from '#lib/tone.js';
	import Copy from '@lucide/svelte/icons/copy';
	import Download from '@lucide/svelte/icons/download';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	// Actions on the whole server that take effect at once: cloning it, sharing it as a template
	// file or code, and deleting it. Each part shows only to a member holding its actions.
	let { instance }: { instance: Instance } = $props();

	const id = $derived(instance.id);
	const allowed = $derived(session.allowed(id));
	const canClone = $derived(allowed.includes(actions.clone));
	// The manifest is settings plus mods plus whole config files, so it needs all three; the same
	// conjunction the daemon checks.
	const canShare = $derived(
		allowed.includes(actions.settings) &&
			allowed.includes(actions.modsList) &&
			allowed.includes(actions.configEdit)
	);
	const canDelete = $derived(allowed.includes(actions.remove));

	let failure = $state<unknown>(null);
	let deleteFailure = $state<unknown>(null);
	let exporting = $state(false);
	let coding = $state(false);
	let template = $state<TemplateCode | null>(null);
	let excluded = $state<string[]>([]);
	let withSecrets = $state<string[]>([]);
	let deleteOpen = $state(false);
	/** Whether deleting also removes the worlds and backups; asked afresh each time. */
	let deleteData = $state(false);

	const flaggedFiles = $derived(
		(template?.configs ?? []).filter(
			(c) => !c.excluded && c.settings.some((s) => carried(c, s) && (s.secret || s.suspicious))
		)
	);

	/** Downloads the template file, built in the browser from the JSON the daemon answers. */
	async function downloadManifest() {
		exporting = true;
		failure = null;
		try {
			const doc = await manifest.export(id);
			const url = URL.createObjectURL(
				new Blob([JSON.stringify(doc, null, 2)], { type: 'application/json' })
			);
			const a = document.createElement('a');
			a.href = url;
			a.download = `${doc.name || 'instance'}.valmin.json`;
			a.click();
			URL.revokeObjectURL(url);
		} catch (err) {
			failure = err;
		} finally {
			exporting = false;
		}
	}

	/** Builds the template code with the current per-file choices. */
	async function createCode() {
		coding = true;
		failure = null;
		try {
			template = await manifest.code(id, { exclude: excluded, includeSecrets: withSecrets });
		} catch (err) {
			failure = err;
		} finally {
			coding = false;
		}
	}

	/** Includes or leaves out one config file, then rebuilds the code. */
	async function includeConfig(file: string, include: boolean) {
		excluded = include ? excluded.filter((f) => f !== file) : [...excluded, file];
		await createCode();
	}

	/** Keeps or leaves out one config file's secret-named settings, then rebuilds the code. */
	async function includeSecrets(file: string, include: boolean) {
		withSecrets = include ? [...withSecrets, file] : withSecrets.filter((f) => f !== file);
		await createCode();
	}

	/** Whether the code carries a setting: secret-named ones only when their file opts in. */
	function carried(config: TemplateConfig, setting: TemplateSetting): boolean {
		return !config.excluded && (!setting.secret || config.secrets_included);
	}

	/** One line on what the code holds and leaves out. */
	function codeSummary(t: TemplateCode): string {
		const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;
		const parts = [
			`${t.code.length} characters`,
			plural(t.mods, 'mod'),
			plural(t.settings, 'changed setting')
		];
		const left = t.configs.filter((c) => c.excluded).length;
		if (left > 0) parts.push(`${plural(left, 'config file')} left out`);
		if (t.secrets_left_out > 0)
			parts.push(`${plural(t.secrets_left_out, 'secret-looking setting')} left out`);
		if (t.disabled_left_out > 0)
			parts.push(`${plural(t.disabled_left_out, 'disabled mod')} left out`);
		return parts.join(' · ');
	}

	/** Deletes the server, keeping its worlds and backups on disk unless asked not to, and returns
	 * to the server list. */
	async function remove() {
		deleteFailure = null;
		try {
			await instances.remove(id, !deleteData);
			await goto(resolve('/'));
		} catch (err) {
			deleteFailure = err;
		}
	}
</script>

{#if canClone || canShare}
	<Card.Root id="manage" class="scroll-mt-16 lg:scroll-mt-6">
		<Card.Header>
			<Card.Title>Copy or share this server</Card.Title>
			<Card.Description>These take effect at once.</Card.Description>
		</Card.Header>
		<Card.Content class="grid divide-y">
			<Problem error={failure} />
			{#if canClone}
				<div class="flex flex-wrap items-center justify-between gap-3 pb-4">
					<div class="grid gap-1">
						<p class="text-sm font-medium">Clone</p>
						<p class="text-sm text-muted-foreground">
							{instance.state === 'stopped' || instance.state === 'running'
								? 'Make a new server with a copy of this one: its world, mods and settings.'
								: 'Wait for this server to stop or start before cloning it.'}
						</p>
					</div>
					<Button
						variant="outline"
						size="sm"
						disabled={instance.state !== 'stopped' && instance.state !== 'running'}
						href={resolve('/instances/[id]/clone', { id })}
					>
						<Copy />
						Clone
					</Button>
				</div>
			{/if}

			{#if canShare}
				<div class="grid gap-4 py-4 first:pt-0 last:pb-0">
					<div class="flex flex-wrap items-center justify-between gap-3">
						<div class="grid gap-1">
							<p class="text-sm font-medium">Share as a template</p>
							<p class="text-sm text-muted-foreground">
								The template file holds the launch settings, the mods at their installed versions
								and, whole, every config file changed in this panel. It carries no password and no
								world, but a mod's config can hold a key or a webhook — read it before you share it.
							</p>
						</div>
						<Button variant="outline" size="sm" disabled={exporting} onclick={downloadManifest}>
							<Download />
							{exporting ? 'Preparing…' : 'Download template file'}
						</Button>
					</div>
					<ConfigLeftOut {id} />
					<div class="grid gap-2">
						<p class="text-sm text-muted-foreground">
							A template code is a short text to paste under New from template on another panel. It
							holds the enabled mods and the settings changed in this panel in the .cfg files at the
							top of the config folder. Other config files go only in the template file.
						</p>
						<Button
							variant="outline"
							size="sm"
							class="justify-self-start"
							disabled={coding}
							onclick={createCode}
						>
							{coding ? 'Preparing…' : template ? 'Refresh template code' : 'Create template code'}
						</Button>
						{#if template}
							<Textarea
								readonly
								rows={4}
								aria-label="Template code"
								class="font-mono text-xs break-all md:text-xs"
								onfocus={(e) => e.currentTarget.select()}
								value={template.code}
							></Textarea>
							<div class="flex flex-wrap items-center gap-3">
								<CopyButton value={template.code} label="Copy code" size="sm" />
								<span class="text-sm text-muted-foreground">{codeSummary(template)}</span>
							</div>
							{#if flaggedFiles.length > 0}
								<p class={['flex items-start gap-2 text-sm', warningText]} role="alert">
									<TriangleAlert class="mt-0.5 size-4 shrink-0" />
									<span>
										{flaggedFiles.map((c) => c.file).join(', ')}
										{flaggedFiles.length === 1 ? 'carries' : 'carry'} settings that look like a webhook,
										a token or a key. Anyone with this code can read them. Leave the file out below unless
										the code stays with people you trust.
									</span>
								</p>
							{/if}
							{#if template.configs.length > 0}
								<ul class="grid gap-2">
									{#each template.configs as config (config.file)}
										<li class="grid gap-1 rounded-md border p-3">
											<div class="flex items-center justify-between gap-3">
												<Label for="include-{config.file}" class="font-mono text-xs">
													{config.file}
												</Label>
												<div class="flex items-center gap-2">
													<span class="text-xs text-muted-foreground">Include</span>
													<Switch
														id="include-{config.file}"
														checked={!config.excluded}
														disabled={coding}
														onCheckedChange={(on) => includeConfig(config.file, on)}
													/>
												</div>
											</div>
											{#if config.settings.some((s) => s.secret)}
												<div class="flex items-center justify-between gap-3">
													<Label
														for="secrets-{config.file}"
														class="text-xs font-normal text-muted-foreground"
													>
														Include secret settings
													</Label>
													<Switch
														id="secrets-{config.file}"
														checked={config.secrets_included}
														disabled={coding || config.excluded}
														onCheckedChange={(on) => includeSecrets(config.file, on)}
													/>
												</div>
											{/if}
											<ul class="grid gap-0.5 text-xs">
												{#each config.settings as setting (setting.key)}
													<li class="flex min-w-0 gap-2">
														<span class="shrink-0 font-mono">{setting.key}</span>
														<span class="truncate text-muted-foreground" title={setting.value}>
															= {setting.value}
														</span>
														{#if !carried(config, setting)}
															<span class="shrink-0 text-muted-foreground">left out</span>
														{:else if setting.secret || setting.suspicious}
															<span class={['shrink-0', warningText]}> looks secret </span>
														{/if}
													</li>
												{/each}
											</ul>
										</li>
									{/each}
								</ul>
							{/if}
						{/if}
					</div>
				</div>
			{/if}
		</Card.Content>
	</Card.Root>
{/if}

{#if canDelete}
	<Card.Root id="delete" class="scroll-mt-16 border-destructive/40 lg:scroll-mt-6">
		<Card.Content class="flex flex-wrap items-center justify-between gap-3">
			<div class="grid gap-1">
				<p class="text-sm font-medium">Delete this server</p>
				<p class="text-sm text-muted-foreground">
					Removes the container and this server's settings. Its worlds can stay on disk.
				</p>
				<Problem error={deleteFailure} />
			</div>
			<Button
				variant="destructive"
				size="sm"
				disabled={isTransient(instance.state)}
				onclick={() => {
					deleteData = false;
					deleteOpen = true;
				}}
			>
				<Trash2 />
				Delete server
			</Button>
		</Card.Content>
	</Card.Root>

	<DestructiveConfirm
		bind:open={deleteOpen}
		name={instance.name}
		title="Delete {instance.name}?"
		confirmLabel="Delete server"
		description={deleteData
			? "The container, this server's settings, its worlds and its backup archives are removed for good. Copies on a remote backup destination are not touched."
			: "The container and this server's settings are removed. Its worlds and backup archives stay on disk, listed under Cache, Deleted servers, where you can delete them later. Another server can import a world from these archives under Backups, Import from a backup."}
		onconfirm={remove}
	>
		<div class="flex items-center gap-3">
			<Switch id="delete-data" bind:checked={deleteData} />
			<Label for="delete-data">Also delete its worlds and backup archives</Label>
		</div>
	</DestructiveConfirm>
{/if}
