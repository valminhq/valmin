<script lang="ts">
	import { plural } from '#lib/format.js';
	import { applyDescription } from '#lib/pre-update.js';
	import { resolve } from '$app/paths';
	import {
		actions,
		instances,
		isTransient,
		type Instance,
		type UpdateStatus,
		type UpdateTest
	} from '#lib/api/instances.js';
	import { unfinishedJob } from '#lib/api/jobs.js';
	import { session } from '#lib/state/session.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics } from '#lib/socket/messages.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import ChangelogToggle from '#lib/components/changelog-toggle.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import LastCopyWarning from '#lib/components/last-copy-warning.svelte';
	import Problem from '#lib/components/problem.svelte';
	import StateBadge from '#lib/components/state-badge.svelte';
	import FlaskConical from '@lucide/svelte/icons/flask-conical';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	let { instance, onchange }: { instance: Instance; onchange?: () => void } = $props();

	let test = $state<UpdateTest | null>(null);
	let status = $state<UpdateStatus | null>(null);
	let jobId = $state<string | null>(null);
	// Whether the first read has ended, so the form to start a test is not drawn over a copy
	// that exists but has not been read yet.
	let loaded = $state(false);
	let failure = $state<unknown>(null);
	// Whether the game-build checkbox has its answer, from the first load or from the person.
	// Neither a reload nor a slow first load may overwrite it.
	let chosen = false;
	let tryGame = $state(true);
	let tryMods = $state(true);
	/** Whether what a test tries can be chosen. */
	let choosing = $state(false);
	let starting = $state(false);
	let confirmingApply = $state(false);
	/** Whether applying replaces the only copy of the game the server runs, as far as that is known. */
	let losesLastCopy = $state(false);
	let confirmingDiscard = $state(false);

	// Derived so a replaced row with the same id does not refetch.
	const id = $derived(instance.id);
	const isCopy = $derived(Boolean(instance.test_of));
	// The page replaces the row on every state message; a derived value only changes when the
	// fact does, so the card does not reload or reset its choices each time.
	const modded = $derived(instance.modded);
	const allowed = $derived(session.allowed(id));
	const canTest = $derived(
		[actions.clone, actions.gameUpdate, actions.modsManage].every((a) => allowed.includes(a))
	);
	const busy = $derived(jobId !== null);
	const copyRunning = $derived(test?.copy_state === 'running');
	const copySettled = $derived(test !== null && !isTransient(test.copy_state));
	const sourceSettled = $derived(instance.state === 'stopped' || instance.state === 'running');
	const gameChanged = $derived(test !== null && test.copy_build_id !== test.source_build_id);
	const gameOffered = $derived(offersGame(status));
	/** The branch's build cannot read the server's world, so a test of it cannot succeed. */
	const gameUnreadable = $derived(status?.world_fits_branch === false);
	const testGame = $derived(tryGame && gameOffered && !gameUnreadable);
	// A server without the mod framework can only have its game build tested.
	const testMods = $derived(modded && tryMods);
	// Crashes the update may have caused, and those the server has as well.
	const newCrashes = $derived(test?.crashed.filter((c) => c.before !== 'crashed') ?? []);
	const oldCrashes = $derived(test?.crashed.filter((c) => c.before === 'crashed') ?? []);
	// What an apply installs, as the confirmation names it. An apply with nothing to install
	// leaves the server running.
	const applyParts = $derived([
		...(test?.game_newer ? ['the game build'] : []),
		...(test && test.mod_changes.length > 0 ? [plural(test.mod_changes.length, 'mod update')] : [])
	]);
	const description = $derived(
		applyDescription({
			parts: applyParts,
			game: test?.game_newer ?? false,
			running: instance.state === 'running',
			problems: test?.problems ?? []
		})
	);

	// Only someone who can test sees the card, so no one else asks the daemon about it.
	$effect(() => {
		if (isCopy || !canTest) return;
		void load(id);
	});

	// The copy stops itself when it has been empty for a while, so its state is followed. Derived
	// so a reload that finds the same copy keeps the subscription.
	const copyId = $derived(test?.copy_id);
	$effect(() => {
		if (!copyId) return;
		return socket.subscribe(topics.state(copyId), (m) => {
			if (m.type === 'state') void load(id);
		});
	});

	/** Whether a test can install a new game build. A status that is not known offers one. */
	function offersGame(status: UpdateStatus | null): boolean {
		return status?.update_available !== false && status?.update_skipped !== true;
	}

	const testJobs = ['update_test', 'update_apply'];

	/** Reads the copy, the update status and whether a test or apply is still running, so the
	 * card is right after a reload. A failed read keeps what the card showed. */
	async function load(id: string) {
		try {
			const [report, latest, page] = await Promise.all([
				instances.updateTest(id),
				instances.updateStatus(id).catch(() => null),
				instances.jobPage(id, 5)
			]);
			test = report;
			status = latest;
			const running = unfinishedJob(page.items, testJobs);
			if (running && jobId === null) jobId = running.job_id;
			if (!chosen) {
				tryGame = offersGame(latest);
				chosen = true;
			}
		} catch (err) {
			failure = err;
		} finally {
			loaded = true;
		}
	}

	/** Runs one request that answers with a job and follows that job. */
	async function run(start: () => Promise<{ job_id: string }>) {
		failure = null;
		try {
			jobId = (await start()).job_id;
		} catch (err) {
			failure = err;
		}
	}

	/** Starts a test of what is ticked. A refused one leaves the choices open, since the answer is about them. */
	async function startTest() {
		if (starting) return;
		starting = true;
		await run(() => instances.startUpdateTest(id, { game: testGame, mods: testMods }));
		starting = false;
		if (jobId !== null) choosing = false;
	}
	/** Opens the confirmation to apply, and looks up whether the old game would be lost. */
	async function askToApply() {
		confirmingApply = true;
		losesLastCopy = false;
		if (!test?.game_newer) return;
		const preview = await instances.updatePreview(id).catch(() => null);
		losesLastCopy = preview?.removed_known === false;
	}

	const apply = () => run(() => instances.applyUpdateTest(id));
	/** Runs action on the test copy, when there is one. */
	function onCopy(action: (copy: string) => Promise<{ job_id: string }>) {
		const copy = copyId;
		if (copy) void run(() => action(copy));
	}
	const discard = () => onCopy((copy) => instances.remove(copy, false));
	const stopCopy = () => onCopy((copy) => instances.stop(copy));

	function finished() {
		jobId = null;
		void load(id);
		onchange?.();
	}

	const limits = (t: UpdateTest) =>
		`${t.copy_mem_limit_mb} MB of memory, ${
			t.copy_cpu_limit === null ? 'all cores' : `${t.copy_cpu_limit} cores`
		}`;
