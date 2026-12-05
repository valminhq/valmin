<script lang="ts">
	import {
		deferral,
		describeExpression,
		describeSteps,
		kindLabel,
		type Schedule
	} from '#lib/api/schedules.js';
	import { inZone, sameZone } from '#lib/format.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Play from '@lucide/svelte/icons/play';

	/** One schedule in the list: what it runs and when, in the viewer's zone, with its actions.
	 * editable is whether the viewer may run it now or change it. */
	let {
		s,
		viewer,
		saving,
		editable,
		ontoggle,
		onrun,
		onedit,
		ondelete
	}: {
		s: Schedule;
		viewer: string;
		saving: boolean;
		editable: boolean;
		ontoggle: (on: boolean) => void;
		onrun: () => void;
		onedit: () => void;
		ondelete: () => void;
	} = $props();

	const words = $derived(describeExpression(s.cron));

	function when(iso: string | null): string {
		return iso ? inZone(iso, viewer) : 'never';
	}
</script>

<div class="flex flex-wrap items-start gap-3 py-3">
	<Switch
		class="mt-0.5"
		checked={s.enabled}
		disabled={saving}
		onCheckedChange={ontoggle}
		aria-label="Enable {kindLabel(s.kind)} schedule"
	/>
	<div class="grid min-w-0 flex-1 gap-1">
		<div class="flex flex-wrap items-center gap-2">
			<span class="text-sm font-medium">{kindLabel(s.kind)}</span>
			{#if s.enabled}
				<span class="text-sm">next {when(s.next_run_at)}</span>
			{/if}
			{#if !s.enabled}<Badge variant="secondary">paused</Badge>{/if}
			{#if s.deferred_since}<Badge>waiting for players</Badge>{/if}
		</div>
		{#if words}
			<p class="text-sm" data-testid="schedule-words">
				{words}{!sameZone(s.timezone, viewer) ? ` (${s.timezone})` : ''}
			</p>
		{/if}
		{#if s.steps}
			<p class="text-sm" data-testid="chain-steps">{describeSteps(s.steps)}</p>
		{/if}
		<!-- Times are in the viewer's zone; the cron is written in the schedule's own. -->
		<p class="text-sm text-muted-foreground">
			last {when(s.last_run_at)}
			{#if !words}· <span class="font-mono">{s.cron}</span>{sameZone(s.timezone, viewer)
					? ''
					: ` in ${s.timezone}`}{/if}
			{#if !sameZone(s.timezone, viewer)}· times shown in {viewer}{/if}
			{#if s.created_by_username}· set up by {s.created_by_username}{/if}
			{#if s.wait_for_empty}· waits up to {deferral(s.max_deferral_seconds)} for players to leave{/if}
			{#if s.apply}· applies the updates when every mod loads and nobody is on{/if}
			{#if s.update_mods}· also updates mods{/if}
			{#if s.wait_for_mod_release}· waits for a mod release{/if}
		</p>
		{#if s.deferred_since}
			<p class="text-sm">
				Waiting since {when(s.deferred_since)}. Runs when no players are connected, or at
				{when(s.deferred_until)}
				{viewer} at the latest.
			</p>
		{/if}
	</div>
	<div class="flex items-center gap-1">
		<!-- An action a schedule lacks keeps its place, so each one stays at one x. -->
		{#if editable && !s.deferred_since}
			<Button
				variant="ghost"
				size="icon-sm"
				disabled={saving}
				aria-label="Run now: {kindLabel(s.kind)}"
				title="Run now"
				onclick={onrun}
			>
				<Play />
			</Button>
		{:else}
			<span class="inline-block size-7" aria-hidden="true"></span>
		{/if}
		{#if editable}
			<Button
				variant="ghost"
				size="icon-sm"
				disabled={saving}
				aria-label="Edit the {kindLabel(s.kind)} schedule"
				title="Edit"
				onclick={onedit}
			>
				<Pencil />
			</Button>
		{:else}
			<span class="inline-block size-7" aria-hidden="true"></span>
		{/if}
		<Button
			variant="ghost"
			size="icon-sm"
			class="hover:text-destructive focus-visible:text-destructive"
			disabled={saving}
			aria-label="Delete the {kindLabel(s.kind)} schedule"
			title="Delete"
			onclick={ondelete}
		>
			<Trash2 />
		</Button>
	</div>
</div>
