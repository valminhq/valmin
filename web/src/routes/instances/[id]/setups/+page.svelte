<script lang="ts">
	import { tick } from 'svelte';
	import { latestCall } from '#lib/latest.js';
	import { NativeSelect } from '#lib/components/ui/native-select/index.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { formatInstant, gameBuildLabel, upperFirst } from '#lib/format.js';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { actions, instances, type Instance, type InstanceState } from '#lib/api/instances.js';
	import { backups, type Backup } from '#lib/api/backups.js';
	import {
		setups,
		type LastRollback as Rollback,
		type RollbackChoice,
		type SavedSetup,
		type SetupDetail,
		type SetupGame,
		type SetupPreview
	} from '#lib/api/setups.js';
	import {
		gameChange,
		gameName,
		gameOf,
		gamesApart,
		gameNameBeside,
		hasGameCopy,
		holdsWorld,
		keepNote,
		versionKeeps
	} from '#lib/versions.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics, type ServerMessage } from '#lib/socket/messages.js';
	import { withLive } from '#lib/state/instances.svelte.js';
	import { changeSummary } from '#lib/compare.js';
	import { linkedChoice } from '#lib/rollback-form.js';
	import { unfinishedJob } from '#lib/api/jobs.js';
	import { mods, type InstalledMod } from '#lib/api/mods.js';
	import type { Job } from '#lib/api/types.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import LastRollback from '#lib/components/last-rollback.svelte';
	import Problem from '#lib/components/problem.svelte';
	import SetupComparison, { type ComparisonSide } from '#lib/components/setup-comparison.svelte';
	import SetupRollback from '#lib/components/setup-rollback.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import GitCompareArrows from '@lucide/svelte/icons/git-compare-arrows';
	import Pin from '@lucide/svelte/icons/pin';
	import PinOff from '@lucide/svelte/icons/pin-off';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	const id = $derived(page.params.id ?? '');
	/** May save and delete versions, choose what mod changes save, and roll back settings too. */
	const canManage = $derived(session.allowed(id).includes(actions.setupsManage));
	/** May see the versions and roll back mods and config files. */
	const canSee = $derived(canManage || session.allowed(id).includes(actions.modsManage));
	const canRollBack = $derived(session.allowed(id).includes(actions.modsManage));
	const canReadConfigs = $derived(session.allowed(id).includes(actions.configRaw));
	const canBackUp = $derived(session.allowed(id).includes(actions.backupsCreate));
	/** The world backup choice that takes a backup during the save. */
	const backUpNow = 'now';
	/** The world backup choice that waits for the one the next mod or game update takes. */
	const linkNext = 'next';

	let instance = $state<Instance | null>(null);
	const stopped = $derived(instance?.state === 'stopped');
	/** A version saves from a stopped or a running server. */
	const canSave = $derived(stopped || instance?.state === 'running');
	/** Why the server cannot save a version now. */
	const unsettled = $derived(
		instance?.state === 'error'
			? 'This server needs a check first; open its overview.'
			: 'Wait for this server to finish starting or stopping.'
	);
	let list = $state<SavedSetup[]>([]);
	/** The game the server runs, null until the versions are read. */
	let currentGame = $state<SetupGame | null>(null);
	const running = $derived({
		build: currentGame?.build ?? '',
		version: currentGame?.game_version ?? null
	});
	/** Whether the panel holds no copy of that game, so no version can keep it. */
	const noCopy = $derived(currentGame?.game_files === 'missing');
	let loading = $state(true);
	let failure = $state<unknown>(null);
	let actionFailure = $state<unknown>(null);
	let backupFailure = $state<unknown>(null);
	let availableBackups = $state<Backup[]>([]);
	let backupCursor = $state<string | null>(null);
	let loadingBackups = $state(false);
	let name = $state('Working before update');
	let worldBackupId = $state(linkNext);
	let keepPackages = $state(true);
	/** Whether the version being saved is kept, and its game build with it. */
	let keepGame = $state(false);
	let selectedId = $state('');
	/** The rollback that the page address or the last rollback leads to: its version, and what is chosen when that
	 * opens. It holds until a version is opened by hand. */
	let asked = $state<{ setupId: string; choice: Partial<RollbackChoice> } | null>(null);
	/** The server's last rollback, null when there is nothing to say about one. */
	let lastRollback = $state<Rollback | null>(null);
	/** Whether the open version's rollback is running, which holds it open. */
	let rolling = $state(false);
	/** A rollback this page found running, which it did not start itself, and whether it still runs. Its result stays
	 * until another rollback has ended. */
	let foundJob = $state('');
	let foundRunning = $state(false);
	/** The selected version's preview, as its rollback read it. */
	let preview = $state<SetupPreview | null>(null);
	/** Whether the open version is compared with another one. */
	let comparing = $state(false);
	/** The version the open one is compared with, '' for none. */
	let compareWith = $state('');
	let other = $state<SetupDetail | null>(null);
	/** The server's installed mods, for what changed after the newest version; null when unread. */
	let currentMods = $state<InstalledMod[] | null>(null);
	let otherFailure = $state<unknown>(null);
	/** Whether the version the page address names has been opened, which happens once. */
	let linkedOpened = false;
	let deleteOpen = $state(false);
	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	let jobAction = $state<'save' | 'delete' | null>(null);
	let jobTarget = $state('');
	const latest = latestCall();

	const selected = $derived(list.find((setup) => setup.id === selectedId) ?? null);
	/** Backups a version can keep: consistent ones taken with the mods installed now, or that
	 * recorded no mods. */
	const linkedBackups = $derived(
		availableBackups.filter((backup) => backup.consistent && backup.mods_match_current !== false)
	);

	/** Whether a server in state has finished what changed it. */
	const settled = (state: InstanceState) => state === 'stopped' || state === 'running';

	// The server's state as it changes, so saving and rolling back say what they do to it now. Once it
	// settles, the versions are read again: an update may have saved one and changed the game.
	$effect(() =>
		socket.subscribe(topics.state(id), (m: ServerMessage) => {
			if (!instance) return;
			const before = instance.state;
			instance = withLive(instance, m);
			if (canSee && !settled(before) && settled(instance.state)) void load(id);
		})
	);

	$effect(() => {
		if (canSee) void load(id);
	});

	async function load(instanceId: string) {
		const current = latest();
		loading = true;
		failure = null;
		try {
			const [server, saved, installed, recent] = await Promise.all([
				instances.get(instanceId),
				setups.list(instanceId),
				mods.installed(instanceId).catch(() => null),
				instances.jobs(instanceId).catch(() => null)
			]);
			if (!current()) return;
			const unfinished = recent && unfinishedJob(recent, ['setup_rollback']);
			if (unfinished && !rolling) {
				foundJob = unfinished.job_id;
				foundRunning = true;
			}
			instance = server;
			list = saved.items;
			currentGame = saved.current_game;
			lastRollback = saved.last_rollback;
			currentMods = installed?.mods ?? null;
			const linked = saved.items.find((setup) => setup.id === page.url.searchParams.get('setup'));
			if (linked && !linkedOpened) {
				linkedOpened = true;
				void ask(linked.id, linkedChoice(page.url.searchParams));
			}
			if (selectedId && !saved.items.some((setup) => setup.id === selectedId)) {
				selectedId = '';
				preview = null;
			}
		} catch (err) {
			if (current()) failure = err;
		} finally {
			if (current()) loading = false;
		}
		if (canManage) void loadBackups(instanceId, false);
	}

	async function loadBackups(instanceId: string, older: boolean) {
		if (loadingBackups) return;
		loadingBackups = true;
		backupFailure = null;
		try {
			const page = await backups.list(instanceId, older ? backupCursor : null);
			if (instanceId !== id) return;
			availableBackups = older ? [...availableBackups, ...page.items] : page.items;
			backupCursor = page.next_cursor;
		} catch (err) {
			backupFailure = err;
		} finally {
			loadingBackups = false;
		}
	}

	// A mark every version carries tells nothing apart, so it is said once or not at all.
	const allAutomatic = $derived(list.length > 1 && list.every((setup) => setup.automatic));
	const allTruncated = $derived(list.length > 1 && list.every((setup) => setup.configs_truncated));

	/** Opens a version's rollback and comparison under its row, or closes the one open. */
	function open(setup: SavedSetup) {
		show(setup.id === selectedId ? '' : setup.id);
	}

	const rowId = (setupId: string) => `version-${setupId}`;

	/** Opens the version setupId with choice in its rollback, and scrolls to it. */
	async function ask(setupId: string, choice: Partial<RollbackChoice>) {
		show(setupId);
		asked = { setupId, choice };
		await tick();
		document.getElementById(rowId(setupId))?.scrollIntoView({ block: 'start', behavior: 'smooth' });
	}

	/** Opens the version setupId, or none for ''. */
	function show(setupId: string) {
		asked = null;
		preview = null;
		comparing = false;
		compareWith = '';
		other = null;
		otherFailure = null;
		selectedId = setupId;
	}

	/** Loads the version the selected one is compared with, or clears it for none. */
	async function loadOther(setupId: string) {
		other = null;
		otherFailure = null;
		if (!setupId) return;
		try {
			const detail = await setups.get(id, setupId);
			if (compareWith === setupId) other = detail;
		} catch (err) {
			if (compareWith === setupId) otherFailure = err;
		}
	}

	/** A side's game build, empty when it recorded none. */
	function buildName(version: string | null, build: string): string {
		return build && gameBuildLabel(version, build);
	}

	/** A saved version as one side of the comparison. */
	function setupSide(setup: SetupDetail, label: string): ComparisonSide {
		return {
			label,
			build: buildName(setup.game_version, setup.game_build_id),
			launch: setup.instance,
			mods: setup.mods,
			configs: setup.configs,
			read: (file) => setups.config(id, setup.id, file)
		};
	}

	/** What changed after each version, the game included: up to the next newer one, or up to the current
	 * server for the newest, whose config files are not compared. */
	const summaries = $derived.by(() => {
		const out: Record<string, string> = {};
		list.forEach((setup, i) => {
			const newer = list[i - 1];
			out[setup.id] = [
				gameChange(gameOf(setup), newer ? gameOf(newer) : running),
				newer
					? changeSummary(setup.mods, newer.mods, setup.configs_digest !== newer.configs_digest)
					: currentMods
						? changeSummary(setup.mods, currentMods)
						: ''
			]
				.filter(Boolean)
				.join(', ');
		});
		return out;
	});

	/** True from a save or delete until the daemon answers, so neither can be sent twice. */
	let sending = $state(false);

	async function run(action: 'save' | 'delete', target: string, call: () => Promise<Job>) {
		if (sending) return;
		sending = true;
		actionFailure = null;
		try {
			const job = await call();
			jobId = job.job_id;
			jobAction = action;
			jobTarget = target;
			jobRunning = true;
		} catch (err) {
			actionFailure = err;
		} finally {
			sending = false;
		}
	}

	/** The world backup choice to send: taking one now needs a stopped server, so a running one
	 * waits for the next mod or game update's instead. */
	const worldChoice = $derived(worldBackupId === backUpNow && !stopped ? linkNext : worldBackupId);

	function save() {
		const value = name.trim();
		if (!value || !canSave || jobRunning) return;
		const choice = worldChoice;
		void run('save', '', () =>
			setups.save(id, value, {
				worldBackupId:
					choice === backUpNow || choice === linkNext ? undefined : choice || undefined,
				backUpWorld: choice === backUpNow,
				linkNextWorld: choice === linkNext,
				light: !keepPackages,
				kept: keepGame && !noCopy
			})
		);
	}

	function remove() {
		const target = selected;
		if (!target || jobRunning) return;
		void run('delete', target.id, () => setups.remove(id, target.id));
	}

	/** True while a version is being kept or released. */
	let keeping = $state(false);

	/** Keeps setup and its game build, or stops keeping them, and reads the list again either way. */
	async function keep(setup: SavedSetup) {
		if (keeping) return;
		keeping = true;
		actionFailure = null;
		try {
			await setups.keep(id, setup.id, !setup.kept);
		} catch (err) {
			actionFailure = err;
		}
		await load(id);
		keeping = false;
	}

	function finished(job: Job) {
		jobRunning = false;
		if (job.status === 'succeeded' && jobAction === 'delete' && selectedId === jobTarget) {
			selectedId = '';
			preview = null;
		}
		void load(id);
	}

	/** Ends following the rollback the page found, whose result stays in view. */
	function foundFinished() {
		foundRunning = false;
		void load(id);
	}

	function when(iso: string): string {
		return formatInstant(iso);
	}
