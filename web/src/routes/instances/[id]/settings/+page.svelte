<script lang="ts">
	import { MIN_PASSWORD_FALLBACK } from '#lib/launch-rules.js';
	import { canScheduleAny, canCompare } from '#lib/nav.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { ApiError } from '#lib/api/errors.js';
	import {
		actions,
		AUTO_STOP_MAX,
		AUTO_STOP_MIN,
		GAME_BACKUPS_MAX,
		GAME_BACKUPS_MIN,
		instances,
		SETUP_KEPT_MAX,
		SETUP_KEPT_MIN,
		STATUS_TEXT_MAX,
		type Action,
		type GameOptions,
		type Instance
	} from '#lib/api/instances.js';
	import { remoteBackups } from '#lib/api/remote-backups.js';
	import { session } from '#lib/state/session.svelte.js';
	import { instanceList } from '#lib/state/instances.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { NativeSelect } from '#lib/components/ui/native-select/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import { tick, untrack } from 'svelte';
	import Field, { focusFirstInvalid } from '#lib/components/field.svelte';
	import GameBranchPicker from '#lib/components/game-branch-picker.svelte';
	import ManageServer from '#lib/components/manage-server.svelte';
	import Problem from '#lib/components/problem.svelte';
	import RestartNotice from '#lib/components/restart-notice.svelte';
	import SaveBar from '#lib/components/save-bar.svelte';
	import WorldModifiers from '#lib/components/world-modifiers.svelte';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { setModifiers } from '#lib/modifiers.js';
	import {
		changedFields,
		fromRow,
		settingsProblems,
		toPatch,
		type SettingsDraft,
		type SettingsField
	} from '#lib/settings-form.js';

	const id = $derived(page.params.id ?? '');
	// The whole link, so an operator can copy it out of the panel and send it to a friend.
	const statusURL = $derived(`${page.url.origin}/status/${id}`);

	let instance = $state<Instance | null>(null);
	let options = $state<GameOptions | null>(null);
	let failure = $state<unknown>(null);
	let loading = $state(true);
	let saving = $state(false);
	let confirming = $state(false);
	/** Whether a remote backup destination is configured; null until read or unreadable. */
	let remoteConfigured = $state<boolean | null>(null);
	let remoteFailure = $state<unknown>(null);
	/** Bumped on each adopt, so controls that keep their own state start again from the row. */
	let adoptions = $state(0);
	/** The game branch last saved here, so the way to switch to it is offered. */
	let savedBranch = $state<string | null>(null);

	/** The form, filled from the row on each read and save. */
	let draft = $state<SettingsDraft | null>(null);

	const allowed = $derived(session.allowed(id));
	const holds = (action: string) => allowed.includes(action);
	const canEdit = $derived(holds(actions.settings));
	const canSeeBackups = $derived(holds(actions.backupsList));
	const canSeeSetups = $derived(holds(actions.setupsManage));
	const canEditBranch = $derived(holds(actions.gameUpdate));
	const canSchedule = $derived(canScheduleAny(allowed));
	const canAdmin = $derived(session.allowedGlobally().includes(actions.panelSettings));

	/** A field the form shows: one PATCH field, or the package choice inside setup_before_update. */
	type FieldId = SettingsField | 'setup_packages';

	/** The actions each field needs, as the daemon checks them on PATCH. */
	const fieldActions: Partial<Record<FieldId, Action[]>> = {
		mem_limit_mb: [actions.limits],
		cpu_limit: [actions.limits],
		backup_keep_cold: [actions.backupsRestore],
		backup_keep_hot: [actions.backupsRestore],
		remote_backup_enabled: [actions.backupsRestore],
		remote_keep_cold: [actions.backupsRestore],
		remote_keep_hot: [actions.backupsRestore],
		remote_keep_snapshots: [actions.backupsRestore],
		setup_before_update: [actions.setupsManage],
		setup_packages: [actions.setupsManage],
		setup_versions_kept: [actions.setupsManage],
		setup_worlds_kept: [actions.setupsManage],
		auto_stop_minutes: [actions.settings, actions.stop],
		game_branch: [actions.gameUpdate]
	};
	/** Whether this member may change field; a field not listed needs instance.settings. */
	function may(field: FieldId): boolean {
		return (fieldActions[field] ?? [actions.settings]).every(holds);
	}
	const mayChangeAnything = $derived(
		canEdit || Object.values(fieldActions).some((needs) => needs.every(holds))
	);

	const apiError = $derived(failure instanceof ApiError ? failure : null);
	const minPassword = $derived(options?.min_password_length ?? MIN_PASSWORD_FALLBACK);
	const minMemory = $derived(options?.min_memory_limit_mb);

	/** The page's sections, in order, as the index lists them. */
	const sections = $derived(
		[
			{ id: 'general', label: 'General', shown: true },
			{ id: 'connections', label: 'Connections', shown: true },
			{ id: 'backups', label: 'Backups', shown: true },
			{ id: 'setups', label: 'Mod history', shown: canSeeSetups },
			{ id: 'power', label: 'Power', shown: true },
			{ id: 'game-version', label: 'Game version', shown: canEditBranch },
			{ id: 'gameplay', label: 'Gameplay', shown: true },
			{ id: 'status-page', label: 'Status page', shown: true },
			{ id: 'limits', label: 'Limits', shown: true },
			{
				id: holds(actions.clone) || canCompare(allowed) ? 'manage' : 'delete',
				label: 'Copy or delete',
				shown: holds(actions.clone) || canCompare(allowed) || holds(actions.remove)
			}
		].filter((section) => section.shown)
	);
	/** The phone index's choice, back to empty once scrolled to so the same one can be chosen
	 * again. */
	let jump = $state('');

	/** Scrolls to the section chosen in the phone index and puts the index back to its prompt. */
	async function jumpTo() {
		document.getElementById(jump)?.scrollIntoView();
		await tick();
		jump = '';
	}

	$effect(() => {
		void id;
		untrack(() => void load());
	});
	// A first read that failed while the panel was unreachable is tried again when it comes back.
	$effect(() => socket.onConnected(() => void (!instance && load())));
	// Whether off-host copies can be set up decides what the backups section offers.
	$effect(() => {
		remoteConfigured = null;
		remoteFailure = null;
		if (!canSeeBackups || !holds(actions.backupsRestore)) return;
		let current = true;
		remoteBackups.list(id).then(
			(list) => current && (remoteConfigured = Boolean(list.summary.destination_id)),
			(err) => current && (remoteFailure = err)
		);
		return () => (current = false);
	});

	async function load() {
		const first = instance === null;
		try {
			const [inst, opts] = await Promise.all([instances.get(id), instances.options()]);
			options = opts;
			adopt(inst);
			failure = null;
		} catch (err) {
			failure = err;
		} finally {
			loading = false;
		}
		// A link to a section arrives before the sections exist, so the first load scrolls to it.
		if (first && instance && page.url.hash) {
			await tick();
			document.getElementById(page.url.hash.slice(1))?.scrollIntoView();
		}
	}

	/** Takes the daemon's row as the form's new baseline, so the screen never shows a value it
	 * merely sent. */
	function adopt(row: Instance) {
		instance = row;
		draft = fromRow(row);
		adoptions++;
	}

	const changed = $derived(draft && instance ? changedFields(draft, instance) : []);
	const modifierCount = $derived(draft ? Object.keys(setModifiers(draft.modifiers)).length : 0);

	unsaved(() => changed.length > 0);

	// The daemon's answers come back beside each field; these are found before it is asked.
	const localProblems = $derived(
		draft
			? settingsProblems(draft, {
					minPassword,
					minMemory,
					worldName: instance?.world_name ?? ''
				})
			: {}
	);

	function problem(field: SettingsField): string | undefined {
		return localProblems[field] ?? apiError?.field(field);
	}

	const ready = $derived(
		changed.length > 0 && changed.every(may) && Object.keys(localProblems).length === 0 && !saving
	);

	/** A new password locks every player out until they are told it, so it is the one field here
	 * that asks twice. */
	function submit() {
		if (changed.includes('password')) confirming = true;
		else void save();
	}

	async function save() {
		if (!draft) return;
		saving = true;
		failure = null;
		const patch = toPatch(draft, changed);
		try {
			adopt(await instances.patch(id, patch));
			if (patch.game_branch !== undefined) savedBranch = patch.game_branch;
			// The header and the server switcher read the name from the list.
			if (patch.name !== undefined) void instanceList.load();
		} catch (err) {
			failure = err;
			// After the rejected fields have rendered, not before.
			void tick().then(() => focusFirstInvalid());
		} finally {
			saving = false;
		}
	}
