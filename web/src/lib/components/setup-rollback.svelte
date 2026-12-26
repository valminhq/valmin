<script lang="ts">
	import { untrack } from 'svelte';
	import { actions, instances, type Instance } from '#lib/api/instances.js';
	import { configs as configFiles } from '#lib/api/configs.js';
	import { hasCode } from '#lib/api/errors.js';
	import { setups, type RollbackChoice, type SetupPreview } from '#lib/api/setups.js';
	import type { Job } from '#lib/api/types.js';
	import { compareMods } from '#lib/compare.js';
	import { formatInstant, plural, upperFirst } from '#lib/format.js';
	import { latestCall } from '#lib/latest.js';
	import { leftVersionsText } from '#lib/mod-catalogue.js';
	import {
		changesNothing,
		confirmationLines,
		differences,
		isEmpty,
		noticesFor,
		rollbackBlocked,
		savedWorld,
		settingsSummary
	} from '#lib/rollback-form.js';
	import { session } from '#lib/state/session.svelte.js';
	import { warningText } from '#lib/tone.js';
	import { gameNameBeside, gameOf, gameName } from '#lib/versions.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import ComparisonConfigs, { type ConfigSide } from '#lib/components/comparison-configs.svelte';
	import ComparisonMods from '#lib/components/comparison-mods.svelte';
	import ComparisonSettings from '#lib/components/comparison-settings.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import RollbackRow from '#lib/components/rollback-row.svelte';
	import RollbackWorlds from '#lib/components/rollback-worlds.svelte';

	// Rolls a server back to one saved version: a row for each part that can go back, with what that means as the
	// daemon says it, then the confirmation, and the job until it ends.
	let {
		instance,
		setupId,
		opensWith = {},
		busy = false,
		preview = $bindable(null),
		rolling = $bindable(false),
		onfinish
	}: {
		instance: Instance;
		setupId: string;
		/** What is chosen when this opens; anything it leaves out has the default, which is mods, configs and settings. */
		opensWith?: Partial<RollbackChoice>;
		/** Whether another task the parent runs on the server blocks a rollback. */
		busy?: boolean;
		preview?: SetupPreview | null;
		/** Whether the rollback this started is still running, for the parent to hold this open. */
		rolling?: boolean;
		onfinish?: (job: Job) => void;
	} = $props();

	const id = $props.id();
	const instanceId = $derived(instance.id);
	const allowed = $derived(session.allowed(instanceId));
	const may = $derived({
		settings: allowed.includes(actions.setupsManage),
		game: allowed.includes(actions.gameUpdate),
		world: allowed.includes(actions.backupsRestore),
		start: allowed.includes(actions.start),
		stop: allowed.includes(actions.stop),
		cancel: allowed.includes(actions.modsManage),
		readConfigs: allowed.includes(actions.configRaw)
	});
	const running = $derived(instance.state === 'running');
	/** Whether something is changing the server, so that a preview of it would not last. */
	const changing = $derived(
		busy || rolling || !['stopped', 'running', 'error'].includes(instance.state)
	);

	// The choices the form opens with; later ones are the operator's.
	const opened = untrack(() => opensWith);
	let mods = $state(opened.mods ?? true);
	let configs = $state(opened.configs ?? true);
	let settings = $state(opened.settings ?? true);
	let game = $state(opened.game ?? false);
	let restoresWorld = $state(Boolean(opened.worldBackupId));
	let worldId = $state(opened.worldBackupId ?? '');
	/** Whether to start the server when done, null until someone chooses. */
	let startWish = $state<boolean | null>(null);
	/** What a person has to agree to when the world stays, for which game and start that was said, and whether they
	 * have. */
	let question = $state({ text: '', about: '' });
	let agreed = $state(false);

	const replacesWorld = $derived(restoresWorld && may.world);
	const startAfter = $derived(startWish ?? running);
	/** What is chosen, as the preview is asked for it. */
	const asks = $derived<RollbackChoice>({
		mods,
		configs,
		settings: settings && may.settings,
		game: game && may.game,
		worldBackupId: replacesWorld ? worldId : '',
		start: startAfter && may.start
	});
	const choiceKey = $derived(JSON.stringify(asks));

	let failure = $state<unknown>(null);
	let actionFailure = $state<unknown>(null);
	/** The choice the preview shown is of. */
	let previewOf = $state('');
	/** Whether the world backup this opened with is no longer there. */
	let backupGone = $state(false);
	let confirmOpen = $state(false);
	let checking = $state(false);
	let jobId = $state<string | null>(null);
	const latest = latestCall();

	const found = $derived(preview && differences(preview));
	/** What a rollback brings back: what is chosen, without settings that are the same as now. */
	const choice = $derived<RollbackChoice>({
		...asks,
		settings: asks.settings && found?.settings.length !== 0
	});
	const notices = $derived(preview?.notices ?? []);
	const backups = $derived(preview?.setup.world_backups ?? []);
	const chosenWorld = $derived(
		backups.find((backup) => backup.id === choice.worldBackupId) ?? null
	);
	const mayBeNew = $derived(!choice.worldBackupId && question.text !== '' && agreed);

	const blocked = $derived(
		rollbackBlocked({
			busy: busy || rolling,
			state: instance.state,
			canStop: may.stop,
			checked: previewOf === choiceKey,
			empty: isEmpty(choice),
			world:
				replacesWorld && !worldId
					? 'backup'
					: !replacesWorld && question.text && !agreed
						? 'question'
						: null,
			ready: preview?.ready ?? false
		})
	);

	/** The game the server has after the rollback, as a sentence names it. */
	const gameAfter = $derived.by(() => {
		if (!preview) return '';
		const now = { build: preview.current.build, version: preview.current.game_version };
		const saved = gameOf(preview.setup);
		return upperFirst(choice.game ? gameNameBeside(saved, now) : gameName(now));
	});

	const gameRow = $derived.by(() => {
		if (!preview || !found?.game) {
			return {
				locked: true,
				summary: preview?.setup.game_build_id
					? 'Same as now'
					: 'Stays. The game of this version is not known'
			};
		}
		const [now, saved] = found.game;
		const stays = `Stays at ${now}. This version ran on ${saved}`;
		if (!may.game)
			return { locked: true, summary: `${stays}. Only an administrator can change the game.` };
		if (preview.setup.game_files === 'missing')
			return { locked: true, summary: `${stays}, which Valmin has no copy of.` };
		return { locked: false, summary: game ? `${now} → ${saved}` : stays };
	});

	const settingsRow = $derived.by(() => {
		if (!found || found.settings.length === 0) return { locked: true, summary: 'Same as now' };
		if (!may.settings)
			return {
				locked: true,
				summary: 'Stay as they are. Only an administrator can change them'
			};
		return {
			locked: false,
			summary: settings ? settingsSummary(found.settings) : 'Stay as they are'
		};
	});

	const worldRow = $derived.by(() => {
		if (question.text) return { locked: true, summary: 'Choose what happens to it' };
		if (replacesWorld) return { locked: false, summary: 'Replaced by' };
		if (backups.length === 0)
			return { locked: true, summary: 'Stays as it is. This server has no world backup' };
		const count = plural(backups.length, 'backup');
		return may.world
			? { locked: false, summary: `Stays as it is. ${count} to choose from` }
			: { locked: true, summary: `Stays as it is. You may not restore one of its ${count}` };
	});

	// Read again for every choice, whenever the server's state changes, and once what changed the server has ended.
	$effect(() => {
		void instance.state;
		if (changing && untrack(() => preview !== null)) {
			// An answer still on its way is of the server before the change.
			void latest();
			previewOf = '';
			return;
		}
		void load(instanceId, setupId, asks, choiceKey);
	});
	// A reply that lands after this closes must not reach the parent's bound preview.
	$effect(() => () => void latest());

	/** Reads what a rollback of wanted means, keeping only the newest reply and the one before in view until then. */
	async function load(server: string, setup: string, wanted: RollbackChoice, key: string) {
		const current = latest();
		if (isEmpty(wanted)) {
			failure = null;
			return;
		}
		try {
			const result = await setups.preview(server, setup, wanted);
			if (!current() || result.setup.id !== setup) return;
			failure = null;
			preview = result;
			previewOf = key;
			askAboutWorld(result, wanted);
			if (gameRow.locked) game = false;
			// Settings that are the same are not sent, so what is wrong with them must not hold up the rest.
			if (
				settingsRow.locked &&
				noticesFor(result.notices, 'settings').some((n) => n.level === 'block')
			)
				settings = false;
		} catch (err) {
			if (!current()) return;
			// Without a preview there is no row to untick a world backup that is gone, so the world stays instead.
			if (wanted.worldBackupId && !preview && hasCode(err, 'validation_failed')) {
				backupGone = true;
				keepWorld();
			} else {
				failure = err;
			}
		}
	}

	/** Keeps the question about the world that stays, as result answers it for wanted. A restored world leaves it in
	 * place, so that the answer can still be changed. */
	function askAboutWorld(result: SetupPreview, wanted: RollbackChoice) {
		const about = `${wanted.game} ${wanted.start}`;
		const text = result.notices.find((notice) => notice.level === 'confirm')?.text ?? '';
		if (wanted.worldBackupId && question.about === about) return;
		if (text !== question.text) agreed = false;
		question = { text, about };
	}

	/** Chooses between a world backup, at first the one saved with this version, and the world as it is. */
	function chooseWorld(restore: boolean) {
		restoresWorld = restore;
		if (restore && !worldId) worldId = savedWorld(backups);
	}

	/** Leaves the world as it is and forgets the backup chosen for it. */
	function keepWorld() {
		restoresWorld = false;
		worldId = '';
	}

	/** Has Valmin compare the server in error with Docker, after which it can be rolled back. */
	async function check() {
		checking = true;
		actionFailure = null;
		try {
			await instances.acknowledge(instanceId);
			startWish = true;
		} catch (err) {
			actionFailure = err;
		} finally {
			checking = false;
		}
	}

	async function rollback() {
		const current = preview;
		if (!current || blocked) return;
		actionFailure = null;
		// Set before the request, so the parent holds this open and a second confirm is refused.
		rolling = true;
		try {
			const job = await setups.rollback(instanceId, setupId, choice, {
				allowNewWorld: mayBeNew,
				etag: instance.state === 'stopped' ? current.etag : undefined
			});
			jobId = job.job_id;
		} catch (err) {
			rolling = false;
			// The preview is read again now, since the server may have refused what it did not know of yet.
			actionFailure = err;
		}
	}

	function finished(job: Job) {
		rolling = false;
		// The choices stand after one that was cancelled or failed, so that trying again does not bring back more.
		if (job.status === 'succeeded') {
			keepWorld();
			game = false;
			agreed = false;
			// With nothing left to bring back there would be no answer about the server as it is now. The settings are
			// not, since they are now the same.
			if (!mods && !configs) mods = configs = true;
		}
		onfinish?.(job);
	}

	const sides = $derived.by((): [ConfigSide, ConfigSide] | null => {
		const shown = preview;
		if (!shown) return null;
		return [
			{
				label: 'the server now',
				configs: shown.current.configs,
				read: (file) => configFiles.readRaw(instanceId, file).then((res) => res.text)
			},
			{
				label: 'this version',
				configs: shown.setup.configs,
				read: (file) => setups.config(instanceId, shown.setup.id, file)
			}
		];
	});
	const modRows = $derived(
		preview
			? compareMods(preview.current.mods, preview.setup.mods).filter((row) => row.change !== 'same')
			: []
	);
	/** What the rows compare, as their tables head the columns. */
	const heads = { a: 'Now', b: 'This version' };
