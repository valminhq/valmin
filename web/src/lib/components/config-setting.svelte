<script lang="ts">
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
	import History from '@lucide/svelte/icons/history';
	import { widgets, type ConfigSetting, type ConfigValue } from '#lib/api/configs.js';

	/**
	 * One setting, rendered as the control the daemon chose.
	 *
	 * The branch below is on `widget` alone, after `secret`, which the daemon sets when it withheld
	 * the value; nothing here reads `type` or a value's shape to decide what to draw. An unknown
	 * widget name falls through to text, so a newer daemon can add one without a setting
	 * disappearing from the form.
	 */
	let {
		setting,
		field,
		value = $bindable(),
		reference,
		changed = false,
		disabled = false,
		problem = ''
	}: {
		setting: ConfigSetting;
		/** `Section.Key`, and the label's target. A key is unique within its section but not
		 * across the file, so the key alone would give two controls one id. */
		field: string;
		value: ConfigValue;
		/** What this setting held in the version being compared against. Undefined when nothing is
		 * being compared, and for a setting that version did not have. */
		reference?: ConfigValue;
		changed?: boolean;
		disabled?: boolean;
		problem?: string;
	} = $props();

	const id = $derived(`setting-${field}`);
	const fieldAttributes = $derived({
		'aria-invalid': problem ? true : undefined,
		'aria-describedby':
			[setting.description ? `${id}-help` : '', problem ? `${id}-error` : '']
				.filter(Boolean)
				.join(' ') || undefined
	});
	const number = $derived(typeof value === 'number' ? value : Number(value));
	const range = $derived(setting.range);
	const step = $derived(setting.step > 0 ? setting.step : 'any');

	/** A default is only known when the file declared metadata for the setting; otherwise the
	 * daemon sends an empty string, which does not mean the default is empty. */
	const hasDefault = $derived(setting.type !== '');
	const atDefault = $derived(String(value) === String(setting.default));

	/** Compared against the file rather than the pending edit, so a row the edit has already put
	 * back still shows that the versions differ. */
	const moved = $derived(
		!setting.secret && reference !== undefined && String(reference) !== String(setting.current)
	);

	/** A multi-value setting is one string holding several options (`03 §9`), split for the
	 * checkboxes and rejoined in the daemon's option order so the line is stable. */
	const chosen = $derived(
		String(value)
			.split(',')
			.map((part) => part.trim())
			.filter(Boolean)
	);

	function toggleOption(option: string, on: boolean) {
		value = (setting.options ?? [])
			.filter((o) => (o === option ? on : chosen.includes(o)))
			.join(', ');
	}

	function takeNumber(event: Event) {
		const entered = (event.currentTarget as HTMLInputElement).valueAsNumber;
		if (!Number.isNaN(entered)) value = entered;
	}
</script>

<div
	class="grid gap-2 border-l-2 py-4 pl-4 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-start sm:gap-6 {changed
		? 'border-l-primary'
		: 'border-l-transparent'}"
>
	<div class="grid gap-1">
		<Label id={`${id}-label`} for={id} class="font-mono text-sm">{setting.key}</Label>
		{#if setting.description}
			<p id={`${id}-help`} class="max-w-prose text-sm whitespace-pre-line text-muted-foreground">
				{setting.description}
			</p>
		{/if}
		{#if problem}
			<p id={`${id}-error`} class="text-sm text-destructive">{problem}</p>
		{/if}
	</div>

	<div class="grid justify-items-start gap-1 sm:w-64 sm:justify-items-end">
		{#if setting.secret}
			<!-- The daemon withheld the value; there is nothing to show, reset or compare. -->
			<span {id} class="text-sm text-muted-foreground">Hidden</span>
		{:else if setting.widget === widgets.toggle}
			<Switch
				{...fieldAttributes}
				{id}
				checked={value === true}
				onCheckedChange={(on) => (value = on)}
				{disabled}
			/>
		{:else if setting.widget === widgets.slider && range}
			<div class="flex w-full items-center gap-3">
				<input
					{...fieldAttributes}
					{id}
					type="range"
					class="h-1.5 w-full min-w-0 accent-primary disabled:opacity-50"
					min={range.min}
					max={range.max}
					{step}
					value={number}
					oninput={takeNumber}
					{disabled}
				/>
				<span class="w-16 shrink-0 text-right text-sm tabular-nums">{number}</span>
			</div>
			<span class="text-xs text-muted-foreground tabular-nums">
				{range.min} to {range.max}
			</span>
		{:else if setting.widget === widgets.number}
			<Input
				{...fieldAttributes}
				{id}
				type="number"
				class="sm:w-40"
				{step}
				value={number}
				oninput={takeNumber}
				{disabled}
			/>
		{:else if setting.widget === widgets.select && setting.options}
			<Select.Root type="single" value={String(value)} onValueChange={(v) => (value = v)}>
				<Select.Trigger {...fieldAttributes} {id} class="sm:w-64" {disabled}
					>{String(value)}</Select.Trigger
				>
				<Select.Content>
					{#each setting.options as option (option)}
						<Select.Item value={option}>{option}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		{:else if setting.widget === widgets.multiSelect && setting.options}
			<div
				{id}
				role="group"
				aria-labelledby={`${id}-label`}
				class="grid gap-1.5 sm:justify-items-start"
			>
				{#each setting.options as option (option)}
					<Label class="gap-2 font-normal">
						<input
							{...fieldAttributes}
							type="checkbox"
							class="size-4 accent-primary"
							checked={chosen.includes(option)}
							onchange={(e) => toggleOption(option, e.currentTarget.checked)}
							{disabled}
						/>
						{option}
					</Label>
				{/each}
			</div>
		{:else}
			<Input
				{...fieldAttributes}
				{id}
				class="font-mono sm:w-64"
				bind:value={value as string}
				{disabled}
			/>
		{/if}

		{#if hasDefault && !atDefault && !disabled && !setting.secret}
			<button
				type="button"
				class="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
				onclick={() => (value = setting.default)}
			>
				<RotateCcw class="size-3" />
				Reset to default: {String(setting.default) || 'empty'}
			</button>
		{/if}

		<!-- Offered as a button like the default is. Which version "was" refers to is named by the
		     comparison control above the form. -->
		{#if moved && !disabled}
			<button
				type="button"
				title="Load the compared value into this field"
				class="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
				onclick={() => (value = reference as ConfigValue)}
			>
				<History class="size-3" />
				Was {String(reference) || 'empty'}
			</button>
		{:else if moved}
			<span class="inline-flex items-center gap-1 text-xs text-muted-foreground">
				<History class="size-3" />
				Was {String(reference) || 'empty'}
			</span>
		{/if}
	</div>
</div>
