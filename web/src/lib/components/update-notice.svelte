<script lang="ts">
	import { stopsFirstFor } from '#lib/nav.js';
	import {
		actions,
		instances,
		type Instance,
		type UpdatePreview,
		type UpdateStatus
	} from '#lib/api/instances.js';
	import { hasCode } from '#lib/api/errors.js';
	import type { Job } from '#lib/api/types.js';
	import { gameBuildLabel } from '#lib/format.js';
	import { latestCall } from '#lib/latest.js';
	import { session } from '#lib/state/session.svelte.js';
	import { tick, type Snippet } from 'svelte';
	import { resolve } from '$app/paths';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import AddedFiles from '#lib/components/added-files.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import LastCopyWarning from '#lib/components/last-copy-warning.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import PatchNotes from '#lib/components/patch-notes.svelte';
	import Problem from '#lib/components/problem.svelte';
	import { warningBox } from '#lib/tone.js';
	import ArrowUpCircle from '@lucide/svelte/icons/arrow-up-circle';

	let {
		instance,
		onchange,
		test
	}: {
		instance: Instance;
		onchange?: () => void;
		/** The test on a copy, offered before the update itself. */
		test?: Snippet;
	} = $props();

	let status = $state<UpdateStatus | null>(null);
	let failure = $state<unknown>(null);
	/** Whether the first status read has ended, so nothing is drawn from a status not yet known. */
	let settled = $state(false);
	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	let confirming = $state(false);
	let changingSkip = $state(false);
	let skipButton = $state<HTMLElement | null>(null);
	let allowButton = $state<HTMLElement | null>(null);
	/** How many times a build was skipped or allowed here. The test on a copy is drawn anew after each, since
	 * what it can test changed. */
	let skipChanges = $state(0);
	/** What the update does with added files, read each time the confirmation opens; null until
	 * it has been read. */
	let preview = $state<UpdatePreview | null>(null);
	let previewFailed = $state(false);
	const latestPreview = latestCall();

	const allowed = $derived(session.allowed(instance.id));
	const canUpdate = $derived(allowed.includes(actions.gameUpdate));
	const canStart = $derived(allowed.includes(actions.start));
	/** An update on a running server stops it first, for a member who may stop it. */
	const stopsFirst = $derived(stopsFirstFor(instance.state, allowed));
	/** Whether the open confirmation stops the server, fixed when it opens. */
	let confirmStops = $state(false);
	let startAfter = $state(true);
	const available = $derived(status?.update_available === true);
	const skipped = $derived(status?.update_skipped === true);
	/** No observation yet, which is not the same answer as a matching one — so it is reported
	 * as unchecked, and the control stays reachable before any check has run. */
	const unchecked = $derived(!status?.public_build_id);
	const branch = $derived(status?.branch ?? instance.game_branch);
	const head = $derived(status?.branch_build_id ?? null);
	/** A password branch: Steam never lists its builds, so updating is the only way to learn
	 * whether a newer one exists. */
	const unlisted = $derived(!unchecked && !head);
	const installed = $derived(status?.installed_build_id ?? null);
	const installedLabel = $derived(
		installed && gameBuildLabel(status?.installed_version ?? null, installed)
	);
	const headLabel = $derived(head && gameBuildLabel(status?.branch_version ?? null, head));
	/** The server and branch of an update refused because its build cannot read the world, which is how a
	 * build Steam does not list becomes known. */
	let refusedBranch = $state<string | null>(null);
	/** The installed game cannot read the server's world, so the server cannot start. */
	const unreadable = $derived(status?.world_fits_installed === false);
	/** The branch's build cannot read it, so the update takes a confirmation of that. */
	const branchUnreadable = $derived(
		status?.world_fits_branch === false ||
			((status?.world_fits_branch ?? null) === null && refusedBranch === `${instance.id} ${branch}`)
	);
	/** Whether the update starts the server again. It cannot on a build that does not read the world:
	 * that start is confirmed on its own. */
	const startsAfter = $derived(confirmStops && startAfter && canStart && !branchUnreadable);
	const older = $derived(status?.older_build === true);
	/** Another branch whose build cannot be compared, so it may be an older one. */
	const maybeOlder = $derived(branch !== 'public' && (status?.older_build ?? null) === null);
	/** A notice is for something an operator has to decide. Being on the current build is a
	 * fact about the server, so it renders as one rather than as a standing alert. */
	const newsworthy = $derived((available || unchecked) && !skipped);
	const verb = $derived(installed && !newsworthy && !unlisted && !skipped ? 'Reinstall' : 'Update');

	/** Whether the update costs a server its game, as far as that is known: a reinstall puts the same one
	 * back, and nobody goes back on a test copy. */
	const losesGame = $derived(verb !== 'Reinstall' && !instance.test_of);
	/** Whether the panel keeps a copy of the game the update replaces. */
	const keepsGame = $derived(
		losesGame && Boolean(preview?.removed_known) && instance.game_builds_kept !== 0
	);
	/** What the update saves, naming the old game only when the panel holds a copy it will keep. A test copy
	 * only has its world backed up. */
	const savedFirst = $derived.by(() => {
		if (instance.test_of) return 'the world';
		const setup = instance.modded ? 'your mods and settings' : 'your settings';
		if (!keepsGame) {
			return `the world and ${setup}`;
		}
		const version = status?.installed_version;
		return `the world, ${setup}, and ${version ? `game ${version}` : 'the game it runs now'}`;
	});

	const savedLine = $derived(
		instance.test_of ? 'The world is saved first' : 'The world, mods and settings are saved first'
	);

	// Derived so a replaced row with the same id does not refetch.
	const id = $derived(instance.id);

	$effect(() => {
		void load(id);
	});

	async function load(id: string) {
		try {
			status = await instances.updateStatus(id);
		} catch (err) {
			failure = err;
		} finally {
			settled = true;
		}
	}

	/** Why an update cannot start, or null. It replaces the whole server tree, so a running
	 * server is stopped first, which only a member who may stop it can ask for. */
	const blocked = $derived.by(() => {
		if (jobRunning) return 'An update is running.';
		if (instance.state !== 'stopped' && !stopsFirst) return 'Stop this server to update it.';
		return null;
	});

	/** What the branch's build would do to the world, null when it reads it or that is not known. A build is
	 * named only when it is the one compared: an update may have been refused another. */
	const worldWarning = $derived(
		branchUnreadable
			? `${(status?.world_fits_branch === false && headLabel) || `The latest build of branch ${branch}`} cannot read this server's world and would start a new, empty one.`
			: null
	);

	function ask() {
		confirmStops = stopsFirst;
		// A new build can break a mod, so a modded server is better checked before players join.
		startAfter = !instance.modded;
		confirming = true;
		void loadPreview(instance.id);
	}

	/** Reads the preview for the open confirmation. */
	async function loadPreview(id: string) {
		const current = latestPreview();
		preview = null;
		previewFailed = false;
		try {
			const answer = await instances.updatePreview(id);
			if (current()) preview = answer;
		} catch {
			if (current()) previewFailed = true;
		}
	}

	async function update() {
		failure = null;
		try {
			const around = confirmStops ? { stop: true, start: startsAfter } : undefined;
			const consent = branchUnreadable ? { allow_new_world: true as const } : undefined;
			const choice = around || consent ? { ...around, ...consent } : undefined;
			const job = await instances.updateGame(instance.id, instance.modded, choice);
			jobId = job.job_id;
			jobRunning = true;
		} catch (err) {
			failure = err;
			if (hasCode(err, 'world_too_new')) refused();
		}
	}

	/** Skips the branch's build, or allows every build again, and reads what that changed. The pressed button
	 * goes away, so focus moves to the one that undoes it. */
	async function changeSkip(change: () => Promise<void>) {
		failure = null;
		changingSkip = true;
		try {
			await change();
			await load(instance.id);
			skipChanges++;
			onchange?.();
		} catch (err) {
			failure = err;
		} finally {
			changingSkip = false;
		}
		await tick();
		if (document.activeElement === document.body) (allowButton ?? skipButton)?.focus();
	}

	/** Notes that the branch's build cannot read the world, so the next update asks to confirm it. */
	function refused() {
		refusedBranch = `${instance.id} ${branch}`;
		void load(instance.id);
	}

	function finished(job: Job) {
		jobRunning = false;
		if (job.error_code === 'world_too_new') refused();
		void load(instance.id);
		onchange?.();
	}