</script>

{#snippet toggle(
	field: FieldId,
	label: string,
	hint: string,
	checked: boolean,
	set: (on: boolean) => void,
	rest?: string
)}
	<div class="flex items-center justify-between gap-4">
		<div class="grid gap-1">
			<Label for={field}>{label}</Label>
			{#if rest}
				{@render more(hint, rest)}
			{:else}
				<p class="text-sm text-muted-foreground">{hint}</p>
			{/if}
		</div>
		<Switch id={field} disabled={!may(field)} {checked} onCheckedChange={set} />
	</div>
{/snippet}

<!-- A help paragraph's first sentence, with the rest folded behind it. -->
{#snippet more(lead: string, rest: string)}
	<details class="text-sm text-muted-foreground">
		<summary class="cursor-pointer">{lead} <span class="underline">More</span></summary>
		<p class="mt-1">{rest}</p>
	</details>
{/snippet}

<div class="grid gap-6">
	<PageHeader title="Server settings" level={2}>
		Everything this server is set to. Each section says when its changes take effect.
	</PageHeader>

	<Problem error={failure} />

	{#if loading}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else if !instance || !draft}
		<!-- A failed read is explained by the problem above. -->
		{#if !failure}
			<p class="text-sm text-muted-foreground">This server is not here.</p>
		{/if}
	{:else}
		<!-- Named here so the bindings below keep the narrowed type. -->
		{@const form = draft}
		<!-- The layout keeps the list's row live, so the notice follows a restart. -->
		<RestartNotice
			instance={instanceList.items.find((row) => row.id === id) ?? instance}
			allowed={session.allowed(id)}
		/>

		{#if !mayChangeAnything}
			<p class="text-sm text-muted-foreground" data-testid="settings-blocked">
				You can see these settings but not change them.
			</p>
		{/if}

		<div class="grid items-start gap-6 lg:grid-cols-[10rem_minmax(0,1fr)] lg:gap-10">
			<nav aria-label="Settings sections" class="sticky top-6 hidden lg:block">
				<ul class="grid gap-0.5 text-sm">
					{#each sections as section (section.id)}
						<li>
							<a
								class="block rounded-sm px-2 py-1.5 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
								href="#{section.id}">{section.label}</a
							>
						</li>
					{/each}
				</ul>
			</nav>

			<div class="grid max-w-3xl min-w-0 gap-6">
				<div class="sticky top-0 z-10 -my-2 bg-background py-2 lg:hidden">
					<NativeSelect
						aria-label="Go to a section"
						class="w-full"
						bind:value={jump}
						onchange={jumpTo}
					>
						<option value="" disabled>Go to a section…</option>
						{#each sections as section (section.id)}
							<option value={section.id}>{section.label}</option>
						{/each}
					</NativeSelect>
				</div>
				<Card.Root id="general" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>General</Card.Title>
						<Card.Description>
							The names this server goes by and the password players use to join. A new server name
							or password applies on the next start.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-4">
						<Field
							id="name"
							label="Panel name"
							hint="What this server is called in the panel."
							error={problem('name')}
						>
							{#snippet children(field)}
								<Input
									id="name"
									class="max-w-md"
									bind:value={form.panelName}
									disabled={!canEdit}
									{...field}
								/>
							{/snippet}
						</Field>

						<Field
							id="server_name"
							label="Server name"
							hint="What players see in the server browser."
							error={problem('server_name')}
						>
							{#snippet children(field)}
								<Input
									id="server_name"
									class="max-w-md"
									bind:value={form.serverName}
									disabled={!canEdit}
									{...field}
								/>
							{/snippet}
						</Field>

						<!-- The world name is the save file's name on disk; renaming it would move files. -->
						<div class="grid gap-1 text-sm" data-testid="world-name">
							<span class="font-medium">World name</span>
							<p>
								<span class="font-mono">{instance.world_name}</span>
								<span class="text-muted-foreground"
									>· the name of the save file on disk. It cannot be changed here.</span
								>
							</p>
						</div>

						<Field
							id="password"
							label="Server password"
							hint="Leave blank to keep the current password. The overview can show the current one."
							error={problem('password')}
						>
							{#snippet children(field)}
								<Input
									id="password"
									class="max-w-md"
									type="password"
									autocomplete="new-password"
									placeholder="Unchanged"
									disabled={!canEdit}
									bind:value={form.password}
									{...field}
								/>
							{/snippet}
						</Field>
					</Card.Content>
				</Card.Root>

				<Card.Root id="connections" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Connections</Card.Title>
						<Card.Description>
							How players find and join this server. Listing and crossplay apply on the next start.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-4">
						<Field
							id="join_host"
							label="Join address"
							hint="The host name or IP address players type to join, without the port, such as play.example.com."
							error={problem('join_host')}
						>
							{#snippet children(field)}
								<Input
									id="join_host"
									class="max-w-md"
									bind:value={form.joinHost}
									disabled={!canEdit}
									autocomplete="off"
									spellcheck="false"
									{...field}
								/>
							{/snippet}
						</Field>

						{@render toggle(
							'public',
							'List publicly',
							'Show this server in the community browser.',
							form.isPublic,
							(on) => (form.isPublic = on)
						)}
						{@render toggle(
							'crossplay',
							'Crossplay',
							'Lets players on other platforms find and join this server.',
							form.crossplay,
							(on) => (form.crossplay = on)
						)}

						<!-- The daemon serves the list, so the panel cannot quietly stop warning. -->
						{#if form.crossplay && options && options.crossplay_untested.length > 0}
							<div
								class="grid gap-2 rounded-lg border border-dashed border-muted-foreground/30 p-3"
							>
								<p class="flex items-center gap-2 text-sm font-medium">
									<TriangleAlert class="size-4" />
									Untested combinations
								</p>
								<p class="text-sm text-muted-foreground">
									Compatibility has not been tested for these combinations:
								</p>
								<ul class="list-inside list-disc text-sm text-muted-foreground">
									{#each options.crossplay_untested as combination (combination)}
										<li>{combination}</li>
									{/each}
								</ul>
								<p class="text-sm text-muted-foreground">
									Turning this off and restarting undoes it. The server is rebuilt on the next start
									either way, and keeps the identity it was given when it was created.
								</p>
							</div>
						{/if}
					</Card.Content>
				</Card.Root>

				<Card.Root id="backups" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Backups</Card.Title>
						<Card.Description>
							How many backups are kept and when the panel takes one. Changes apply at once, apart
							from game backups kept, which applies on the next start.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-5">
						{#if canSeeBackups}
							<div class="flex flex-wrap items-start gap-x-6 gap-y-3">
								<Field
									id="keep-cold"
									label="Consistent backups to keep"
									error={problem('backup_keep_cold')}
								>
									{#snippet children(field)}
										<Input
											id="keep-cold"
											class="w-24"
											type="number"
											min="0"
											step="1"
											disabled={!may('backup_keep_cold')}
											bind:value={form.keepCold}
											{...field}
										/>
									{/snippet}
								</Field>
								<Field
									id="keep-hot"
									label="Best-effort backups to keep"
									error={problem('backup_keep_hot')}
								>
									{#snippet children(field)}
										<Input
											id="keep-hot"
											class="w-24"
											type="number"
											min="0"
											step="1"
											disabled={!may('backup_keep_hot')}
											bind:value={form.keepHot}
											{...field}
										/>
									{/snippet}
								</Field>
							</div>
							{@render more(
								'Older backups are deleted after the next backup or scheduled cleanup; 0 keeps all of that type.',
								'Snapshots taken before a restore, import or update are kept apart, up to the same number as consistent backups. A backup kept with a mod history version stays until that version is deleted.'
							)}
							{@render toggle(
								'backup_on_restart',
								'Back up on restarts and automatic stops',
								'Restarts, scheduled stops and auto-stops wait for the backup to finish. Large worlds can add several minutes. A stop you make by hand does not back up.',
								form.onRestart,
								(on) => (form.onRestart = on)
							)}
						{/if}

						<Field
							id="game_backups"
							inline
							label="Game backups kept"
							hint="How many rolling saves the game keeps beside the world. They are separate from the panel's backups; load one from Backups, Worlds on disk."
							error={problem('game_backups')}
						>
							{#snippet children(field)}
								<Input
									id="game_backups"
									class="w-24"
									type="number"
									min={GAME_BACKUPS_MIN}
									max={GAME_BACKUPS_MAX}
									step="1"
									disabled={!canEdit}
									bind:value={form.gameBackups}
									{...field}
								/>
							{/snippet}
						</Field>

						{#if canSeeBackups && may('remote_backup_enabled')}
							<div class="grid gap-3 border-t pt-4" data-testid="remote-policy">
								<p class="text-sm font-medium">Remote backups</p>
								<Problem error={remoteFailure} />
								{#if remoteConfigured === null && !remoteFailure}
									<p class="text-sm text-muted-foreground">Checking remote storage…</p>
								{:else if remoteConfigured === false}
									<p class="text-sm text-muted-foreground">
										Remote storage is not configured.
										{#if canAdmin}
											<a class="underline" href={resolve('/admin/remote-backups')}
												>Configure destination</a
											>
										{:else}
											Ask an administrator to configure it.
										{/if}
									</p>
								{:else if remoteConfigured}
									{@render toggle(
										'remote_backup_enabled',
										'Automatically upload new backups',
										'Existing local backups are uploaded only when requested. Pending archives stay protected locally for up to 24 hours.',
										form.remoteEnabled,
										(on) => (form.remoteEnabled = on)
									)}
									<div class="flex flex-wrap items-start gap-x-6 gap-y-3">
										<Field
											id="remote-cold"
											label="Consistent copies to keep"
											error={problem('remote_keep_cold')}
										>
											{#snippet children(field)}
												<Input
													id="remote-cold"
													class="w-24"
													type="number"
													min="0"
													step="1"
													bind:value={form.remoteCold}
													{...field}
												/>
											{/snippet}
										</Field>
										<Field
											id="remote-hot"
											label="Best-effort copies to keep"
											error={problem('remote_keep_hot')}
										>
											{#snippet children(field)}
												<Input
													id="remote-hot"
													class="w-24"
													type="number"
													min="0"
													step="1"
													bind:value={form.remoteHot}
													{...field}
												/>
											{/snippet}
										</Field>
										<Field
											id="remote-snapshots"
											label="Safety snapshots to keep"
											error={problem('remote_keep_snapshots')}
										>
											{#snippet children(field)}
												<Input
													id="remote-snapshots"
													class="w-24"
													type="number"
													min="0"
													step="1"
													bind:value={form.remoteSnapshots}
													{...field}
												/>
											{/snippet}
										</Field>
									</div>
									<p class="text-sm text-muted-foreground">
										Local and remote retention are independent; 0 keeps every copy of that type.
									</p>
								{/if}
							</div>
						{/if}

						{#if canSchedule}
							<p class="text-sm text-muted-foreground">
								Automatic backups are scheduled under
								<a class="underline" href={resolve('/instances/[id]/maintenance', { id })}
									>Maintenance</a
								>.
							</p>
						{/if}
					</Card.Content>
				</Card.Root>

				{#if canSeeSetups}
					<Card.Root id="setups" class="scroll-mt-16 lg:scroll-mt-6">
						<Card.Header>
							<Card.Title>Mod history</Card.Title>
							<Card.Description>
								What a mod install, removal or update saves first, so it can be undone from Mod
								history. Changes apply at once.
							</Card.Description>
						</Card.Header>
						<Card.Content class="grid gap-4">
							{@render toggle(
								'setup_before_update',
								'Save a version before mod changes',
								"Each mod install, removal and update first saves this server's mods and configuration files as an automatic version.",
								form.setupEnabled,
								(on) => (form.setupEnabled = on),
								'An update links it to the world backup it takes. Disabling or enabling a mod saves nothing.'
							)}
							{#if form.setupEnabled}
								{@render toggle(
									'setup_packages',
									'Keep package files (restore works offline)',
									form.setupPackages
										? 'The version keeps a copy of every mod package, so a restore needs neither the registry nor the download cache. Packages the download cache holds take no extra space.'
										: 'Light: the version keeps only mods that cannot be downloaded again, and a restore fetches the rest from the download cache or the registry. It fails for a version the registry has removed.',
									form.setupPackages,
									(on) => (form.setupPackages = on)
								)}
							{/if}
							<div class="flex flex-wrap items-start gap-x-6 gap-y-3">
								<Field
									id="setup-versions-kept"
									label="Automatic versions to keep"
									error={problem('setup_versions_kept')}
								>
									{#snippet children(field)}
										<Input
											id="setup-versions-kept"
											class="w-24"
											type="number"
											min={SETUP_KEPT_MIN}
											max={SETUP_KEPT_MAX}
											step="1"
											bind:value={form.setupVersions}
											{...field}
										/>
									{/snippet}
								</Field>
								<Field
									id="setup-worlds-kept"
									label="Of those, with their world backup"
									error={problem('setup_worlds_kept')}
								>
									{#snippet children(field)}
										<Input
											id="setup-worlds-kept"
											class="w-24"
											type="number"
											min="0"
											max={SETUP_KEPT_MAX}
											step="1"
											bind:value={form.setupWorlds}
											{...field}
										/>
									{/snippet}
								</Field>
							</div>
							{@render more(
								'The oldest automatic versions go first; lowering a number removes them when you save.',
								'A world backup an automatic version keeps stays outside backup retention, so each one adds to disk use. Versions you save yourself are never removed.'
							)}
						</Card.Content>
					</Card.Root>
				{/if}

				<Card.Root id="power" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Power</Card.Title>
						<Card.Description>
							Stop the server when nobody plays, and notice when it hangs. Changes apply at once.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-5">
						<div class="grid gap-3">
							{@render toggle(
								'auto_stop_minutes',
								'Stop when empty',
								'Stops the server when nobody is on it, to save power.',
								form.autoStopOn,
								(on) => (form.autoStopOn = on),
								'Players cannot join until the server is started again. While the player count is unknown, which can last up to 10 minutes after the server starts, the server counts as occupied.'
							)}
							{#if form.autoStopOn}
								<Field
									id="auto-stop-minutes"
									inline
									label="Minutes with no players"
									error={problem('auto_stop_minutes')}
								>
									{#snippet children(field)}
										<Input
											id="auto-stop-minutes"
											class="w-24"
											type="number"
											min={AUTO_STOP_MIN}
											max={AUTO_STOP_MAX}
											step="1"
											disabled={!may('auto_stop_minutes')}
											bind:value={form.autoStopMinutes}
											{...field}
										/>
									{/snippet}
								</Field>
							{/if}
						</div>
						<div class="grid gap-2 border-t pt-4">
							<Label for="watchdog-mode">When the server stops responding</Label>
							<NativeSelect
								id="watchdog-mode"
								class="sm:w-80"
								disabled={!canEdit}
								bind:value={form.watchdog}
							>
								<option value="off">Do nothing</option>
								<option value="alert">Alert me</option>
								<option value="restart" disabled={!holds(actions.restart)}
									>Alert me and restart the server</option
								>
							</NativeSelect>
							{@render more(
								'A server counts as not responding when it has logged no status line for 15 minutes, or for 25 minutes after it starts.',
								'The game writes a status line every 10 minutes while it works. A restart puts the world back to its last autosave, up to 30 minutes old, and happens at most once an hour.'
							)}
						</div>
					</Card.Content>
				</Card.Root>

				{#if canEditBranch}
					<Card.Root id="game-version" class="scroll-mt-16 lg:scroll-mt-6">
						<Card.Header>
							<Card.Title>Game version</Card.Title>
							<Card.Description>
								The Steam branch this server installs: the current release, an older one, or a test
								branch. The next game update switches to it.
							</Card.Description>
						</Card.Header>
						<Card.Content class="grid gap-3">
							{#if options}
								{#key adoptions}
									<GameBranchPicker
										branches={options.branches}
										bind:branch={form.branch}
										bind:password={form.branchPassword}
									/>
								{/key}
								{#if problem('game_branch')}
									<p class="text-sm text-destructive">{problem('game_branch')}</p>
								{/if}
							{/if}
							<p class="text-sm text-muted-foreground">
								An older build may not load a world a newer one saved. The update archives the world
								first, so it can be restored.
							</p>
							{#if savedBranch !== null && savedBranch === form.branch.trim() && form.branchPassword === ''}
								<a class="text-sm underline" href={resolve('/instances/[id]#update', { id })}
									>Run the game update to switch</a
								>
							{/if}
						</Card.Content>
					</Card.Root>
				{/if}

				<Card.Root id="gameplay" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Gameplay</Card.Title>
						<Card.Description>
							World preset and individual modifiers for combat, raids, and other game rules. Changes
							apply on the next start.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-4">
						<!-- What a changed preset does to an existing world is unmeasured, so this claims nothing. -->
						<p
							class="flex items-start gap-2 rounded-lg border border-dashed border-muted-foreground/30 p-3 text-sm text-muted-foreground"
						>
							<TriangleAlert class="mt-0.5 size-4 shrink-0" />
							<span>
								The effects on existing worlds have not been verified. Back up your world before
								changing these settings.
							</span>
						</p>

						<div class="grid gap-2">
							<Label for="preset">World preset</Label>
							<Select.Root type="single" disabled={!canEdit} bind:value={form.preset}>
								<Select.Trigger id="preset">
									{form.preset || 'Server default'}
								</Select.Trigger>
								<Select.Content>
									<Select.Item value="">Server default</Select.Item>
									{#each options?.presets ?? [] as value (value)}
										<Select.Item {value}>{value}</Select.Item>
									{/each}
								</Select.Content>
							</Select.Root>
							{#if options && !options.presets_complete}
								<!-- The list holds the names the game's parser was seen to accept, not all of them. -->
								<p class="text-sm text-muted-foreground">The game may accept other presets too.</p>
							{/if}
							{#if problem('preset')}<p class="text-sm text-destructive">
									{problem('preset')}
								</p>{/if}
						</div>

						{#if options}
							{@const count = modifierCount}
							<details class="rounded-lg bg-muted">
								<summary
									class="cursor-pointer rounded-lg p-3 text-sm font-medium focus-visible:outline-2 focus-visible:outline-ring"
									>World modifiers <span class="ml-2 font-normal text-muted-foreground"
										>{count ? `${count} set` : 'Optional'}</span
									></summary
								>
								<div class="border-t p-3">
									<WorldModifiers {options} bind:modifiers={form.modifiers} disabled={!canEdit} />
								</div>
							</details>
							{#if problem('modifiers')}
								<p class="text-sm text-destructive">{problem('modifiers')}</p>
							{/if}
						{/if}
					</Card.Content>
				</Card.Root>

				<Card.Root id="status-page" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Public status page</Card.Title>
						<Card.Description>
							A page anyone with the link can open without signing in. It shows this server's name,
							whether it is up or under maintenance, how many players are on it, and the text below.
							Changes apply at once.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-4">
						<div class="flex items-center justify-between gap-4">
							<div class="grid gap-1">
								<Label for="status_published">Publish the status page</Label>
								{#if instance.status_published}
									<a
										class="text-xs break-all underline underline-offset-4"
										href={resolve('/status/[id]', { id })}
										target="_blank"
										rel="noopener noreferrer">{statusURL}</a
									>
								{:else}
									<p class="text-sm text-muted-foreground">Off unless you turn it on.</p>
								{/if}
							</div>
							<Switch
								id="status_published"
								disabled={!canEdit}
								bind:checked={form.statusPublished}
							/>
						</div>

						{#if form.statusPublished}
							<Field
								id="status_notice"
								label="Status page notice"
								hint={`Shown on the status page, for example "Down for the update until 20:00". Plain text, up to ${STATUS_TEXT_MAX} characters.`}
								error={problem('status_notice')}
							>
								{#snippet children(field)}
									<Textarea
										id="status_notice"
										rows={2}
										maxlength={STATUS_TEXT_MAX}
										disabled={!canEdit}
										bind:value={form.statusNotice}
										{...field}
									></Textarea>
								{/snippet}
							</Field>

							<div class="flex items-center justify-between gap-4">
								<div class="grid gap-1">
									<Label for="status_show_join">Show how to join</Label>
									<p class="text-sm text-muted-foreground">
										Adds the join address and the Steam link, or the join code on a crossplay
										server. Anyone with the link sees them.
									</p>
									{#if form.statusShowJoin && !form.crossplay && form.joinHost.trim() === ''}
										<p class="text-sm text-muted-foreground">
											Set a join address under Connections, or the page has none to show.
										</p>
									{/if}
								</div>
								<Switch
									id="status_show_join"
									disabled={!canEdit}
									bind:checked={form.statusShowJoin}
								/>
							</div>

							{@render toggle(
								'status_show_modpack',
								'Show the profile code',
								'Adds the last profile code created for this server, while its mods still match it. Anyone with the link sees it.',
								form.statusShowModpack,
								(on) => (form.statusShowModpack = on)
							)}

							<Field
								id="status_connect_info"
								label="How to join"
								hint={`Shown on the status page, for example where to get the password. Plain text, up to ${STATUS_TEXT_MAX} characters.`}
								error={problem('status_connect_info')}
							>
								{#snippet children(field)}
									<Textarea
										id="status_connect_info"
										rows={3}
										maxlength={STATUS_TEXT_MAX}
										disabled={!canEdit}
										bind:value={form.statusConnectInfo}
										{...field}
									></Textarea>
								{/snippet}
							</Field>
						{/if}
					</Card.Content>
				</Card.Root>

				<Card.Root id="limits" class="scroll-mt-16 lg:scroll-mt-6">
					<Card.Header>
						<Card.Title>Resource limits</Card.Title>
						<Card.Description>
							The panel uses these limits when it builds the container on the next start. Saving
							does not change the running container.
						</Card.Description>
					</Card.Header>
					<Card.Content class="grid gap-4" data-testid="limit-controls">
						<Field
							id="mem_limit_mb"
							inline
							label="Memory limit (MB)"
							hint={minMemory !== undefined
								? `At least ${minMemory} MB. Use generous headroom: exhausting the limit can interrupt a save.`
								: 'Use generous headroom: exhausting the limit can interrupt a save.'}
							error={problem('mem_limit_mb')}
						>
							{#snippet children(field)}
								<Input
									id="mem_limit_mb"
									class="w-32"
									type="number"
									min={minMemory}
									step="256"
									disabled={!may('mem_limit_mb')}
									bind:value={form.memLimitMB}
									{...field}
								/>
							{/snippet}
						</Field>

						<Field
							id="cpu_limit"
							inline
							label="CPU limit (cores)"
							hint="Leave blank for no CPU quota. A tight quota can hurt a simulation that depends heavily on one core."
							error={problem('cpu_limit')}
						>
							{#snippet children(field)}
								<Input
									id="cpu_limit"
									class="w-32"
									type="number"
									min="0.01"
									step="0.25"
									placeholder="No quota"
									disabled={!may('cpu_limit')}
									bind:value={form.cpuLimit}
									{...field}
								/>
							{/snippet}
						</Field>

						{#if !may('mem_limit_mb')}
							<p class="text-xs text-muted-foreground sm:col-span-2">
								You can see these limits but not change them.
							</p>
						{/if}
					</Card.Content>
				</Card.Root>

				{#if mayChangeAnything && (changed.length > 0 || saving)}
					<SaveBar
						busy={saving}
						disabled={!ready}
						ondiscard={() => instance && adopt(instance)}
						onsave={submit}
					>
						{changed.length}
						{changed.length === 1 ? 'setting' : 'settings'} changed.
					</SaveBar>
				{/if}

				<ManageServer {instance} />
			</div>
		</div>
	{/if}
</div>

<Dialog.Root bind:open={confirming}>
	<Dialog.Content>
		<Dialog.Header>
			<Dialog.Title>Change the server password?</Dialog.Title>
			<Dialog.Description>
				Everyone who plays here needs the new password before they can get back in, and the panel
				cannot tell them. Players connected right now stay connected until the server restarts.
			</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer>
			<Button variant="outline" onclick={() => (confirming = false)}>Cancel</Button>
			<Button
				onclick={() => {
					confirming = false;
					void save();
				}}
			>
				Save changes and password
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
