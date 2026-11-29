<script lang="ts">
	import { socket } from '#lib/socket/index.svelte.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { ApiError } from '#lib/api/errors.js';
	import { passwordInName, validJoinHost } from '#lib/launch-rules.js';
	import {
		actions,
		GAME_BACKUPS_MAX,
		GAME_BACKUPS_MIN,
		instances,
		isTransient,
		STATUS_TEXT_MAX,
		type GameOptions,
		type Instance,
		type PatchInstance
	} from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import { instanceList } from '#lib/state/instances.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import { tick } from 'svelte';
	import Field, { focusFirstInvalid } from '#lib/components/field.svelte';
	import Problem from '#lib/components/problem.svelte';
	import RestartNotice from '#lib/components/restart-notice.svelte';
	import SaveBar from '#lib/components/save-bar.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import {
		manifest,
		type TemplateCode,
		type TemplateConfig,
		type TemplateSetting
	} from '#lib/api/manifest.js';
	import CopyButton from '#lib/components/copy-button.svelte';
	import WorldModifiers from '#lib/components/world-modifiers.svelte';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import Copy from '@lucide/svelte/icons/copy';
	import Download from '@lucide/svelte/icons/download';
	import Lock from '@lucide/svelte/icons/lock';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import { warningText } from '#lib/tone.js';
	import ConfigLeftOut from '#lib/components/config-left-out.svelte';

	const id = $derived(page.params.id ?? '');
	// The whole link, so an operator can copy it out of the panel and send it to a friend.
	const statusURL = $derived(`${page.url.origin}/status/${id}`);
	let instance = $state<Instance | null>(null);
	let options = $state<GameOptions | null>(null);
	let failure = $state<unknown>(null);
	let loading = $state(true);
	let saving = $state(false);
	let confirming = $state(false);
	let exporting = $state(false);
	let template = $state<TemplateCode | null>(null);
	let excluded = $state<string[]>([]);
	let withSecrets = $state<string[]>([]);
	let coding = $state(false);
	let deleteOpen = $state(false);
	let deleteData = $state(false);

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

	const allowed = $derived(session.allowed(id));
	const canEdit = $derived(allowed.includes(actions.settings));
	// The manifest is settings plus mods plus whole config files, so the button appears only
	// for someone who holds all three; the same conjunction the daemon checks.
	const canExportManifest = $derived(
		allowed.includes(actions.settings) &&
			allowed.includes(actions.modsList) &&
			allowed.includes(actions.configEdit)
	);
	const canEditLimits = $derived(allowed.includes(actions.limits));
	const canClone = $derived(allowed.includes(actions.clone));
	const canDelete = $derived(allowed.includes(actions.remove));
	const apiError = $derived(failure instanceof ApiError ? failure : null);
	const flaggedFiles = $derived(
		(template?.configs ?? []).filter(
			(c) => !c.excluded && c.settings.some((s) => carried(c, s) && (s.secret || s.suspicious))
		)
	);
	const minPassword = $derived(options?.min_password_length ?? 5);
	const minMemory = $derived(options?.min_memory_limit_mb);

	$effect(() => {
		void load();
	});
	// A first read that failed while the panel was unreachable is tried again when it comes back.
	$effect(() => socket.onConnected(() => void (!instance && load())));

	/** Built in the browser rather than served as a file: the endpoint answers JSON, and a
	 * blob keeps the one download from needing a second representation on the daemon. */
	async function downloadManifest() {
		exporting = true;
		failure = null;
		try {
			const doc = await manifest.export(id);
			const url = URL.createObjectURL(
				new Blob([JSON.stringify(doc, null, 2)], { type: 'application/json' })
			);
			const a = document.createElement('a');
			a.href = url;
			a.download = `${doc.name || 'instance'}.valmin.json`;
			a.click();
			URL.revokeObjectURL(url);
		} catch (err) {
			failure = err;
		} finally {
			exporting = false;
		}
	}

	async function createCode() {
		coding = true;
		failure = null;
		try {
			template = await manifest.code(id, { exclude: excluded, includeSecrets: withSecrets });
		} catch (err) {
			failure = err;
		} finally {
			coding = false;
		}
	}

	/** Includes or leaves out one config file, then rebuilds the code. */
	async function includeConfig(file: string, include: boolean) {
		excluded = include ? excluded.filter((f) => f !== file) : [...excluded, file];
		await createCode();
	}

	/** Keeps or leaves out one config file's secret-named settings, then rebuilds the code. */
	async function includeSecrets(file: string, include: boolean) {
		withSecrets = include ? [...withSecrets, file] : withSecrets.filter((f) => f !== file);
		await createCode();
	}

	/** Whether the code carries a setting: secret-named ones only when their file opts in. */
	function carried(config: TemplateConfig, setting: TemplateSetting): boolean {
		return !config.excluded && (!setting.secret || config.secrets_included);
	}

	/** One line on what the code holds and leaves out. */
	function codeSummary(t: TemplateCode): string {
		const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;
		const parts = [
			`${t.code.length} characters`,
			plural(t.mods, 'mod'),
			plural(t.settings, 'changed setting')
		];
		const left = t.configs.filter((c) => c.excluded).length;
		if (left > 0) parts.push(`${plural(left, 'config file')} left out`);
		if (t.secrets_left_out > 0)
			parts.push(`${plural(t.secrets_left_out, 'secret-looking setting')} left out`);
		if (t.disabled_left_out > 0)
			parts.push(`${plural(t.disabled_left_out, 'disabled mod')} left out`);
		return parts.join(' · ');
	}

	async function load() {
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
	}

	/** Takes the daemon's row as the form's new baseline, so the screen never shows a value it
	 * merely sent (F4). */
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
	}

	/** Modifiers are stored as a JSON object in one column (`04 §2`). Anything unparseable is
	 * treated as no modifiers rather than as a broken screen. */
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

	const changed = $derived.by(() => {
		if (!instance) return [];
		const fields: string[] = [];
		if (panelName.trim() !== instance.name) fields.push('name');
		if (serverName.trim() !== instance.server_name) fields.push('server_name');
		if (password !== '') fields.push('password');
		if (isPublic !== instance.public) fields.push('public');
		if (statusPublished !== instance.status_published) fields.push('status_published');
		if (statusNotice.trim() !== (instance.status_notice ?? '')) fields.push('status_notice');
		if (statusConnectInfo.trim() !== (instance.status_connect_info ?? '')) {
			fields.push('status_connect_info');
		}
		if (statusShowJoin !== instance.status_show_join) fields.push('status_show_join');
		if (statusShowModpack !== instance.status_show_modpack) fields.push('status_show_modpack');
		if (joinHost.trim() !== instance.join_host) fields.push('join_host');
		if (crossplay !== instance.crossplay) fields.push('crossplay');
		if (preset !== (instance.preset ?? '')) fields.push('preset');
		if (gameBackups !== instance.game_backups) fields.push('game_backups');
		if (normalise(modifiers) !== normalise(decodeModifiers(instance.modifiers))) {
			fields.push('modifiers');
		}
		if (memLimitMB !== instance.mem_limit_mb) fields.push('mem_limit_mb');
		if ((cpuLimit ?? null) !== instance.cpu_limit) fields.push('cpu_limit');
		return fields;
	});

	unsaved(() => changed.length > 0);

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
		if (memLimitMB === undefined || !Number.isInteger(memLimitMB)) {
			problems.mem_limit_mb = 'Enter a whole number of megabytes.';
		} else if (minMemory !== undefined && memLimitMB < minMemory) {
			problems.mem_limit_mb = `Use at least ${minMemory} MB.`;
		}
		if (
			gameBackups === undefined ||
			!Number.isInteger(gameBackups) ||
			gameBackups < GAME_BACKUPS_MIN ||
			gameBackups > GAME_BACKUPS_MAX
		) {
			problems.game_backups = `Keep ${GAME_BACKUPS_MIN} to ${GAME_BACKUPS_MAX} backups.`;
		}
		if (cpuLimit !== undefined && (!Number.isFinite(cpuLimit) || cpuLimit <= 0)) {
			problems.cpu_limit = 'Use a number greater than 0, or leave this blank.';
		}
		return problems;
	});

	function problem(field: string): string | undefined {
		return localProblems[field] ?? apiError?.field(field);
	}

	const maySave = $derived(
		changed.every((field) =>
			field === 'mem_limit_mb' || field === 'cpu_limit' ? canEditLimits : canEdit
		)
	);
	const ready = $derived(
		maySave && changed.length > 0 && Object.keys(localProblems).length === 0 && !saving
	);

	/** A new password locks every player out until they are told it, so it is the one field here
	 * that asks twice (F5). */
	function submit() {
		if (changed.includes('password')) confirming = true;
		else void save();
	}

	async function save() {
		saving = true;
		failure = null;
		const body: PatchInstance = {};
		if (changed.includes('name')) body.name = panelName.trim();
		if (changed.includes('server_name')) body.server_name = serverName.trim();
		if (changed.includes('password')) body.password = password;
		if (changed.includes('public')) body.public = isPublic;
		if (changed.includes('status_published')) body.status_published = statusPublished;
		if (changed.includes('status_notice')) body.status_notice = statusNotice.trim();
		if (changed.includes('status_connect_info')) {
			body.status_connect_info = statusConnectInfo.trim();
		}
		if (changed.includes('status_show_join')) body.status_show_join = statusShowJoin;
		if (changed.includes('status_show_modpack')) body.status_show_modpack = statusShowModpack;
		if (changed.includes('join_host')) body.join_host = joinHost.trim();
		if (changed.includes('crossplay')) body.crossplay = crossplay;
		if (changed.includes('preset')) body.preset = preset;
		if (changed.includes('game_backups')) body.game_backups = gameBackups;
		if (changed.includes('modifiers')) body.modifiers = setModifiers;
		if (changed.includes('mem_limit_mb') && memLimitMB !== undefined) {
			body.mem_limit_mb = memLimitMB;
		}
		if (changed.includes('cpu_limit')) body.cpu_limit = cpuLimit ?? null;
		try {
			adopt(await instances.patch(id, body));
			// The header and the server switcher read the name from the list.
			if (body.name !== undefined) void instanceList.load();
		} catch (err) {
			failure = err;
			// After the rejected fields have rendered, not before.
			void tick().then(() => focusFirstInvalid());
		} finally {
			saving = false;
		}
	}

	$effect(() => {
		if (!deleteOpen) deleteData = false;
	});

	/** Deletes the server, keeping its worlds and backups on disk unless asked not to, and returns
	 * to the server list. */
	async function remove() {
		failure = null;
		try {
			await instances.remove(id, !deleteData);
			await goto(resolve('/'));
		} catch (err) {
			failure = err;
		}
	}