</script>

{#if unreadable}
	<div role="alert" class={['grid gap-1 rounded-md border p-3 text-sm', warningBox]}>
		<p class="font-medium">The installed game cannot read this server's world</p>
		<p>
			A newer game saved it. {installedLabel ?? 'The installed game'} would start a new, empty world,
			so Valmin does not start this server. {#if !branchUnreadable}
				Update the game,
			{:else if canUpdate}
				Choose a newer game version under <a
					class="underline"
					href={resolve('/instances/[id]/settings#game-version', { id: instance.id })}>Settings</a
				>, then update,
			{:else}
				Ask an administrator to install a newer game version,
			{/if} or restore an older backup{#if allowed.includes(actions.backupsList)}&nbsp;from
				<a class="underline" href={resolve('/instances/[id]/backups', { id: instance.id })}
					>Backups</a
				>{/if}.
		</p>
	</div>
{/if}

<!-- The test on a copy is rendered once, outside the branches that follow the status, so a
     status read never rebuilds it. -->
{#if settled && newsworthy}
	<div id="update" role="region" class="grid gap-2" aria-labelledby="update-heading">
		<h3 id="update-heading" class="flex items-center gap-2 text-sm font-semibold">
			<ArrowUpCircle class="size-4" aria-hidden="true" />
			{#if !available}
				Game update
			{:else if older}
				Branch {branch} has an older game build
			{:else if branch === 'public'}
				A newer game build is available
			{:else}
				Branch {branch} has a different game build
			{/if}
		</h3>
		<div class="grid gap-2 text-sm text-muted-foreground">
			{#if available}
				<p>
					This server runs {installedLabel ?? 'an unknown build'}; the {branch} branch is on {headLabel}.
				</p>
				{#if !older}<PatchNotes />{/if}
			{:else}
				<p>
					No update check has completed yet. Updating fetches the current build of the {branch}
					branch directly.
				</p>
			{/if}
			{#if branch !== 'public'}
				<p>Players need the same branch: in Steam, open Valheim's Properties, then Betas.</p>
			{/if}
			{#if (older || maybeOlder) && !branchUnreadable && status?.world_fits_branch !== true}
				<p>
					An older build may not load a world a newer one saved, and may start a new, empty one. The
					archive taken first restores it.
				</p>
			{/if}
			{#if instance.modded}
				<p data-testid="modded-notice">
					A new build can break a mod, and the panel cannot check which.{test
						? ' Test it on a copy first.'
						: ''}
				</p>
			{/if}
		</div>
	</div>
{:else if settled && skipped}
	<div id="update" class="grid gap-3 text-sm" data-testid="skipped-build">
		<div class="grid gap-1 text-muted-foreground">
			{#if headLabel}
				<p class="first-letter:uppercase">
					{headLabel} is skipped until this branch gets another build.
				</p>
				{#if !older}
					<p>Players whose game has already updated may not be able to join.</p>
				{/if}
			{:else}
				<p>
					This server skips a game build, and the newest build of branch {branch} is not known. Schedules
					leave the game alone until updates are allowed again.
				</p>
			{/if}
		</div>
		{#if canUpdate}
			<div class="flex flex-wrap items-center gap-3">
				<Button
					bind:ref={allowButton}
					variant="outline"
					size="sm"
					disabled={changingSkip}
					onclick={() => changeSkip(() => instances.allowUpdate(instance.id))}
				>
					Allow again
				</Button>
				<Button variant="ghost" size="sm" disabled={blocked !== null} onclick={ask}>
					{stopsFirst ? 'Stop and update anyway' : 'Update anyway'}
				</Button>
				{#if blocked || worldWarning}
					<span class="text-muted-foreground">{blocked ?? worldWarning}</span>
				{/if}
			</div>
		{/if}
	</div>
{:else if settled && canUpdate}
	<div id="update" class="flex flex-wrap items-center justify-between gap-3">
		<p class="text-sm text-muted-foreground">
			{#if installed && unlisted}
				This server runs {installedLabel} from branch {branch}. Steam does not list this branch's
				builds, so updating downloads its latest one.
			{:else if installed}
				The installed {installedLabel} is the current {branch} build.
			{:else}
				This server's game build is unknown.
			{/if}
		</p>
		<div class="flex flex-wrap items-center gap-3">
			{#if worldWarning && !unreadable}
				<span class="text-sm text-muted-foreground">{worldWarning}</span>
			{/if}
			<Button variant="ghost" size="sm" disabled={blocked !== null} onclick={ask}>
				{stopsFirst ? `Stop and ${verb.toLowerCase()}` : verb}
			</Button>
		</div>
	</div>
{/if}

{#key skipChanges}
	{@render test?.()}
{/key}

{#if settled && newsworthy && canUpdate}
	<div class="flex flex-wrap items-center gap-3">
		<Button size="sm" disabled={blocked !== null} onclick={ask}>
			{stopsFirst ? 'Stop and update' : 'Update the game'}
		</Button>
		{#if available && head}
			<Button
				bind:ref={skipButton}
				variant="ghost"
				size="sm"
				disabled={changingSkip || jobRunning}
				onclick={() => changeSkip(() => instances.skipUpdate(instance.id, head))}
			>
				Skip this version
			</Button>
		{/if}
		<span class="text-sm text-muted-foreground">
			{blocked ??
				worldWarning ??
				(stopsFirst
					? `Players are disconnected while the server stops. ${savedLine}.`
					: `${savedLine}, and this server is left stopped afterwards.`)}
		</span>
	</div>
{/if}

<Problem error={failure} />

{#if jobId}
	<!--
		The update takes a pre-update archive, downloads the build, clones it and
		replays every installed package, and parks the server stopped afterwards rather
		than starting it (B7). All of that is the daemon's job to report.
	-->
	<div class="rounded-lg border p-4">
		<JobProgress {jobId} onfinish={finished} />
	</div>
{/if}

{#if settled && (newsworthy || canUpdate)}
	<!--
		An update replaces the whole server tree, and on a modded server it also decides what
		happens to the mods — which is the confirmation the daemon refuses to run without.
	-->
	<DestructiveConfirm
		bind:open={confirming}
		name={instance.name}
		title="{verb} {instance.name}?"
		description="{confirmStops
			? 'Connected players are disconnected while the server saves the world and stops. Then the'
			: 'The'} server files are replaced with {head
			? headLabel
			: `the current build of branch ${branch}`}{instance.modded
			? ', and every installed mod is put back onto the new build'
			: ''}. The world is not touched. Saved first: {savedFirst}.{keepsGame
			? ' You can go back to that game later.'
			: ''}{startsAfter
			? ''
			: ' This server stays stopped afterwards so you can check it before starting.'}"
		confirmLabel={confirmStops ? `Stop and ${verb.toLowerCase()}` : verb}
		onconfirm={update}
	>
		{#if worldWarning}
			<p class={['rounded-md border p-3 text-sm', warningBox]} data-testid="unreadable-build">
				{worldWarning}
				{status?.world_fits_installed === true && installedLabel
					? `${installedLabel}, which is installed now, reads it.`
					: ''}
				The world is backed up first, and Valmin asks again before the server starts on it.
			</p>
		{:else if (older || maybeOlder) && status?.world_fits_branch !== true}
			<p class={['rounded-md border p-3 text-sm', warningBox]} data-testid="older-build">
				{older
					? 'This build is older than the one installed. It may'
					: 'Valmin cannot tell whether this build is older than the one installed. An older one may'}
				not load the current world and may start a new, empty one. The world is backed up first.
			</p>
		{/if}
		{#if losesGame && installed && preview?.removed_known === false}
			<LastCopyWarning />
		{/if}
		{#if preview}
			<AddedFiles {preview} />
		{:else if previewFailed}
			<p class="text-sm text-muted-foreground">
				Files you added outside the mods folder are removed. They could not be listed.
			</p>
		{/if}
		{#if confirmStops && canStart && !branchUnreadable}
			<div class="flex items-center gap-2">
				<Switch id="update-start" bind:checked={startAfter} />
				<Label for="update-start" class="font-normal">Start the server again when done</Label>
			</div>
		{/if}
	</DestructiveConfirm>
{/if}
