<script lang="ts">
	import { stopsFirstFor } from '#lib/nav.js';
	import { resolve } from '$app/paths';
	import {
		actions,
		instances,
		stateSentence,
		type CommandCapabilities,
		type Instance,
		type WorldToolRequest
	} from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';

	let { instance, onchange }: { instance: Instance; onchange?: () => void } = $props();

	type Tool = WorldToolRequest['tool'];

	/** The catalogue search for a mod: its name without the author. */
	function install(fullName: string) {
		return { name: fullName, query: fullName.slice(fullName.indexOf('-') + 1) };
	}

	let caps = $state<CommandCapabilities | null>(null);
	let failure = $state<unknown>(null);
	let jobId = $state<string | null>(null);
	let jobRunning = $state(false);
	/** True from a confirmed start until the daemon answers, so the start cannot be sent twice. */
	let sending = $state(false);
	let minDistance = $state<number | null>(null);
	let operation = $state('');
	let pending = $state<{ request: WorldToolRequest; title: string; effect: string } | null>(null);
	let confirmOpen = $state(false);

	const canRun = $derived(session.allowed(instance.id).includes(actions.worldTools));

	$effect(() => {
		if (canRun) void load(instance.id);
	});

	async function load(id: string) {
		try {
			caps = await instances.capabilities(id);
			failure = null;
		} catch (err) {
			failure = err;
		}
	}

	/** Why a tool's actions cannot run, with the mod to install when that is the reason. */
	function blocked(tool: Tool): { text: string; install?: { name: string; query: string } } | null {
		if (!caps) return { text: 'Checking which mods this server has.' };
		if (!caps.world_tools[tool]) {
			const mod = caps.packages[tool];
			return { text: `Install ${mod} to use these actions.`, install: install(mod) };
		}
		if (caps.command_channel !== 'rcon') {
			return {
				text: `Install ${caps.packages.rcon}: Valmin sends the command over RCON.`,
				install: install(caps.packages.rcon)
			};
		}
		if (jobRunning || sending) return { text: 'A world tool is running. Wait for it to finish.' };
		if (instance.state !== 'stopped' && !stopsFirst) {
			const now = instance.state === 'running' ? '' : `${stateSentence(instance.state)} `;
			return {
				text: `${now}Stop the server first: Valmin backs up the world, starts the server, and runs the command.`
			};
		}
		return null;
	}

	/** A tool on a running server stops it first, for a member who may stop it. */
	const stopsFirst = $derived(stopsFirstFor(instance.state, session.allowed(instance.id)));
	/** Whether the open confirmation stops the server, fixed when it opens. */
	let confirmStops = $state(false);
	const upgradeBlocked = $derived(blocked('upgrade_world'));
	const freshBlocked = $derived(blocked('fresh_world'));
	const distanceValid = $derived(
		minDistance === null ||
			(Number.isInteger(minDistance) && minDistance >= 0 && minDistance <= 20000)
	);
	const operationValid = $derived(operation.trim() !== '');

	function ask(request: WorldToolRequest, title: string, effect: string) {
		pending = { request, title, effect };
		confirmStops = stopsFirst;
		confirmOpen = true;
	}

	async function confirm() {
		if (!pending || sending) return;
		const { request } = pending;
		confirmOpen = false;
		sending = true;
		failure = null;
		try {
			const job = await instances.runWorldTool(
				instance.id,
				confirmStops ? { ...request, stop: true } : request
			);
			jobId = job.job_id;
			jobRunning = true;
		} catch (err) {
			failure = err;
		} finally {
			sending = false;
		}
	}

	function finished() {
		jobRunning = false;
		onchange?.();
	}
</script>

