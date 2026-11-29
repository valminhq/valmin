<script lang="ts">
	import { formatInstant } from '#lib/api/schedules.js';
	import { formatBytes } from '#lib/format.js';
	import { backupAge } from '#lib/backup-points.js';
	import { warningBox } from '#lib/tone.js';
	import { actions, type Instance } from '#lib/api/instances.js';
	import { ApiError } from '#lib/api/errors.js';
	import { setups, type SetupPreview } from '#lib/api/setups.js';
	import type { Job } from '#lib/api/types.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';

	// Rolls a server back to one saved version: reads its preview, offers a world backup to restore
	// with it, the settings and start-again choices, confirms, and follows the job. The preview is
	// shared with the parent, which may show what the rollback changes.
	let {
		instance,
		setupId,
		world = '',
		busy = false,
		preview = $bindable(null),
		restoreSettings = $bindable(true),
		rolling = $bindable(false),
		onfinish
	}: {
		instance: Instance;
		setupId: string;
		/** The world backup chosen when this opens, '' to keep the current world. */
		world?: string;
		/** Whether another task the parent runs on the server blocks a rollback. */
		busy?: boolean;
		preview?: SetupPreview | null;
		/** Whether launch and backup settings are rolled back too, for a member who manages setups. */
		restoreSettings?: boolean;
		/** Whether the rollback this started is still running, for the parent to hold this open. */
		rolling?: boolean;
		onfinish?: (job: Job) => void;
	} = $props();

	const allowed = $derived(session.allowed(instance.id));
	/** May roll back launch and backup settings too, not only mods and config files. */
	const canManage = $derived(allowed.includes(actions.setupsManage));
	const canRestoreWorld = $derived(allowed.includes(actions.backupsRestore));
	const canStart = $derived(allowed.includes(actions.start));
	const canStop = $derived(allowed.includes(actions.stop));
	const stopped = $derived(instance.state === 'stopped');
	const running = $derived(instance.state === 'running');
	/** How many world backups are listed before "Show more". */
	const worldsShown = 5;

	let loading = $state(false);
	let failure = $state<unknown>(null);
	let actionFailure = $state<unknown>(null);
	// The initial choice only; later choices are the operator's.
	// svelte-ignore state_referenced_locally
	let worldId = $state(world);
	// svelte-ignore state_referenced_locally
	let allWorlds = $state(world !== '');
	let startAfter = $state(true);
	let confirmOpen = $state(false);
	let jobId = $state<string | null>(null);
	let request = 0;

	const worldBackups = $derived(preview?.setup.world_backups ?? []);
	const shownWorlds = $derived(allWorlds ? worldBackups : worldBackups.slice(0, worldsShown));
	const chosenWorld = $derived(
		worldBackups.find((backup) => backup.id === worldId && backup.available !== false) ?? null
	);
	const withWorld = $derived(chosenWorld !== null && canRestoreWorld);
	const modsOnly = $derived(!(canManage && restoreSettings));

	const blocked = $derived.by(() => {
		if (busy || rolling) return 'Wait for the current task to finish.';
		if (!stopped && !running) {
			return instance.state === 'error'
				? 'This server needs a check first; open its overview.'
				: 'Wait for this server to finish starting or stopping.';
		}
		if (running && !canStop)
			return "You can't stop this server, so it can't be rolled back while it runs.";
		if (!preview) return 'Load a current preview before rolling back.';
		if (!preview.ready) return 'Resolve the preview problems before rolling back.';
		return null;
	});

	const description = $derived(
		"This replaces the server's managed mods and configuration files" +
			(modsOnly ? '' : ', and its launch and backup settings,') +
			' with this version, after saving the current one as an automatic version, so the rollback can be undone.' +
			(withWorld && chosenWorld
				? ` It also replaces the current world with the backup taken ${formatInstant(chosenWorld.created_at)}, after archiving it. Everything played since then is lost.` +
					(chosenWorld.mods_match === false ? ' That world was played with other mods.' : '')
				: ' World files are unchanged.') +
			(running ? ' The server is stopped first.' : '') +
			' Valmin rolls the change back if it fails to apply.'
	);

	// Keyed on the id, so a re-read of the same server's row does not read the preview again.
	const instanceId = $derived(instance.id);
	$effect(() => {
		void load(instanceId, setupId, modsOnly);
	});
	// A reply that lands after this closes must not reach the parent's bound preview.
	$effect(() => () => void ++request);

	/** Reads the preview of setup on server id, keeping only the newest reply. */
	async function load(id: string, setup: string, onlyMods: boolean) {
		const mine = ++request;
		preview = null;
		failure = null;
		loading = true;
		try {
			const result = await setups.preview(id, setup, onlyMods);
			if (mine === request && result.setup.id === setup) preview = result;
		} catch (err) {
			if (mine === request) failure = err;
		} finally {
			if (mine === request) loading = false;
		}
	}

	async function rollback() {
		const current = preview;
		if (!current || blocked) return;
		actionFailure = null;
		// Set before the request, so the parent holds this open and a second confirm is refused.
		rolling = true;
		try {
			const job = await setups.rollback(instance.id, setupId, {
				worldBackupId: withWorld ? chosenWorld?.id : undefined,
				start: startAfter && canStart && running,
				modsOnly,
				etag: stopped ? current.etag : undefined
			});
			jobId = job.job_id;
		} catch (err) {
			rolling = false;
			// A preview the server no longer matches is read again rather than retried.
			if (err instanceof ApiError && err.code === 'stale_write') {
				preview = null;
				failure = err;
			} else {
				actionFailure = err;
			}
		}
	}

	function finished(job: Job) {
		rolling = false;
		worldId = '';
		void load(instanceId, setupId, modsOnly);
		onfinish?.(job);
	}
