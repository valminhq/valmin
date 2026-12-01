<script lang="ts">
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { pageNarrow } from '#lib/layout.js';
	import { goto } from '$app/navigation';
	import { tick } from 'svelte';
	import { latestCall } from '#lib/latest.js';
	import { resolve } from '$app/paths';
	import { actions, type GameOptions, instances } from '#lib/api/instances.js';
	import { dailyBackup, schedules } from '#lib/api/schedules.js';
	import {
		manifest,
		templates,
		type CatalogueTemplate,
		type InstanceManifest,
		type ManifestPreview,
		type ManifestSource,
		type TemplateCatalogue
	} from '#lib/api/manifest.js';
	import type { Job } from '#lib/api/types.js';
	import { instanceList } from '#lib/state/instances.svelte.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import FileInput from '#lib/components/file-input.svelte';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import Problem from '#lib/components/problem.svelte';
	import { ApiError } from '#lib/api/errors.js';
	import Field, { focusFirstInvalid } from '#lib/components/field.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import AutoBackup, { autoBackupReady } from '#lib/components/auto-backup.svelte';
	import RefreshCw from '@lucide/svelte/icons/refresh-cw';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { warningText } from '#lib/tone.js';

	let options = $state<GameOptions | null>(null);
	let failure = $state<unknown>(null);
	let fileError = $state('');
	let from = $state<ManifestSource | null>(null);
	let code = $state('');
	let manifestFiles = $state<FileList | undefined>();
	let preview = $state<ManifestPreview | null>(null);
	let busy = $state(false);
	let job = $state<Job | null>(null);

	let name = $state('');
	let password = $state('');
	let startAfter = $state(false);
	let autoBackup = $state(true);
	let backupAt = $state('04:00');
	let backupKeep = $state<number | null>(7);
	let backupOnRestart = $state(true);
	let backupFailure = $state<unknown>(null);
	let provisionFailed = $state(false);
	/** The new server, once its creation has finished. */
	let finishedId = $state<string | null>(null);
	/** The schedule request, so leaving waits for its answer. */
	let backupSetup: Promise<void> = Promise.resolve();
	const backupOk = $derived(!autoBackup || autoBackupReady(backupAt, backupKeep));

	let catalogue = $state<TemplateCatalogue | null>(null);
	let catalogueFailure = $state<unknown>(null);
	let loadingCatalogue = $state(false);
	let filter = $state('');

	const canCreate = $derived(session.allowedGlobally().includes(actions.create));
	const shownTemplates = $derived.by(() => {
		const q = filter.trim().toLowerCase();
		return (catalogue?.templates ?? []).filter(
			(t) => q === '' || `${t.name}\n${t.description}`.toLowerCase().includes(q)
		);
	});
	const minPassword = $derived(options?.min_password_length ?? 5);
	const blocking = $derived(preview?.problems ?? []);
	const ready = $derived(
		from !== null &&
			preview !== null &&
			blocking.length === 0 &&
			name.trim() !== '' &&
			password.length >= minPassword &&
			backupOk
	);

	$effect(() => {
		instances
			.options()
			.then((o) => (options = o))
			.catch((err) => (failure = err));
	});

	$effect(() => {
		if (canCreate) void loadCatalogue(false);
	});

	async function loadCatalogue(refresh: boolean) {
		loadingCatalogue = true;
		catalogueFailure = null;
		try {
			catalogue = await templates.list(refresh);
		} catch (err) {
			catalogueFailure = err;
		} finally {
			loadingCatalogue = false;
		}
	}

	/** A repository's archive URL shortened to its host and first two path segments, such as
	 * github.com/owner/repo. */
	function repository(url: string): string {
		const u = new URL(url);
		return u.host + u.pathname.split('/').slice(0, 3).join('/');
	}

	async function use(template: CatalogueTemplate) {
		manifestFiles = undefined;
		fileError = '';
		code = template.code;
		await check({ code: template.code });
	}

	async function chose(event: Event) {
		const file = (event.currentTarget as HTMLInputElement).files?.[0];
		fileError = '';
		if (!file) return;
		code = '';
		let parsed: InstanceManifest;
		try {
			parsed = JSON.parse(await file.text()) as InstanceManifest;
		} catch {
			reset();
			fileError =
				'This file could not be read as a template. Choose a template file downloaded from Valmin.';
			return;
		}
		await check({ manifest: parsed });
	}

	async function pasted() {
		manifestFiles = undefined;
		fileError = '';
		await check({ code: code.trim() });
	}

	const latest = latestCall();

	/** Clears the definition and its preview, and drops a preview still being read. Returns the
	 * check that stays true until the next reset. */
	function reset(): () => boolean {
		from = null;
		preview = null;
		failure = null;
		return latest();
	}

	/** Previews a definition; the daemon decides what is wrong with it, and the page holds no
	 * copy of the rules. Only the last definition checked lands. */
	async function check(next: ManifestSource) {
		const current = reset();
		from = next;
		try {
			const [read] = await Promise.all([manifest.preview(next), instanceList.load()]);
			if (!current()) return;
			preview = read;
			// The card starts from what the template keeps; one that carries no policy, such as a
			// mod manager profile, starts from the panel's own suggestion.
			backupKeep = read.instance.backup_keep_cold ?? 7;
			backupOnRestart = read.instance.backup_on_restart ?? true;
			if (!name) name = unusedName(read.name ?? '');
		} catch (err) {
			if (current()) failure = err;
		}
	}

	const apiError = $derived(failure instanceof ApiError ? failure : null);

	/** base, or base with the first number after it that no listed server is called, since a
	 * template usually carries the name of a server that still exists. */
	function unusedName(base: string): string {
		const taken = new Set(instanceList.items.map((row) => row.name.toLowerCase()));
		if (!base || !taken.has(base.toLowerCase())) return base;
		for (let n = 2; ; n++) {
			if (!taken.has(`${base} ${n}`.toLowerCase())) return `${base} ${n}`;
		}
	}

	async function submit() {
		if (!from) return;
		busy = true;
		failure = null;
		try {
			job = await manifest.import(from, {
				name: name.trim(),
				password,
				start: startAfter,
				...(autoBackup && backupKeep !== null
					? { backup_keep_cold: backupKeep, backup_on_restart: backupOnRestart }
					: {})
			});
			if (autoBackup) backupSetup = addDailyBackup(job.instance_id);
		} catch (err) {
			failure = err;
			void tick().then(() => focusFirstInvalid());
		} finally {
			busy = false;
		}
	}

	/** Adds the new server's daily backup schedule. The server exists either way, so a refusal
	 * is shown beside the progress rather than stopping it. */
	async function addDailyBackup(id: string | null | undefined) {
		try {
			if (!id) throw new Error('the import job names no server');
			await schedules.create(dailyBackup(id, backupAt));
		} catch (err) {
			backupFailure = err;
		}
	}

	/** What still keeps the template from being used, as one sentence. */
	const waiting = $derived.by(() => {
		if (blocking.length > 0)
			return 'This template cannot be used until the problems above are fixed.';
		const missing = [
			...(name.trim() === '' ? ['a name'] : []),
			...(password.length < minPassword
				? [`a server password of at least ${minPassword} characters`]
				: [])
		];
		if (missing.length > 0) return `Still needed: ${missing.join(' and ')}.`;
		return backupOk ? '' : 'Fix the fields marked above.';
	});

	// A chosen template or a typed name is lost on leaving; once submitted the daemon owns it.
	unsaved(() => job === null && (from !== null || name !== '' || password !== ''));

	async function finished(finishedJob: Job) {
		if (finishedJob.status !== 'succeeded') {
			provisionFailed = true;
			return;
		}
		const id = finishedJob.instance_id ?? job?.instance_id ?? null;
		// A schedule that could not be added is said here rather than lost to the redirect.
		await backupSetup;
		if (backupFailure) {
			finishedId = id;
			return;
		}
		await instanceList.load();
		await goto(id ? resolve('/instances/[id]', { id }) : resolve('/'));
	}
