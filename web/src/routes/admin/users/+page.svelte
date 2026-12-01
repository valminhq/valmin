<script lang="ts">
	import EmptyState from '#lib/components/empty-state.svelte';
	import PageHeader from '#lib/components/page-header.svelte';
	import { pageWide } from '#lib/layout.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { resolve } from '$app/paths';
	import { userAdmin } from '#lib/api/admin.js';
	import {
		grants,
		type Grant,
		type GrantPage,
		type GrantRole,
		type GrantRoleOption
	} from '#lib/api/grants.js';
	import { roleLabel } from '#lib/access.js';
	import { instances, type Instance } from '#lib/api/instances.js';
	import { adminRole, type Role, type User } from '#lib/api/types.js';
	import { session } from '#lib/state/session.svelte.js';
	import { serversReached, type ServerGrants } from '#lib/user-access.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { NativeSelect } from '#lib/components/ui/native-select/index.js';
	import Problem from '#lib/components/problem.svelte';
	import DestructiveConfirm from '#lib/components/destructive-confirm.svelte';
	import CopyButton from '#lib/components/copy-button.svelte';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import ServerCog from '@lucide/svelte/icons/server-cog';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import UserPlus from '@lucide/svelte/icons/user-plus';
	import UserCheck from '@lucide/svelte/icons/user-check';
	import UserX from '@lucide/svelte/icons/user-x';
	import * as Table from '#lib/components/ui/table/index.js';

	const roles: Role[] = ['member', adminRole];
	const roleLabels: Record<Role, string> = { member: 'Member', admin: 'Administrator' };
	/** A one-line explanation of what each panel role can do, shown once beside the create form. */
	const roleHelp: Record<Role, string> = {
		member: 'Uses only the servers they are given access to, at the level each grant allows.',
		admin:
			'Reaches every server and manages the panel: servers, users, access, settings, schedules, and the audit log.'
	};

	let people = $state<User[]>([]);
	let loading = $state(true);
	let busy = $state<string | null>(null);
	let failure = $state<unknown>(null);
	let username = $state('');
	let role = $state<Role>('member');
	let credential = $state<{ username: string; password: string; created?: User } | null>(null);
	let deleting = $state<User | null>(null);
	let deleteOpen = $state(false);
	/** A change that waits for the administrator to confirm it. */
	let pending = $state<{
		title: string;
		description: string;
		confirmLabel: string;
		run: () => Promise<void>;
	} | null>(null);
	let confirmOpen = $state(false);
	/** Remounts the role selects, so a cancelled promotion shows the stored role again. */
	let roleReset = $state(0);
	/** Every server, or null while they are unlisted or could not be listed. */
	let servers = $state<Instance[] | null>(null);
	let readable = $state<ServerGrants[]>([]);
	let unreadable = $state<string[]>([]);
	/** The base roles a grant can give, as the daemon lists them. */
	let grantRoles = $state<GrantRoleOption[]>([]);

	const accessNote = $derived(
		servers === null
			? 'Server access could not be loaded.'
			: unreadable.length
				? `Access on ${unreadable.join(', ')} could not be read, so it may be missing below.`
				: ''
	);

	$effect(() => {
		void load();
	});

	async function load() {
		loading = true;
		failure = null;
		try {
			[people] = await Promise.all([userAdmin.list(), loadAccess()]);
		} catch (err) {
			failure = err;
		} finally {
			loading = false;
		}
	}

	/** Reads every server's grants in parallel. A failure narrows what the summaries show and
	 * never blocks the user list. */
	async function loadAccess() {
		let list: Instance[];
		try {
			list = await instances.list();
		} catch {
			[servers, readable, unreadable] = [null, [], []];
			return;
		}
		const reads = await Promise.allSettled(list.map((server) => grants.list(server.id)));
		servers = list;
		readable = list.flatMap(({ id, name }, i) => {
			const read = reads[i];
			return read.status === 'fulfilled' ? [{ id, name, grants: read.value.items }] : [];
		});
		unreadable = list.filter((_, i) => reads[i].status === 'rejected').map((server) => server.name);
		const first = reads.find(
			(read): read is PromiseFulfilledResult<GrantPage> => read.status === 'fulfilled'
		);
		grantRoles = first?.value.roles ?? [];
	}

	/** The member whose access on every server is being set, while that dialog is open. */
	let giving = $state<User | null>(null);
	let giveOpen = $state(false);
	/** The base access each readable server is to give that member. */
	let draft = $state<Record<string, GrantRole | 'none'>>({});

	/** The member's grant on a server, expired or not, or undefined. */
	function grantOn(server: ServerGrants, userId: string): Grant | undefined {
		return server.grants.find((item) => item.user_id === userId);
	}

	/** Opens the access dialog for person, set to what each server gives them now. */
	function askToGive(person: User) {
		giving = person;
		draft = Object.fromEntries(
			readable.map((server) => [server.id, grantOn(server, person.id)?.role ?? 'none'])
		);
		giveOpen = true;
	}

	/** Applies the dialog: a grant is added, changed or removed on each server whose choice
	 * changed, keeping its extra capabilities. It stops at the first failure and re-reads. */
	async function giveAccess(person: User) {
		giveOpen = false;
		busy = person.id;
		failure = null;
		try {
			for (const server of readable) {
				// A server read since the dialog opened was not shown in it, so it is left alone.
				if (!(server.id in draft)) continue;
				const current = grantOn(server, person.id);
				const wanted = draft[server.id];
				if (!current && wanted !== 'none') {
					await grants.create(server.id, person.id, { role: wanted, perms: [] });
				} else if (current && wanted === 'none') {
					await grants.remove(server.id, person.id, current.etag);
				} else if (current && wanted !== 'none' && wanted !== current.role) {
					await grants.replace(
						server.id,
						person.id,
						{ role: wanted, perms: current.perms },
						current.etag
					);
				}
			}
		} catch (err) {
			failure = err;
		} finally {
			await loadAccess();
			busy = null;
		}
	}

	/** The access page of one server with the person preselected. */
	function accessHref(serverId: string, userId: string) {
		return resolve(`/instances/[id]/access?user=${encodeURIComponent(userId)}`, { id: serverId });
	}

	function generatedPassword(): string {
		const bytes = crypto.getRandomValues(new Uint8Array(18));
		return btoa(String.fromCharCode(...bytes))
			.replaceAll('+', '-')
			.replaceAll('/', '_');
	}

	async function createUser(event: SubmitEvent) {
		event.preventDefault();
		const password = generatedPassword();
		busy = 'create';
		failure = null;
		credential = null;
		try {
			const created = await userAdmin.create({ username, password, role });
			credential = { username, password, created };
			username = '';
			role = 'member';
			await load();
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}

	async function updateUser(person: User, patch: { role?: Role; disabled?: boolean }) {
		busy = person.id;
		failure = null;
		credential = null;
		try {
			await userAdmin.update(person.id, patch);
			await load();
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}

	async function resetPassword(person: User) {
		busy = person.id;
		failure = null;
		credential = null;
		try {
			const result = await userAdmin.resetPassword(person.id);
			credential = { username: person.username, password: result.password };
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}

	function ask(change: NonNullable<typeof pending>) {
		pending = change;
		confirmOpen = true;
	}

	function closeConfirm() {
		confirmOpen = false;
		roleReset++;
	}

	function changeRole(person: User, next: Role) {
		if (next !== adminRole) {
			void updateUser(person, { role: next });
			return;
		}
		ask({
			title: `Make ${person.username} an administrator?`,
			description:
				'Administrators reach every server and manage the panel, including other users. Their current sessions end.',
			confirmLabel: 'Make administrator',
			run: () => updateUser(person, { role: next })
		});
	}

	function toggleSignIn(person: User) {
		if (person.disabled) {
			void updateUser(person, { disabled: false });
			return;
		}
		ask({
			title: `Disable sign-in for ${person.username}?`,
			description:
				'Every session of this account ends, and it cannot sign in until you enable it again. Its server access and schedules stay.',
			confirmLabel: 'Disable sign-in',
			run: () => updateUser(person, { disabled: true })
		});
	}

	function askToReset(person: User) {
		ask({
			title: `Reset the password of ${person.username}?`,
			description:
				'Valmin sets a new password and shows it once. The old one stops working and every session of this account ends.',
			confirmLabel: 'Reset password',
			run: () => resetPassword(person)
		});
	}

	function askToDelete(person: User) {
		deleting = person;
		deleteOpen = true;
	}

	async function removeUser(person: User) {
		busy = person.id;
		failure = null;
		credential = null;
		try {
			await userAdmin.remove(person.id);
			await load();
		} catch (err) {
			failure = err;
		} finally {
			busy = null;
		}
	}
</script>

<!-- Holds an absent row action's place, so each action stays at one x down the table. -->
{#snippet spacer()}
	<span class="inline-block size-7 align-middle" aria-hidden="true"></span>
{/snippet}

{#snippet serverLink(server: { id: string; name: string }, userId: string)}
	<a class="underline hover:text-foreground" href={accessHref(server.id, userId)}>{server.name}</a>
{/snippet}

<main class={pageWide}>
	<PageHeader title="Users">
		Create accounts, change panel roles, and revoke access to the panel.
	</PageHeader>

	<Problem error={failure} />

	{#if credential}
		<section
			class="grid gap-3 rounded-lg border border-l-4 border-l-primary bg-muted/40 p-4"
			aria-live="polite"
		>
			<div>
				<h2 class="font-semibold">Copy this password now</h2>
				<p class="text-sm text-muted-foreground">
					This is the only time Valmin shows the password for {credential.username}.
				</p>
			</div>
			<div class="flex flex-wrap items-center gap-2">
				<code class="min-w-0 rounded bg-background px-3 py-2 text-sm break-all"
					>{credential.password}</code
				>
				<CopyButton value={credential.password} label="Copy password" />
			</div>
			{#if credential.created}
				{@const created = credential.created}
				<div class="grid gap-1 border-t pt-3 text-sm">
					{#if created.role === adminRole}
						<p class="text-muted-foreground">
							Administrators reach every server, so {credential.username} needs no server access.
						</p>
					{:else if servers}
						<p class="font-medium">Give server access</p>
						{#if servers.length}
							<p class="text-muted-foreground">
								{credential.username} sees no server until you give them access to one:
							</p>
							<ul class="flex flex-wrap gap-x-4 gap-y-1">
								{#each servers as server (server.id)}
									<li>{@render serverLink(server, created.id)}</li>
								{/each}
							</ul>
						{:else}
							<p class="text-muted-foreground">
								No servers exist yet, so there is nothing to give access to.
							</p>
						{/if}
					{/if}
				</div>
			{/if}
		</section>
	{/if}

	<section class="grid gap-3" aria-labelledby="create-user">
		<h2 id="create-user" class="text-lg font-semibold">Create user</h2>
		<Card.Root>
			<form onsubmit={createUser}>
				<Card.Content class="grid gap-4 sm:grid-cols-[1fr_12rem_auto] sm:items-end">
					<div class="grid gap-2">
						<Label for="username">Username</Label>
						<Input
							id="username"
							autocomplete="off"
							autocapitalize="none"
							autocorrect="off"
							spellcheck="false"
							required
							bind:value={username}
						/>
					</div>
					<div class="grid gap-2">
						<Label for="new-role">Panel role</Label>
						<Select.Root type="single" bind:value={role}>
							<Select.Trigger id="new-role">{roleLabels[role]}</Select.Trigger>
							<Select.Content>
								{#each roles as option (option)}
									<Select.Item value={option}>{roleLabels[option]}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
					</div>
					<Button type="submit" disabled={!username || busy === 'create'}>
						<UserPlus /> Create user
					</Button>
					<div class="grid gap-1 text-sm text-muted-foreground sm:col-span-3">
						{#each roles as option (option)}
							<p>
								<span class="font-medium text-foreground">{roleLabels[option]}:</span>
								{roleHelp[option]}
							</p>
						{/each}
					</div>
				</Card.Content>
			</form>
		</Card.Root>
	</section>

	<section class="grid gap-3" aria-labelledby="existing-users">
		<h2 id="existing-users" class="text-lg font-semibold">Existing users</h2>
		{#if !loading && accessNote}
			<p class="text-sm text-destructive" role="status">{accessNote}</p>
		{/if}
		{#if loading}
			<p class="text-sm text-muted-foreground">Loading…</p>
		{:else if people.length === 0}
			<EmptyState>No users exist.</EmptyState>
		{/if}

		{#if people.length}
			<Table.Root>
				<Table.Header>
					<Table.Row>
						<Table.Head>User</Table.Head>
						<Table.Head>Panel role</Table.Head>
						<Table.Head>Server access</Table.Head>
						<Table.Head><span class="sr-only">Actions</span></Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each people as person (person.id)}
						<Table.Row>
							<th scope="row" class="py-2 pr-4 text-left align-middle font-normal">
								<span class="flex flex-wrap items-center gap-x-2 font-medium">
									<span class="wrap-anywhere">{person.username}</span>
									{#if person.id === session.user?.id}
										<span class="text-xs font-normal text-muted-foreground">You</span>
									{/if}
									{#if person.owner}
										<span class="text-xs font-normal text-muted-foreground">Owner</span>
									{/if}
									{#if person.disabled}
										<span class="text-xs font-normal text-destructive">Disabled</span>
									{/if}
								</span>
								<span class="block text-xs text-muted-foreground">
									{person.last_login_at
										? `Last signed in ${formatInstant(person.last_login_at)}`
										: 'Never signed in'}
								</span>
							</th>
							<Table.Cell>
								{#if person.owner}
									{roleLabels[person.role]}
								{:else}
									{#key roleReset}
										<Select.Root
											type="single"
											value={person.role}
											disabled={busy === person.id}
											onValueChange={(next) => changeRole(person, next as Role)}
										>
											<Select.Trigger
												id={`role-${person.id}`}
												size="sm"
												class="w-36"
												aria-label={`Panel role for ${person.username}`}
												>{roleLabels[person.role]}</Select.Trigger
											>
											<Select.Content>
												{#each roles as option (option)}
													<Select.Item value={option}>{roleLabels[option]}</Select.Item>
												{/each}
											</Select.Content>
										</Select.Root>
									{/key}
								{/if}
							</Table.Cell>
							<Table.Cell>
								{#if person.role === adminRole}
									Every server (administrator)
								{:else if servers}
									{@const reach = serversReached(person.id, readable)}
									{#if reach.length}
										{#each reach as item, i (item.id)}
											{i ? ', ' : ''}{@render serverLink(item, person.id)} ({roleLabel(item.role)})
										{/each}
									{:else}
										<span class="text-muted-foreground">None yet</span>
									{/if}
								{/if}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap">
								{#if person.role !== adminRole && readable.length}
									<Button
										variant="ghost"
										size="icon-sm"
										disabled={busy === person.id}
										aria-label={`Give ${person.username} server access`}
										title="Give server access"
										onclick={() => askToGive(person)}
									>
										<ServerCog />
									</Button>
								{:else}
									{@render spacer()}
								{/if}
								<Button
									variant="ghost"
									size="icon-sm"
									disabled={busy === person.id}
									aria-label={`Reset ${person.username}'s password`}
									title="Reset password"
									onclick={() => askToReset(person)}
								>
									<KeyRound />
								</Button>
								{#if person.owner}
									{@render spacer()}
									{@render spacer()}
								{:else}
									<Button
										variant="ghost"
										size="icon-sm"
										disabled={busy === person.id}
										aria-label={`${person.disabled ? 'Enable' : 'Disable'} sign-in for ${person.username}`}
										title={person.disabled ? 'Enable sign-in' : 'Disable sign-in'}
										onclick={() => toggleSignIn(person)}
									>
										{#if person.disabled}<UserCheck />{:else}<UserX />{/if}
									</Button>
									<Button
										variant="ghost"
										size="icon-sm"
										class="hover:text-destructive focus-visible:text-destructive"
										disabled={busy === person.id}
										aria-label={`Delete ${person.username}`}
										title="Delete"
										onclick={() => askToDelete(person)}
									>
										<Trash2 />
									</Button>
								{/if}
							</Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
			{#if people.some((person) => person.owner)}
				<p class="text-sm text-muted-foreground">
					The owner is always an administrator and cannot be disabled or deleted, so this panel
					always has one.
				</p>
			{/if}
		{/if}
	</section>
</main>

<Dialog.Root
	bind:open={confirmOpen}
	onOpenChange={(open) => {
		if (!open) roleReset++;
	}}
>
	{#if pending}
		{@const change = pending}
		<Dialog.Content>
			<Dialog.Header>
				<Dialog.Title>{change.title}</Dialog.Title>
				<Dialog.Description>{change.description}</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Button variant="outline" onclick={closeConfirm}>Cancel</Button>
				<Button
					onclick={() => {
						// A second click before the dialog unmounts must not run the change twice.
						if (!confirmOpen) return;
						closeConfirm();
						void change.run();
					}}>{change.confirmLabel}</Button
				>
			</Dialog.Footer>
		</Dialog.Content>
	{/if}
</Dialog.Root>

<Dialog.Root bind:open={giveOpen}>
	{#if giving}
		{@const person = giving}
		<Dialog.Content>
			<Dialog.Header>
				<Dialog.Title>Server access for {person.username}</Dialog.Title>
				<Dialog.Description>
					Choose what {person.username} can do on each server. Extra capabilities a server already gives
					them stay as they are; change those on the server's Panel access page.
				</Dialog.Description>
			</Dialog.Header>
			<div class="grid gap-3">
				{#each readable as server (server.id)}
					<div class="flex items-center justify-between gap-4">
						<Label for={`give-${server.id}`} class="min-w-0 font-normal wrap-anywhere">
							{server.name}
						</Label>
						<NativeSelect id={`give-${server.id}`} class="w-36" bind:value={draft[server.id]}>
							<option value="none">No access</option>
							{#each grantRoles as option (option.role)}
								<option value={option.role}>{roleLabel(option.role)}</option>
							{/each}
						</NativeSelect>
					</div>
				{/each}
			</div>
			<Dialog.Footer>
				<Button variant="outline" onclick={() => (giveOpen = false)}>Cancel</Button>
				<Button onclick={() => void giveAccess(person)}>Save access</Button>
			</Dialog.Footer>
		</Dialog.Content>
	{/if}
</Dialog.Root>

{#if deleting}
	{@const target = deleting}
	<DestructiveConfirm
		bind:open={deleteOpen}
		name={target.username}
		title="Delete {target.username}?"
		confirmLabel="Delete user"
		description="Their sessions, server grants, and issued invites are removed. Schedules remain and show an unnamed author."
		onconfirm={() => removeUser(target)}
	/>
{/if}
