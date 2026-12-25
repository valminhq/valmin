<script lang="ts">
	import SwitchRow from '#lib/components/switch-row.svelte';
	import ChainStepsEditor from '#lib/components/chain-steps-editor.svelte';
	import CronBuilder from '#lib/components/cron-builder.svelte';
	import ScheduleWaitFields from '#lib/components/schedule-wait-fields.svelte';
	import ScheduleDeleteDialog from '#lib/components/schedule-delete-dialog.svelte';
	import ScheduleRow from '#lib/components/schedule-row.svelte';
	import UpcomingRuns from '#lib/components/upcoming-runs.svelte';
	import { tick } from 'svelte';
	import { resolve } from '$app/paths';
	import { type Instance } from '#lib/api/instances.js';
	import {
		buildCron,
		chainSteps,
		defaultCronForm,
		deferralLimit,
		describeCron,
		describeExpression,
		kindLabel,
		kindPlayerAware,
		readCron,
		schedules,
		scheduleKinds,
		stopsServer,
		type ChainStep,
		type CronForm,
		type Schedule,
		type ScheduleKind
	} from '#lib/api/schedules.js';
	import { clockChanges, inClockChange, sameZone, viewerZone } from '#lib/format.js';
	import { session } from '#lib/state/session.svelte.js';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics } from '#lib/socket/messages.js';
	import { poll } from '#lib/poll.js';
	import { latestCall } from '#lib/latest.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import Problem from '#lib/components/problem.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import {
		createBody,
		runDescription,
		runMinutes,
		schedulePatch,
		stepDraft,
		stepValid,
		toSteps,
		upcomingRuns,
		type ScheduleForm,
		type StepDraft
	} from '#lib/schedule-form.js';

	let { instance }: { instance: Instance } = $props();

	let list = $state<Schedule[]>([]);
	let loading = $state(true);
	let failure = $state<unknown>(null);
	let saving = $state(false);
	let kind = $state<ScheduleKind | ''>('');
	let deleting = $state<Schedule | null>(null);
	let deleteOpen = $state(false);

	/**
	 * The builder's controls, which write the expression. An existing expression is read back
	 * into them only through readCron, which accepts nothing the builder could not have produced;
	 * anything else opens as a written expression.
	 */
	let form = $state<CronForm>(defaultCronForm());
	let waitForEmpty = $state(false);
	let maxDeferral = $state('7200');
	let unknownPlayers = $state<'wait' | 'run'>('wait');
	/** Whether an update test schedule applies what it tested. */
	let applyTested = $state(false);
	/** Whether a game update schedule also updates mods. */
	let updateMods = $state(false);
	/** Whether a game update or update test schedule waits for a mod release. */
	let waitForModRelease = $state(false);

	const built = $derived(buildCron(form));

	/** What the built expression means, said from the controls rather than read back off the
	 * string. */
	const meaning = $derived(describeCron(form));

	let zone = $state<string | null>(null);
	const viewer = $derived(viewerZone());

	/** The schedule being edited as it was when Edit was chosen, or null while adding one. The
	 * form is filled from this copy once, so a reload of the list never overwrites the form. */
	let editBase = $state<Schedule | null>(null);
	/** Moves the schedule being edited to the viewer's zone. */
	let moveZone = $state(false);
	/** The zone the form's times are on: the edited schedule's own unless it is being moved. */
	const runZone = $derived(editBase && !moveZone ? editBase.timezone : viewer);

	/** The local times of day, in minutes, the built expression runs at. None for a written
	 * expression: only the daemon knows what that one means. */
	const runTimes = $derived(runMinutes(form));
	/** The clock changes of the run zone that land on one of those times. */
	const changes = $derived(clockChanges(runZone));
	const clashes = $derived(
		changes.filter((c) => runTimes.some((minute) => inClockChange(minute, c)))
	);

	const allowed = $derived(session.allowed(instance.id));
	/** Each kind is gated on the action its tick would exercise, not on one schedule
	 * capability: a member who may back this server up may schedule a backup of it
	 * (ADR-132). */
	const offered = $derived(scheduleKinds.filter((k) => allowed.includes(k.action)));

	/** Common schedules, each filling the form for review. Only those whose kind and steps this
	 * member may schedule are offered. */
	const recipes: {
		label: string;
		kind: ScheduleKind;
		atTime: string;
		wait: boolean;
		maxDeferral: string;
		apply: boolean;
		steps?: ChainStep[];
	}[] = [
		{
			label: 'Nightly restart with warning',
			kind: 'restart',
			atTime: '04:00',
			wait: true,
			maxDeferral: '900',
			apply: false
		},
		{
			label: 'Daily backup when empty',
			kind: 'backup',
			atTime: '04:00',
			wait: true,
			maxDeferral: '7200',
			apply: false
		},
		{
			label: 'Test updates nightly and apply if clean',
			kind: 'update_test',
			atTime: '05:00',
			wait: false,
			maxDeferral: '7200',
			apply: true
		},
		{
			label: 'Tested update with warning',
			kind: 'chain',
			atTime: '05:00',
			wait: false,
			maxDeferral: '7200',
			apply: false,
			steps: [
				{ type: 'test_update' },
				{
					type: 'command',
					command: 'say A server update is ready. It runs once everyone has left.',
					only_if: ['update_test_passed']
				},
				{ type: 'wait_for', condition: 'empty', seconds: 600, only_if: ['update_test_passed'] },
				{ type: 'game_update', only_if: ['update_test_passed', 'empty'] }
			]
		}
	];
	const offeredRecipes = $derived(
		recipes.filter(
			(recipe) =>
				offered.some((option) => option.kind === recipe.kind) &&
				(recipe.steps ?? []).every((st) => offeredSteps.some((o) => o.type === st.type))
		)
	);

	/** Fills the new-schedule form from recipe, every day at its time. Nothing is saved until
	 * Add schedule. */
	function useRecipe(recipe: (typeof recipes)[number]) {
		kind = recipe.kind;
		draft = (recipe.steps ?? []).map((step) => stepDraft(step, nextStepId++));
		form = { ...defaultCronForm(), every: 'day', atTime: recipe.atTime };
		waitForEmpty = recipe.wait;
		maxDeferral = recipe.maxDeferral;
		unknownPlayers = 'wait';
		applyTested = recipe.apply;
		updateMods = false;
		waitForModRelease = false;
	}

	/** Gives a new schedule the waiting rules its kind starts with: a game update waits for
	 * players, for at most as long as the daemon lets it. */
	function pickKind(next: string) {
		waitForEmpty = next === 'game_update';
		maxDeferral = String(Math.min(7200, deferralLimit(next)));
	}
	const mine = $derived(list.filter((s) => s.instance_id === instance.id));

	let draft = $state<StepDraft[]>([]);
	let nextStepId = 0;
	let formHeading = $state<HTMLElement | null>(null);
	/** Whether the folded schedule form is open. */
	let formOpen = $state(false);

	const effectiveKind = $derived(editBase?.kind ?? kind);
	const isChain = $derived(effectiveKind === 'chain');
	const isUpdateTest = $derived(effectiveKind === 'update_test');
	const isGameUpdate = $derived(effectiveKind === 'game_update');
	/** Each step is offered to whoever may do it by hand; the daemon checks it again on write. */
	const offeredSteps = $derived(
		chainSteps.filter((c) => c.action === null || allowed.includes(c.action))
	);

	/** Whether the viewer may change s: its kind is offered and they may run each of its steps. */
	function canEdit(s: Schedule): boolean {
		return (
			offered.some((k) => k.kind === s.kind) &&
			(s.steps ?? []).every((st) => offeredSteps.some((o) => o.type === st.type))
		);
	}

	const steps = $derived(toSteps(draft));
	// The daemon refuses a test of the update that comes after the update.
	const testAfterUpdate = $derived(
		draft.some(
			(d, i) => d.type === 'test_update' && draft.slice(0, i).some((e) => e.type === 'game_update')
		)
	);
	const stepsOk = $derived(
		!isChain || (draft.length > 0 && draft.every(stepValid) && !testAfterUpdate)
	);

	function addStep() {
		const first = offeredSteps[0]?.type ?? 'wait';
		draft.push(stepDraft({ type: first }, nextStepId++));
	}

	const playerAware = $derived(isChain ? stopsServer(steps) : kindPlayerAware(effectiveKind));

	/** The schedule as the form describes it, whether added or edited. */
	const described = $derived<ScheduleForm>({
		cron: built,
		steps: isChain ? steps : null,
		apply: isUpdateTest ? applyTested : null,
		updateMods: isGameUpdate ? updateMods : null,
		waitForModRelease: isGameUpdate || isUpdateTest ? waitForModRelease : null,
		playerAware,
		waitForEmpty,
		maxDeferralSeconds: Number(maxDeferral),
		unknownPlayers
	});
	/** The fields an edit changes. */
	const patchBody = $derived(
		editBase ? schedulePatch(editBase, described, moveZone ? viewer : null) : {}
	);
	const edited = $derived(Object.keys(patchBody).length > 0);
	/** Whether the form holds work that choosing another schedule to edit would lose. */
	const formDirty = $derived(editBase ? edited : draft.length > 0);
	unsaved(() => formDirty);

	const ready = $derived(
		(editBase ? edited : kind !== '') && built !== '' && stepsOk && !!zone && !saving
	);

	const upcoming = $derived(upcomingRuns(mine));

	// Someone who may schedule nothing sees no list, so nothing is read or polled for them.
	const canSchedule = $derived(offered.length > 0);

	$effect(() => {
		if (canSchedule) void load();
	});

	$effect(() => {
		if (!canSchedule) return;
		const off = socket.subscribe(topics.state(instance.id), (m) => {
			if (m.type === 'maintenance') void load();
		});
		// A run that fires or is skipped sends no message, so upcoming times are re-read each
		// minute.
		const stop = poll(() => void load(), 60_000);
		return () => {
			off();
			stop();
		};
	});

	const latest = latestCall();

	/** Reads the schedules; a reply older than the latest read is dropped. */
	async function load() {
		const current = latest();
		try {
			const page = await schedules.list();
			if (!current()) return;
			list = page.items;
			zone = page.timezone;
			const base = editBase;
			if (base && !list.some((s) => s.id === base.id)) stopEditing();
			failure = null;
		} catch (err) {
			if (current()) failure = err;
		} finally {
			if (current()) loading = false;
		}
	}

	async function act(call: () => Promise<unknown>) {
		saving = true;
		failure = null;
		started = null;
		try {
			await call();
			await load();
		} catch (err) {
			failure = err;
		} finally {
			saving = false;
		}
	}

	/** Adds the schedule; when the form folds under the focused button, focus moves to its summary. */
	async function create() {
		const chosen = kind;
		if (chosen === '') return;
		await act(async () => {
			await schedules.create(createBody(instance.id, chosen, viewer, described));
			stopEditing();
		});
		await tick();
		if (document.activeElement === document.body) formHeading?.focus();
	}

	/** Fills the form with s's time, steps and waiting rules and moves focus to it. */
	async function edit(s: Schedule) {
		if (formDirty) {
			switching = s;
			discardOpen = true;
			return;
		}
		editBase = s;
		moveZone = false;
		form = { ...defaultCronForm(), ...readCron(s.cron) };
		draft = (s.steps ?? []).map((step) => stepDraft(step, nextStepId++));
		waitForEmpty = s.wait_for_empty;
		maxDeferral = String(Math.min(s.max_deferral_seconds, deferralLimit(s.kind)));
		unknownPlayers = s.unknown_players;
		applyTested = s.apply ?? false;
		updateMods = s.update_mods ?? false;
		waitForModRelease = s.wait_for_mod_release ?? false;
		await tick();
		formHeading?.focus();
	}

	/** Leaves an edit and returns the form to a new schedule's starting values. */
	function stopEditing() {
		editBase = null;
		moveZone = false;
		kind = '';
		draft = [];
		form = defaultCronForm();
		waitForEmpty = false;
		maxDeferral = '7200';
		unknownPlayers = 'wait';
		applyTested = false;
		updateMods = false;
		waitForModRelease = false;
	}

	/** Leaves an edit the user ended and moves focus back to the form's heading or summary. */
	async function finishEditing() {
		stopEditing();
		await tick();
		formHeading?.focus();
	}

	/** Writes the fields the form changed over the schedule being edited. */
	function save() {
		const target = editBase;
		if (!target) return;
		const body = patchBody;
		void act(async () => {
			await schedules.patch(target.id, body);
			await finishEditing();
		});
	}

	/** This server's schedules that run in another zone than the viewer's and that they may edit. */
	const movable = $derived(mine.filter((s) => !sameZone(s.timezone, viewer) && canEdit(s)));
	let moveOpen = $state(false);

	/** What moving s to the viewer's zone does, in a line: its words or cron, and both zones. */
	function describeMove(s: Schedule): string {
		return `${label(s.kind)}, ${describeExpression(s.cron) || s.cron} in ${s.timezone}`;
	}

	/** Moves each of the movable schedules to the viewer's zone, keeping its clock times as
	 * written, as the switch on a single schedule does. */
	function moveAll() {
		const targets = movable;
		void act(async () => {
			try {
				for (const s of targets) {
					const cron = buildCron({ ...defaultCronForm(), ...readCron(s.cron) });
					await schedules.patch(s.id, { cron, timezone: viewer });
				}
			} finally {
				await load();
			}
		});
	}

	const toggle = (s: Schedule, enabled: boolean) =>
		void act(() => schedules.patch(s.id, { enabled }));

	function remove() {
		const target = deleting;
		deleteOpen = false;
		if (target?.id === editBase?.id) stopEditing();
		if (target) void act(() => schedules.remove(target.id));
	}

	/** The schedule chosen for editing while the form held unsaved work. */
	let switching = $state<Schedule | null>(null);
	let discardOpen = $state(false);

	/** Drops the form's unsaved work and edits the schedule that was waiting for it. */
	function discardAndEdit() {
		const next = switching;
		switching = null;
		stopEditing();
		if (next) void edit(next);
	}

	function ask(s: Schedule) {
		deleting = s;
		deleteOpen = true;
	}

	/** The schedule whose run now is being confirmed, and the label of the last one started. */
	let runTarget = $state<Schedule | null>(null);
	let runOpen = $state(false);
	let started = $state<string | null>(null);

	function askRun(s: Schedule) {
		runTarget = s;
		runOpen = true;
	}

	/** Starts the confirmed schedule's run now. */
	function runNow() {
		const target = runTarget;
		if (!target) return;
		void act(async () => {
			await schedules.run(target.id);
			started = label(target.kind);
		});
	}

	const label = kindLabel;
