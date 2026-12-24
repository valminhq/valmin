<script lang="ts">
	import {
		actions,
		instances,
		worldTooNewRefusal,
		type Instance,
		type WorldTooNew
	} from '#lib/api/instances.js';
	import { cancelJob, getJob, isTerminal, jobError, watchJob } from '#lib/api/jobs.js';
	import { deferral } from '#lib/api/schedules.js';
	import { Button, type ButtonVariant } from '#lib/components/ui/button/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import StartAnywayDialog from '#lib/components/start-anyway-dialog.svelte';
	import PlayerWaitFields from '#lib/components/player-wait-fields.svelte';
	import { followWait, playerWaits } from '#lib/state/player-waits.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import Play from '@lucide/svelte/icons/play';
	import Square from '@lucide/svelte/icons/square';
	import RotateCw from '@lucide/svelte/icons/rotate-cw';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';

	let {
		instance,
		allowed,
		owes = false,
		only,
		startVariant = 'default',
		onfailure
	}: {
		instance: Instance;
		allowed: string[];
		/** The server's setup has steps left to run, which holds Start. */
		owes?: boolean;
		/** Offer Restart alone, for a notice that asks for one. */
		only?: 'restart';
		/** How Start is drawn: outline where something else on the page is the main action. */
		startVariant?: ButtonVariant;
		/** Told each request's error, and null when a new request starts. */
		onfailure: (error: unknown) => void;
	} = $props();

	let busy = $state(false);
	let asking = $state<'stop' | 'restart'>('stop');
	let confirmOpen = $state(false);
	let waitOn = $state(false);
	let waitSeconds = $state('300');

	/** Why the last start was refused, when the game cannot read the server's world. */
	let refusal = $state.raw<WorldTooNew | null>(null);
	let anywayOpen = $state(false);

	/** The job backing the world up before it starts the server, until it ends. */
	let backingUp = $state<string | null>(null);

	const running = $derived(instance.state === 'running');
	const canStart = $derived(
		!only && instance.state === 'stopped' && allowed.includes(actions.start)
	);
	const canStop = $derived(!only && running && allowed.includes(actions.stop));
	const canRestart = $derived(running && allowed.includes(actions.restart));
	const waiting = $derived(running ? playerWaits[instance.id] : undefined);
	const verb = $derived(asking === 'stop' ? 'stops' : 'restarts');

	async function run(action: () => Promise<unknown>) {
		busy = true;
		onfailure(null);
		try {
			await action();
		} catch (err) {
			onfailure(err);
		} finally {
			busy = false;
		}
	}

	/** Starts the server, or explains why its game cannot read its world and what to do instead. */
	function start() {
		void run(async () => {
			try {
				await instances.start(instance.id);
			} catch (err) {
				refusal = worldTooNewRefusal(err);
				if (!refusal) throw err;
				anywayOpen = true;
			}
		});
	}

	/** Starts the server on a world its game cannot read, backing the world up first when asked to. */
	function startAnyway(backUpFirst: boolean) {
		void run(async () => {
			const job = await instances.startAnyway(instance.id, backUpFirst);
			if (backUpFirst) backingUp = job.job_id;
		});
	}

	// The backup leaves the server's state alone, so only its job says that it runs or has failed.
	$effect(() => {
		const jobId = backingUp;
		if (!jobId) return;
		let live = true;
		const release = watchJob(socket, jobId, (seen) => {
			if (!isTerminal(seen.status)) return;
			// A live event carries no error; the job's row does.
			void getJob(jobId)
				.catch(() => seen)
				.then((job) => {
					if (!live) return;
					live = false;
					backingUp = null;
					if (job.status === 'failed') {
						onfailure(jobError(job, 'The backup or the start after it failed.'));
					}
				});
		});
		return () => {
			live = false;
			release();
		};
	});

	function ask(what: 'stop' | 'restart') {
		asking = what;
		confirmOpen = true;
	}

	/** Cancels the wait; the job's own end clears it from every control. */
	function cancelWait() {
		const jobId = waiting;
		if (jobId) void run(() => cancelJob(jobId));
	}

	function confirmed() {
		confirmOpen = false;
		const { id } = instance;
		const wait = waitOn ? { wait_minutes: Number(waitSeconds) / 60 } : undefined;
		void run(async () => {
			const job = await (asking === 'stop'
				? instances.stop(id, wait)
				: instances.restart(id, wait));
			if (wait) followWait(id, job.job_id, onfailure);
		});
	}
</script>

<!--
	Start, Stop and Restart for one server: only the ones its state and the viewer's
	permissions allow, and nothing at all when there are none. Stop and Restart ask first,
	because both disconnect whoever is playing, and can wait for the players to leave. While
	they wait, the wait and its Cancel take the place of Stop and Restart. A backup that runs
	before a start takes the place of Start.
-->
{#if waiting}
	<div
		role="group"
		aria-label="Controls for {instance.name}"
		class="flex flex-wrap items-center gap-2"
	>
		<p class="inline-flex items-center gap-1.5 text-sm text-muted-foreground" role="status">
			<LoaderCircle class="size-4 motion-safe:animate-spin" aria-hidden="true" />
			Waiting for players to leave…
		</p>
		{#if allowed.includes(actions.stop)}
			<Button variant="outline" size="sm" disabled={busy} onclick={cancelWait}>Cancel</Button>
		{/if}
	</div>
{:else if backingUp && instance.state === 'stopped'}
	<p class="inline-flex items-center gap-1.5 text-sm text-muted-foreground" role="status">
		<LoaderCircle class="size-4 motion-safe:animate-spin" aria-hidden="true" />
		Backing up, then starting…
	</p>
{:else if canStart || canStop || canRestart}
	<div
		role="group"
		aria-label="Controls for {instance.name}"
		class="flex flex-wrap items-center gap-2"
	>
		{#if canStart}
			<Button variant={startVariant} size="sm" disabled={busy || owes} onclick={start}>
				<Play /> Start
			</Button>
		{/if}
		{#if canStop}
			<Button variant="outline" size="sm" disabled={busy} onclick={() => ask('stop')}>
				<Square /> Stop
			</Button>
		{/if}
		{#if canRestart}
			<Button variant="outline" size="sm" disabled={busy} onclick={() => ask('restart')}>
				<RotateCw /> Restart
			</Button>
		{/if}
	</div>
	<DestructiveConfirm
		bind:open={confirmOpen}
		title={asking === 'stop' ? `Stop ${instance.name}?` : `Restart ${instance.name}?`}
		description={waitOn
			? `The server ${verb} once every player has left, or after ${deferral(Number(waitSeconds))} at the latest.`
			: `Connected players are disconnected while the server saves the world and ${verb}.`}
		confirmLabel={asking === 'stop' ? 'Stop' : 'Restart'}
		onconfirm={confirmed}
	>
		<PlayerWaitFields
			instanceId={instance.id}
			open={confirmOpen}
			canReadStats={allowed.includes(actions.statsRead)}
			bind:enabled={waitOn}
			bind:seconds={waitSeconds}
		/>
	</DestructiveConfirm>
{/if}

{#if refusal}
	<StartAnywayDialog
		bind:open={anywayOpen}
		{instance}
		{refusal}
		canForce={allowed.includes(actions.gameUpdate)}
		canRestore={allowed.includes(actions.backupsRestore)}
		canUpdate={allowed.includes(actions.gameUpdate)}
		onstart={({ backUpFirst }) => startAnyway(backUpFirst)}
	/>
{/if}
