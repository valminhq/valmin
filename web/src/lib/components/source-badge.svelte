<script lang="ts">
	import { sourceBadge, sourceLabel, type ModSource } from '#lib/api/mods.js';
	import { Badge } from '#lib/components/ui/badge/index.js';

	/** Names the registry a mod comes from, in that registry's colour. */
	let { source }: { source: ModSource } = $props();
</script>

<Badge variant="outline" class={sourceBadge[source]}>
	{sourceLabel[source] ?? source}
</Badge>
