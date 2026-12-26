<script lang="ts">
	import { rollbackBlocked, rollbackDescription, worldTooNew } from '#lib/blocked.js';
	import { formatInstant, formatBytes } from '#lib/format.js';
	import { backupAge } from '#lib/backup-points.js';
	import { warningBox, warningText } from '#lib/tone.js';
	import { actions, type Instance } from '#lib/api/instances.js';
	import { hasCode } from '#lib/api/errors.js';
	import { latestCall } from '#lib/latest.js';
	import { leftVersionsText } from '#lib/mod-catalogue.js';
	import { gameOf, gamesApart, alreadyApplied } from '#lib/versions.js';
	import { setups, type LinkedWorldBackup, type SetupPreview } from '#lib/api/setups.js';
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
	/** May roll back at all, and so cancel a rollback too. */
	const canRollBack = $derived(allowed.includes(actions.modsManage));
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
	const latest = latestCall();

	const worldBackups = $derived(preview?.setup.world_backups ?? []);
	const shownWorlds = $derived(allWorlds ? worldBackups : worldBackups.slice(0, worldsShown));
	const chosenWorld = $derived(
		worldBackups.find((backup) => backup.id === worldId && restorable(backup)) ?? null
	);

	/** Whether a rollback can restore the backup: its archive is there and the game reads its world. */
	function restorable(backup: LinkedWorldBackup): boolean {
		return backup.available !== false && backup.fits_game !== false;
	}
	const withWorld = $derived(chosenWorld !== null && canRestoreWorld);
	const modsOnly = $derived(!(canManage && restoreSettings));

	const blocked = $derived(
		rollbackBlocked({ busy: busy || rolling, state: instance.state, canStop, preview })
	);

	/** The version's game and the one the server runs, which a rollback leaves alone; null when they are the
	 * same or not known. */
	const games = $derived(
		preview &&
			gamesApart(gameOf(preview.setup), {
				build: preview.current.build,
				version: preview.current.game_version
			})
	);
	/** Whether a rollback only writes the files again that the server should already have. */
	const applied = $derived(preview !== null && !withWorld && alreadyApplied(preview, !modsOnly));

	const description = $derived(
		rollbackDescription({
			modsOnly,
			world:
				withWorld && chosenWorld
					? { at: formatInstant(chosenWorld.created_at), modsMatch: chosenWorld.mods_match }
					: null,
			running
		})
	);

	// Keyed on the id, so a re-read of the same server's row does not read the preview again.
	const instanceId = $derived(instance.id);
	$effect(() => {
		void load(instanceId, setupId, modsOnly);
	});
	// A reply that lands after this closes must not reach the parent's bound preview.
	$effect(() => () => void latest());

	/** Reads the preview of setup on server id, keeping only the newest reply. */
	async function load(id: string, setup: string, onlyMods: boolean) {
		const current = latest();
		preview = null;
		failure = null;
		loading = true;
		try {
			const result = await setups.preview(id, setup, onlyMods);
			if (current() && result.setup.id === setup) preview = result;
		} catch (err) {
			if (current()) failure = err;
		} finally {
			if (current()) loading = false;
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
			if (hasCode(err, 'stale_write')) {
				preview = null;
				failure = err;
			} else {
				actionFailure = err;
			}
		}
	}

	function finished(job: Job) {
		rolling = false;
		// A cancelled rollback changed nothing, so the choices stand.
		if (job.status !== 'cancelled') worldId = '';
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
			<p class="text-sm text-destructive">
				The world backup saved with this version is unavailable.
			</p>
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
							!restorable(backup) && 'opacity-60'
						]}
					>
						<input
							type="radio"
							name="rollback-world-{setupId}"
							value={backup.id}
							class="mt-0.5"
							disabled={!restorable(backup)}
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
								{#if backup.linked}<Badge variant="outline">Saved with this version</Badge>{/if}
								{#if backup.mods_match === false}<Badge variant="secondary"
										>Played with other mods</Badge
									>{/if}
								{#if !backup.consistent}<Badge variant="secondary">Best-effort</Badge>{/if}
								{#if backup.available === false}<Badge variant="destructive">Unavailable</Badge
									>{/if}
							</span>
							{#if backup.fits_game === false}
								<span class={['text-xs', warningText]}>{worldTooNew}</span>
							{/if}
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
	{#if applied}
		<p class="rounded-md border p-3 text-sm" data-testid="already-applied">
			This server already has this version's {modsOnly
				? 'mods and config files'
				: 'mods, config files and settings'}. Rolling back only writes the same files again.
		</p>
	{/if}
	{#if preview && preview.skips.length > 0}
		<p class="text-sm text-muted-foreground" data-testid="rollback-skips">
			{leftVersionsText(preview.skips)}
		</p>
	{/if}
	{#if games}
		<p class="text-sm text-muted-foreground" data-testid="game-stays">
			The game stays at {games[1]}. This version was saved on {games[0]}, which Valmin cannot put
			back yet.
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
		<div class="rounded-lg border p-4">
			<JobProgress {jobId} onfinish={finished} cancel={canRollBack} />
		</div>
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