</script>

<div class="grid gap-4" data-testid="setup-rollback">
	{#if loading}
		<p class="text-sm text-muted-foreground">Checking this version against the server…</p>
	{/if}
	<Problem error={failure} />
	{#if preview}
		<span class="sr-only" data-testid="rollback-preview">Preview loaded</span>
		{#if preview.setup.world_backup?.available === false}
			<p class="text-sm text-destructive">The kept world backup is unavailable.</p>
		{/if}
		{#if worldBackups.length === 0}
			<p class="text-sm text-muted-foreground">
				This server has no world backup, so the world stays as it is.
			</p>
		{:else if !canRestoreWorld}
			<p class="text-sm text-muted-foreground">
				This server has {worldBackups.length} world
				{worldBackups.length === 1 ? 'backup' : 'backups'}. Restoring one needs the right to restore
				backups.
			</p>
		{:else}
			<fieldset class="grid gap-2" data-testid="rollback-world">
				<legend class="mb-1 text-sm font-medium">World</legend>
				<label class="flex items-start gap-3 rounded-md border p-3 text-sm">
					<input
						type="radio"
						name="rollback-world-{setupId}"
						value=""
						class="mt-0.5"
						bind:group={worldId}
					/>
					<span class="grid gap-0.5">
						<span>Keep the current world</span>
						<span class="text-xs text-muted-foreground">World files are not touched.</span>
					</span>
				</label>
				{#each shownWorlds as backup (backup.id)}
					<label
						class={[
							'flex items-start gap-3 rounded-md border p-3 text-sm',
							backup.available === false && 'opacity-60'
						]}
					>
						<input
							type="radio"
							name="rollback-world-{setupId}"
							value={backup.id}
							class="mt-0.5"
							disabled={backup.available === false}
							bind:group={worldId}
						/>
						<span class="grid gap-1">
							<span
								>Restore the backup from {formatInstant(backup.created_at)}
								<span class="text-muted-foreground"
									>· {backupAge(backup.created_at, Date.now())}</span
								></span
							>
							<span class="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
								{#if backup.trigger}{backup.trigger.replaceAll('_', ' ')} ·{/if}
								{backup.world_name}{#if backup.size_bytes}
									· {formatBytes(backup.size_bytes)}{/if}
								{#if backup.linked}<Badge variant="outline">Kept with this version</Badge>{/if}
								{#if backup.mods_match === false}<Badge variant="secondary"
										>Played with other mods</Badge
									>{/if}
								{#if !backup.consistent}<Badge variant="secondary">Best-effort</Badge>{/if}
								{#if backup.available === false}<Badge variant="destructive">Unavailable</Badge
									>{/if}
							</span>
						</span>
					</label>
				{/each}
				{#if worldBackups.length > shownWorlds.length}
					<Button
						variant="ghost"
						size="sm"
						class="justify-self-start"
						onclick={() => (allWorlds = true)}
						>Show {worldBackups.length - shownWorlds.length} more</Button
					>
				{/if}
				{#if chosenWorld}
					<p class="text-xs text-muted-foreground">
						Play after {formatInstant(chosenWorld.created_at)} is lost. The current world is archived
						first.
					</p>
					{#if chosenWorld.mods_match === false}
						<p
							class={['rounded-md border p-3 text-sm', warningBox]}
							data-testid="rollback-world-mods-warning"
						>
							This world was played with other mods than this version holds, so it would start with
							mods it was not played with.
						</p>
					{/if}
				{/if}
			</fieldset>
		{/if}
		{#if preview.problems.length > 0}
			<div role="alert" class="rounded-md border border-destructive p-3 text-sm">
				<p class="font-medium">This version is not ready to roll back to</p>
				<ul class="mt-2 list-disc pl-5">
					{#each preview.problems as problem (problem)}<li>{problem}</li>{/each}
				</ul>
			</div>
		{/if}
	{/if}
	{#if canManage}
		<div class="flex items-center gap-2">
			<Switch id="rollback-settings-{setupId}" bind:checked={restoreSettings} />
			<Label for="rollback-settings-{setupId}" class="font-normal">
				Also restore launch and backup settings
			</Label>
		</div>
	{:else}
		<p class="text-sm text-muted-foreground">
			Mods and configuration files are rolled back; launch and backup settings stay as they are.
		</p>
	{/if}
	{#if running && canStart}
		<div class="flex items-center gap-2">
			<Switch id="rollback-start-{setupId}" bind:checked={startAfter} />
			<Label for="rollback-start-{setupId}" class="font-normal">
				Start the server again when done
			</Label>
		</div>
	{/if}
	{#if running}
		<p class="text-sm text-muted-foreground">
			This server is running, so it is stopped first and players are disconnected.
		</p>
	{/if}
	<div class="flex flex-wrap items-center gap-3">
		<Button disabled={blocked !== null} onclick={() => (confirmOpen = true)}
			>Roll back to this version</Button
		>
		<Button
			variant="ghost"
			size="sm"
			disabled={loading}
			onclick={() => void load(instanceId, setupId, modsOnly)}>Check again</Button
		>
	</div>
	{#if blocked && !loading}<p class="text-sm text-muted-foreground">{blocked}</p>{/if}
	<Problem error={actionFailure} />
	{#if jobId}
		<div class="rounded-lg border p-4"><JobProgress {jobId} onfinish={finished} /></div>
	{/if}
</div>

<DestructiveConfirm
	bind:open={confirmOpen}
	name={withWorld ? instance.name : undefined}
	title="Roll back to this version?"
	{description}
	confirmLabel="Roll back"
	onconfirm={rollback}
/>