{#snippet reason(why: ReturnType<typeof blocked>)}
	{#if why}
		<p class="text-sm text-muted-foreground">
			{why.text}
			{#if why.install}
				<a
					class="underline underline-offset-4"
					href={resolve(`/instances/[id]/mods?q=${encodeURIComponent(why.install.query)}`, {
						id: instance.id
					})}>Find it in mods</a
				>
			{/if}
		</p>
	{/if}
{/snippet}

{#if canRun}
	<Card.Root>
		<Card.Header>
			<Card.Title>World tools</Card.Title>
			<Card.Description>
				Mods that reset or upgrade parts of the world from inside the server. Each action backs up
				the world first, as a pre update backup, then starts the server and sends the mod's command.
				The server keeps running afterwards.
			</Card.Description>
		</Card.Header>
		<Card.Content class="grid gap-5">
			<section class="grid gap-3" aria-labelledby="upgrade-world">
				<h3 id="upgrade-world" class="text-sm font-semibold">Upgrade World</h3>
				{@render reason(upgradeBlocked)}
				{#if !upgradeBlocked?.install}
					<div class="grid gap-3">
						<div class="grid gap-2 rounded-lg bg-muted p-4">
							<p class="text-sm font-medium">Reset zones</p>
							<p class="text-sm text-muted-foreground">
								Removes everything in generated zones away from player bases, so they generate again
								when someone visits. Frees space and brings back resources.
							</p>
							<div class="grid gap-1">
								<Label for="uw-min">Only beyond this distance from the centre (m)</Label>
								<Input
									id="uw-min"
									type="number"
									min="0"
									max="20000"
									class="w-40"
									placeholder="Everywhere"
									bind:value={minDistance}
								/>
							</div>
							<Button
								size="sm"
								variant="destructive"
								class="justify-self-start"
								disabled={upgradeBlocked !== null || !distanceValid}
								onclick={() =>
									ask(
										{
											tool: 'upgrade_world',
											action: 'zones_reset',
											...(minDistance ? { min_distance_m: minDistance } : {})
										},
										'Reset zones',
										'Generated zones away from player bases are emptied and generate again when visited.'
									)}>Reset zones</Button
							>
						</div>
						<div class="grid gap-2 rounded-lg bg-muted p-4">
							<p class="text-sm font-medium">Content upgrade</p>
							<p class="text-sm text-muted-foreground">
								Adds content from a game update to areas that were already explored.
							</p>
							<div class="grid gap-1">
								<Label for="uw-op">Operation</Label>
								<Input id="uw-op" class="w-56" bind:value={operation} />
							</div>
							<Button
								size="sm"
								variant="outline"
								class="justify-self-start"
								disabled={upgradeBlocked !== null || !operationValid}
								onclick={() =>
									ask(
										{ tool: 'upgrade_world', action: 'upgrade', operation },
										`Run the ${operation} upgrade`,
										'Upgrade World adds or regenerates content in explored areas away from player bases.'
									)}>Upgrade</Button
							>
						</div>
						<div class="grid gap-2 rounded-lg bg-muted p-4">
							<p class="text-sm font-medium">World clean</p>
							<p class="text-sm text-muted-foreground">
								Removes objects and locations left by uninstalled mods, duplicates, and extra saved
								data.
							</p>
							<Button
								size="sm"
								variant="destructive"
								class="justify-self-start"
								disabled={upgradeBlocked !== null}
								onclick={() =>
									ask(
										{ tool: 'upgrade_world', action: 'world_clean' },
										'Clean the world',
										'Missing objects, missing locations and duplicate objects are removed from the world.'
									)}>Clean world</Button
							>
						</div>
					</div>
				{/if}
			</section>

			<section class="grid gap-3" aria-labelledby="fresh-world">
				<h3 id="fresh-world" class="text-sm font-semibold">FreshWorld</h3>
				{@render reason(freshBlocked)}
				{#if !freshBlocked?.install}
					<div class="grid gap-2 rounded-lg bg-muted p-4">
						<p class="text-sm font-medium">Run now</p>
						<p class="text-sm text-muted-foreground">
							Restores zones, resources and locations the way the mod's own settings describe,
							protecting player bases.
						</p>
						<Button
							size="sm"
							variant="destructive"
							class="justify-self-start"
							disabled={freshBlocked !== null}
							onclick={() =>
								ask(
									{ tool: 'fresh_world', action: 'run' },
									'Run FreshWorld',
									'FreshWorld restores the world using the settings in its own config file.'
								)}>Run FreshWorld</Button
						>
					</div>
				{/if}
			</section>

			<Problem error={failure} />

			{#if jobId}
				<div class="rounded-lg border p-4">
					<JobProgress
						{jobId}
						onfinish={finished}
						undo={session.allowed(instance.id).includes(actions.backupsRestore)}
					/>
				</div>
			{/if}
		</Card.Content>
	</Card.Root>

	<DestructiveConfirm
		bind:open={confirmOpen}
		title="{pending?.title ?? ''} on {instance.world_name}?"
		description="{pending?.effect ?? ''}{confirmStops
			? ' Connected players are disconnected while the server saves the world and stops.'
			: ''} Valmin backs up the world first, as a pre update backup, then starts the server and sends the command. The server keeps running afterwards."
		confirmLabel={pending?.title ?? 'Run'}
		onconfirm={confirm}
	/>
{/if}