</script>

<Card.Root>
	<Card.Header>
		<Card.Title>Schedules</Card.Title>
		<Card.Description>
			Run backups, restarts, game updates, update tests on a copy and sequences of steps
			automatically at scheduled times. If the server is busy when a task is due, that run is
			skipped.
		</Card.Description>
	</Card.Header>
	<Card.Content class="grid gap-4">
		{#if offered.length === 0}
			<p class="text-sm text-muted-foreground" data-testid="schedules-blocked">
				Scheduling is not available to you.
			</p>
		{:else}
			<Problem error={failure} />
			<p class={['text-sm text-muted-foreground', !started && 'sr-only']} role="status">
				{#if started}
					Started “{started}”. Its progress shows under
					<a class="underline" href={resolve('/instances/[id]', { id: instance.id })}>Operations</a> on
					the overview.
				{/if}
			</p>

			<!-- Only while a run waits for players: otherwise each row already says when it runs next. -->
			{#if !loading && upcoming.some((run) => run.held)}
				<UpcomingRuns {upcoming} {viewer} />
			{/if}

			{#if loading}
				<p class="text-sm text-muted-foreground">Loading…</p>
			{:else if mine.length === 0}
				<p class="text-sm text-muted-foreground">Nothing is scheduled for this server.</p>
			{:else}
				{#if movable.length > 0}
					<div
						class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed p-3"
					>
						<p class="text-sm text-muted-foreground">
							{movable.length === 1 ? '1 schedule runs' : `${movable.length} schedules run`} in another
							time zone than yours ({viewer}).
						</p>
						<Button
							variant="outline"
							size="sm"
							disabled={saving || editBase !== null}
							onclick={() => (moveOpen = true)}
						>
							Move to {viewer}
						</Button>
					</div>
				{/if}
				<div class="divide-y">
					{#each mine as s (s.id)}
						<ScheduleRow
							{s}
							{viewer}
							{saving}
							editable={canEdit(s)}
							ontoggle={(v) => toggle(s, v)}
							onrun={() => askRun(s)}
							onedit={() => edit(s)}
							ondelete={() => ask(s)}
						/>
					{/each}
				</div>
			{/if}

			<!-- Shown open while nothing is scheduled and while a schedule is edited; folded otherwise. -->
			{#if !loading && (editBase || mine.length === 0)}
				<div class="grid gap-3 border-t pt-4">
					<h3 class="text-sm font-medium outline-none" tabindex="-1" bind:this={formHeading}>
						{editBase ? `Edit “${label(editBase.kind)}”` : 'Add a schedule'}
					</h3>
					{@render scheduleForm()}
				</div>
			{:else if !loading}
				<details class="border-t pt-4" bind:open={formOpen}>
					<summary
						class="cursor-pointer rounded-md text-sm font-medium focus-visible:outline-2 focus-visible:outline-ring"
						bind:this={formHeading}
					>
						Add a schedule
					</summary>
					<div class="pt-3">{@render scheduleForm()}</div>
				</details>
			{/if}

			{#snippet scheduleForm()}
				<div class="grid gap-3">
					<!-- Hidden while a sequence is being written, so a click cannot discard its steps. -->
					{#if !editBase && !formDirty && offeredRecipes.length}
						<div
							class="flex flex-wrap gap-2"
							role="group"
							aria-label="Start from a common schedule"
						>
							{#each offeredRecipes as recipe (recipe.label)}
								<Button variant="outline" size="sm" onclick={() => useRecipe(recipe)}>
									{recipe.label}
								</Button>
							{/each}
						</div>
					{/if}
					<div class={['grid gap-2', editBase && 'hidden']}>
						<Label for="schedule-kind">What to run</Label>
						<Select.Root type="single" bind:value={kind} onValueChange={pickKind}>
							<Select.Trigger id="schedule-kind">
								{kind ? label(kind) : 'Choose…'}
							</Select.Trigger>
							<Select.Content>
								{#each offered as option (option.kind)}
									<Select.Item value={option.kind}>{option.label}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
					</div>
					{#if isChain}
						<ChainStepsEditor bind:draft {offeredSteps} {addStep} />
						{#if testAfterUpdate}
							<p class="text-sm text-destructive">
								Move Test the update on a copy above Update the game.
							</p>
						{/if}
					{/if}
					<CronBuilder
						bind:form
						{built}
						{meaning}
						{clashes}
						{runZone}
						editing={editBase !== null}
					/>

					<p class="text-sm text-muted-foreground">
						{#if zone}
							{#if editBase}
								The times above are in {runZone}, where this schedule runs.
							{:else}
								New schedules run in {viewer}. Existing schedules keep their own zone.
							{/if}
							Times on this page are shown in {viewer}.

							<a class="underline" href={resolve('account/date-time')}>Change time zone</a>
						{:else}
							Scheduler timezone is unavailable. Reload this page before creating a schedule.
						{/if}
					</p>

					{#if editBase && !sameZone(editBase.timezone, viewer)}
						<SwitchRow
							id="schedule-move-zone"
							label={`Run it in ${viewer} instead`}
							describedby="schedule-move-zone-help"
							bind:checked={moveZone}
						>
							<p id="schedule-move-zone-help" class="text-sm text-muted-foreground">
								The times above stay as they are and are read in {viewer}.
							</p>
						</SwitchRow>
					{/if}

					{#if isUpdateTest}
						<SwitchRow
							id="schedule-apply"
							label="Apply when every mod loads and nobody is on"
							describedby="schedule-apply-help"
							bind:checked={applyTested}
						>
							<p id="schedule-apply-help" class="text-sm text-muted-foreground">
								Otherwise the copy is kept for you to apply or discard. Either way, an Update test
								finished rule tells you the result.
							</p>
						</SwitchRow>
					{/if}

					{#if isGameUpdate}
						<p class="text-sm text-muted-foreground">
							The update is tested on a copy of this server first and applied only if the copy comes
							out clean. A stopped server stays stopped; a running one is stopped, updated and
							started again.
						</p>
						<SwitchRow
							id="schedule-update-mods"
							label="Also update mods"
							describedby="schedule-update-mods-help"
							bind:checked={updateMods}
						>
							<p id="schedule-update-mods-help" class="text-sm text-muted-foreground">
								Pending mod updates are tested on the copy with the game and applied with it. Locked
								mods and skipped versions are left out.
							</p>
						</SwitchRow>
					{/if}

					{#if isGameUpdate || isUpdateTest}
						<SwitchRow
							id="schedule-wait-mod-release"
							label="Wait for a mod release"
							describedby="schedule-wait-mod-release-help"
							bind:checked={waitForModRelease}
						>
							<p id="schedule-wait-mod-release-help" class="text-sm text-muted-foreground">
								Only test once one of this server's mods has a release newer than the game build.
								Has no effect on a server without mods.
							</p>
						</SwitchRow>
					{/if}

					{#if playerAware}
						<ScheduleWaitFields
							bind:waitForEmpty
							bind:maxDeferral
							bind:unknownPlayers
							maxSeconds={deferralLimit(effectiveKind)}
						/>
					{/if}

					{#if editBase}
						<div class="flex flex-wrap gap-2">
							<Button size="sm" disabled={!ready} onclick={save}>Save changes</Button>
							<Button size="sm" variant="outline" disabled={saving} onclick={finishEditing}
								>Cancel</Button
							>
						</div>
					{:else}
						<Button size="sm" class="justify-self-start" disabled={!ready} onclick={create}>
							Add schedule
						</Button>
					{/if}
				</div>
			{/snippet}
		{/if}
	</Card.Content>
</Card.Root>

<ScheduleDeleteDialog bind:open={deleteOpen} {deleting} onconfirm={remove} />

<DestructiveConfirm
	bind:open={discardOpen}
	title="Discard the changes in the form?"
	description="The form holds changes that are not saved. Editing {switching
		? `“${label(switching.kind)}”`
		: 'another schedule'} replaces them."
	confirmLabel="Discard changes"
	onconfirm={discardAndEdit}
/>

<DestructiveConfirm
	bind:open={moveOpen}
	title="Move {movable.length === 1
		? 'this schedule'
		: `these ${movable.length} schedules`} to {viewer}?"
	description="Each keeps its clock times and reads them in {viewer} from now on, so it runs at a different moment than today. {movable
		.map(describeMove)
		.join('; ')}."
	confirmLabel="Move to {viewer}"
	onconfirm={moveAll}
/>

<DestructiveConfirm
	bind:open={runOpen}
	title="Run this schedule now?"
	description={runTarget
		? runDescription(runTarget, { unsaved: formDirty && editBase?.id === runTarget.id })
		: ''}
	confirmLabel="Run now"
	onconfirm={runNow}
/>
