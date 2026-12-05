<script lang="ts">
	import { deferral, deferralChoices } from '#lib/api/schedules.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import SwitchRow from '#lib/components/switch-row.svelte';

	/** Whether a schedule's run waits for its players to leave, for how long, and what an unknown
	 * player count counts as. maxSeconds is the longest wait offered. */
	let {
		waitForEmpty = $bindable(),
		maxDeferral = $bindable(),
		unknownPlayers = $bindable(),
		maxSeconds
	}: {
		waitForEmpty: boolean;
		maxDeferral: string;
		unknownPlayers: 'wait' | 'run';
		maxSeconds: number;
	} = $props();
</script>

<SwitchRow
	id="schedule-wait"
	label="Wait until no players are connected"
	bind:checked={waitForEmpty}
/>
{#if waitForEmpty}
	<div class="grid gap-4 sm:grid-cols-2">
		<div class="grid gap-2">
			<Label for="schedule-max-deferral">Wait at most</Label>
			<Select.Root type="single" bind:value={maxDeferral}>
				<Select.Trigger id="schedule-max-deferral" class="w-full">
					{deferral(Number(maxDeferral))}
				</Select.Trigger>
				<Select.Content>
					{#each deferralChoices.filter((s) => s <= maxSeconds) as seconds (seconds)}
						<Select.Item value={String(seconds)}>{deferral(seconds)}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
		<div class="grid gap-2">
			<Label for="schedule-unknown">If the player count is unknown</Label>
			<Select.Root type="single" bind:value={unknownPlayers}>
				<Select.Trigger id="schedule-unknown" class="w-full">
					{unknownPlayers === 'wait'
						? 'Wait, as if players are connected'
						: 'Run, as if the server is empty'}
				</Select.Trigger>
				<Select.Content>
					<Select.Item value="wait">Wait, as if players are connected</Select.Item>
					<Select.Item value="run">Run, as if the server is empty</Select.Item>
				</Select.Content>
			</Select.Root>
		</div>
	</div>
	<p class="text-sm text-muted-foreground">
		Valmin reads the player count from the server log. It can be unknown for up to 10 minutes after
		the server starts. With the RCON mod installed, players are warned in chat when the run starts
		waiting and 5 minutes before the latest time.
	</p>
{/if}
