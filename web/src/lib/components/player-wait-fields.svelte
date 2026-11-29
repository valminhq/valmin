<script lang="ts">
	import { untrack } from 'svelte';
	import { instances } from '#lib/api/instances.js';
	import { deferral, deferralChoices, maxWaitSeconds } from '#lib/api/schedules.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';

	let {
		instanceId,
		open,
		canReadStats,
		enabled = $bindable(false),
		seconds = $bindable('300')
	}: {
		instanceId: string;
		/** Whether the dialog holding the fields is open; each opening reads the player count. */
		open: boolean;
		/** Whether the viewer may read the server's stats, which carry its player count. */
		canReadStats: boolean;
		/** Whether to warn the players and wait for them to leave. */
		enabled?: boolean;
		/** The longest wait, in seconds, as the select holds it. */
		seconds?: string;
	} = $props();

	// Five minutes, as the Discord commands default to, then the schedule form's choices that a
	// sequence's wait allows.
	const choices = [300, ...deferralChoices.filter((s) => s <= maxWaitSeconds)];
	const uid = $props.id();

	let players = $state<number | null>(null);
	// Set once the viewer flips the switch, so a late player count does not undo their choice.
	let touched = false;

	// The wait is offered on when someone is playing, read fresh each time the dialog opens. Only
	// opening re-runs it: the server's row is replaced on every state message.
	$effect(() => {
		if (!open) return;
		let current = true;
		players = null;
		enabled = false;
		touched = false;
		const [id, may] = untrack(() => [instanceId, canReadStats] as const);
		if (!may) return;
		instances
			.stats(id)
			.then((reading) => {
				if (!current) return;
				players = reading.players;
				if (!touched) enabled = (reading.players ?? 0) > 0;
			})
			.catch(() => undefined);
		return () => {
			current = false;
		};
	});
</script>

<!--
	The choice to warn a running server's players and wait for them to leave before it goes down,
	worded as the schedule form words its own wait. A sequence's wait treats an unknown player
	count as players being connected, so it says so when the count is unknown.
-->
<div class="grid gap-3">
	<div class="flex items-center justify-between gap-4">
		<Label for="{uid}-wait">Wait until no players are connected</Label>
		<Switch id="{uid}-wait" bind:checked={enabled} onCheckedChange={() => (touched = true)} />
	</div>
	{#if enabled}
		<div class="grid gap-2">
			<Label for="{uid}-wait-max">Wait at most</Label>
			<Select.Root type="single" bind:value={seconds}>
				<Select.Trigger id="{uid}-wait-max" class="w-full"
					>{deferral(Number(seconds))}</Select.Trigger
				>
				<Select.Content>
					{#each choices as choice (choice)}
						<Select.Item value={String(choice)}>{deferral(choice)}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
		<p class="text-sm text-muted-foreground">
			With the RCON mod installed, players are warned in chat first.
			{#if players === null}
				The player count is unknown right now, so it waits the whole time.
			{/if}
		</p>
	{/if}
</div>
