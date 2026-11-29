<script module lang="ts">
	import { validKeepCount } from '#lib/api/instances.js';
	import { validClockTime } from '#lib/api/schedules.js';

	/** Whether the card's values can be sent: a whole time and a retention count the daemon
	 * takes. The page holds its submit until they are. */
	export function autoBackupReady(atTime: string, keep: number | null): boolean {
		return validClockTime(atTime) && validKeepCount(keep);
	}
</script>

<script lang="ts">
	import { keepCountError } from '#lib/api/instances.js';
	import { viewerZone } from '#lib/api/schedules.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Separator } from '#lib/components/ui/separator/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import Field from '#lib/components/field.svelte';

	/**
	 * The backups a new server starts with: a daily backup schedule, how many consistent backups
	 * to keep, and a backup on every restart and automatic stop. The page creating the server
	 * sends these; `error` is the daemon's answer on the keep count.
	 */
	let {
		on = $bindable(),
		atTime = $bindable(),
		keep = $bindable(),
		onRestart = $bindable(),
		error
	}: {
		on: boolean;
		atTime: string;
		keep: number | null;
		onRestart: boolean;
		error?: string;
	} = $props();

	const keepError = $derived(validKeepCount(keep) ? error : keepCountError);
	const timeError = $derived(validClockTime(atTime) ? undefined : 'Enter a time.');
</script>

<Card.Root>
	<Card.Header>
		<Card.Title>Backups</Card.Title>
		<Card.Description>
			Back up this server on a schedule, so a world that breaks can be brought back.
		</Card.Description>
	</Card.Header>
	<Card.Content class="grid gap-4">
		<div class="flex items-center justify-between gap-4">
			<div class="grid gap-1">
				<Label for="auto-backup">Back up automatically</Label>
				<p class="text-sm text-muted-foreground">
					Every day, once nobody is playing. Change the schedule later under Maintenance, and the
					rest under Settings.
				</p>
			</div>
			<Switch id="auto-backup" bind:checked={on} />
		</div>
		{#if on}
			<div class="grid gap-4 sm:grid-cols-[minmax(8rem,max-content)_14rem]">
				<Field id="auto-backup-time" label="Time" hint={`In ${viewerZone()}.`} error={timeError}>
					{#snippet children(field)}
						<Input id="auto-backup-time" type="time" step="60" bind:value={atTime} {...field} />
					{/snippet}
				</Field>
				<Field
					id="auto-backup-keep"
					label="Consistent backups to keep"
					hint="0 keeps every backup."
					error={keepError}
				>
					{#snippet children(field)}
						<Input
							id="auto-backup-keep"
							type="number"
							min="0"
							step="1"
							bind:value={keep}
							{...field}
						/>
					{/snippet}
				</Field>
			</div>

			<Separator />

			<div class="flex items-center justify-between gap-4">
				<div class="grid gap-1">
					<Label for="auto-backup-on-restart">Back up on restarts and automatic stops</Label>
					<p class="text-sm text-muted-foreground">
						Restarts, scheduled stops and auto-stops wait for the backup to finish. Large worlds can
						add several minutes. A stop you make by hand does not back up.
					</p>
				</div>
				<Switch id="auto-backup-on-restart" bind:checked={onRestart} />
			</div>
		{/if}
	</Card.Content>
</Card.Root>
