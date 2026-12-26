<script lang="ts">
	import { resolve } from '$app/paths';
	import { actions, type Instance, type StartChanges } from '#lib/api/instances.js';
	import type { RollbackChoice, SetupList } from '#lib/api/setups.js';
	import type { Job } from '#lib/api/types.js';
	import { formatInstant } from '#lib/format.js';
	import { ago, changeLine, jobActor, jobLabel } from '#lib/job-history.js';
	import { gameAlone } from '#lib/rollback-form.js';
	import { session } from '#lib/state/session.svelte.js';
	import { gameNameBeside, gameOf, hasGameCopy } from '#lib/versions.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import SetupRollback from '#lib/components/setup-rollback.svelte';

	// What changed on a server before a start that went wrong, newest first, with the way back to
	// the version saved before it.
	let {
		instance,
		changes,
		rolling = $bindable(false),
		undoing = $bindable(null),
		versions = null,
		onchange
	}: {
		instance: Instance;
		changes: StartChanges;
		/** Whether a rollback is running, for the parent to hold this open. */
		rolling?: boolean;
		/** The version whose rollback is open, for the parent to keep this in view meanwhile. */
		undoing?: string | null;
		/** The server's versions and its last rollback, null while they are not known. */
		versions?: SetupList | null;
		/** Called once a rollback has ended, failed ones included. */
		onchange?: (job: Job) => void;
	} = $props();

	/** Most packages one line names before it counts the rest. */
	const namedChanges = 3;

	const allowed = $derived(session.allowed(instance.id));
	const seesVersions = $derived(
		allowed.includes(actions.modsManage) || allowed.includes(actions.setupsManage)
	);
	const mayUpdate = $derived(allowed.includes(actions.gameUpdate));
	const settled = $derived(['stopped', 'running', 'error'].includes(instance.state));
	const gameChanged = $derived(changes.jobs.some((job) => job.kind === 'game_update'));
	/** Whether everything listed is a game update, which only bringing back the game undoes. */
	const onlyGame = $derived(
		gameChanged &&
			changes.jobs.every((job) => job.kind === 'game_update') &&
			changes.configs.length === 0 &&
			changes.more === 0
	);

	/** The version from before the changes, undefined while the versions are not known. */
	const before = $derived(versions?.items.find((setup) => setup.id === changes.undo?.setup_id));
	const sameGame = $derived(before?.game_build_id === versions?.current_game.build);
	/** That version's game, '' when it is the running one or Valmin has no copy of it. */
	const gameBefore = $derived.by(() => {
		if (!versions || !before || sameGame || !hasGameCopy(before)) return '';
		const { build, game_version: version } = versions.current_game;
		return gameNameBeside(gameOf(before), { build, version });
	});

	interface Way {
		label: string;
		choice: Partial<RollbackChoice>;
	}
	/** The way back that can be opened now, null when there is none for this person. */
	const way = $derived.by((): Way | null => {
		if (!changes.undo) return null;
		if (!onlyGame) return { label: 'Undo these changes', choice: { settings: false } };
		return gameBefore && mayUpdate
			? { label: `Go back to ${gameBefore}`, choice: gameAlone }
			: null;
	});
	/** The way back that is open, and when the last rollback before it finished. It stays what it was, since the
	 * rollback itself changes the server. */
	let opened = $state<(Way & { after?: string }) | null>(null);
	const shown = $derived(undoing === null ? way : opened);

	/** Whether the newest change was a rollback with a way on of its own, which the page shows. */
	const rolledBack = $derived(
		!rolling && Boolean(versions?.last_rollback?.undo || versions?.last_rollback?.game)
	);
	// A rollback recorded since this opened is most likely its own, and has ended it.
	$effect(() => {
		const last = versions?.last_rollback;
		if (!rolling && last && last.finished_at !== opened?.after) undoing = null;
	});

	/** Opens the way back to the version setupId, or closes it when it is open. */
	function toggle(setupId: string) {
		opened = way && { ...way, after: versions?.last_rollback?.finished_at };
		undoing = undoing === setupId ? null : setupId;
	}

	/** What a job changed: its packages by name, or the job itself when it names none. */
	function jobLine(job: Job): string {
		const lines = (job.changes ?? []).map((change) => changeLine(change, true));
		if (lines.length === 0) return jobLabel(job.kind);
		const more = lines.length - namedChanges;
		return lines.slice(0, namedChanges).join(', ') + (more > 0 ? ` and ${more} more` : '');
	}

	const lines = $derived(
		[
			...changes.jobs.map((job) => ({
				key: job.job_id,
				text: jobLine(job),
				by: jobActor(job),
				at: job.finished_at ?? job.created_at
			})),
			...changes.configs.map((config) => ({
				key: `config ${config.file}`,
				text: `Edited ${config.file}`,
				by: config.saved_by,
				at: config.saved_at
			}))
		].sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
	);

	/** Closes the rollback that changed the server, and keeps any other open to be tried again. */
	function finished(job: Job) {
		if (job.status === 'succeeded') undoing = null;
		onchange?.(job);
	}

	const setupsUrl = $derived(resolve('/instances/[id]/setups', { id: instance.id }));
