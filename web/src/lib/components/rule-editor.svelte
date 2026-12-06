<script lang="ts">
	import type { AlertRule, NotificationsApi, RuleKind, Webhook } from '#lib/api/notifications.js';
	import { expand } from '#lib/message.js';
	import { doubledChannel } from '#lib/notification-channels.js';
	import { GROUPS, NOTIFY_EVENTS, TIMED, eventOf } from '#lib/notification-events.js';
	import {
		DEFAULT_CRASH_COUNT,
		DEFAULT_CRASH_WINDOW_MINUTES,
		DEFAULT_STALE_FACTOR,
		DEFAULT_STUCK_MINUTES,
		isCondition,
		isHostWide
	} from '#lib/notification-defaults.js';
	import {
		badCount,
		badFactor,
		badMinutes,
		badQuiet,
		blankDraft,
		fromRule,
		ruleBody,
		ruleProblem,
		type RuleDraft
	} from '#lib/rule-draft.js';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import DiscordPreview from '#lib/components/discord-preview.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import MessageStyleFields from '#lib/components/message-style-fields.svelte';
	import MessageTemplateField from '#lib/components/message-template-field.svelte';
	import Problem from '#lib/components/problem.svelte';
	import QuietHoursFields from '#lib/components/quiet-hours-fields.svelte';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import Send from '@lucide/svelte/icons/send';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/**
	 * Adds, edits and duplicates an alert rule in a dialog: first the event, then where it posts,
	 * what it says and when it stays quiet. Open it with `add`, `edit` or `duplicate`. `channels`
	 * are the webhooks a rule in this scope may post to, and `server` names the server in the
	 * preview, '' for a panel-wide rule.
	 */
	let {
		api,
		channels,
		server,
		hostWide = false,
		pluginMissing = false,
		onsaved
	}: {
		api: NotificationsApi;
		channels: Webhook[];
		server: string;
		/** Whether host-wide events, such as low disk, are offered. */
		hostWide?: boolean;
		/** Whether the server lacks the ValminEye plugin that game events come from. */
		pluginMissing?: boolean;
		onsaved: () => void;
	} = $props();

	const zones =
		typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : [];

	let open = $state(false);
	let editing = $state<AlertRule | null>(null);
	let draft = $state<RuleDraft>(blankDraft([]));
	let baseline = $state('');
	let saving = $state(false);
	let failure = $state<unknown>(null);
	let tests = $state<{ id: string; name: string; job: string }[]>([]);

	const event = $derived(draft.kind ? eventOf(draft.kind) : null);
	const offered = $derived(NOTIFY_EVENTS.filter((e) => hostWide || !isHostWide(e.kind)));
	const dirty = $derived(open && JSON.stringify(draft) !== baseline);
	const problem = $derived(event ? ruleProblem(draft, event) : '');
	const previewServer = $derived(event && isHostWide(event.kind) ? '' : server || 'Your server');
	/** Two chosen channels posting in the same Discord channel, which would get every message twice. */
	const doubled = $derived(doubledChannel(draft.channels, channels));

	unsaved(() => dirty);

	/** Opens the dialog on the event list, for a new rule. */
	export function add() {
		start(null, null);
	}

	/** Opens the dialog on rule's settings, to change it. */
	export function edit(rule: AlertRule) {
		start(rule, rule);
	}

	/** Opens the dialog on a copy of rule's settings, to save as a new rule. */
	export function duplicate(rule: AlertRule) {
		start(null, rule);
	}

	function start(target: AlertRule | null, source: AlertRule | null) {
		editing = target;
		draft = source ? fromRule(source) : blankDraft(channels);
		baseline = JSON.stringify(draft);
		failure = null;
		tests = [];
		open = true;
	}

	function choose(kind: RuleKind) {
		draft.kind = kind;
		draft.template = eventOf(kind).template;
	}

	async function save() {
		if (!event || problem) return;
		saving = true;
		failure = null;
		try {
			const body = ruleBody(draft, event);
			if (editing) await api.rules.update(editing.id, body);
			else await api.rules.create(body);
			open = false;
			onsaved();
		} catch (err) {
			failure = err;
		} finally {
			saving = false;
		}
	}

	/** True while a test is being sent, so it is not sent twice. */
	let testing = $state(false);

	/** Posts the message this rule would send, over the preview's sample values, to each chosen
	 * channel. A channel that refuses is reported without hiding the tests queued on the others. */
	async function sendTest() {
		if (!event || testing) return;
		const e = event;
		const params = ruleBody(draft, e).params ?? {};
		failure = null;
		testing = true;
		try {
			const results = await Promise.allSettled(
				draft.channels.map(async (id) => ({
					id,
					name: channels.find((c) => c.id === id)?.name ?? id,
					job: (
						await api.rules.test({
							condition_kind: e.kind,
							params,
							webhook_id: id,
							fields: e.sample
						})
					).job_id
				}))
			);
			tests = results.flatMap((r) => (r.status === 'fulfilled' ? [r.value] : []));
			const refused = results.find((r) => r.status === 'rejected');
			if (refused) failure = refused.reason;
		} finally {
			testing = false;
		}
	}

	const toggled = (list: string[], item: string, on: boolean) =>
		on ? [...list, item] : list.filter((other) => other !== item);
	// Unsaved changes survive a stray click outside the dialog or Escape; Cancel discards them.
	const keepOpen = (ev: Event) => {
		if (dirty) ev.preventDefault();
	};
