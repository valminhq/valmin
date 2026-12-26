<script lang="ts">
	import { ApiError, NetworkError } from '#lib/api/errors.js';
	import * as Alert from '#lib/components/ui/alert/index.js';

	let { error }: { error: unknown } = $props();

	const api = $derived(error instanceof ApiError ? error : null);
	const network = $derived(error instanceof NetworkError ? error : null);
	const message = $derived(
		api?.message ?? network?.message ?? (error ? 'Valmin could not complete the action.' : '')
	);
</script>

<!--
	A server error's message is generic, and the chain that explains it is in the daemon's log
	under its request id, so the id is shown for those. A refusal explains itself and shows none.
	The title is kept in the first column, which it would leave inside an alert with an icon.
-->
{#if error}
	<Alert.Root variant="destructive">
		<Alert.Title class="col-start-1!">{message}</Alert.Title>
		{#if api?.retryAfterSeconds}
			<Alert.Description>You can try again in {api.retryAfterSeconds} s.</Alert.Description>
		{/if}
		{#if api?.fields.some((field) => field.message !== message)}
			<Alert.Description>
				<ul class="list-disc space-y-1 pl-4">
					{#each api.fields.filter((field) => field.message !== message) as field, i (i)}
						<li>
							<span class="font-medium">{field.field.replaceAll('_', ' ')}:</span>
							{field.message}
						</li>
					{/each}
				</ul>
			</Alert.Description>
		{/if}
		{#if api?.requestId && api.status >= 500}
			<Alert.Description>
				<span class="text-xs"
					>Request ID: <span class="font-mono">{api.requestId}</span>. Share this ID with an
					administrator if you need help.</span
				>
			</Alert.Description>
		{/if}
	</Alert.Root>
{/if}
