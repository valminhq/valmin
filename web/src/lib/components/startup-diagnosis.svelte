<script lang="ts">
	import { resolve } from '$app/paths';
	import {
		actions,
		instances,
		type Diagnosis,
		type Finding,
		type Instance,
		type StartChanges
	} from '#lib/api/instances.js';
	import type { SetupList } from '#lib/api/setups.js';
	import type { Job } from '#lib/api/types.js';
	import { latestCall } from '#lib/latest.js';
	import { session } from '#lib/state/session.svelte.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import DisableMod from '#lib/components/disable-mod.svelte';
	import StartChangesList from '#lib/components/start-changes.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import Info from '@lucide/svelte/icons/info';

	// Why a server's last start failed or left mods broken, what changed before it, and the ways
	// back: disabling the mod at fault, or undoing the changes.
	let {
		instance,
		versions = null,
		onchange
	}: {
		instance: Instance;
		/** The server's versions and its last rollback, null while they are not known. */
		versions?: SetupList | null;
		onchange?: () => void;
	} = $props();

	let findings = $state<Finding[]>([]);
	let changes = $state<StartChanges | null>(null);
	const first = $derived(findings.at(0));
	const others = $derived(findings.slice(1));

	// Derived so a replaced row with the same id and state does not refetch.
	const id = $derived(instance.id);
	const phase = $derived(instance.state);
	const canChangeMods = $derived(session.allowed(id).includes(actions.modsManage));
	/** Whether a change made here is running, which holds the explanation as it is. */
	let changing = $state(false);
	/** The version whose rollback is open. */
	let undoing = $state<string | null>(null);
	/** Whether an answer was left out because it had no place for the open rollback. */
	let outdated = $state(false);
	/** Whether a change made here has ended since the last answer, which then counts in any case. */
	let ended = false;
	const latest = latestCall();

	// Refetched on every state change, since a start that fails or recovers changes the answer.
	$effect(() => {
		void phase;
		void load(id);
	});
	$effect(() => {
		if (outdated && undoing === null) void load(id);
	});

	/** Whether read still offers the way back to the version setup. */
	function offers(read: Diagnosis | null, setup: string): boolean {
		const next = read?.changes;
		return next?.undo?.setup_id === setup && !next.changed_after;
	}

	/** Reads the diagnosis of server id, keeping only the newest reply, none while changing, and none that
	 * would take away an open rollback, unless a change made here is what it tells of. */
	async function load(id: string) {
		const current = latest();
		const read = await instances.diagnosis(id).catch(() => null);
		if (!current() || changing) return;
		const closes = undoing !== null && !offers(read, undoing);
		outdated = closes && !ended;
		if (outdated) return;
		if (closes) undoing = null;
		ended = false;
		// The page stays usable without an explanation.
		findings = read?.findings ?? [];
		changes = read?.changes ?? null;
	}

	/** Reads the diagnosis again after a change made here, and tells the page. */
	function changed(job?: Job) {
		// A cancelled rollback changed nothing, so its form stays open.
		if (job?.status !== 'cancelled') ended = true;
		void load(id);
		onchange?.();
	}

	const targets = {
		mods: { label: 'Open mods', route: '/instances/[id]/mods' },
		settings: { label: 'Server settings', route: '/instances/[id]/settings' }
	} as const;
</script>

<!-- One finding: what was observed, the log line it rests on, what to do, and where. -->
{#snippet explained(finding: Finding)}
	<Alert.Root variant={finding.severity === 'error' ? 'destructive' : 'default'}>
		{#if finding.severity === 'error'}<TriangleAlert />{:else}<Info />{/if}
		<Alert.Title>{finding.title}</Alert.Title>
		<Alert.Description class="grid justify-items-start gap-2">
			<span>{finding.detail}</span>
			{#if finding.evidence}
				<code
					class="w-full rounded bg-muted px-2 py-1 font-mono text-xs break-words text-foreground"
				>
					{finding.evidence}
				</code>
			{/if}
			<ol class="list-decimal pl-5">
				{#each finding.fixes as fix (fix)}
					<li>{fix}</li>
				{/each}
			</ol>
			{#if finding.related?.length}
				<details>
					<summary class="cursor-pointer">
						{finding.related.length} more skipped because of this
					</summary>
					<ul class="list-disc pl-5">
						{#each finding.related as name (name)}
							<li>{name}</li>
						{/each}
					</ul>
				</details>
			{/if}
			{#if finding.target || finding.mod}
				<div class="flex w-full flex-wrap items-center gap-2 text-foreground">
					{#if finding.mod && canChangeMods}
						<DisableMod
							{instance}
							fullName={finding.mod}
							bind:running={changing}
							onchange={changed}
						/>
					{/if}
					{#if finding.target}
						{@const target = targets[finding.target]}
						<Button variant="outline" size="sm" href={resolve(target.route, { id })}>
							{target.label}
						</Button>
					{/if}
				</div>
			{/if}
		</Alert.Description>
	</Alert.Root>
{/snippet}

<!-- The findings come most actionable first, so the first is open and the others fold. -->
{#if first}
	<section aria-label="Start problems" class="grid gap-2">
		{@render explained(first)}
		{#if others.length > 0}
			<details>
				<summary class="cursor-pointer text-sm text-muted-foreground">
					{others.length} more start {others.length === 1 ? 'problem' : 'problems'}
				</summary>
				<div class="mt-2 grid gap-2">
					{#each others as finding, i (i)}
						{@render explained(finding)}
					{/each}
				</div>
			</details>
		{/if}
		{#if changes}
			<StartChangesList
				{instance}
				{changes}
				{versions}
				bind:rolling={changing}
				bind:undoing
				onchange={changed}
			/>
		{/if}
	</section>
{/if}