</script>

<Dialog.Root bind:open>
	<Dialog.Content
		class="max-h-[90vh] overflow-y-auto sm:max-w-3xl"
		onInteractOutside={keepOpen}
		onEscapeKeydown={keepOpen}
	>
		{#if !event}
			<Dialog.Header>
				<Dialog.Title>Add rule</Dialog.Title>
				<Dialog.Description>Choose what should be posted.</Dialog.Description>
			</Dialog.Header>
			<div class="grid gap-5">
				{#each GROUPS as group (group.name)}
					{@const events = offered.filter((e) => e.group === group.name)}
					{#if events.length > 0}
						<section class="grid gap-2" aria-labelledby="pick-{group.name}">
							<div class="grid gap-0.5">
								<h3 id="pick-{group.name}" class="text-sm font-medium">{group.name}</h3>
								<p class="text-xs text-muted-foreground">
									{group.note}
									{#if group.game && pluginMissing}
										These need the ValminEye plugin on the server.
									{/if}
								</p>
							</div>
							<div class="grid gap-2 sm:grid-cols-2">
								{#each events as e (e.kind)}
									<button
										type="button"
										class="grid gap-0.5 rounded-lg border p-3 text-left hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
										data-testid="pick-{e.kind}"
										onclick={() => choose(e.kind)}
									>
										<span class="text-sm font-medium">{e.label}</span>
										<span class="text-xs text-muted-foreground">{e.when}</span>
									</button>
								{/each}
							</div>
						</section>
					{/if}
				{/each}
			</div>
		{:else}
			<Dialog.Header>
				<Dialog.Title>{editing ? 'Edit rule' : 'Add rule'} · {event.label}</Dialog.Title>
				<Dialog.Description>{event.when}</Dialog.Description>
			</Dialog.Header>

			<div class="grid gap-5">
				<div class="grid gap-2">
					<h3 class="text-sm font-medium">Post to</h3>
					{#if channels.length === 0}
						<p class="text-sm text-muted-foreground">
							No channels yet. Add one under Channels first.
						</p>
					{:else}
						<div class="flex flex-wrap gap-2">
							{#each channels as c (c.id)}
								<label
									class="flex cursor-pointer items-center gap-2 rounded-md border px-3 py-1.5 text-sm has-[:checked]:border-primary has-[:checked]:bg-primary/5 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring"
								>
									<input
										type="checkbox"
										class="size-4 accent-primary"
										checked={draft.channels.includes(c.id)}
										onchange={(ev) =>
											(draft.channels = toggled(draft.channels, c.id, ev.currentTarget.checked))}
									/>
									{c.name}
									{#if server && c.instance_id === null}<Badge variant="secondary">shared</Badge
										>{/if}
									{#if !c.enabled}<Badge variant="outline">paused</Badge>{/if}
								</label>
							{/each}
						</div>
						{#if doubled}
							<p class="flex gap-1.5 text-sm" data-testid="rule-same-channel">
								<TriangleAlert class="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
								<span>
									{doubled[0].name} and {doubled[1].name} post in the same Discord channel, so this rule
									would send each message there twice.
								</span>
							</p>
						{/if}
					{/if}
				</div>

				{#if event.kind === 'crash_loop'}
					<div class="grid gap-3 sm:grid-cols-2">
						<div class="grid gap-2">
							<Label for="rule-crash-count">Stops</Label>
							<Input
								id="rule-crash-count"
								type="number"
								min="0"
								step="1"
								placeholder={String(DEFAULT_CRASH_COUNT)}
								aria-invalid={badCount(draft.crashCount)}
								bind:value={draft.crashCount}
							/>
						</div>
						<div class="grid gap-2">
							<Label for="rule-crash-window">Within minutes</Label>
							<Input
								id="rule-crash-window"
								type="number"
								min="0"
								placeholder={String(DEFAULT_CRASH_WINDOW_MINUTES)}
								aria-invalid={badMinutes(draft.crashWindowMinutes)}
								bind:value={draft.crashWindowMinutes}
							/>
						</div>
					</div>
				{:else if event.kind === 'job_stuck'}
					<div class="grid gap-2 sm:w-1/2">
						<Label for="rule-stuck-minutes">Minutes a job may run</Label>
						<Input
							id="rule-stuck-minutes"
							type="number"
							min="0"
							placeholder={String(DEFAULT_STUCK_MINUTES)}
							aria-invalid={badMinutes(draft.stuckMinutes)}
							bind:value={draft.stuckMinutes}
						/>
					</div>
				{:else if event.kind === 'stale_backup'}
					<div class="grid gap-2 sm:w-1/2">
						<Label for="rule-stale-factor">Times the backup interval</Label>
						<Input
							id="rule-stale-factor"
							type="number"
							step="0.1"
							placeholder={String(DEFAULT_STALE_FACTOR)}
							aria-invalid={badFactor(draft.staleFactor)}
							bind:value={draft.staleFactor}
						/>
					</div>
				{/if}

				<div class="grid gap-4 md:grid-cols-2">
					<MessageTemplateField
						id="rule-message"
						bind:value={draft.template}
						fallback={event.template}
						placeholders={event.placeholders}
					/>
					<div class="grid content-start gap-2">
						<DiscordPreview
							data-testid="rule-preview"
							server={previewServer}
							headline={event.headline}
							text={expand(draft.template.trim() || event.template, {
								...event.sample,
								server: previewServer,
								event: event.headline
							})}
							style={draft.style}
							accent={event.accent}
						/>
						{#if isCondition(event.kind)}
							<p class="text-xs text-muted-foreground">
								When it clears, this message is edited to show it’s resolved.
							</p>
						{/if}
					</div>
				</div>

				{#if TIMED.includes(event.kind)}
					<div class="grid gap-2 sm:w-1/2">
						<Label for="rule-zone">Timezone for times in the message</Label>
						<Input id="rule-zone" list="rule-zones" placeholder="UTC" bind:value={draft.timezone} />
					</div>
				{/if}

				<div class="grid gap-2">
					<h3 class="text-sm font-medium">Message style</h3>
					<MessageStyleFields id="rule-style" bind:style={draft.style} accent={event.accent} />
				</div>

				<div class="grid gap-3">
					<QuietHoursFields
						id="rule-quiet"
						zonesList="rule-zones"
						bind:on={draft.quiet.on}
						bind:start={draft.quiet.start}
						bind:end={draft.quiet.end}
						bind:zone={draft.quiet.zone}
						invalid={badQuiet(draft.quiet)}
						hint="Alerts still open when quiet hours end are sent then; one that opens and clears inside the window is not sent."
					/>
				</div>
				<datalist id="rule-zones">
					{#each zones as zone (zone)}<option value={zone}></option>{/each}
				</datalist>

				{#each tests as t (t.id)}
					<div class="grid gap-1 rounded-lg border p-3">
						<p class="text-sm font-medium">Test to {t.name}</p>
						<JobProgress jobId={t.job} />
					</div>
				{/each}

				<Problem error={failure} />
			</div>

			<Dialog.Footer class="flex-wrap items-center gap-2 sm:justify-between">
				<p class="text-sm text-destructive sm:mr-auto" role="status">{problem}</p>
				<div class="flex flex-wrap gap-2">
					{#if !editing}
						<Button variant="ghost" onclick={() => (draft.kind = null)}>
							<ArrowLeft /> Back
						</Button>
					{/if}
					<Button
						variant="outline"
						disabled={draft.channels.length === 0 || problem !== '' || testing}
						onclick={sendTest}
					>
						<Send /> Send test
					</Button>
					<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
					<Button disabled={saving || problem !== ''} onclick={save}>
						{saving ? 'Saving…' : editing ? 'Save rule' : 'Add rule'}
					</Button>
				</div>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
