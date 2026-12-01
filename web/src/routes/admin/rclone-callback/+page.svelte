<script lang="ts">
	import PageHeader from '#lib/components/page-header.svelte';
	import { pageNarrow } from '#lib/layout.js';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { rcloneSetups } from '#lib/api/remote-backups.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Problem from '#lib/components/problem.svelte';

	// The provider's redirect, read once: the address bar loses it before anything is sent.
	const query = page.url.searchParams;
	const callback = {
		state: query.get('state') ?? '',
		code: query.get('code') ?? '',
		error: query.get('error') ?? ''
	};
	const setupId = callback.state.split('.')[0];
	const returnTo = resolve('admin/remote-backups') + '?setup=' + encodeURIComponent(setupId);

	let failure = $state<unknown>(null);
	let sent = false;

	onMount(() => goto(resolve('admin/rclone-callback'), { shallow: true, replace: true }));

	$effect(() => {
		if (!setupId || sent) return;
		sent = true;
		void submit();
	});

	async function submit() {
		try {
			await rcloneSetups.advance(setupId, callback);
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			await goto(returnTo, { replace: true });
		} catch (err) {
			failure = err;
		}
	}
</script>

<main class={pageNarrow}>
	<PageHeader title="Connect storage account" />
	{#if !setupId}
		<p>This page finishes a storage provider's sign-in. Start from Remote backups.</p>

		<Button class="justify-self-start" href={resolve('admin/remote-backups')}>Remote backups</Button
		>
	{:else if failure}
		<Problem error={failure} />
		<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -->
		<Button class="justify-self-start" href={returnTo}>Return to setup</Button>
	{:else}
		<p role="status">Finishing authorization…</p>
	{/if}
</main>
