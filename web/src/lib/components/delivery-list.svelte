<script lang="ts">
	import type {
		AlertRule,
		Delivery,
		DeliveryFilter,
		DeliveryStatus,
		NotificationsApi,
		Webhook
	} from '#lib/api/notifications.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { GAME_EVENTS } from '#lib/game-events.js';
	import { eventOf } from '#lib/notification-events.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import Problem from '#lib/components/problem.svelte';
	import * as Table from '#lib/components/ui/table/index.js';
	import X from '@lucide/svelte/icons/x';

	/** The scope's delivery history, newest first, filtered by channel, status or the rule that
	 * sent it. `serverName`, when given, labels each delivery with its server. Call `reload`
	 * after a change that sends something. */
	let {
		api,
		channels,
		serverName,
		rule = $bindable(null)
	}: {
		api: NotificationsApi;
		channels: Webhook[];
		serverName?: (id: string) => string;
		rule?: AlertRule | null;
	} = $props();

	const ANY = 'any';
	const STATUSES: DeliveryStatus[] = ['pending', 'delivered', 'failed'];
	const STATUS_LABEL: Record<DeliveryStatus, string> = {
		pending: 'Pending',
		delivered: 'Delivered',
		failed: 'Failed'
	};
	// What each event kind reads as; an unknown kind falls back to its words.
	const EVENT_LABEL: Record<string, string> = {
		test: 'Test notification',
		instance_down: 'Server stopped unexpectedly',
		update_available: 'Server update available',
		backup_failed: 'Backup failed',
		alert_opened: 'Alert raised',
		alert_resolved: 'Alert cleared',
		instance_auto_stopped: 'Server stopped: no players',
		power_cut_soon: 'Power cut soon',
		sign_ins_blocked: 'Sign-ins blocked',
		server_started: 'Server started',
		server_stopped: 'Server stopped',
		game_updated: 'Server updated',
		update_test_finished: 'Update test finished',
		...Object.fromEntries(GAME_EVENTS.map((e) => [e.kind, e.headline]))
	};

	let deliveries = $state.raw<Delivery[]>([]);
	let cursor = $state<string | null>(null);
	let loading = $state(true);
	let loadingMore = $state(false);
	let failure = $state<unknown>(null);
	let channel = $state(ANY);
	let status = $state(ANY);

	const filter = $derived<DeliveryFilter>({
		webhook_id: channel === ANY ? undefined : channel,
		status: STATUSES.find((s) => s === status),
		rule_id: rule?.id ?? undefined
	});
	const filtered = $derived(Object.values(filter).some(Boolean));
	const named = (id: string) => channels.find((c) => c.id === id)?.name ?? 'a deleted channel';
	const label = (kind: string) => EVENT_LABEL[kind] ?? kind.replaceAll('_', ' ');

	// Re-runs whenever a filter changes, which also discards the old list's cursor.
	$effect(() => {
		void load(filter);
	});

	/** Loads the first page again, for the filters as they are. */
	export function reload() {
		void load(filter);
	}

	// A response is applied only if no newer load has started since its request left. Starting
	// one aborts the previous request, so a slow older answer cannot overwrite newer filters.
	let generation = 0;
	let controller = new AbortController();

	async function load(f: DeliveryFilter) {
		const mine = ++generation;
		controller.abort();
		controller = new AbortController();
		deliveries = [];
		cursor = null;
		loading = true;
		loadingMore = false;
		failure = null;
		try {
			const page = await api.webhooks.deliveries(f, undefined, controller.signal);
			if (mine !== generation) return;
			deliveries = page.items;
			cursor = page.next_cursor;
		} catch (err) {
			if (mine === generation) failure = err;
		} finally {
			if (mine === generation) loading = false;
		}
	}

	async function loadMore() {
		if (!cursor || loadingMore) return;
		const mine = generation;
		loadingMore = true;
		try {
			const page = await api.webhooks.deliveries(filter, cursor, controller.signal);
			if (mine !== generation) return;
			deliveries = [...deliveries, ...page.items];
			cursor = page.next_cursor;
		} catch (err) {
			if (mine === generation) failure = err;
		} finally {
			if (mine === generation) loadingMore = false;
		}
	}