</script>

<div class="grid gap-6">
	<PageHeader title="Mod history" level={2}>
		Every mod install, removal and update, and every game update, first saves a version of the
		server's mods and configuration files. Roll back to any version, with one of the server's world
		backups if you choose.
	</PageHeader>

	{#if !canSee}
		<p class="text-sm text-muted-foreground">You don't have permission to see the mod history.</p>
	{:else}
		<Problem error={failure} />
		{#if loading && !instance}
			<p class="text-sm text-muted-foreground">Loading…</p>
		{:else if instance}
			{#if foundJob && !rolling}
				<section
					class="grid gap-2 rounded-lg border p-4"
					aria-labelledby="found-rollback"
					data-testid="found-rollback"
				>
					<h3 id="found-rollback" class="text-sm font-semibold">
						{foundRunning ? 'Rolling back this server' : 'Last rollback'}
					</h3>
					<JobProgress jobId={foundJob} onfinish={foundFinished} cancel={canRollBack} />
				</section>
			{/if}
			{#if lastRollback && !rolling && !foundRunning}
				<LastRollback
					instanceId={id}
					last={lastRollback}
					onopen={(setupId, choice) => void ask(setupId, choice)}
				/>
			{/if}
			<Card.Root>
				<Card.Header>
					<Card.Title>Versions</Card.Title>
					<Card.Description
						>Newest first. Open one to see what it saved and roll back.</Card.Description
					>
				</Card.Header>
				<Card.Content>
					{#if list.length === 0}
						<p class="text-sm text-muted-foreground">No versions saved for this server yet.</p>
					{:else}
						{#if allTruncated}
							<p class="mb-3 text-sm text-muted-foreground">
								Every version here skipped config files larger than 1 MiB, more than 8 folders deep,
								or past the first 5,000.
							</p>
						{:else if list.some((setup) => setup.configs_truncated)}
							<p class="mb-3 text-sm text-muted-foreground">
								A version marked <strong>Some configs left out</strong> skipped config files larger than
								1 MiB, more than 8 folders deep, or past the first 5,000.
							</p>
						{/if}
						<ul class="divide-y">
							{#each list as setup (setup.id)}
								{@const isOpen = selectedId === setup.id}
								<li
									id={rowId(setup.id)}
									class={['grid scroll-mt-4 gap-4 py-3', isOpen && '-mx-3 bg-muted/40 px-3']}
								>
									<!-- The row opens on a click to what it saved, its worlds, and the rollback. -->
									<div class="flex items-start gap-2">
										<button
											type="button"
											class="-mx-1 flex min-w-0 flex-1 cursor-pointer items-start gap-2 rounded-md px-1 text-left hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed"
											aria-expanded={isOpen}
											disabled={rolling}
											onclick={() => open(setup)}
										>
											<ChevronRight
												class={[
													'mt-1 size-4 shrink-0 text-muted-foreground transition-transform',
													isOpen && 'rotate-90'
												]}
												aria-hidden="true"
											/>
											<span class="grid min-w-0 gap-1">
												<strong class={isOpen ? 'break-words' : 'truncate'} title={setup.name}
													><span class="sr-only">Roll back or compare:</span> {setup.name}</strong
												>
												<span
													class="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground"
												>
													<span
														>{when(setup.created_at)}{setup.created_by
															? ` · by ${setup.created_by}`
															: ''}</span
													>
													{#if setup.automatic && !allAutomatic}<Badge variant="outline"
															>Automatic</Badge
														>{/if}
													{#if setup.kept}<Badge variant="outline">Kept</Badge>{/if}
													{#if hasGameCopy(setup) && gamesApart(gameOf(setup), running)}
														<Badge variant="outline"
															>{upperFirst(gameNameBeside(gameOf(setup), running))}</Badge
														>
													{/if}
													{#if holdsWorld(setup)}<Badge variant="outline">World</Badge>{/if}
													{#if setup.light}<Badge variant="outline">Light</Badge>{/if}
													{#if !setup.config_tree}
														<Badge variant="outline">Top-level .cfg only</Badge>
													{/if}
													{#if setup.configs_truncated && !allTruncated}
														<Badge variant="outline">Some configs left out</Badge>
													{/if}
												</span>
											</span>
										</button>
										{#if isOpen}{@render versionActions(setup)}{/if}
									</div>

									{#if isOpen}
										{@const kept = versionKeeps(setup, {
											running,
											canKeep: canManage
										})}
										<section class="grid gap-4 border-t pt-4" aria-label="Roll back or compare">
											<div class="grid gap-1 text-sm">
												<p class="flex flex-wrap gap-x-4 gap-y-1">
													<span data-testid="setup-keeps">{kept.keeps}</span>
													{#each [...kept.notes, ...(canManage ? [keepNote(setup)] : [])] as note (note)}
														<span class="text-muted-foreground">{note}</span>
													{/each}
												</p>
												{#if summaries[setup.id] && setup !== list[0]}
													<span class="text-sm break-words" data-testid="setup-then"
														>Then: {summaries[setup.id]}</span
													>
												{/if}
											</div>
											{#if comparing}
												<div
													class="grid gap-3 rounded-lg border bg-card p-3"
													data-testid="setup-compare"
												>
													<div class="flex flex-wrap items-center gap-x-3 gap-y-2">
														<Label for="setup-compare-with">Compare with</Label>
														<NativeSelect
															id="setup-compare-with"
															class="max-w-lg min-w-48 flex-1"
															bind:value={compareWith}
															onchange={() => loadOther(compareWith)}
														>
															<option value="">Choose a version</option>
															{#each list.filter((s) => s.id !== setup.id) as s (s.id)}
																<option value={s.id}>{s.name} · {when(s.created_at)}</option>
															{/each}
														</NativeSelect>
													</div>
													<Problem error={otherFailure} />
													{#if other && preview}
														<SetupComparison
															a={setupSide(other, `${other.name} (${when(other.created_at)})`)}
															b={setupSide(preview.setup, 'This version')}
															configTree={preview.setup.config_tree && other.config_tree}
															readable={canReadConfigs}
														/>
													{/if}
												</div>
											{/if}
											<h3 class="sr-only">Roll back</h3>
											{#key asked}
												<SetupRollback
													{instance}
													setupId={setup.id}
													opensWith={asked?.choice}
													busy={jobRunning || sending || foundRunning}
													bind:rolling
													bind:preview
													onfinish={() => {
														foundJob = '';
														void load(id);
													}}
												/>
											{/key}
										</section>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</Card.Content>
			</Card.Root>

			<Problem error={actionFailure} />
			{#if jobId}
				<div class="rounded-lg border p-4"><JobProgress {jobId} onfinish={finished} /></div>
			{/if}

			{#if canManage}
				<details class="group" data-testid="save-version">
					<summary
						class="flex cursor-pointer list-none flex-wrap items-center gap-x-2 gap-y-1 rounded-xl border bg-card px-6 py-4 text-sm font-medium hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden"
					>
						<ChevronRight
							class="size-4 transition-transform group-open:rotate-90"
							aria-hidden="true"
						/>
						Save a version now
						<span class="font-normal text-muted-foreground"
							>for a point you want to come back to, such as before an update</span
						>
					</summary>
					<Card.Root class="mt-4">
						<Card.Content class="grid gap-4">
							<p class="text-sm text-muted-foreground">
								Captures launch and backup settings, managed mods, and every file in the
								configuration editor except the console password file. The server may be running or
								stopped. Credentials and world files are not included.
							</p>
							<div class="grid max-w-lg gap-2">
								<Label for="setup-name">Name</Label>
								<Input id="setup-name" bind:value={name} required />
							</div>
							<div class="grid max-w-lg gap-2">
								<Label for="setup-backup">World backup to save with this version</Label>
								<NativeSelect id="setup-backup" bind:value={worldBackupId}>
									<option value={linkNext}>The backup the next mod or game update takes</option>
									{#if canBackUp && stopped}
										<option value={backUpNow}>Back up the world now</option>
									{/if}
									<option value="">None</option>
									{#each linkedBackups as backup (backup.id)}
										<option value={backup.id}
											>{when(backup.created_at)} · {backup.world_name}</option
										>
									{/each}
								</NativeSelect>
								<p class="text-xs text-muted-foreground">
									{worldChoice === linkNext
										? 'The world backup the next mod or game update takes is linked, if the mods are still the same then. Installing a new mod, removing one or disabling one before then leaves the version without one.'
										: 'Only consistent backups of this server taken with the mods installed now are listed.'}
									A rollback can restore any backup of this server; the one saved here is never removed
									by retention until the version is deleted, so it adds to disk use.
								</p>
								<Problem error={backupFailure} />
								{#if backupCursor}
									<Button
										variant="outline"
										size="sm"
										class="justify-self-start"
										disabled={loadingBackups}
										onclick={() => loadBackups(id, true)}>Load older backups</Button
									>
								{/if}
							</div>
							<div class="grid max-w-lg gap-2">
								<div class="flex items-center gap-2">
									<Switch id="setup-keep-packages" bind:checked={keepPackages} />
									<Label for="setup-keep-packages">Keep package files (restore works offline)</Label
									>
								</div>
								<p class="text-xs text-muted-foreground">
									{keepPackages
										? 'The version keeps a copy of every mod package, so a restore needs neither the registry nor the download cache.'
										: 'Light: the version keeps only mods that cannot be downloaded again, and a restore fetches the rest from the download cache or the registry. It fails for a version the registry has removed.'}
								</p>
							</div>
							<div class="grid max-w-lg gap-2">
								<div class="flex items-center gap-2">
									<Switch
										id="setup-keep-game"
										bind:checked={() => keepGame && !noCopy, (on) => (keepGame = on)}
										disabled={noCopy}
										aria-describedby="setup-keep-game-note"
									/>
									<Label for="setup-keep-game">Keep the game too (about 2 GB)</Label>
								</div>
								<p id="setup-keep-game-note" class="text-xs text-muted-foreground">
									{#if noCopy}
										Valmin has no copy of {gameName(running)}, which this server runs, so there is
										none to keep.
									{:else if keepGame}
										The version stays until you stop keeping it, and so does {gameName(running) ||
											'its game'}.
									{:else}
										The version stays until you delete it. Its game can go once no server needs it.
									{/if}
								</p>
							</div>
							<div class="grid justify-items-start gap-2">
								<Button
									disabled={!canSave ||
										jobRunning ||
										sending ||
										rolling ||
										foundRunning ||
										!name.trim()}
									onclick={save}>Save version</Button
								>
								{#if !canSave}
									<p class="text-sm text-muted-foreground">{unsettled}</p>
								{/if}
							</div>
						</Card.Content>
					</Card.Root>
				</details>

				<p class="text-sm text-muted-foreground">
					What a mod change saves first, and how many automatic versions are kept, are in
					<a class="underline" href={resolve('/instances/[id]/settings#setups', { id })}>Settings</a
					>.
				</p>
			{/if}
		{/if}
	{/if}
</div>

<DestructiveConfirm
	bind:open={deleteOpen}
	name={instance?.name ?? ''}
	title="Delete this version?"
	description="{selected?.name ?? ''} · {selected
		? when(selected.created_at)
		: ''}. The version and its kept package copies are released. A linked world backup stays in the backup list and counts toward retention again."
	confirmLabel="Delete version"
	onconfirm={remove}
/>

<!-- What can be done with the open version besides rolling back to it. Narrow screens get the icons alone. -->
{#snippet versionActions(setup: SavedSetup)}
	{@const locked = keeping || jobRunning || sending || rolling || foundRunning}
	<div class="flex shrink-0 gap-1" data-testid="version-actions">
		{#if list.length > 1}
			<Button
				variant="ghost"
				size="sm"
				aria-label="Compare with another version"
				title="Compare with another version"
				aria-expanded={comparing}
				onclick={() => (comparing = !comparing)}
				><GitCompareArrows /><span class="hidden sm:inline">Compare</span></Button
			>
		{/if}
		{#if canManage}
			<Button
				variant="ghost"
				size="sm"
				disabled={locked}
				aria-label={setup.kept ? 'Stop keeping this version' : 'Keep this version'}
				title={setup.kept
					? 'Stop keeping this version'
					: 'Keep this version until you stop keeping it or delete the server'}
				onclick={() => keep(setup)}
			>
				{#if setup.kept}<PinOff />{:else}<Pin />{/if}
				<span class="hidden sm:inline">{setup.kept ? 'Stop keeping' : 'Keep'}</span>
			</Button>
			<Button
				variant="ghost"
				size="sm"
				class="hover:text-destructive focus-visible:text-destructive"
				disabled={setup.kept || locked}
				aria-label="Delete this version"
				title={setup.kept ? 'Stop keeping this version to delete it' : 'Delete this version'}
				onclick={() => (deleteOpen = true)}
				><Trash2 /><span class="hidden sm:inline">Delete</span></Button
			>
		{/if}
	</div>
{/snippet}
