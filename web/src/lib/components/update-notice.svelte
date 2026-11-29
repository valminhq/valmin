<script lang="ts">
	import { actions, instances, type Instance, type UpdateStatus } from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import PatchNotes from '#lib/components/patch-notes.svelte';
	import Problem from '#lib/components/problem.svelte';
	import ArrowUpCircle from '@lucide/svelte/icons/arrow-up-circle';

	let { instance, onchange }: { instance: Instance; onchange?: () => void } = $props();

	let status = $state<UpdateStatus | null>(null);
	let failure = $state<unknown>(null);
	/** Whether the first status read has ended, so nothing is drawn from a status not yet known. */
	let settled = $state(false);
	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	let confirming = $state(false);

	const allowed = $derived(session.allowed(instance.id));
	const canUpdate = $derived(allowed.includes(actions.gameUpdate));
	const canStart = $derived(allowed.includes(actions.start));
	/** An update on a running server stops it first, for a member who may stop it. */
	const stopsFirst = $derived(instance.state === 'running' && allowed.includes(actions.stop));
	/** Whether the open confirmation stops the server, fixed when it opens. */
	let confirmStops = $state(false);
	let startAfter = $state(true);
	const available = $derived(status?.update_available === true);
	/** No observation yet, which is not the same answer as a matching one — so it is reported
	 * as unchecked, and the control stays reachable before any check has run. */
	const unchecked = $derived(!status?.public_build_id);
	const branch = $derived(status?.branch ?? instance.game_branch);
	const head = $derived(status?.branch_build_id ?? null);
	/** A password branch: Steam never lists its builds, so updating is the only way to learn
	 * whether a newer one exists. */
	const unlisted = $derived(!unchecked && !head);
	const installed = $derived(status?.installed_build_id ?? null);
	/** A notice is for something an operator has to decide. Being on the current build is a
	 * fact about the server, so it renders as one rather than as a standing alert. */
	const newsworthy = $derived(available || unchecked);
	const verb = $derived(installed && !newsworthy && !unlisted ? 'Reinstall' : 'Update');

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

	function ask() {
		confirmStops = stopsFirst;
		// A new build can break a mod, so a modded server is better checked before players join.
		startAfter = !instance.modded;
		confirming = true;
	}

	async function update() {
		failure = null;
		try {
			const around = confirmStops ? { stop: true, start: startAfter && canStart } : undefined;
			const job = await instances.updateGame(instance.id, instance.modded, around);
			jobId = job.job_id;
			jobRunning = true;
		} catch (err) {
			failure = err;
		}
	}

	function finished() {
		jobRunning = false;
		void load(instance.id);
		onchange?.();
	}
</script>

{#if settled && (newsworthy || canUpdate)}
	<div id="update" class="grid gap-3">
		{#if newsworthy}
			<Alert.Root>
				<ArrowUpCircle />
				<Alert.Title>
					{#if !available}
						Game update
					{:else if branch === 'public'}
						A newer game build is available
					{:else}
						Branch {branch} has a different game build
					{/if}
				</Alert.Title>
				<Alert.Description class="[&_p:not(:last-child)]:mb-0">
					<div class="grid gap-3">
						{#if available}
							<p>
								This server runs build <span class="font-mono"
									>{status?.installed_build_id ?? 'unknown'}</span
								>; the {branch} branch is on
								<span class="font-mono">{head}</span>.
							</p>
						{:else}
							<p>
								No update check has completed yet. Updating fetches the current build of the {branch}
								branch directly.
							</p>
						{/if}
						{#if available}
							<PatchNotes />
						{/if}
						{#if branch !== 'public'}
							<p>
								Players need the same branch: in Steam, open Valheim's Properties, then Betas. An
								older build may not load a world a newer one saved; the archive taken first restores
								it.
							</p>
						{/if}

						{#if instance.modded}
							<!--
								Nothing auto-updates a modded server. A new build can break every mod on
								it, and the panel has no way to know in advance which ones — so the operator is
								told and decides, and the schedule that exists for vanilla servers skips this one.
							-->
							<p data-testid="modded-notice">
								This server has mods. Updating installs the new build and puts the mods back on it,
								but a new build can break a mod in ways the panel cannot check for. Test the update
								on a copy first. Nothing updates this server on its own — a schedule skips it and
								records the skip.
							</p>
						{/if}

						{#if canUpdate}
							<div class="flex flex-wrap items-center gap-3">
								<Button size="sm" disabled={blocked !== null} onclick={ask}>
									{stopsFirst ? 'Stop and update' : 'Update the game'}
								</Button>
								<span class="text-sm text-muted-foreground">
									{blocked ??
										(stopsFirst
											? 'Players are disconnected while the server stops. The world is archived first.'
											: 'The world is archived first, and this server is left stopped afterwards.')}
								</span>
							</div>
						{/if}
					</div>
				</Alert.Description>
			</Alert.Root>
		{:else}
			<div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border px-4 py-3">
				<p class="text-sm text-muted-foreground">
					{#if installed && unlisted}
						Game build <span class="font-mono text-foreground">{installed}</span> from branch {branch}.
						Steam does not list this branch's builds, so updating downloads its latest one.
					{:else if installed}
						Game build <span class="font-mono text-foreground">{installed}</span> is the current {branch}
						build.
					{:else}
						This server's game build is unknown.
					{/if}
				</p>
				<Button variant="ghost" size="sm" disabled={blocked !== null} onclick={ask}>
					{stopsFirst ? `Stop and ${verb.toLowerCase()}` : verb}
				</Button>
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
	</div>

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
			? `build ${head}`
			: `the current build of branch ${branch}`}. The world is archived first and is not touched by the update{instance.modded
			? ', and every installed mod is put back onto the new build'
			: ''}.{confirmStops && startAfter && canStart
			? ''
			: ' This server stays stopped afterwards so you can check it before starting.'}"
		confirmLabel={confirmStops ? `Stop and ${verb.toLowerCase()}` : verb}
		onconfirm={update}
	>
		{#if confirmStops && canStart}
			<div class="flex items-center gap-2">
				<Switch id="update-start" bind:checked={startAfter} />
				<Label for="update-start" class="font-normal">Start the server again when done</Label>
			</div>
		{/if}
	</DestructiveConfirm>
{/if}
