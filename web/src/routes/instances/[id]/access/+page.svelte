<script lang="ts">
	import EmptyState from '#lib/components/empty-state.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { formatInstant } from '#lib/format.js';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import {
		actionLabel,
		capitalise,
		describeAccess,
		describeGrant,
		impliedActions,
		roleLabel,
		withPerm
	} from '#lib/access.js';
	import { ApiError } from '#lib/api/errors.js';
	import {
		grants,
		type Grant,
		type GrantPage,
		type GrantRole,
		type ReplaceGrant
	} from '#lib/api/grants.js';
	import { userAdmin } from '#lib/api/admin.js';
	import { actions, instances, type Instance } from '#lib/api/instances.js';
	import { adminRole, type User } from '#lib/api/types.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import GrantFields from '#lib/components/grant-fields.svelte';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import Problem from '#lib/components/problem.svelte';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	type Draft = ReplaceGrant;
	interface Conflict {
		current: Grant | null;
		etag: string;
		revoke: boolean;
	}

	const id = $derived(page.params.id ?? '');
	let instance = $state<Instance | null>(null);
	let catalogue = $state<GrantPage | null>(null);
	let people = $state<User[]>([]);
	let drafts = $state<Record<string, Draft>>({});
	let conflicts = $state<Record<string, Conflict>>({});
	let loading = $state(true);
	let busy = $state<string | null>(null);
	let revokeOpen = $state(false);
	let revoking = $state<Grant | null>(null);
	let failure = $state<unknown>(null);
	let newUser = $state('');
	let newRole = $state<GrantRole>();
	let newPerms = $state<string[]>([]);

	const canManage = $derived(session.allowedGlobally().includes(actions.grantsManage));
	const canInvite = $derived(session.allowedGlobally().includes(actions.invitesManage));

	/** A draft differs from the grant it was seeded from. Permissions are compared as sets:
	 * ticking a box and unticking it is not an edit. */
	function edited(grant: Grant, draft: Draft | undefined): boolean {
		return (
			!!draft &&
			(draft.role !== grant.role ||
				draft.perms.length !== grant.perms.length ||
				draft.perms.some((action) => !grant.perms.includes(action)))
		);
	}

	const changed = $derived(
		(catalogue?.items ?? []).some((grant) => edited(grant, drafts[grant.user_id]))
	);
	unsaved(() => changed);

	const admins = $derived(people.filter((person) => person.role === adminRole && !person.disabled));
	const availablePeople = $derived(
		people.filter(
			(person) =>
				person.role !== adminRole && !catalogue?.items.some((grant) => grant.user_id === person.id)
		)
	);
	/** Who the Give access form is aimed at: the chosen person, or the first one who can still
	 * be given access. */
	const target = $derived(
		availablePeople.find((person) => person.id === newUser)?.id ?? availablePeople[0]?.id ?? ''
	);

	$effect(() => {
		void load(id);
	});

	/** A draft that starts equal to the grant. */
	function seed(grant: Grant): Draft {
		return { role: grant.role, perms: [...grant.perms] };
	}

	/** Loads this server's grants and the people list, and resets every draft and conflict. */
	async function load(instanceId: string) {
		loading = true;
		failure = null;
		try {
			[instance, catalogue, people] = await Promise.all([
				instances.get(instanceId),
				grants.list(instanceId),
				userAdmin.list()
			]);
			drafts = Object.fromEntries(catalogue.items.map((grant) => [grant.user_id, seed(grant)]));
			conflicts = {};
			newPerms = [];
			const wanted = page.url.searchParams.get('user') ?? '';
			if (availablePeople.some((person) => person.id === wanted)) newUser = wanted;
		} catch (err) {
			failure = err;
		} finally {
			loading = false;
		}
	}

	/** Puts a grant the daemon returned into the list and reseeds only its draft. Other people's
	 * grants, drafts and conflicts stay exactly as they were loaded. */
	function adopt(grant: Grant) {
		if (!catalogue || grant.instance_id !== id) return;
		const at = catalogue.items.findIndex((item) => item.user_id === grant.user_id);
		if (at >= 0) catalogue.items[at] = grant;
		else catalogue.items.push(grant);
		drafts[grant.user_id] = seed(grant);
		delete conflicts[grant.user_id];
	}

	/** Drops a revoked grant with its draft and conflict, leaving everyone else's alone. */
	function forget(grant: Grant) {
		if (!catalogue || grant.instance_id !== id) return;
		catalogue.items = catalogue.items.filter((item) => item.user_id !== grant.user_id);
		delete drafts[grant.user_id];
		delete conflicts[grant.user_id];
	}

	function nameOf(userId: string): string {
		return people.find((person) => person.id === userId)?.username ?? userId;
	}

	/** Whether the account is an administrator, whose access a grant cannot change. */
	function holdsAdmin(userId: string): boolean {
		return people.some((person) => person.id === userId && person.role === adminRole);
	}

	/** Reads the grant as it is now and holds it as a conflict, remembering whether the refused
	 * write was a revoke. A revoke of a grant someone else already removed is simply done. */
	async function rememberConflict(grant: Grant, revoke: boolean) {
		const userId = grant.user_id;
		try {
			const latest = await grants.get(grant.instance_id, userId);
			if (grant.instance_id !== id) return;
			conflicts[userId] = { current: latest.data, etag: latest.etag, revoke };
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				if (revoke) forget(grant);
				else if (grant.instance_id === id) conflicts[userId] = { current: null, etag: '', revoke };
				return;
			}
			throw err;
		}
	}

	/** A stale write becomes a conflict for that person to resolve; anything else is shown above. */
	async function report(err: unknown, grant: Grant, revoke = false) {
		if (!(err instanceof ApiError && err.status === 412)) {
			failure = err;
			return;
		}
		try {
			await rememberConflict(grant, revoke);
		} catch (refreshError) {
			failure = refreshError;
		}
	}

	async function save(grant: Grant, etag = grant.etag) {
		busy = grant.user_id;
		failure = null;
		try {
			const saved = await grants.replace(id, grant.user_id, drafts[grant.user_id], etag);
			adopt(saved.data);
			await session.refreshPermissions();
		} catch (err) {
			await report(err, grant);
		} finally {
			busy = null;
		}
	}

	/** Repeats the refused write over the version the conflict showed: the revoke, the draft on
	 * the current ETag, or the draft as a new grant when the old one is gone. */
	async function overwrite(grant: Grant) {
		const conflict = conflicts[grant.user_id];
		if (!conflict) return;
		if (conflict.revoke) {
			await remove(grant, conflict.etag);
			return;
		}
		if (conflict.current) {
			await save(grant, conflict.etag);
			return;
		}
		busy = grant.user_id;
		try {
			const created = await grants.create(id, grant.user_id, drafts[grant.user_id]);
			adopt(created.data);
			await session.refreshPermissions();
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}

	async function remove(grant: Grant, etag = grant.etag) {
		busy = grant.user_id;
		failure = null;
		try {
			await grants.remove(id, grant.user_id, etag);
			forget(grant);
			await session.refreshPermissions();
		} catch (err) {
			// Someone else already revoked it, which is what was asked.
			if (err instanceof ApiError && err.status === 404) forget(grant);
			else await report(err, grant, true);
		} finally {
			busy = null;
		}
	}

	async function createGrant() {
		const userId = target;
		if (!userId || !newRole) return;
		busy = userId;
		failure = null;
		try {
			const created = await grants.create(id, userId, { role: newRole, perms: newPerms });
			adopt(created.data);
			newPerms = [];
			await session.refreshPermissions();
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}
</script>

<div class="grid gap-6">
	<PageHeader title="Panel access" level={2}>
		Choose what each person can see and change on {instance?.name ?? 'this server'}.
	</PageHeader>

	<Problem error={failure} />

	{#if loading}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else if !canManage}
		<p class="text-sm text-muted-foreground">Access management is not available to you.</p>
	{:else if catalogue}
		<section class="grid gap-3" aria-labelledby="current-access">
			<h2 id="current-access" class="text-lg font-semibold">People with access</h2>
			<p class="text-sm text-muted-foreground">
				Grants given on this server. Administrators are listed separately below.
			</p>
			{#if catalogue.items.length === 0}
				<EmptyState>Nobody has been given access to this server.</EmptyState>
			{/if}

			{#if catalogue.items.length > 0}
				{@const vocabulary = catalogue}
				{@const columns = vocabulary.extra_capabilities.length + 3}
				<Table.Root>
					<Table.Header>
						<Table.Row>
							<Table.Head>Person</Table.Head>
							<Table.Head>Base access</Table.Head>
							{#each vocabulary.extra_capabilities as extra (extra.action)}
								<Table.Head class="w-20 text-center align-bottom leading-tight font-normal">
									{capitalise(actionLabel(extra.action))}
								</Table.Head>
							{/each}
							<Table.Head><span class="sr-only">Save and more actions</span></Table.Head>
						</Table.Row>
					</Table.Header>
					<Table.Body>
						{#each vocabulary.items as grant (grant.user_id)}
							{@const draft = drafts[grant.user_id]}
							{@const conflict = conflicts[grant.user_id]}
							{@const name = nameOf(grant.user_id)}
							{#if draft}
								{@const implied = impliedActions(vocabulary.extra_capabilities, draft.perms)}
								<Table.Row>
									<th scope="row" class="py-2 pr-4 text-left align-middle font-normal">
										<span class="block font-medium wrap-anywhere">{name}</span>
										<span class="block text-xs whitespace-nowrap text-muted-foreground">
											{#if holdsAdmin(grant.user_id)}
												Administrator, so this grant changes nothing
											{:else if edited(grant, draft)}
												Unsaved changes
											{:else}
												Set {formatInstant(grant.granted_at)}
											{/if}
										</span>
									</th>
									<Table.Cell>
										<Select.Root type="single" bind:value={drafts[grant.user_id].role}>
											<Select.Trigger
												id={`role-${grant.user_id}`}
												size="sm"
												class="w-28"
												aria-label={`Base access for ${name}`}
											>
												{roleLabel(draft.role)}
											</Select.Trigger>
											<Select.Content>
												{#each vocabulary.roles as option (option.role)}
													<Select.Item value={option.role}>{roleLabel(option.role)}</Select.Item>
												{/each}
											</Select.Content>
										</Select.Root>
									</Table.Cell>
									{#each vocabulary.extra_capabilities as extra (extra.action)}
										<Table.Cell class="text-center">
											<input
												type="checkbox"
												class="size-4 align-middle accent-primary"
												aria-label={`${capitalise(actionLabel(extra.action))} for ${name}`}
												checked={draft.perms.includes(extra.action) ||
													implied.includes(extra.action)}
												disabled={implied.includes(extra.action)}
												onchange={(event) =>
													(drafts[grant.user_id].perms = withPerm(
														draft.perms,
														extra.action,
														event.currentTarget.checked
													))}
											/>
										</Table.Cell>
									{/each}
									<Table.Cell>
										<div class="flex items-center justify-end gap-1">
											<Button
												size="sm"
												variant={edited(grant, draft) ? 'default' : 'outline'}
												disabled={busy === grant.user_id || !edited(grant, draft)}
												aria-label={`Save access for ${name}`}
												onclick={() => save(grant)}>Save</Button
											>
											<Button
												variant="ghost"
												size="icon-sm"
												class="hover:text-destructive focus-visible:text-destructive"
												disabled={busy === grant.user_id}
												aria-label={`Revoke ${name}'s access`}
												title="Revoke access"
												onclick={() => {
													revoking = grant;
													revokeOpen = true;
												}}
											>
												<Trash2 />
											</Button>
										</div>
									</Table.Cell>
								</Table.Row>
								{#if conflict}
									<Table.Detail colspan={columns}>
										<div
											class="grid gap-3 rounded-lg border border-l-4 border-l-destructive bg-muted/40 p-4"
										>
											<p class="text-sm">
												Someone else {conflict.current
													? 'changed this access'
													: 'removed this access'} since you loaded it.{conflict.revoke
													? ''
													: ' Your edits are still here.'}
											</p>
											{#if conflict.current}
												<p class="text-sm text-muted-foreground">
													Saved access: {roleLabel(conflict.current.role)}.
													{describeGrant(vocabulary, conflict.current.role, conflict.current.perms)}
												</p>
											{/if}
											<div class="flex flex-wrap gap-2">
												<Button variant="outline" onclick={() => load(id)}
													>Discard all access edits</Button
												>
												<Button onclick={() => overwrite(grant)}
													>{conflict.revoke ? 'Revoke anyway' : 'Overwrite saved access'}</Button
												>
											</div>
										</div>
									</Table.Detail>
								{/if}
							{/if}
						{/each}
					</Table.Body>
				</Table.Root>

				<section class="grid max-w-3xl gap-2" aria-labelledby="access-legend">
					<h3 id="access-legend" class="text-sm font-medium">What each column allows</h3>
					<dl class="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[auto_minmax(0,1fr)]">
						{#each vocabulary.roles as option (option.role)}
							<dt class="font-medium">{roleLabel(option.role)}</dt>
							<dd class="text-muted-foreground">{describeAccess(option.allowed_actions)}</dd>
						{/each}
						{#each vocabulary.extra_capabilities as extra (extra.action)}
							<dt class="font-medium">{capitalise(actionLabel(extra.action))}</dt>
							<dd class="text-muted-foreground">
								{extra.risk}
								{#if extra.implies.length}
									Includes {extra.implies.map(actionLabel).join(', ')}.
								{/if}
							</dd>
						{/each}
					</dl>
				</section>
			{/if}
		</section>

		<section class="grid max-w-3xl gap-3" aria-labelledby="give-access">
			<h2 id="give-access" class="text-lg font-semibold">Give access</h2>
			{#if canInvite}
				<a
					class="justify-self-start text-sm underline hover:text-foreground"
					href={resolve(`admin/invites?instance=${encodeURIComponent(id)}`)}
					>Invite someone new to this server</a
				>
			{/if}
			{#if availablePeople.length === 0}
				<EmptyState>
					There is nobody to give access to: administrators already have it and every other user has
					a grant.
				</EmptyState>
			{:else}
				<Card.Root>
					<Card.Content class="grid gap-5">
						<div class="grid gap-2">
							<Label for="new-user">User</Label>

							<Select.Root type="single" value={target} onValueChange={(next) => (newUser = next)}>
								<Select.Trigger id="new-user">{nameOf(target)}</Select.Trigger>
								<Select.Content>
									{#each availablePeople as person (person.id)}
										<Select.Item value={person.id}>{person.username}</Select.Item>
									{/each}
								</Select.Content>
							</Select.Root>
						</div>
						<GrantFields
							vocabulary={catalogue}
							id="new-role"
							bind:role={newRole}
							bind:perms={newPerms}
						/>
					</Card.Content>
					<Card.Footer>
						<Button disabled={!target || busy === target} onclick={createGrant}>Give access</Button>
					</Card.Footer>
				</Card.Root>
			{/if}
		</section>

		<section class="grid gap-3" aria-labelledby="administrators">
			<h2 id="administrators" class="text-lg font-semibold">Administrators</h2>
			<p class="text-sm text-muted-foreground">
				Administrators can use every server without a grant. Their access cannot be limited here.
			</p>
			<ul class="flex flex-wrap gap-2">
				{#each admins as admin (admin.id)}
					<li><Badge variant="secondary">{admin.username}</Badge></li>
				{/each}
			</ul>
		</section>
	{/if}
</div>

{#if revoking}
	{@const grant = revoking}
	<DestructiveConfirm
		bind:open={revokeOpen}
		title="Revoke {nameOf(grant.user_id)}'s access?"
		description="They lose this server at once and it disappears from their list. Their account stays."
		confirmLabel="Revoke access"
		onconfirm={() => void remove(grant)}
	/>
{/if}
