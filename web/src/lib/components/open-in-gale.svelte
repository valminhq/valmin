<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.js';

	let { code }: { code: string } = $props();
</script>

<!-- Hands a profile code to the Gale mod manager on the player's computer. The browser says nothing
     when Gale is not installed, so the code to copy stays beside it. -->
<Button variant="outline" size="sm" href="gale://profile/import/{code}">Open in Gale</Button>
<span class="text-xs text-muted-foreground">Needs Gale, with Valheim selected.</span>