</script>

<main class={pageNarrow}>
	<PageHeader title="New server from a template" />

	{#if !canCreate}
		<p class="text-sm text-muted-foreground">You don't have permission to create servers.</p>
	{:else if job}
		<Card.Root>
			<Card.Header>
				<Card.Title>Creating {name}</Card.Title>
				<Card.Description>
					The game files are downloaded and copied, then each pinned mod is installed in turn, then
					the config from the template is written. Every step is its own job.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-4">
				<JobProgress jobId={job.job_id} onfinish={finished} />
				<Problem error={failure} />
				{#if backupFailure && !provisionFailed}
					<div class="grid gap-2 border-t pt-4" data-testid="backup-failed">
						<p class="text-sm font-medium">Daily backup</p>
						<p class="text-sm text-muted-foreground">
							The daily backup could not be added. Add it under Maintenance.
						</p>
						<Problem error={backupFailure} />
						{#if finishedId}
							<Button
								variant="outline"
								size="sm"
								class="justify-self-start"
								href={resolve('/instances/[id]', { id: finishedId })}
							>
								Go to {name}
							</Button>
						{/if}
					</div>
				{/if}
				{#if fileError}<p class="text-sm text-destructive" role="alert">{fileError}</p>{/if}
			</Card.Content>
		</Card.Root>
	{:else}
		<Problem error={failure} />
		{#if fileError}<p class="text-sm text-destructive" role="alert">{fileError}</p>{/if}

		{#if catalogue === null || catalogue.sources.length > 0}
			<Card.Root>
				<Card.Header>
					<Card.Title>Shared templates</Card.Title>
					<Card.Description>
						Ready-made servers from template repositories. Choose one to see what it would create.
					</Card.Description>
				</Card.Header>
				<Card.Content class="grid gap-3">
					<div class="flex gap-2">
						<Input aria-label="Filter templates" placeholder="Filter" bind:value={filter} />
						<Button
							variant="outline"
							size="sm"
							disabled={loadingCatalogue}
							onclick={() => loadCatalogue(true)}
						>
							<RefreshCw /> Refresh
						</Button>
					</div>
					<Problem error={catalogueFailure} />
					{#each catalogue?.sources ?? [] as source (source.url)}
						{#if source.error}
							<p class="text-sm text-destructive" role="alert">
								{repository(source.url)} could not be read: {source.error}
							</p>
						{/if}
					{/each}
					{#if catalogue && shownTemplates.length === 0}
						<p class="text-sm text-muted-foreground">
							{filter.trim() ? 'No template matches.' : 'No templates yet.'}
						</p>
					{/if}
					{#if shownTemplates.length > 0}
						<ul class="grid gap-2">
							{#each shownTemplates as template (template.source + '/' + template.slug)}
								<li class="flex items-start justify-between gap-3 rounded-md border p-3">
									<div class="grid min-w-0 gap-1">
										<span class="font-medium">{template.name}</span>
										{#if template.description}
											<p class="text-sm whitespace-pre-line text-muted-foreground">
												{template.description}
											</p>
										{/if}
										<span class="text-xs text-muted-foreground">
											{template.mods}
											{template.mods === 1 ? 'mod' : 'mods'} · {repository(template.source)}
										</span>
									</div>
									<Button
										variant="outline"
										size="sm"
										aria-label="Use {template.name}"
										onclick={() => use(template)}
									>
										Use
									</Button>
								</li>
							{/each}
						</ul>
					{/if}
					{#if catalogue && catalogue.problems.length > 0}
						<details class="text-sm text-muted-foreground">
							<summary>
								{catalogue.problems.length}
								{catalogue.problems.length === 1 ? 'template' : 'templates'} could not be read
							</summary>
							<ul class="mt-1 grid gap-0.5">
								{#each catalogue.problems as problem (problem.source + '/' + problem.path)}
									<li>
										<span class="font-mono text-xs"
											>{repository(problem.source)}/{problem.path}</span
										>:
										{problem.detail}
									</li>
								{/each}
							</ul>
						</details>
					{/if}
				</Card.Content>
			</Card.Root>
		{/if}

		<Card.Root>
			<Card.Header>
				<Card.Title>Template file</Card.Title>
				<Card.Description>
					A file downloaded from a server's settings on this panel or another one: launch settings,
					pinned mods and config. It carries no world and no password.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-2">
				<Label for="manifest-file">File</Label>
				<FileInput
					id="manifest-file"
					accept="application/json,.json"
					bind:files={manifestFiles}
					onchange={chose}
				/>
			</Card.Content>
		</Card.Root>

		<Card.Root>
			<Card.Header>
				<Card.Title>Or paste a code</Card.Title>
				<Card.Description>
					A template code copied from a server's settings, or a profile code from r2modman or Gale.
					Either brings the mods and their settings.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-2">
				<Label for="template-code">Template code</Label>
				<Textarea
					id="template-code"
					rows={4}
					spellcheck="false"
					placeholder="valmin1:… or a profile code"
					class="font-mono text-xs break-all md:text-xs"
					bind:value={code}
				></Textarea>
				<Button
					variant="outline"
					size="sm"
					class="justify-self-start"
					disabled={code.trim() === ''}
					onclick={pasted}
				>
					Check code
				</Button>
			</Card.Content>
		</Card.Root>

		{#if preview}
			{#if blocking.length > 0}
				<Alert.Root variant="destructive">
					<TriangleAlert />
					<Alert.Title>This template cannot be used as it is</Alert.Title>
					<Alert.Description class="grid gap-1">
						{#each blocking as problem, i (i)}
							<span>{problem.detail}</span>
						{/each}
					</Alert.Description>
				</Alert.Root>
			{/if}

			<Card.Root>
				<Card.Header>
					<Card.Title>What this would create</Card.Title>
				</Card.Header>
				<Card.Content class="grid gap-3 text-sm">
					<div class="grid gap-1">
						<span class="text-muted-foreground">Server</span>
						<span>
							{preview.instance.server_name} · world {preview.instance.world_name} ·
							{preview.instance.mem_limit_mb} MB
							{preview.instance.crossplay ? '· crossplay' : ''}
							{preview.instance.public ? '· public' : ''}
						</span>
					</div>

					<div class="grid gap-1">
						<span class="text-muted-foreground">
							{preview.mods.length}
							{preview.mods.length === 1 ? 'mod' : 'mods'}, pinned
						</span>
						{#if preview.mods.length > 0}
							<ul class="grid gap-0.5">
								{#each preview.mods as mod (mod.full_name)}
									<li class="flex flex-wrap items-center gap-2">
										<span class="font-mono text-xs">{mod.full_name}</span>
										<span class="text-xs text-muted-foreground">{mod.version}</span>
										{#if !mod.available}
											<span class="text-xs text-destructive">not in the catalogue</span>
										{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</div>

					<div class="grid gap-1">
						<span class="text-muted-foreground">
							{preview.configs.length}
							{preview.configs.length === 1 ? 'config file' : 'config files'}
						</span>
						{#if preview.configs.length > 0 && from && 'code' in from}
							<p class="text-sm text-muted-foreground">
								These settings are applied over the files the mods create.
							</p>
							<ul class="grid gap-2">
								{#each preview.configs as config (config.file)}
									<li class="grid gap-1 rounded-md border p-3">
										<span class="font-mono text-xs">{config.file}</span>
										<ul class="grid gap-0.5 text-xs">
											{#each config.settings ?? [] as setting (setting.key)}
												<li class="flex min-w-0 gap-2">
													<span class="shrink-0 font-mono">{setting.key}</span>
													<span class="truncate text-muted-foreground" title={setting.value}>
														= {setting.value}
													</span>
													{#if setting.secret || setting.suspicious}
														<span class={['shrink-0', warningText]}> looks secret </span>
													{/if}
												</li>
											{/each}
										</ul>
									</li>
								{/each}
							</ul>
						{:else if preview.configs.length > 0}
							<p class="text-sm text-muted-foreground">
								{preview.configs.map((c) => c.file).join(', ')}
								— written as they are in the file. A mod's config can hold a key or a webhook, so read
								them if the file came from someone else.
							</p>
						{/if}
					</div>
				</Card.Content>
			</Card.Root>

			<Card.Root>
				<Card.Header>
					<Card.Title>New server details</Card.Title>
					<Card.Description>
						Choose a unique panel name and a server password. A template never carries either.
					</Card.Description>
				</Card.Header>
				<Card.Content class="grid gap-4">
					<Field id="name" label="Name" error={apiError?.field('name')}>
						{#snippet children(field)}
							<Input id="name" bind:value={name} autocomplete="off" {...field} />
						{/snippet}
					</Field>
					<div class="grid gap-2">
						<Label for="password">Server password</Label>
						<Input
							id="password"
							type="password"
							bind:value={password}
							autocomplete="new-password"
						/>
						<p class="text-sm text-muted-foreground">At least {minPassword} characters.</p>
					</div>
					<div class="flex items-center justify-between gap-3">
						<Label for="start-after">Start server after setup</Label>
						<Switch id="start-after" bind:checked={startAfter} />
					</div>
				</Card.Content>
			</Card.Root>

			<AutoBackup
				bind:on={autoBackup}
				bind:atTime={backupAt}
				bind:keep={backupKeep}
				bind:onRestart={backupOnRestart}
				error={apiError?.field('backup_keep_cold')}
			/>

			<div class="flex flex-wrap items-center gap-3">
				<Button disabled={!ready || busy} onclick={submit}>
					{busy ? 'Creating…' : 'Create server'}
				</Button>
				<p class="text-sm text-muted-foreground" role="status">{busy ? '' : waiting}</p>
			</div>
		{/if}
	{/if}
</main>
