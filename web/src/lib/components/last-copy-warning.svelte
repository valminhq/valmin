<script lang="ts">
	import { warningBox } from '#lib/tone.js';
	// Warns before a game update that replaces the only copy of the game a server runs.
</script>

<p class={['rounded-md border p-3 text-sm', warningBox]} data-testid="last-copy">
	Valmin has no copy of the game this server runs. After the update you cannot get it back.
</p>
