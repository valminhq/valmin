<script lang="ts">
	import type {
		AlertRule,
		CreateWebhook,
		NotificationsApi,
		Webhook
	} from '#lib/api/notifications.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { starterKinds } from '#lib/notification-events.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import Send from '@lucide/svelte/icons/send';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	/** The webhooks of one scope with their switches, and the form that adds one. `server` is the
	 * server whose own webhooks these are, absent for the shared ones; on a server, shared rows
	 * are listed read-only. `rules` are the rules that may post to them, so a row can say when
	 * none does. `onchange` runs after every change. */
	let {
		api,
		channels,
		rules,
		server,
		onchange
	}: {
		api: NotificationsApi;
		channels: Webhook[];
		rules: AlertRule[];
		server?: string;
		onchange: () => void;
	} = $props();

	let name = $state('');
	let kind = $state<CreateWebhook['kind']>('discord');
	let url = $state('');
	let saving = $state(false);
	let failure = $state<unknown>(null);
	let testJob = $state<string | null>(null);
	let deleting = $state<Webhook | null>(null);
	let deleteOpen = $state(false);

	const ready = $derived(name.trim() !== '' && url.trim() !== '' && !saving);
	const editable = (c: Webhook) => (c.instance_id ?? undefined) === server;
	/** Whether the channel being added gets the starter rules; ticked while this page has no
	 * channel of its own yet. */
	let usual = $derived(!channels.some(editable));
	const unrouted = (c: Webhook) => !rules.some((r) => r.enabled && r.webhook_ids.includes(c.id));

	async function act(call: () => Promise<unknown>) {
		saving = true;
		failure = null;
		try {
			await call();
			onchange();
		} catch (err) {
			failure = err;
		} finally {
			saving = false;
		}
	}

	/** Adds the channel, then, when asked, one starter rule of each kind posting to it. The page
	 * is re-read even when a rule fails, so the new channel and the rules made show at once. */
	const add = () =>
		act(async () => {
			const withRules = usual;
			const created = await api.webhooks.create({ name: name.trim(), kind, url: url.trim() });
			name = '';
			url = '';
			if (!withRules) return;
			try {
				for (const condition_kind of starterKinds(!server)) {
					await api.rules.create({ condition_kind, webhook_ids: [created.id] });
				}
			} catch (err) {
				onchange();
				throw err;
			}
		});
	const test = (c: Webhook) =>
		act(async () => {
			testJob = (await api.webhooks.test(c.id)).job_id;
		});
	const remove = () => {
		const target = deleting;
		if (target) void act(() => api.webhooks.remove(target.id));
	};
</script>

<div class="grid gap-4">
	<Problem error={failure} />

	{#if channels.length === 0}
		<p class="text-sm text-muted-foreground">
			No channels yet. Add one below, then send a test notification.
		</p>
	{:else}
		<div class="grid gap-2">
			{#each channels as c (c.id)}
				<div class="grid gap-3 rounded-lg border p-3" data-testid="channel-{c.id}">
					<div class="flex flex-wrap items-center gap-3">
						<div class="grid flex-1 gap-1">
							<div class="flex flex-wrap items-center gap-2">
								<span class="text-sm font-medium">{c.name}</span>
								<Badge variant="outline">{c.kind}</Badge>
								{#if server && c.instance_id === null}<Badge variant="secondary">shared</Badge>{/if}
								{#if !c.enabled}<Badge variant="secondary">paused</Badge>{/if}
							</div>
							{#if editable(c)}
								<p class="text-sm text-muted-foreground">
									added {formatInstant(c.created_at)}{#if unrouted(c)}<span>
											· No rule posts here yet</span
										>{/if}
								</p>
							{/if}
						</div>
						{#if editable(c)}
							<Button variant="outline" size="sm" disabled={saving} onclick={() => test(c)}>
								<Send /> Send test notification
							</Button>
							<Switch
								checked={c.enabled}
								disabled={saving}
								onCheckedChange={(enabled) => act(() => api.webhooks.update(c.id, { enabled }))}
								aria-label="Enable notifications for {c.name}"
							/>
							<Button
								variant="ghost"
								size="sm"
								disabled={saving}
								onclick={() => {
									deleting = c;
									deleteOpen = true;
								}}
							>
								<Trash2 />
								<span class="sr-only">Delete {c.name}</span>
							</Button>
						{/if}
					</div>
				</div>
			{/each}
		</div>
		{#if channels.some((c) => !editable(c))}
			<p class="text-sm text-muted-foreground">
				Every server can post to a shared channel. Shared channels are managed in Administration ›
				Notifications.
			</p>
		{/if}
	{/if}

	{#if testJob}
		<div class="rounded-lg border p-4">
			<JobProgress jobId={testJob} onfinish={onchange} />
		</div>
	{/if}

	<!-- With no channel yet the form is shown as it is; after that it folds behind one line. -->
	{#if channels.length === 0}
		<div class="border-t pt-4">{@render addForm()}</div>
	{:else}
		<details class="group border-t pt-4">
			<summary
				class="flex cursor-pointer list-none items-center gap-2 text-sm font-medium focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden"
			>
				<ChevronRight class="size-4 transition-transform group-open:rotate-90" aria-hidden="true" />
				Add a channel
			</summary>
			<div class="mt-3">{@render addForm()}</div>
		</details>
	{/if}
</div>

{#snippet addForm()}
	<div class="grid gap-3">
		<div class="grid gap-3 sm:grid-cols-[1fr_10rem]">
			<div class="grid gap-2">
				<Label for="webhook-name">Name</Label>
				<Input id="webhook-name" bind:value={name} placeholder="Friends’ Discord" />
			</div>
			<div class="grid gap-2">
				<Label for="webhook-kind">Receiver</Label>
				<Select.Root type="single" bind:value={kind}>
					<Select.Trigger id="webhook-kind">
						{kind === 'discord' ? 'Discord' : 'Generic JSON'}
					</Select.Trigger>
					<Select.Content>
						<Select.Item value="discord">Discord</Select.Item>
						<Select.Item value="generic">Generic JSON</Select.Item>
					</Select.Content>
				</Select.Root>
			</div>
		</div>
		<div class="grid gap-2">
			<Label for="webhook-url">URL</Label>
			<Input id="webhook-url" bind:value={url} placeholder="https://discord.com/api/webhooks/…" />
			<p class="text-sm text-muted-foreground">
				Must be an <code>https://</code> address on the public internet. Addresses on this machine or
				its network are refused, and the panel does not follow redirects.
			</p>
		</div>
		<div class="flex items-start gap-3">
			<Switch id="webhook-usual" bind:checked={usual} />
			<div class="grid gap-1">
				<Label for="webhook-usual">Post the usual alerts here</Label>
				<p class="text-sm text-muted-foreground">
					Adds rules for <strong>Stopped unexpectedly</strong> and
					<strong>Backup failed</strong>{#if !server}, and <strong>New game build</strong>{/if},
					posting to this channel.
				</p>
			</div>
		</div>
		<Button class="justify-self-start" disabled={!ready} onclick={add}>Add channel</Button>
	</div>
{/snippet}

<DestructiveConfirm
	bind:open={deleteOpen}
	name={deleting?.name ?? ''}
	title="Delete this channel?"
	description={`${deleting?.name ?? 'It'} stops receiving notifications, and the rules posting to it stop posting there. Its delivery history goes with it, and the URL cannot be recovered.`}
	confirmLabel="Delete channel"
	onconfirm={remove}
/>