</script>

<div class="grid gap-3 rounded-lg border bg-card p-4 text-sm" data-testid="start-changes">
	{#if lines.length > 0}
		<div class="grid gap-1">
			<h3 class="font-medium">
				{changes.started_since ? 'Last changes' : 'Changed before this start'}
			</h3>
			{#if changes.started_since}
				<p class="text-muted-foreground">
					None of these came right before this start: the server has already started once with them.
				</p>
			{/if}
			<ul class="grid gap-1">
				{#each lines as line (line.key)}
					<li class="flex flex-wrap gap-x-2">
						<span class="wrap-anywhere">{line.text}</span>
						<span class="text-muted-foreground" title={formatInstant(line.at)}
							>{line.by}, {ago(line.at, Date.now())}</span
						>
					</li>
				{/each}
			</ul>
			{#if changes.more > 0}
				<p class="text-muted-foreground">And {changes.more} earlier.</p>
			{/if}
		</div>
	{/if}

	{#if changes.changed_after}
		<p>
			Something changed after this start.
			{instance.state === 'running' ? 'Restart' : 'Start'} the server to see whether it helped.
		</p>
	{:else if rolledBack}
		<!-- Said once, by the last rollback itself. -->
	{:else if changes.undo && shown}
		{@const undo = changes.undo}
		<div class="flex flex-wrap items-center gap-x-3 gap-y-2">
			<Button
				variant="outline"
				size="sm"
				disabled={!settled || rolling}
				aria-expanded={undoing === undo.setup_id}
				onclick={() => toggle(undo.setup_id)}>{shown.label}</Button
			>
			<a class="underline" href="{setupsUrl}?setup={encodeURIComponent(undo.setup_id)}"
				>Compare first</a
			>
			<span class="text-muted-foreground">
				Goes back to “{undo.name}”{gameChanged && !onlyGame
					? ': mods and config files, and the game only if you tick it'
					: ''}.
				{#if undo.partial}Changes made before that version stay.{/if}
			</span>
		</div>
		{#if undoing === undo.setup_id}
			<section class="grid gap-3 border-t pt-3" aria-label={shown.label}>
				<SetupRollback
					{instance}
					setupId={undo.setup_id}
					opensWith={shown.choice}
					bind:rolling
					onfinish={finished}
				/>
			</section>
		{/if}
	{:else if changes.undo}
		<p class="text-muted-foreground">
			{#if gameBefore}
				Ask an administrator to go back to {gameBefore}.
			{:else if before && sameGame}
				The update put the same game back, so there is no other game to go back to.
			{:else if before}
				Valmin has no copy of the game from before.
			{:else}
				<a class="underline" href={setupsUrl}>Open mod history</a> to go back to the game from before.
			{/if}
		</p>
	{:else if seesVersions && lines.length > 0}
		<p class="text-muted-foreground">
			No saved version undoes these changes in one step.
			<a class="underline" href={setupsUrl}>Open mod history</a> to go back further.
		</p>
	{/if}
</div>
