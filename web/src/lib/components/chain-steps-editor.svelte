<script lang="ts">
	import {
		chainSteps,
		checkableConditions,
		maxChainSteps,
		maxWaitSeconds,
		waitableConditions,
		type ChainStepType,
		type OnlyIfCondition
	} from '#lib/api/schedules.js';
	import { onlyIfChoices, typesFor, type StepDraft } from '#lib/schedule-form.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import Plus from '@lucide/svelte/icons/plus';

	/** A sequence's steps as being written, in order, each with its own fields and Only if
	 * conditions. offeredSteps are the step types the viewer may add; addStep appends one. */
	let {
		draft = $bindable(),
		offeredSteps,
		addStep
	}: {
		draft: StepDraft[];
		offeredSteps: readonly { type: ChainStepType; label: string }[];
		addStep: () => void;
	} = $props();

	function moveStep(i: number, by: -1 | 1) {
		const j = i + by;
		if (j < 0 || j >= draft.length) return;
		[draft[i], draft[j]] = [draft[j], draft[i]];
	}

	function toggleOnlyIf(d: StepDraft, value: OnlyIfCondition, on: boolean) {
		d.onlyIf = on ? [...d.onlyIf, value] : d.onlyIf.filter((v) => v !== value);
	}
</script>

<div class="grid gap-2" data-testid="chain-editor">
	<Label>Steps, in order</Label>
	{#each draft as d, i (d.id)}
		{@const choices = onlyIfChoices(draft, i)}
		<!-- Number, the step's own fields, and a fixed icon group, so every row's controls
		     line up whatever the step asks for. -->
		<div class="grid grid-cols-[1.25rem_minmax(0,1fr)_auto] items-start gap-2">
			<span class="pt-2 text-sm text-muted-foreground">{i + 1}.</span>
			<div class="grid min-w-0 gap-2">
				<div class="flex min-w-0 flex-wrap items-center gap-2">
					<Select.Root type="single" bind:value={d.type}>
						<Select.Trigger class="w-56 max-w-full" aria-label="Step {i + 1} type">
							{chainSteps.find((c) => c.type === d.type)?.label}
						</Select.Trigger>
						<Select.Content>
							{#each typesFor(offeredSteps, draft, i) as option (option.type)}
								<Select.Item value={option.type}>{option.label}</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
					{#if d.type === 'command'}
						<Input
							bind:value={d.command}
							class="min-w-48 flex-1 font-mono"
							autocomplete="off"
							placeholder="say Restarting in 5 minutes"
							aria-label="Step {i + 1} command"
						/>
					{:else if d.type === 'wait'}
						<Input
							inputmode="numeric"
							autocomplete="off"
							bind:value={d.seconds}
							class="w-28"
							aria-label="Step {i + 1} seconds (1 to {maxWaitSeconds})"
						/>
						<span class="text-sm text-muted-foreground">seconds</span>
					{:else if d.type === 'wait_for'}
						<Select.Root type="single" bind:value={d.condition}>
							<Select.Trigger class="w-48" aria-label="Step {i + 1} condition">
								{waitableConditions.find((c) => c.value === d.condition)?.waitLabel}
							</Select.Trigger>
							<Select.Content>
								{#each waitableConditions as option (option.value)}
									<Select.Item value={option.value}>{option.waitLabel}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
						<span class="text-sm text-muted-foreground">for at most</span>
						<Input
							inputmode="numeric"
							autocomplete="off"
							bind:value={d.seconds}
							class="w-28"
							aria-label="Step {i + 1} longest wait in seconds (1 to {maxWaitSeconds})"
						/>
						<span class="text-sm text-muted-foreground">seconds</span>
					{:else if d.type === 'test_update'}
						<Label class="gap-2 font-normal">
							<input
								type="checkbox"
								class="size-4 accent-primary"
								aria-describedby="step-{d.id}-mods-help"
								bind:checked={d.updateMods}
							/>
							Also update mods
						</Label>
					{/if}
				</div>
				{#if d.type === 'test_update'}
					<p id="step-{d.id}-mods-help" class="text-sm text-muted-foreground">
						Pending mod updates are tested on the copy with the game and applied with it. Locked
						mods and skipped versions are left out.
					</p>
				{/if}
				<div
					class="flex flex-wrap items-center gap-x-4 gap-y-1"
					role="group"
					aria-label="Step {i + 1} only if"
				>
					<span class="text-sm text-muted-foreground">Only if</span>
					{#each checkableConditions.filter( (c) => choices.offered.includes(c.value) ) as c (c.value)}
						{@const locked = choices.locked === c.value}
						<Label
							class="gap-2 font-normal"
							title={locked ? 'A game update after a test step runs only if it passed' : undefined}
						>
							<input
								type="checkbox"
								class="size-4 accent-primary"
								checked={locked || d.onlyIf.includes(c.value)}
								disabled={locked}
								onchange={(event) => toggleOnlyIf(d, c.value, event.currentTarget.checked)}
							/>
							{c.onlyIfLabel}
						</Label>
					{/each}
				</div>
			</div>
			<div class="flex items-center">
				<Button variant="ghost" size="sm" disabled={i === 0} onclick={() => moveStep(i, -1)}>
					<ArrowUp />
					<span class="sr-only">Move step {i + 1} up</span>
				</Button>
				<Button
					variant="ghost"
					size="sm"
					disabled={i === draft.length - 1}
					onclick={() => moveStep(i, 1)}
				>
					<ArrowDown />
					<span class="sr-only">Move step {i + 1} down</span>
				</Button>
				<Button variant="ghost" size="sm" onclick={() => draft.splice(i, 1)}>
					<Trash2 />
					<span class="sr-only">Remove step {i + 1}</span>
				</Button>
			</div>
		</div>
	{/each}
	<Button
		size="sm"
		variant="outline"
		class="justify-self-start"
		disabled={draft.length >= maxChainSteps}
		onclick={addStep}
	>
		<Plus /> Add step
	</Button>
	<p class="text-sm text-muted-foreground">
		Steps run one after another and the sequence stops at the first that fails. A step with Only if
		conditions is skipped unless all of them hold. A command is skipped when the server is not
		running or has no RCON mod. Stopping a stopped server, or starting a running one, counts as
		done. A wait for the server ends when its condition holds or after its longest wait, whichever
		comes first, and the sequence goes on either way. Testing the update works on a copy and leaves
		the server as it is; a game update after it runs only if the test passed.
	</p>
</div>
