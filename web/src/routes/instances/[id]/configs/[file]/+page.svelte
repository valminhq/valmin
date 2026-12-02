<script lang="ts">
	import { page } from '$app/state';
	import ConfigFileEditor from '#lib/components/config-file-editor.svelte';

	const id = $derived(page.params.id ?? '');
	const file = $derived(page.params.file ?? '');
</script>

<!-- One editor per file: opening another file mounts a fresh one. -->
{#key `${id}/${file}`}
	<ConfigFileEditor {id} {file} />
{/key}