</script>

<div class="grid gap-4" data-testid="setup-rollback">
	{#if instance.state === 'error'}
		<div class="grid justify-items-start gap-2 text-sm" data-testid="rollback-check">
			{#if may.start}
				<p>
					Something failed on this server, so Valmin has to check it before you can roll it back.
				</p>
				<Button variant="outline" size="sm" disabled={checking} onclick={check}
					>Check this server</Button
				>
			{:else}
				<p>
					Something failed on this server. Someone who may start it has to check it before it can be
					rolled back.
				</p>
			{/if}
		</div>
	{/if}

	{#if !preview && !failure}
		<p class="text-sm text-muted-foreground">Checking this version against the server…</p>
	{/if}
	{#if failure}
		<div class="grid justify-items-start gap-2">
			<Problem error={failure} />
			<Button
				variant="outline"
				size="sm"
				onclick={() => void load(instanceId, setupId, asks, choiceKey)}>Check again</Button
			>
		</div>
	{/if}

	{#if preview && found && sides}
		{@const version = preview.setup}
		<div class="divide-y rounded-lg border bg-card" data-testid="rollback-preview">
			<RollbackRow
				label="Mods"
				bind:checked={mods}
				summary={!found.mods ? 'Same as now' : mods ? found.mods : 'Stay as they are'}
				notices={[
					...noticesFor(notices, 'mods'),
					...(mods && preview.skips.length > 0
						? [
								{
									part: 'mods' as const,
									level: 'note' as const,
									text: leftVersionsText(preview.skips)
								}
							]
						: [])
				]}
				details={modRows.length > 0 ? modDetails : undefined}
			/>
			<RollbackRow
				label="Configs"
				bind:checked={configs}
				summary={found.configs === 0
					? 'Same as now'
					: configs
						? `${plural(found.configs, 'file')} ${found.configs === 1 ? 'changes' : 'change'}`
						: 'Stay as they are'}
				notices={noticesFor(notices, 'configs')}
				details={found.configs > 0 ? configDetails : undefined}
			/>
			<RollbackRow
				label="Game"
				bind:checked={game}
				locked={gameRow.locked}
				summary={gameRow.summary}
				notices={noticesFor(notices, 'game')}
			/>
			<RollbackRow
				label="World"
				bind:checked={() => restoresWorld, chooseWorld}
				locked={worldRow.locked}
				summary={worldRow.summary}
				notices={noticesFor(notices, 'world').filter((notice) => notice.level !== 'confirm')}
				choice={replacesWorld && !question.text ? worldBackup : undefined}
				children={question.text || chosenWorld ? worldDetails : undefined}
			/>
			<RollbackRow
				label="Settings"
				bind:checked={() => choice.settings, (on) => (settings = on)}
				locked={settingsRow.locked}
				summary={settingsRow.summary}
				notices={noticesFor(notices, 'settings')}
				details={found.settings.length > 0 ? settingDetails : undefined}
			/>
		</div>

		<div class="grid gap-1 text-sm text-muted-foreground">
			{#each noticesFor(notices, 'server') as notice (notice.text)}
				<p class={notice.level === 'block' ? 'text-destructive' : ''}>{notice.text}</p>
			{/each}
			{#if !isEmpty(choice) && changesNothing(found, choice)}
				<p class="text-foreground" data-testid="already-applied">
					Nothing you ticked differs from the server now.
					{#if found.game && !choice.game}
						Since this version the game changed: {found.game[1]} → {found.game[0]}.
						{#if !gameRow.locked}Tick <span class="font-medium">Game</span> to go back.{/if}
					{:else}
						Rolling back writes the same files again, which repairs missing or damaged ones.
					{/if}
				</p>
			{/if}
			{#if backupGone && !replacesWorld}
				<p class={warningText}>
					The world backup you chose is no longer available, so the world stays as it is.
				</p>
			{/if}
			{#if running}
				<p>Players are disconnected. The server stops only once everything is prepared.</p>
			{/if}
			{#if running && !may.start}
				<p class="text-foreground">
					The server stays stopped afterwards, because you may not start it.
				</p>
			{/if}
			{#each noticesFor(notices, 'undo') as notice (notice.text)}
				<p class={warningText}>{notice.text}</p>
			{:else}
				<p>The server is saved first, so you can undo this.</p>
			{/each}
			{#if version.config_tree === false && configs}
				<p>This version holds only the .cfg files at the top of the config folder.</p>
			{/if}
		</div>

		<div class="flex flex-wrap items-center gap-x-4 gap-y-2">
			<Button disabled={blocked !== null} onclick={() => (confirmOpen = true)}>Roll back</Button>
			{#if may.start}
				<label class="flex items-center gap-2 text-sm">
					<input
						type="checkbox"
						class="size-4 accent-primary"
						bind:checked={() => startAfter, (on) => (startWish = on)}
					/>
					{running ? 'Start the server again when done' : 'Start the server when done'}
				</label>
			{/if}
		</div>
		{#if blocked && !failure}
			<p class="text-sm text-muted-foreground" data-testid="rollback-blocked">{blocked}</p>
		{/if}
	{/if}
	<Problem error={actionFailure} />
	{#if jobId}
		<div class="rounded-lg border p-4">
			<JobProgress {jobId} onfinish={finished} cancel={may.cancel} />
		</div>
	{/if}
</div>

{#snippet modDetails()}
	<ComparisonMods rows={modRows} {...heads} />
{/snippet}

{#snippet configDetails()}
	{#if sides}
		<ComparisonConfigs
			a={sides[0]}
			b={sides[1]}
			headings={{ removed: 'Removed', added: 'Added', changed: 'Changed' }}
			readable={may.readConfigs}
		/>
	{/if}
{/snippet}

{#snippet settingDetails()}
	<ComparisonSettings rows={found?.settings ?? []} {...heads} />
{/snippet}

{#snippet worldBackup()}
	<RollbackWorlds {backups} game={gameAfter} bind:value={worldId} />
{/snippet}

{#snippet worldDetails()}
	<div class="grid gap-2">
		{#if question.text}
			<div class="grid gap-2" role="radiogroup" aria-label="What happens to the world">
				<label class="flex items-start gap-2 text-sm">
					<input
						type="radio"
						name="{id}-world"
						class="mt-0.5 size-4 accent-primary"
						disabled={!may.game}
						checked={agreed && !replacesWorld}
						onchange={() => {
							chooseWorld(false);
							agreed = true;
						}}
					/>
					<span class="grid gap-0.5">
						Keep it
						<span class={warningText}>{question.text}</span>
						{#if !may.game}
							<span class="text-muted-foreground"
								>Only an administrator can do that. You can leave the server stopped instead.</span
							>
						{/if}
					</span>
				</label>
				<label class="flex items-start gap-2 text-sm">
					<input
						type="radio"
						name="{id}-world"
						class="mt-0.5 size-4 accent-primary"
						disabled={!may.world || backups.length === 0}
						checked={replacesWorld}
						onchange={() => chooseWorld(true)}
					/>
					<span>
						Restore a backup
						{#if backups.length === 0}
							<span class="text-muted-foreground">· there is none</span>
						{/if}
					</span>
				</label>
			</div>
		{/if}
		{#if replacesWorld && question.text}
			<div class="pl-6">{@render worldBackup()}</div>
		{/if}
		{#if chosenWorld}
			<div class={['text-sm', question.text && 'pl-6']} data-testid="rollback-world-loss">
				<p>
					{chosenWorld.linked ? 'Saved with this version. ' : ''}Play after
					{formatInstant(chosenWorld.created_at)} is lost. The current world is backed up first.
				</p>
				{#if !chosenWorld.consistent}
					<p class={warningText}>
						This backup was copied while the server ran (best-effort) and may not restore.
					</p>
				{/if}
				{#if chosenWorld.mods_match === false}
					<p class={warningText} data-testid="rollback-world-mods-warning">
						This world was played with other mods than this version holds.
					</p>
				{/if}
			</div>
		{/if}
	</div>
{/snippet}

<DestructiveConfirm
	bind:open={confirmOpen}
	name={choice.worldBackupId || mayBeNew ? instance.name : undefined}
	title="Roll back to this version?"
	description={running
		? 'The server is stopped, and players are disconnected.'
		: 'What you did not tick stays as it is.'}
	confirmLabel="Roll back"
	onconfirm={rollback}
>
	{#if found}
		<ul class="grid list-disc gap-1 pl-5 text-sm" data-testid="rollback-confirmation">
			{#each confirmationLines(found, choice, { backup: chosenWorld, mayBeNew }) as line (line)}
				<li class="wrap-anywhere">{line}</li>
			{/each}
		</ul>
	{/if}
</DestructiveConfirm>
