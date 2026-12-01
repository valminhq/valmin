<script lang="ts">
	import { stopsFirstFor } from '#lib/nav.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { actions, instances, type Instance } from '#lib/api/instances.js';
	import type { Job } from '#lib/api/types.js';
	import { instanceList } from '#lib/state/instances.svelte.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Switch } from '#lib/components/ui/switch/index.js';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import Info from '@lucide/svelte/icons/info';

	const id = $derived(page.params.id ?? '');
	let source = $state<Instance | null>(null);
	let name = $state('');
	let job = $state<Job | null>(null);
	let failure = $state<unknown>(null);
	let busy = $state(false);
	/** The copy a stop and clone made before a later step failed, so it can still be opened. */
	let leftCopy = $state<string | null>(null);

	const canClone = $derived(session.allowed(id).includes(actions.clone));
	const canStart = $derived(session.allowed(id).includes(actions.start));
	/** A running source is stopped first, so it is copied at rest, for a member who may stop it. */
	const stopsFirst = $derived(stopsFirstFor(source?.state, session.allowed(id)));
	let startAfter = $state(true);
	const ready = $derived(
		canClone && (source?.state === 'stopped' || stopsFirst) && name.trim() !== '' && !busy
	);

	$effect(() => {
		instances
			.get(id)
			.then((row) => {
				source = row;
				if (!name) name = `${row.name} copy`;
			})
			.catch((err) => (failure = err));
	});

	async function submit() {
		if (!ready) return;
		busy = true;
		failure = null;
		try {
			const around = stopsFirst ? { stop: true, start: startAfter && canStart } : undefined;
			job = await instances.clone(id, name.trim(), around);
		} catch (err) {
			failure = err;
		} finally {
			busy = false;
		}
	}

	/** Opens the new server once the job succeeds. A stop and clone runs on the source, so the
	 * copy is found by the name it was given; when only its start of the source failed, the copy
	 * is offered instead of opened. */
	async function finished(result: Job) {
		if (result.kind !== 'stop_and_clone') {
			if (result.status !== 'succeeded' || !result.instance_id) return;
			await Promise.all([instanceList.load(), session.refreshPermissions()]);
			await goto(resolve('/instances/[id]', { id: result.instance_id }));
			return;
		}
		await Promise.all([instanceList.load(), session.refreshPermissions()]);
		const copy = instanceList.items.find((i) => i.name === name.trim())?.id;
		if (!copy) return;
		if (result.status === 'succeeded') await goto(resolve('/instances/[id]', { id: copy }));
		else leftCopy = copy;
	}
</script>

<div class="grid max-w-2xl gap-4">
	<PageHeader title="Clone this server" level={2} />
	<Problem error={failure} />

	{#if !canClone}
		<p class="text-sm text-muted-foreground">You don't have permission to clone servers.</p>
	{:else if job}
		<Card.Root>
			<Card.Header>
				<Card.Title>Creating {name}</Card.Title>
				<Card.Description>
					{job.kind !== 'stop_and_clone'
						? 'The copy will stay stopped when its files and container are ready.'
						: `${source?.name ?? 'The server'} is stopped and copied at rest. The copy will stay stopped when it is ready.`}
				</Card.Description>
			</Card.Header>
			<Card.Content>
				<JobProgress jobId={job.job_id} onfinish={finished} />
				{#if leftCopy}
					<p class="mt-3 text-sm text-muted-foreground">
						The copy was made, but {source?.name ?? 'the source'} was not started again.
					</p>
					<Button
						class="mt-2"
						variant="outline"
						size="sm"
						href={resolve('/instances/[id]', { id: leftCopy })}>Open {name.trim()}</Button
					>
				{/if}
			</Card.Content>
		</Card.Root>
	{:else if source}
		{#if stopsFirst}
			<Alert.Root>
				<Info />
				<Alert.Title>{source.name} is stopped for the copy</Alert.Title>
				<Alert.Description class="grid gap-3">
					<span>
						Connected players are disconnected while the server saves its world and stops, so the
						copy is exact. Copying the files takes a few minutes.
					</span>
					{#if canStart}
						<span class="flex items-center gap-2">
							<Switch id="clone-start" bind:checked={startAfter} />
							<Label for="clone-start" class="font-normal"
								>Start {source.name} again when done</Label
							>
						</span>
					{/if}
				</Alert.Description>
			</Alert.Root>
		{:else if source.state !== 'stopped'}
			<Alert.Root variant="destructive">
				<Info />
				<Alert.Title>Stop {source.name} first</Alert.Title>
				<Alert.Description>A server is cloned while it is stopped.</Alert.Description>
			</Alert.Root>
		{/if}

		<Card.Root>
			<Card.Header>
				<Card.Title>What is copied</Card.Title>
				<Card.Description>
					The world, installed game build, mods, settings files, launch settings, and game password.
					The new server receives its own ports, identity, data directories, and stopped container.
				</Card.Description>
			</Card.Header>
			<Card.Content class="grid gap-4">
				<div class="grid gap-2">
					<Label for="clone-name">New panel name</Label>
					<Input id="clone-name" bind:value={name} autocomplete="off" />
				</div>
				<p class="text-sm text-muted-foreground">
					Users, access grants, and the source backup catalogue are not copied. Changes to either
					server after cloning do not affect the other.
				</p>
				<Button class="justify-self-start" disabled={!ready} onclick={submit}>
					{busy ? 'Cloning…' : stopsFirst ? 'Stop and clone' : 'Clone server'}
				</Button>
			</Card.Content>
		</Card.Root>
	{/if}
</div>