</script>

<!-- It stands in the row of the update's own buttons, and takes a line of its own for anything more. -->
{#if isCopy}
	<Alert.Root class="basis-full">
		<FlaskConical />
		<Alert.Title>This is a copy made to test an update</Alert.Title>
		<Alert.Description>
			It stops itself after 10 minutes with nobody on it. Apply the update or discard this copy from <a
				class="underline"
				href={resolve('/instances/[id]', { id: instance.test_of ?? '' })}>the original server</a
			>.
		</Alert.Description>
	</Alert.Root>
{:else if canTest && ((busy && jobId) || test)}
	<section id="update-test" class="grid basis-full gap-3" aria-labelledby="update-test-heading">
		<h3 id="update-test-heading" class="text-sm font-semibold">Test on a copy</h3>
		{#if busy && jobId}
			<div class="rounded-lg border p-4">
				<JobProgress {jobId} onfinish={finished} />
			</div>
		{:else if test}
			<div class="grid gap-1 text-sm">
				<p class="flex flex-wrap items-center gap-2">
					<a class="font-medium underline" href={resolve('/instances/[id]', { id: test.copy_id })}
						>{test.copy_name}</a
					>
					<StateBadge state={test.copy_state} />
					<span class="text-muted-foreground">
						port {test.copy_port}, {limits(test)}
					</span>
				</p>
				<p>
					Game build
					{#if !test.copy_build_id}
						<span class="text-muted-foreground">not known yet</span>
					{:else if gameChanged}
						<span class="font-mono">{test.source_build_id}</span> becomes
						<span class="font-mono">{test.copy_build_id}</span>
					{:else}
						<span class="font-mono">{test.copy_build_id}</span> is unchanged
					{/if}
				</p>
				{#if test.made_by_schedule}
					<p class="text-muted-foreground">
						Made by a schedule. A scheduled game update replaces it on its next run, or, after a
						failed test, once a newer game build or mod release is out or you skip an update. A
						scheduled update test waits until you apply or discard it.
					</p>
				{/if}
			</div>

			{#if test.mod_changes.length > 0}
				<div class="grid gap-2">
					<p class="text-sm font-medium">
						{plural(test.mod_changes.length, 'mod update')} on the copy
					</p>
					<ul class="grid gap-2">
						{#each test.mod_changes as change (change.full_name)}
							<li class="rounded-md border px-3 py-2 text-sm">
								<span class="font-medium">{change.full_name}</span>
								<span class="text-muted-foreground">
									{change.from ?? 'new'} to {change.to}
								</span>
								<ChangelogToggle
									instanceId={id}
									fullName={change.full_name}
									version={change.to}
									source={change.source}
								/>
							</li>
						{/each}
					</ul>
				</div>
			{/if}

			<div class="grid gap-2 text-sm" data-testid="boot-result">
				{#if test.new_world}
					<Alert.Root variant="destructive">
						<TriangleAlert />
						<Alert.Title>
							The copy started a new world instead of loading the one of {instance.name}
						</Alert.Title>
						<Alert.Description>
							The update may do the same on {instance.name}, so do not apply it.
						</Alert.Description>
					</Alert.Root>
				{/if}
				{#if test.result === 'needs_look'}
					<Alert.Root>
						<TriangleAlert />
						<Alert.Title>This test needs a look</Alert.Title>
						<Alert.Description>
							<p>The test does not prove that the update works:</p>
							<ul class="list-disc pl-5">
								{#each test.problems as problem (problem)}
									<li>{problem}</li>
								{/each}
							</ul>
							<p>
								{copyRunning ? 'Join the copy' : 'Start the copy, join it'} and check its world before
								you apply the update.
							</p>
						</Alert.Description>
					</Alert.Root>
				{/if}
				{#if test.failed.length > 0}
					<Alert.Root variant="destructive">
						<Alert.Title>
							{test.failed.length}
							{test.failed.length === 1 ? 'mod' : 'mods'} failed to load on the copy
						</Alert.Title>
						<Alert.Description>
							<ul class="grid gap-1">
								{#each test.failed as f (f.full_name)}
									<li>
										<span class="font-medium">{f.full_name}</span>
										<span class="font-mono text-xs break-all">{f.load_error}</span>
									</li>
								{/each}
							</ul>
						</Alert.Description>
					</Alert.Root>
				{/if}
				{#if newCrashes.length > 0}
					<Alert.Root variant={test.result === 'failed' ? 'destructive' : 'default'}>
						<Alert.Title>
							{plural(newCrashes.length, 'mod')} crashed while loading on the copy
						</Alert.Title>
						<Alert.Description>
							<ul class="grid gap-1">
								{#each newCrashes as c, i (i)}
									<li>
										<span class="font-medium">{c.name} {c.version}</span>
										<span class="font-mono text-xs break-all">{c.load_error}</span>
										{#if c.before === 'loaded'}
											<span class="block"
												>It did not crash this way when {instance.name} last started.</span
											>
										{/if}
									</li>
								{/each}
							</ul>
						</Alert.Description>
					</Alert.Root>
				{/if}
				{#if test.failed.length > 0 || newCrashes.length > 0}
					<!-- The alerts above are the report. -->
				{:else if test.plugin_load === null && !test.modded}
					{#if test.result === 'passed'}
						<p>No mods to check: the copy started and reported ready.</p>
					{/if}
				{:else if test.plugin_load === null}
					<p class="text-muted-foreground">
						The copy has not written a mod loader log, so no mod has been checked yet.
					</p>
				{:else if test.plugin_load.complete}
					<p>
						{test.plugin_load.loaded}
						{test.plugin_load.loaded === 1 ? 'mod' : 'mods'} loaded on the copy and none failed.
					</p>
				{/if}
				{#if test.plugin_load && !test.plugin_load.complete}
					<p class="text-muted-foreground">
						The mod loader on the copy had not finished: {test.plugin_load.loaded}
						{test.plugin_load.loaded === 1 ? 'mod' : 'mods'} loaded so far.
					</p>
				{/if}
				{#if oldCrashes.length > 0}
					<p class="text-muted-foreground">
						Crashed while loading, as on {instance.name} now:
						{[...new Set(oldCrashes.map((c) => c.name))].join(', ')}.
					</p>
				{/if}
				{#if test.not_seen.length > 0}
					<p class="text-muted-foreground">
						The loader said nothing about {test.not_seen.join(', ')}.
					</p>
				{/if}
			</div>

			<div class="flex flex-wrap items-center gap-3">
				<Button size="sm" disabled={!test.applicable || !sourceSettled} onclick={askToApply}>
					Apply to {instance.name}
				</Button>
				{#if copyRunning}
					<Button size="sm" variant="outline" onclick={stopCopy}>Stop the copy</Button>
				{:else}
					<Button
						size="sm"
						variant="outline"
						disabled={!copySettled}
						onclick={() => (confirmingDiscard = true)}
					>
						Discard the copy
					</Button>
				{/if}
				<span class="text-sm text-muted-foreground">
					{#if copyRunning}
						Join the copy on port {test.copy_port} to try it, and stop it before discarding it.
					{:else}
						Applying stops {instance.name} if it runs, installs this update and starts it again.
					{/if}
				</span>
			</div>
			{#if test.apply_blocker}
				<p class="text-sm text-muted-foreground first-letter:uppercase">{test.apply_blocker}.</p>
			{:else if !sourceSettled}
				<p class="text-sm text-muted-foreground">
					{instance.name} is {instance.state}; the update can be applied once it is stopped or
					running.
				</p>
			{/if}
		{/if}
		<Problem error={failure} />
	</section>
{:else if canTest && loaded}
	<Button
		size="sm"
		variant="outline"
		aria-expanded={choosing}
		aria-controls={choosing ? 'update-test' : undefined}
		onclick={() => (choosing = !choosing)}
	>
		<FlaskConical /> Test on a copy
	</Button>
	{#if choosing}
		<div
			id="update-test"
			role="group"
			aria-label="Test on a copy"
			class="grid basis-full gap-3 rounded-lg border p-3 text-sm"
		>
			<div class="flex flex-wrap items-center gap-x-6 gap-y-2">
				<div class="flex items-start gap-2">
					<input
						id="try-game"
						type="checkbox"
						class="mt-0.5 size-4 accent-primary"
						bind:checked={() => testGame, (on) => (tryGame = on)}
						disabled={gameUnreadable || !gameOffered}
						onchange={() => (chosen = true)}
					/>
					<Label for="try-game" class="grid gap-1 text-sm font-normal">
						New game build
						{#if gameUnreadable}
							<span class="text-xs text-muted-foreground">
								It cannot read this server's world.
							</span>
						{:else if status?.update_skipped}
							<span class="text-xs text-muted-foreground">This server skips it.</span>
						{:else if !gameOffered}
							<span class="text-xs text-muted-foreground">
								This server already has the newest {status?.branch ?? ''} build.
							</span>
						{/if}
					</Label>
				</div>
				{#if modded}
					<div class="flex items-start gap-2">
						<input
							id="try-mods"
							type="checkbox"
							class="mt-0.5 size-4 accent-primary"
							bind:checked={tryMods}
						/>
						<Label for="try-mods" class="text-sm font-normal">Pending mod updates</Label>
					</div>
				{/if}
				<Button
					size="sm"
					aria-disabled={starting}
					disabled={!testGame && !testMods}
					onclick={startTest}>Start the test</Button
				>
			</div>
			<p class="text-muted-foreground">
				The copy runs beside {instance.name} on half the CPU, unlisted, and stops after 10 minutes with
				nobody on it.
			</p>
		</div>
	{/if}
	{#if failure}<div class="basis-full"><Problem error={failure} /></div>{/if}
{/if}

{#if canTest && !isCopy && test}
	<DestructiveConfirm
		bind:open={confirmingApply}
		name={instance.name}
		title="Apply the update to {instance.name}?"
		{description}
		confirmLabel="Apply"
		onconfirm={apply}
	>
		{#if losesLastCopy}
			<LastCopyWarning />
		{/if}
	</DestructiveConfirm>
	<DestructiveConfirm
		bind:open={confirmingDiscard}
		name={test.copy_name}
		title="Discard {test.copy_name}?"
		description="The copy is deleted with its world and backups. {instance.name} is not touched."
		confirmLabel="Discard"
		onconfirm={discard}
	/>
{/if}
