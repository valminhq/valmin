<script lang="ts">
	import {
		hourChoices,
		monthDays,
		ordinal,
		weekdayChoices,
		type CronForm,
		type Every
	} from '#lib/api/schedules.js';
	import type { ClockChange } from '#lib/format.js';
	import { clashNote } from '#lib/schedule-form.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { warningText } from '#lib/tone.js';

	/**
	 * When a schedule runs, from controls or as a cron expression. built is the expression the
	 * controls make and meaning what it says; clashes are the clock changes in runZone that fall
	 * on a run; editing words the hint for a schedule being edited.
	 */
	let {
		form = $bindable(),
		built,
		meaning,
		clashes,
		runZone,
		editing
	}: {
		form: CronForm;
		built: string;
		meaning: string;
		clashes: readonly ClockChange[];
		runZone: string;
		editing: boolean;
	} = $props();

	const everyLabels: Record<Every, string> = {
		hours: 'Every few hours',
		day: 'Every day',
		days: 'On days of the week',
		month: 'Every month',
		custom: 'Cron expression'
	};

	function toggleDay(value: string) {
		form.weekdays = form.weekdays.includes(value)
			? form.weekdays.filter((d) => d !== value)
			: [...form.weekdays, value];
	}
</script>

<div class="grid gap-2">
	<Label for="schedule-every">How often</Label>
	<div class="flex flex-wrap items-end gap-2">
		<Select.Root type="single" bind:value={form.every}>
			<Select.Trigger id="schedule-every" class="w-48">{everyLabels[form.every]}</Select.Trigger>
			<Select.Content>
				{#each Object.entries(everyLabels) as [value, text] (value)}
					<Select.Item {value}>{text}</Select.Item>
				{/each}
			</Select.Content>
		</Select.Root>

		{#if form.every === 'hours'}
			<Select.Root type="single" bind:value={form.everyHours}>
				<Select.Trigger class="w-32" aria-label="Hours between runs">
					{form.everyHours} hours
				</Select.Trigger>
				<Select.Content>
					{#each hourChoices as h (h)}
						<Select.Item value={h}>{h} hours</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
			<Input
				type="time"
				class="w-32"
				bind:value={form.startAt}
				aria-label="Starting at"
				step="60"
			/>
		{/if}

		{#if form.every === 'month'}
			<Select.Root type="single" bind:value={form.monthDay}>
				<Select.Trigger class="w-36" aria-label="Day of the month">
					on the {ordinal(Number(form.monthDay))}
				</Select.Trigger>
				<Select.Content>
					{#each monthDays as d (d)}
						<Select.Item value={d}>{ordinal(Number(d))}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		{/if}

		{#if form.every === 'day' || form.every === 'days' || form.every === 'month'}
			<!-- Native time input: a locale-correct picker with no library behind it. -->
			<Input type="time" class="w-32" bind:value={form.atTime} aria-label="Time of day" step="60" />
		{/if}
	</div>
	{#if form.every === 'days'}
		<div class="flex flex-wrap gap-1" role="group" aria-label="Days of the week">
			{#each weekdayChoices as d (d.value)}
				{@const on = form.weekdays.includes(d.value)}
				<Button
					size="sm"
					variant={on ? 'default' : 'outline'}
					aria-pressed={on}
					aria-label={d.label}
					onclick={() => toggleDay(d.value)}
				>
					{d.label.slice(0, 3)}
				</Button>
			{/each}
		</div>
	{/if}
</div>

{#if form.every === 'custom'}
	<div class="grid gap-2">
		<Label for="schedule-cron">Cron expression</Label>
		<!--
			The expression is the daemon's to validate: it answers an invalid one with the
			field and its own help text, so there is no second, weaker parser here.
		-->
		<Input
			id="schedule-cron"
			bind:value={form.custom}
			autocomplete="off"
			placeholder="0 4 * * *"
			class="font-mono"
		/>
		<p class="text-sm text-muted-foreground">
			Five fields: minute, hour, day of month, month, day of week. Shorthands such as
			<span class="font-mono">@daily</span> work too. Once {editing ? 'saved' : 'added'}, its next
			run shows in the schedule list.
		</p>
	</div>
{:else}
	<!-- The generated expression stays visible, so it can be read and written by hand. -->
	<p class="text-sm text-muted-foreground">
		{meaning} · <span class="font-mono">{built}</span>
	</p>
	{#if clashes.length > 0}
		<p class={['text-sm', warningText]} data-testid="clock-change">
			{runZone} changes its clocks at this time. {clashNote(clashes)} Choose another time to avoid it.
		</p>
	{/if}
{/if}