</script>

<div class="grid gap-6">
	<PageHeader title="Server settings" level={2}>
		Names, connections, the status page, gameplay and resource limits.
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

		{#if !canEdit && !canEditLimits}
			<p class="text-sm text-muted-foreground" data-testid="settings-blocked">
				You can see these settings but not change them.
			</p>
		{/if}

		<div class="grid gap-6">
			<div class="grid items-start gap-6 lg:grid-cols-2">
				<div class="grid gap-6">
					<Card.Root>
						<Card.Header>
							<Card.Title>Server identity</Card.Title>
							<Card.Description
								>The names this server goes by and the password players use to join.</Card.Description
							>
						</Card.Header>
						<Card.Content class="grid gap-4">
							<Field
								id="name"
								label="Panel name"
								hint="What this server is called in the panel."
								error={problem('name')}
							>
								{#snippet children(field)}
									<Input id="name" bind:value={panelName} disabled={!canEdit} {...field} />
								{/snippet}
							</Field>

							<Field
								id="server_name"
								label="Server name"
								hint="What players see in the server browser."
								error={problem('server_name')}
							>
								{#snippet children(field)}
									<Input id="server_name" bind:value={serverName} disabled={!canEdit} {...field} />
								{/snippet}
							</Field>

							<!--
					Shown read-only rather than omitted (Q48): `-world` names the save file basename, so
					renaming it moves the `.db`/`.fwl` pair and needs a job rather than a column write
					(`03 §1.3`, `03 §4.1`, ADR-077).
				-->
							<div class="grid gap-2">
								<Label for="world_name">World name</Label>
								<div class="relative">
									<Input id="world_name" value={instance.world_name} readonly disabled />
									<Lock
										class="pointer-events-none absolute top-1/2 right-3 size-4 -translate-y-1/2 text-muted-foreground"
									/>
								</div>
								<p class="text-sm text-muted-foreground">
									The name of the save file on disk. It cannot be changed here.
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

					<Card.Root>
						<Card.Header>
							<Card.Title>Connections</Card.Title>
							<Card.Description>How players find and join this server.</Card.Description>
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
										bind:value={joinHost}
										disabled={!canEdit}
										autocomplete="off"
										spellcheck="false"
										{...field}
									/>
								{/snippet}
							</Field>

							<div class="flex items-center justify-between gap-4">
								<div class="grid gap-1">
									<Label for="public">List publicly</Label>
									<p class="text-sm text-muted-foreground">
										Show this server in the community browser.
									</p>
								</div>
								<Switch id="public" disabled={!canEdit} bind:checked={isPublic} />
							</div>

							<div class="flex items-center justify-between gap-4">
								<div class="grid gap-1">
									<Label for="crossplay">Crossplay</Label>
									<p class="text-sm text-muted-foreground">
										Lets players on other platforms find and join this server.
									</p>
								</div>
								<Switch id="crossplay" disabled={!canEdit} bind:checked={crossplay} />
							</div>

							<!--
					`03 §1.4` rule 5, with the list from the daemon so the panel cannot quietly stop
					warning (Q6). The join code is rendered above, not here.
				-->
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
										Turning this off and restarting undoes it. The server is rebuilt on the next
										start either way, and keeps the identity it was given when it was created.
									</p>
								</div>
							{/if}
						</Card.Content>
					</Card.Root>
				</div>
				<div class="grid gap-6">
					<Card.Root>
						<Card.Header>
							<Card.Title>Public status page</Card.Title>
							<Card.Description>
								A page anyone with the link can open without signing in. It shows this server's
								name, whether it is up or under maintenance, how many players are on it, and the
								text below.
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
											rel="noreferrer">{statusURL}</a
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

								<div class="flex items-center justify-between gap-4">
									<div class="grid gap-1">
										<Label for="status_show_modpack">Show the profile code</Label>
										<p class="text-sm text-muted-foreground">
											Adds the last profile code created for this server, while its mods still match
											it. Anyone with the link sees it.
										</p>
									</div>
									<Switch
										id="status_show_modpack"
										disabled={!canEdit}
										bind:checked={statusShowModpack}
									/>
								</div>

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

					<Card.Root>
						<Card.Header>
							<Card.Title>Gameplay</Card.Title>
							<Card.Description>
								World preset and individual modifiers for combat, raids, and other game rules.
							</Card.Description>
						</Card.Header>
						<Card.Content class="grid gap-4">
							<!--
					What a changed preset does to an existing world is unmeasured (Q49, E8); `03 §1.3.1`
					measured only which names the parser accepts. The screen claims nothing either way.
				-->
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
									<!--
							The list was built by feeding candidates to the real parser, which confirms what
							it is given and cannot enumerate the rest (`03 §1.3.1`).
						-->
									<p class="text-sm text-muted-foreground">
										The game may accept other presets too.
									</p>
								{/if}
								{#if problem('preset')}<p class="text-sm text-destructive">
										{problem('preset')}
									</p>{/if}
							</div>

							<Field
								id="game_backups"
								label="Game backups kept"
								hint="How many rolling saves the game keeps beside the world. They are separate from the panel's backups; load one from Backups → Worlds on disk. Applies on the next start."
								error={problem('game_backups')}
							>
								{#snippet children(field)}
									<Input
										id="game_backups"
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

							{#if options}
								{@const count = Object.keys(setModifiers).length}
								<details class="rounded-lg border">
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

					<Card.Root>
						<Card.Header>
							<Card.Title>Resource limits</Card.Title>
							<Card.Description>
								The panel uses these limits when it builds the container on the next start. Saving
								does not change the running container.
							</Card.Description>
						</Card.Header>
						<Card.Content class="grid gap-4 sm:grid-cols-2" data-testid="limit-controls">
							<Field
								id="mem_limit_mb"
								label="Memory limit (MB)"
								hint={minMemory !== undefined
									? `At least ${minMemory} MB. Use generous headroom: exhausting the limit can interrupt a save.`
									: 'Use generous headroom: exhausting the limit can interrupt a save.'}
								error={problem('mem_limit_mb')}
							>
								{#snippet children(field)}
									<Input
										id="mem_limit_mb"
										type="number"
										min={minMemory}
										step="256"
										disabled={!canEditLimits}
										bind:value={memLimitMB}
										{...field}
									/>
								{/snippet}
							</Field>

							<Field
								id="cpu_limit"
								label="CPU limit (cores)"
								hint="Leave blank for no CPU quota. A tight quota can hurt a simulation that depends heavily on one core."
								error={problem('cpu_limit')}
							>
								{#snippet children(field)}
									<Input
										id="cpu_limit"
										type="number"
										min="0.01"
										step="0.25"
										placeholder="No quota"
										disabled={!canEditLimits}
										bind:value={cpuLimit}
										{...field}
									/>
								{/snippet}
							</Field>

							{#if !canEditLimits}
								<p class="text-xs text-muted-foreground sm:col-span-2">
									You can see these limits but not change them.
								</p>
							{/if}
						</Card.Content>
					</Card.Root>
				</div>
			</div>

			{#if (canEdit || canEditLimits) && (changed.length > 0 || saving)}
				<SaveBar
					busy={saving}
					disabled={!ready}
					ondiscard={() => instance && adopt(instance)}
					onsave={submit}
				>
					{changed.length}
					{changed.length === 1 ? 'setting' : 'settings'} changed. The server picks
					{changed.length === 1 ? 'it' : 'them'} up on its next start.
				</SaveBar>
			{/if}
		</div>

		{#if canClone || canExportManifest || canDelete}
			<Card.Root>
				<Card.Header>
					<Card.Title>Manage server</Card.Title>
					<Card.Description
						>These take effect at once, apart from the settings above.</Card.Description
					>
				</Card.Header>
				<Card.Content class="grid divide-y">
					{#if canClone}
						<div class="flex flex-wrap items-center justify-between gap-3 pb-4">
							<div class="grid gap-1">
								<p class="text-sm font-medium">Clone</p>
								<p class="text-sm text-muted-foreground">
									{instance.state === 'stopped' || instance.state === 'running'
										? 'Make a new server with a copy of this one: its world, mods and settings.'
										: 'Wait for this server to stop or start before cloning it.'}
								</p>
							</div>
							<Button
								variant="outline"
								size="sm"
								disabled={instance.state !== 'stopped' && instance.state !== 'running'}
								href={resolve('/instances/[id]/clone', { id })}
							>
								<Copy />
								Clone
							</Button>
						</div>
					{/if}

					{#if canExportManifest}
						<div class="grid gap-4 py-4 first:pt-0">
							<div class="flex flex-wrap items-center justify-between gap-3">
								<div class="grid gap-1">
									<p class="text-sm font-medium">Share as a template</p>
									<p class="text-sm text-muted-foreground">
										The template file holds the launch settings, the mods at their installed
										versions and, whole, every config file changed in this panel. It carries no
										password and no world, but a mod's config can hold a key or a webhook — read it
										before you share it.
									</p>
								</div>
								<Button variant="outline" size="sm" disabled={exporting} onclick={downloadManifest}>
									<Download />
									{exporting ? 'Preparing…' : 'Download template file'}
								</Button>
							</div>
							<ConfigLeftOut {id} />
							<div class="grid gap-2">
								<p class="text-sm text-muted-foreground">
									A template code is a short text to paste under New from template on another panel.
									It holds the enabled mods and the settings changed in this panel in the .cfg files
									at the top of the config folder. Other config files go only in the template file.
								</p>
								<Button
									variant="outline"
									size="sm"
									class="justify-self-start"
									disabled={coding}
									onclick={createCode}
								>
									{coding
										? 'Preparing…'
										: template
											? 'Refresh template code'
											: 'Create template code'}
								</Button>
								{#if template}
									<Textarea
										readonly
										rows={4}
										aria-label="Template code"
										class="font-mono text-xs break-all md:text-xs"
										onfocus={(e) => e.currentTarget.select()}
										value={template.code}
									></Textarea>
									<div class="flex flex-wrap items-center gap-3">
										<CopyButton value={template.code} label="Copy code" size="sm" />
										<span class="text-sm text-muted-foreground">{codeSummary(template)}</span>
									</div>
									{#if flaggedFiles.length > 0}
										<p class={['flex items-start gap-2 text-sm', warningText]} role="alert">
											<TriangleAlert class="mt-0.5 size-4 shrink-0" />
											<span>
												{flaggedFiles.map((c) => c.file).join(', ')}
												{flaggedFiles.length === 1 ? 'carries' : 'carry'} settings that look like a webhook,
												a token or a key. Anyone with this code can read them. Leave the file out below
												unless the code stays with people you trust.
											</span>
										</p>
									{/if}
									{#if template.configs.length > 0}
										<ul class="grid gap-2">
											{#each template.configs as config (config.file)}
												<li class="grid gap-1 rounded-md border p-3">
													<div class="flex items-center justify-between gap-3">
														<Label for="include-{config.file}" class="font-mono text-xs">
															{config.file}
														</Label>
														<div class="flex items-center gap-2">
															<span class="text-xs text-muted-foreground">Include</span>
															<Switch
																id="include-{config.file}"
																checked={!config.excluded}
																disabled={coding}
																onCheckedChange={(on) => includeConfig(config.file, on)}
															/>
														</div>
													</div>
													{#if config.settings.some((s) => s.secret)}
														<div class="flex items-center justify-between gap-3">
															<Label
																for="secrets-{config.file}"
																class="text-xs font-normal text-muted-foreground"
															>
																Include secret settings
															</Label>
															<Switch
																id="secrets-{config.file}"
																checked={config.secrets_included}
																disabled={coding || config.excluded}
																onCheckedChange={(on) => includeSecrets(config.file, on)}
															/>
														</div>
													{/if}
													<ul class="grid gap-0.5 text-xs">
														{#each config.settings as setting (setting.key)}
															<li class="flex min-w-0 gap-2">
																<span class="shrink-0 font-mono">{setting.key}</span>
																<span class="truncate text-muted-foreground" title={setting.value}>
																	= {setting.value}
																</span>
																{#if !carried(config, setting)}
																	<span class="shrink-0 text-muted-foreground">left out</span>
																{:else if setting.secret || setting.suspicious}
																	<span class={['shrink-0', warningText]}> looks secret </span>
																{/if}
															</li>
														{/each}
													</ul>
												</li>
											{/each}
										</ul>
									{/if}
								{/if}
							</div>
						</div>
					{/if}

					{#if canDelete}
						<div class="flex flex-wrap items-center justify-between gap-3 pt-4 first:pt-0">
							<div class="grid gap-1">
								<p class="text-sm font-medium">Delete this server</p>
								<p class="text-sm text-muted-foreground">
									Removes the container and this server's settings. Its worlds can stay on disk.
								</p>
							</div>
							<Button
								variant="destructive"
								size="sm"
								disabled={isTransient(instance.state)}
								onclick={() => (deleteOpen = true)}
							>
								<Trash2 />
								Delete server
							</Button>
						</div>
					{/if}
				</Card.Content>
			</Card.Root>

			<DestructiveConfirm
				bind:open={deleteOpen}
				name={instance.name}
				title="Delete {instance.name}?"
				confirmLabel="Delete server"
				description={deleteData
					? "The container, this server's settings, its worlds and its backup archives are removed for good. Copies on a remote backup destination are not touched."
					: "The container and this server's settings are removed. Its worlds and backup archives stay on disk, listed under Cache, Deleted servers, where you can delete them later. Another server can import a world from these archives under Backups, Import from a backup."}
				onconfirm={remove}
			>
				<div class="flex items-center gap-3">
					<Switch id="delete-data" bind:checked={deleteData} />
					<Label for="delete-data">Also delete its worlds and backup archives</Label>
				</div>
			</DestructiveConfirm>
		{/if}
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
