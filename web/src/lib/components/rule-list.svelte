<script lang="ts">
	import type { AlertRule, Webhook } from '#lib/api/notifications.js';
	import { eventOf } from '#lib/notification-events.js';
	import { ruleDetails } from '#lib/rule-draft.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import Copy from '@lucide/svelte/icons/copy';
	import History from '@lucide/svelte/icons/history';
	import Pencil from '@lucide/svelte/icons/pencil';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	/** Alert rules as rows: the event, where it posts, its settings in brief, and its actions. A row
	 * without the change handlers is read-only. `channels` names the webhooks the rules post to,
	 * and `ondelete` runs once the deletion is confirmed. */
	let {
		rules,
		channels,
		busy = false,
		ontoggle,
		onedit,
		onduplicate,
		ondelete,
		ondeliveries
	}: {
		rules: AlertRule[];
		channels: Webhook[];
		busy?: boolean;
		ontoggle?: (rule: AlertRule, enabled: boolean) => void;
		onedit?: (rule: AlertRule) => void;
		onduplicate?: (rule: AlertRule) => void;
		ondelete?: (rule: AlertRule) => void;
		ondeliveries?: (rule: AlertRule) => void;
	} = $props();

	let deleting = $state<AlertRule | null>(null);
	let deleteOpen = $state(false);

	const channelNames = (r: AlertRule) =>
		r.webhook_ids.map((id) => channels.find((c) => c.id === id)?.name ?? 'a deleted channel');
</script>

<ul class="divide-y rounded-lg border">
	{#each rules as r (r.id)}
		{@const e = eventOf(r.condition_kind)}
		{@const names = channelNames(r)}
		<li class="flex flex-wrap items-start gap-3 p-3" data-testid="rule-{r.id}">
			{#if ontoggle}
				<Switch
					class="mt-0.5"
					checked={r.enabled}
					disabled={busy}
					onCheckedChange={(on) => ontoggle(r, on)}
					aria-label="Send {e.label}"
				/>
			{/if}
			<div class="grid min-w-0 flex-1 gap-0.5">
				<div class="flex flex-wrap items-center gap-2">
					<span class="text-sm font-medium">{e.label}</span>
					{#if !r.enabled}<Badge variant="secondary">paused</Badge>{/if}
				</div>
				<p class="text-sm text-muted-foreground">
					{names.length > 0 ? `→ ${names.join(', ')}` : 'Posts nowhere yet'}
					{#each ruleDetails(r) as detail (detail)}<span> · {detail}</span>{/each}
				</p>
				{#if r.params.template}
					<p class="truncate font-mono text-xs text-muted-foreground">
						{r.params.template.split('\n')[0]}
					</p>
				{/if}
			</div>
			<div class="flex flex-wrap items-center gap-1">
				{#if ondeliveries}
					<Button
						variant="ghost"
						size="icon-sm"
						aria-label="Deliveries of the {e.label} rule"
						title="Deliveries"
						onclick={() => ondeliveries(r)}
					>
						<History />
					</Button>
				{/if}
				{#if onduplicate}
					<Button
						variant="ghost"
						size="icon-sm"
						disabled={busy}
						title="Duplicate"
						onclick={() => onduplicate(r)}
					>
						<Copy /><span class="sr-only">Duplicate the {e.label} rule</span>
					</Button>
				{/if}
				{#if onedit}
					<Button
						variant="ghost"
						size="icon-sm"
						disabled={busy}
						title="Edit"
						onclick={() => onedit(r)}
					>
						<Pencil /><span class="sr-only">Edit the {e.label} rule</span>
					</Button>
				{/if}
				{#if ondelete}
					<Button
						variant="ghost"
						size="icon-sm"
						class="hover:text-destructive focus-visible:text-destructive"
						disabled={busy}
						title="Delete"
						onclick={() => {
							deleting = r;
							deleteOpen = true;
						}}
					>
						<Trash2 /><span class="sr-only">Delete the {e.label} rule</span>
					</Button>
				{/if}
			</div>
		</li>
	{/each}
</ul>

<DestructiveConfirm
	bind:open={deleteOpen}
	title="Delete this rule?"
	description="{deleting
		? eventOf(deleting.condition_kind).label
		: 'Its'} messages stop. Its channels are kept."
	confirmLabel="Delete rule"
	onconfirm={() => deleting && ondelete?.(deleting)}
/>
