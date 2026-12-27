<script lang="ts">
	import { releaseStatus, type ReleaseStatus } from '#lib/api/admin.js';

	const upgradeGuide =
		'https://github.com/valminhq/valmin/blob/main/docs/operations.md#update-the-panel-or-game';

	let status = $state<ReleaseStatus | null>(null);

	// A check that fails says nothing: it is no reason to worry anybody.
	$effect(() => {
		releaseStatus().then(
			(answer) => (status = answer),
			() => {}
		);
	});
</script>

<!-- Tells an administrator that a newer Valmin is out. Both links leave the panel. -->
{#if status?.newer}
	<p class="flex flex-wrap gap-x-3 gap-y-1 text-sm text-muted-foreground">
		<span>
			<span class="font-medium text-foreground">Valmin {status.newer.version} is available</span>,
			you run {status.running}.
		</span>
		<!-- eslint-disable svelte/no-navigation-without-resolve -->
		<a
			class="underline underline-offset-4"
			href={status.newer.url}
			target="_blank"
			rel="noopener noreferrer">Release notes</a
		>
		<a
			class="underline underline-offset-4"
			href={upgradeGuide}
			target="_blank"
			rel="noopener noreferrer">How to upgrade</a
		>
		<!-- eslint-enable svelte/no-navigation-without-resolve -->
	</p>
{/if}
