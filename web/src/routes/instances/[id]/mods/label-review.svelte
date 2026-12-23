<script lang="ts">
	import {
		mods,
		sideLabel,
		type InstalledMod,
		type LabelResult,
		type ModLabel,
		type ModSide
	} from '#lib/api/mods.js';
	import { explainModError } from '#lib/mod-catalogue.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import Problem from '#lib/components/problem.svelte';

	/** Lets the administrator accept the labels suggested for unlabelled mods, then says which
	 * other mods got a label from it. onlabelled runs after the labels are written. */
	let { instanceId, onlabelled }: { instanceId: string; onlabelled: () => void } = $props();

	const groups: { side: ModSide; meaning: string }[] = [
		{ side: 'client_required', meaning: 'Players must have these to join.' },
		{ side: 'client_optional', meaning: 'Players may want these. The server works without them.' },
		{ side: 'server_only', meaning: 'Players do not need these.' }
	];

	let open = $state(false);
	/** The suggestions under review, fixed when the dialog opens. */
	let suggestions = $state.raw<ModLabel[]>([]);
	let left = $state.raw<string[]>([]);
	let saving = $state(false);
	let failure = $state<unknown>(null);
	let result = $state<LabelResult | null>(null);

	const ticked = $derived(suggestions.filter((s) => !left.includes(s.full_name)));
	const reason = $derived(explainModError(failure));
	/** The skipped mods whose label no other mod raised either. */
	const unchanged = $derived(
		result?.skipped.filter((name) => !result?.raised.some((r) => r.full_name === name)) ?? []
	);

	/** Opens the review of what is suggested for installed, with every suggestion ticked. */
	export function review(installed: readonly InstalledMod[]) {
		suggestions = installed.flatMap((m) =>
			m.suggested_side ? [{ full_name: m.full_name, side: m.suggested_side }] : []
		);
		left = [];
		failure = null;
		result = null;
		open = true;
	}

	function toggle(name: string, on: boolean) {
		left = on ? left.filter((n) => n !== name) : [...left, name];
	}

	/** Writes the ticked labels. The dialog stays open only when there is more to tell. */
	async function accept() {
		saving = true;
		failure = null;
		try {
			const answer = await mods.label(instanceId, ticked);
			if (answer.raised.length > 0 || answer.skipped.length > 0) result = answer;
			else open = false;
			onlabelled();
		} catch (err) {
			failure = err;
		} finally {
			saving = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content>
		{#if result}
			<Dialog.Header>
				<Dialog.Title>Labels saved</Dialog.Title>
				<Dialog.Description>
					{result.raised.length > 0
						? 'These mods got a new label too, because a mod you labelled needs them.'
						: 'Some mods kept the label they had.'}
				</Dialog.Description>
			</Dialog.Header>
			{#if result.raised.length > 0}
				<ul class="grid max-h-56 gap-2 overflow-y-auto text-sm">
					{#each result.raised as mod (mod.full_name)}
						<li class="flex flex-wrap items-baseline gap-x-2">
							<span class="font-medium wrap-anywhere">{mod.full_name}</span>
							<span class="text-muted-foreground">{sideLabel(mod.side)}</span>
						</li>
					{/each}
				</ul>
			{/if}
			{#if unchanged.length > 0}
				<p class="text-sm text-muted-foreground">
					Not changed: {unchanged.join(', ')}. They were labelled or removed meanwhile.
				</p>
			{/if}
			<Dialog.Footer>
				<Button onclick={() => (open = false)}>Close</Button>
			</Dialog.Footer>
		{:else}
			<Dialog.Header>
				<Dialog.Title>Review suggested labels</Dialog.Title>
				<Dialog.Description>
					These come from the tags each author chose, so untick any that look wrong. A label also
					reaches the mods that mod needs.
				</Dialog.Description>
			</Dialog.Header>
			<div class="-m-1 grid max-h-80 gap-4 overflow-y-auto p-1">
				{#each groups as group (group.side)}
					{@const listed = suggestions.filter((s) => s.side === group.side)}
					{#if listed.length > 0}
						<div role="group" aria-labelledby="labels-{group.side}" class="grid gap-2 text-sm">
							<div>
								<h3 id="labels-{group.side}" class="font-medium">{sideLabel(group.side)}</h3>
								<p class="text-muted-foreground">{group.meaning}</p>
							</div>
							{#each listed as mod (mod.full_name)}
								<div class="flex items-center gap-2">
									<input
										id="label-{mod.full_name}"
										type="checkbox"
										class="size-4 shrink-0 accent-primary"
										checked={!left.includes(mod.full_name)}
										disabled={saving}
										onchange={(e) => toggle(mod.full_name, e.currentTarget.checked)}
									/>
									<Label for="label-{mod.full_name}" class="font-normal wrap-anywhere"
										>{mod.full_name}</Label
									>
								</div>
							{/each}
						</div>
					{/if}
				{/each}
			</div>
			<Problem error={failure} />
			{#if reason}
				<p class="text-sm text-muted-foreground">{reason}</p>
			{/if}
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
				<Button disabled={saving || ticked.length === 0} onclick={() => void accept()}>
					{saving
						? 'Saving…'
						: `Accept ${ticked.length} ${ticked.length === 1 ? 'label' : 'labels'}`}
				</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
