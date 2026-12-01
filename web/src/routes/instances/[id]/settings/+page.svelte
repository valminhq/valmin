<script lang="ts">
	import { socket } from '#lib/socket/index.svelte.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { ApiError } from '#lib/api/errors.js';
	import { passwordInName, validJoinHost } from '#lib/launch-rules.js';
	import {
		actions,
		AUTO_STOP_MAX,
		AUTO_STOP_MIN,
		GAME_BACKUPS_MAX,
		GAME_BACKUPS_MIN,
		instances,
		keepCountError,
		SETUP_KEPT_MAX,
		SETUP_KEPT_MIN,
		STATUS_TEXT_MAX,
		validKeepCount,
		type GameOptions,
		type Instance,
		type PatchInstance,
		type SetupBeforeUpdate,
		type WatchdogMode
	} from '#lib/api/instances.js';
	import { remoteBackups } from '#lib/api/remote-backups.js';
	import { scheduleKinds } from '#lib/api/schedules.js';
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
	import { cpuProblem, memoryProblem } from '#lib/limits.js';

	const id = $derived(page.params.id ?? '');
	// The whole link, so an operator can copy it out of the panel and send it to a friend.
	const statusURL = $derived(`${page.url.origin}/status/${id}`);
	/** The auto-stop delay offered when auto-stop is turned on. */
	const DEFAULT_AUTO_STOP = 30;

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

	let panelName = $state('');
	let serverName = $state('');
	let password = $state('');
	let isPublic = $state(false);
	let statusPublished = $state(false);
	let statusNotice = $state('');
	let statusConnectInfo = $state('');
	let statusShowJoin = $state(false);
	let statusShowModpack = $state(false);
	let joinHost = $state('');
	let crossplay = $state(false);
	let preset = $state('');
	let gameBackups = $state<number | undefined>();
	let modifiers = $state<Record<string, string>>({});
	let memLimitMB = $state<number | undefined>();
	let cpuLimit = $state<number | undefined>();
	let keepCold = $state<number | undefined>();
	let keepHot = $state<number | undefined>();
	let onRestart = $state(false);
	let remoteEnabled = $state(false);
	let remoteCold = $state<number | undefined>();
	let remoteHot = $state<number | undefined>();
	let remoteSnapshots = $state<number | undefined>();
	let setupEnabled = $state(true);
	let setupPackages = $state(true);
	let setupVersions = $state<number | undefined>();
	let setupWorlds = $state<number | undefined>();
	let autoStopOn = $state(false);
	let autoStopMinutes = $state<number | undefined>(DEFAULT_AUTO_STOP);
	let watchdog = $state<WatchdogMode>('off');
	let branch = $state('public');
	let branchPassword = $state('');

	const allowed = $derived(session.allowed(id));
	const holds = (action: string) => allowed.includes(action);
	const canEdit = $derived(holds(actions.settings));
	const canSeeBackups = $derived(holds(actions.backupsList));
	const canSeeSetups = $derived(holds(actions.setupsManage));
	const canEditBranch = $derived(holds(actions.gameUpdate));
	const canSchedule = $derived(scheduleKinds.some((kind) => holds(kind.action)));
	const canAdmin = $derived(session.allowedGlobally().includes(actions.panelSettings));

	/** The actions each field needs, as the daemon checks them on PATCH. */
	const fieldActions: Record<string, string[]> = {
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
	function may(field: string): boolean {
		return (fieldActions[field] ?? [actions.settings]).every(holds);
	}
	const mayChangeAnything = $derived(canEdit || Object.keys(fieldActions).some(may));

	const apiError = $derived(failure instanceof ApiError ? failure : null);
	const minPassword = $derived(options?.min_password_length ?? 5);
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
				id: holds(actions.clone) || canShare() ? 'manage' : 'delete',
				label: 'Copy or delete',
				shown: holds(actions.clone) || canShare() || holds(actions.remove)
			}
		].filter((section) => section.shown)
	);
	/** Whether this member may share the server as a template, which reads settings, mods and
	 * whole config files. */
	function canShare(): boolean {
		return holds(actions.settings) && holds(actions.modsList) && holds(actions.configEdit);
	}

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
		panelName = row.name;
		serverName = row.server_name;
		password = '';
		isPublic = row.public;
		statusPublished = row.status_published;
		statusNotice = row.status_notice ?? '';
		statusConnectInfo = row.status_connect_info ?? '';
		statusShowJoin = row.status_show_join;
		statusShowModpack = row.status_show_modpack;
		joinHost = row.join_host;
		crossplay = row.crossplay;
		preset = row.preset ?? '';
		gameBackups = row.game_backups;
		modifiers = decodeModifiers(row.modifiers);
		memLimitMB = row.mem_limit_mb;
		cpuLimit = row.cpu_limit ?? undefined;
		keepCold = row.backup_keep_cold;
		keepHot = row.backup_keep_hot;
		onRestart = row.backup_on_restart;
		remoteEnabled = row.remote_backup_enabled ?? false;
		remoteCold = row.remote_keep_cold ?? 10;
		remoteHot = row.remote_keep_hot ?? 5;
		remoteSnapshots = row.remote_keep_snapshots ?? 10;
		setupEnabled = row.setup_before_update !== 'off';
		setupPackages = row.setup_before_update !== 'light';
		setupVersions = row.setup_versions_kept;
		setupWorlds = row.setup_worlds_kept;
		autoStopOn = row.auto_stop_minutes > 0;
		autoStopMinutes = row.auto_stop_minutes > 0 ? row.auto_stop_minutes : DEFAULT_AUTO_STOP;
		watchdog = row.watchdog;
		branch = row.game_branch;
		branchPassword = '';
		adoptions++;
	}

	/** Modifiers are stored as a JSON object in one column. Anything unparseable is treated as no
	 * modifiers rather than as a broken screen. */
	function decodeModifiers(raw: string | undefined): Record<string, string> {
		if (!raw) return {};
		try {
			const parsed: unknown = JSON.parse(raw);
			return parsed && typeof parsed === 'object' ? (parsed as Record<string, string>) : {};
		} catch {
			return {};
		}
	}

	/** Blank values are absent values, and order is not a change. */
	function normalise(m: Record<string, string>): string {
		return JSON.stringify(
			Object.entries(m)
				.map(([key, value]) => [key, value.trim()] as const)
				.filter(([, value]) => value !== '')
				.sort(([a], [b]) => a.localeCompare(b))
		);
	}

	const setModifiers = $derived(
		Object.fromEntries(
			Object.entries(modifiers)
				.map(([key, value]) => [key, value.trim()] as const)
				.filter(([, value]) => value !== '')
		)
	);
	const setupChoice = $derived<SetupBeforeUpdate>(
		!setupEnabled ? 'off' : setupPackages ? 'full' : 'light'
	);
	const autoStop = $derived(autoStopOn ? autoStopMinutes : 0);

	const changed = $derived.by(() => {
		if (!instance) return [];
		const row = instance;
		const fields: string[] = [];
		const differs = (field: string, now: unknown, saved: unknown) => {
			if (now !== saved) fields.push(field);
		};
		differs('name', panelName.trim(), row.name);
		differs('server_name', serverName.trim(), row.server_name);
		differs('password', password !== '', false);
		differs('public', isPublic, row.public);
		differs('status_published', statusPublished, row.status_published);
		differs('status_notice', statusNotice.trim(), row.status_notice ?? '');
		differs('status_connect_info', statusConnectInfo.trim(), row.status_connect_info ?? '');
		differs('status_show_join', statusShowJoin, row.status_show_join);
		differs('status_show_modpack', statusShowModpack, row.status_show_modpack);
		differs('join_host', joinHost.trim(), row.join_host);
		differs('crossplay', crossplay, row.crossplay);
		differs('preset', preset, row.preset ?? '');
		differs('game_backups', gameBackups, row.game_backups);
		differs('modifiers', normalise(modifiers), normalise(decodeModifiers(row.modifiers)));
		differs('mem_limit_mb', memLimitMB, row.mem_limit_mb);
		differs('cpu_limit', cpuLimit ?? null, row.cpu_limit);
		differs('backup_keep_cold', keepCold, row.backup_keep_cold);
		differs('backup_keep_hot', keepHot, row.backup_keep_hot);
		differs('backup_on_restart', onRestart, row.backup_on_restart);
		differs('remote_backup_enabled', remoteEnabled, row.remote_backup_enabled ?? false);
		differs('remote_keep_cold', remoteCold, row.remote_keep_cold ?? 10);
		differs('remote_keep_hot', remoteHot, row.remote_keep_hot ?? 5);
		differs('remote_keep_snapshots', remoteSnapshots, row.remote_keep_snapshots ?? 10);
		differs('setup_before_update', setupChoice, row.setup_before_update);
		differs('setup_versions_kept', setupVersions, row.setup_versions_kept);
		differs('setup_worlds_kept', setupWorlds, row.setup_worlds_kept);
		differs('auto_stop_minutes', autoStop, row.auto_stop_minutes);
		differs('watchdog', watchdog, row.watchdog);
		if (branch.trim() !== row.game_branch || branchPassword !== '') fields.push('game_branch');
		return fields;
	});

	unsaved(() => changed.length > 0);

	/** Whether n is a whole number from min to max. */
	function within(n: number | undefined, min: number, max: number): boolean {
		return n !== undefined && Number.isInteger(n) && n >= min && n <= max;
	}

	// The daemon checks every rule again and its answers come back beside each field; the ones
	// it serves or that are cheap to copy are checked here first.
	const localProblems = $derived.by(() => {
		const problems: Record<string, string> = {};
		if (password && password.length < minPassword) {
			problems.password = `At least ${minPassword} characters.`;
		} else if (passwordInName(password, serverName.trim(), instance?.world_name ?? '')) {
			problems.password = 'Must not appear inside the server name or the world name.';
		}
		if (joinHost.trim() !== '' && !validJoinHost(joinHost.trim())) {
			problems.join_host =
				'Enter a host name or IP address without a port or http://, such as play.example.com.';
		}
		if (serverName.trim() === '') problems.server_name = 'Players need a name to find.';
		if (panelName.trim() === '') problems.name = 'Give this server a name.';
		const memory = memoryProblem(memLimitMB, minMemory);
		if (memory) problems.mem_limit_mb = memory;
		if (!within(gameBackups, GAME_BACKUPS_MIN, GAME_BACKUPS_MAX)) {
			problems.game_backups = `Keep ${GAME_BACKUPS_MIN} to ${GAME_BACKUPS_MAX} backups.`;
		}
		const cpu = cpuProblem(cpuLimit);
		if (cpu) problems.cpu_limit = cpu;
		const counts = {
			backup_keep_cold: keepCold,
			backup_keep_hot: keepHot,
			remote_keep_cold: remoteCold,
			remote_keep_hot: remoteHot,
			remote_keep_snapshots: remoteSnapshots
		};
		for (const [field, count] of Object.entries(counts)) {
			if (!validKeepCount(count ?? null)) problems[field] = keepCountError;
		}
		if (!within(setupVersions, SETUP_KEPT_MIN, SETUP_KEPT_MAX)) {
			problems.setup_versions_kept = `Enter a whole number from ${SETUP_KEPT_MIN} to ${SETUP_KEPT_MAX}.`;
		}
		if (!within(setupWorlds, 0, SETUP_KEPT_MAX)) {
			problems.setup_worlds_kept = `Enter a whole number from 0 to ${SETUP_KEPT_MAX}.`;
		}
		if (autoStopOn && !within(autoStopMinutes, AUTO_STOP_MIN, AUTO_STOP_MAX)) {
			problems.auto_stop_minutes = `Enter a whole number from ${AUTO_STOP_MIN} to ${AUTO_STOP_MAX}.`;
		}
		if (branch.trim() === '') problems.game_branch = 'Name the branch.';
		return problems;
	});

	function problem(field: string): string | undefined {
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

	/** The PATCH body: each changed field, trimmed where it is text, and nothing else. */
	function body(): PatchInstance {
		const out: PatchInstance = {};
		const has = (field: string) => changed.includes(field);
		if (has('name')) out.name = panelName.trim();
		if (has('server_name')) out.server_name = serverName.trim();
		if (has('password')) out.password = password;
		if (has('public')) out.public = isPublic;
		if (has('status_published')) out.status_published = statusPublished;
		if (has('status_notice')) out.status_notice = statusNotice.trim();
		if (has('status_connect_info')) out.status_connect_info = statusConnectInfo.trim();
		if (has('status_show_join')) out.status_show_join = statusShowJoin;
		if (has('status_show_modpack')) out.status_show_modpack = statusShowModpack;
		if (has('join_host')) out.join_host = joinHost.trim();
		if (has('crossplay')) out.crossplay = crossplay;
		if (has('preset')) out.preset = preset;
		if (has('game_backups')) out.game_backups = gameBackups;
		if (has('modifiers')) out.modifiers = setModifiers;
		if (has('mem_limit_mb')) out.mem_limit_mb = memLimitMB;
		if (has('cpu_limit')) out.cpu_limit = cpuLimit ?? null;
		if (has('backup_keep_cold')) out.backup_keep_cold = keepCold;
		if (has('backup_keep_hot')) out.backup_keep_hot = keepHot;
		if (has('backup_on_restart')) out.backup_on_restart = onRestart;
		if (has('remote_backup_enabled')) out.remote_backup_enabled = remoteEnabled;
		if (has('remote_keep_cold')) out.remote_keep_cold = remoteCold;
		if (has('remote_keep_hot')) out.remote_keep_hot = remoteHot;
		if (has('remote_keep_snapshots')) out.remote_keep_snapshots = remoteSnapshots;
		if (has('setup_before_update')) out.setup_before_update = setupChoice;
		if (has('setup_versions_kept')) out.setup_versions_kept = setupVersions;
		if (has('setup_worlds_kept')) out.setup_worlds_kept = setupWorlds;
		if (has('auto_stop_minutes')) out.auto_stop_minutes = autoStop;
		if (has('watchdog')) out.watchdog = watchdog;
		if (has('game_branch')) {
			out.game_branch = branch.trim();
			if (branchPassword) out.game_branch_password = branchPassword;
		}
		return out;
	}

	async function save() {
		saving = true;
		failure = null;
		const patch = body();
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
	field: string,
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
	{:else if !instance}
		<!-- A failed read is explained by the problem above. -->
		{#if !failure}
			<p class="text-sm text-muted-foreground">This server is not here.</p>
		{/if}
	{:else}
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
									bind:value={panelName}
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
									bind:value={serverName}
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
									bind:value={password}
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
									bind:value={joinHost}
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
							isPublic,
							(on) => (isPublic = on)
						)}
						{@render toggle(
							'crossplay',
							'Crossplay',
							'Lets players on other platforms find and join this server.',
							crossplay,
							(on) => (crossplay = on)
						)}

						<!-- The daemon serves the list, so the panel cannot quietly stop warning. -->
						{#if crossplay && options && options.crossplay_untested.length > 0}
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
											bind:value={keepCold}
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
											bind:value={keepHot}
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
								onRestart,
								(on) => (onRestart = on)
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
									bind:value={gameBackups}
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
										remoteEnabled,
										(on) => (remoteEnabled = on)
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
													bind:value={remoteCold}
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
													bind:value={remoteHot}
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
													bind:value={remoteSnapshots}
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
								setupEnabled,
								(on) => (setupEnabled = on),
								'An update links it to the world backup it takes. Disabling or enabling a mod saves nothing.'
							)}
							{#if setupEnabled}
								{@render toggle(
									'setup_packages',
									'Keep package files (restore works offline)',
									setupPackages
										? 'The version keeps a copy of every mod package, so a restore needs neither the registry nor the download cache. Packages the download cache holds take no extra space.'
										: 'Light: the version keeps only mods that cannot be downloaded again, and a restore fetches the rest from the download cache or the registry. It fails for a version the registry has removed.',
									setupPackages,
									(on) => (setupPackages = on)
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
											bind:value={setupVersions}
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
											bind:value={setupWorlds}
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
								autoStopOn,
								(on) => (autoStopOn = on),
								'Players cannot join until the server is started again. While the player count is unknown, which can last up to 10 minutes after the server starts, the server counts as occupied.'
							)}
							{#if autoStopOn}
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
											bind:value={autoStopMinutes}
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
								bind:value={watchdog}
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
										bind:branch
										bind:password={branchPassword}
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
							{#if savedBranch !== null && savedBranch === branch.trim() && branchPassword === ''}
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
							<Select.Root type="single" disabled={!canEdit} bind:value={preset}>
								<Select.Trigger id="preset">
									{preset || 'Server default'}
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
							{@const count = Object.keys(setModifiers).length}
							<details class="rounded-lg bg-muted">
								<summary
									class="cursor-pointer rounded-lg p-3 text-sm font-medium focus-visible:outline-2 focus-visible:outline-ring"
									>World modifiers <span class="ml-2 font-normal text-muted-foreground"
										>{count ? `${count} set` : 'Optional'}</span
									></summary
								>
								<div class="border-t p-3">
									<WorldModifiers {options} bind:modifiers disabled={!canEdit} />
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
							<Switch id="status_published" disabled={!canEdit} bind:checked={statusPublished} />
						</div>

						{#if statusPublished}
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
										bind:value={statusNotice}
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
									{#if statusShowJoin && !crossplay && joinHost.trim() === ''}
										<p class="text-sm text-muted-foreground">
											Set a join address under Connections, or the page has none to show.
										</p>
									{/if}
								</div>
								<Switch id="status_show_join" disabled={!canEdit} bind:checked={statusShowJoin} />
							</div>

							{@render toggle(
								'status_show_modpack',
								'Show the profile code',
								'Adds the last profile code created for this server, while its mods still match it. Anyone with the link sees it.',
								statusShowModpack,
								(on) => (statusShowModpack = on)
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
										bind:value={statusConnectInfo}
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
									bind:value={memLimitMB}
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
									bind:value={cpuLimit}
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