</script>

<div class="grid gap-4">
	<div class="flex flex-wrap gap-3">
		<div class="grid gap-2">
			<Label for="delivery-destination">Channel</Label>
			<Select.Root type="single" bind:value={channel}>
				<Select.Trigger id="delivery-destination" class="w-52">
					<span class="truncate">{channel === ANY ? 'Every channel' : named(channel)}</span>
				</Select.Trigger>
				<Select.Content>
					<Select.Item value={ANY}>Every channel</Select.Item>
					{#each channels as c (c.id)}
						<Select.Item value={c.id}>{c.name}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
		<div class="grid gap-2">
			<Label for="delivery-status">Status</Label>
			<Select.Root type="single" bind:value={status}>
				<Select.Trigger id="delivery-status" class="w-40">
					{filter.status ? STATUS_LABEL[filter.status] : 'Any status'}
				</Select.Trigger>
				<Select.Content>
					<Select.Item value={ANY}>Any status</Select.Item>
					{#each STATUSES as s (s)}
						<Select.Item value={s}>{STATUS_LABEL[s]}</Select.Item>
					{/each}
				</Select.Content>
			</Select.Root>
		</div>
	</div>

	{#if rule}
		<div
			class="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/40 p-3"
			data-testid="delivery-rule-filter"
		>
			<p class="flex-1 text-sm">
				Only messages sent by the {eventOf(rule.condition_kind).label} rule. Messages sent before the
				panel began recording their rule are not listed.
			</p>
			<Button variant="ghost" size="sm" onclick={() => (rule = null)}>
				<X /> Clear rule filter
			</Button>
		</div>
	{/if}

	<Problem error={failure} />

	{#if deliveries.length > 0}
		<Table.Root>
			<Table.Header>
				<Table.Row>
					<Table.Head>Event</Table.Head>
					<Table.Head>Channel</Table.Head>
					{#if serverName}<Table.Head>Server</Table.Head>{/if}
					<Table.Head>Status</Table.Head>
					<Table.Head class="text-right">Attempts</Table.Head>
					<Table.Head>When</Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each deliveries as d (d.id)}
					<Table.Row data-testid="delivery-{d.id}">
						<Table.Cell class="font-medium">{label(d.event_kind)}</Table.Cell>
						<Table.Cell>{named(d.webhook_id)}</Table.Cell>
						{#if serverName}
							<Table.Cell>{d.instance_id ? serverName(d.instance_id) : ''}</Table.Cell>
						{/if}
						<Table.Cell>
							<Badge
								variant={d.status === 'delivered'
									? 'outline'
									: d.status === 'failed'
										? 'destructive'
										: 'secondary'}
							>
								{STATUS_LABEL[d.status] ?? d.status}
							</Badge>
						</Table.Cell>
						<Table.Cell class="text-right tabular-nums">{d.attempts}</Table.Cell>
						<Table.Cell class="text-xs whitespace-nowrap text-muted-foreground">
							<span class="block">created {formatInstant(d.created_at)}</span>
							{#if d.updated_at !== d.created_at}
								<span class="block">updated {formatInstant(d.updated_at)}</span>
							{/if}
						</Table.Cell>
					</Table.Row>
					{#if d.status === 'failed' && d.last_error}
						<Table.Detail colspan={serverName ? 6 : 5}>
							<p class="text-xs text-destructive">{d.last_error}</p>
						</Table.Detail>
					{/if}
				{/each}
			</Table.Body>
		</Table.Root>
	{:else if !loading && !failure}
		<p class="text-sm text-muted-foreground">
			{filtered ? 'No deliveries match these filters.' : 'Nothing has been sent yet.'}
		</p>
	{/if}

	{#if loading || loadingMore}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else if cursor}
		<Button variant="outline" class="justify-self-start" onclick={loadMore}>Load more</Button>
	{/if}
</div>
