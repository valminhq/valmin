<script lang="ts">
	import type { LinkedWorldBackup } from '#lib/api/setups.js';
	import { backupAge } from '#lib/backup-points.js';
	import { formatBytes, formatInstant } from '#lib/format.js';
	import { restorable, worldGroups } from '#lib/rollback-form.js';
	import { NativeSelect } from '#lib/components/ui/native-select/index.js';

	let {
		backups,
		game,
		value = $bindable('')
	}: {
		backups: LinkedWorldBackup[];
		/** The game the server has after the rollback, as a sentence names it. */
		game: string;
		/** The chosen backup, '' while none is. */
		value?: string;
	} = $props();

	const severalWorlds = $derived(new Set(backups.map((backup) => backup.world_name)).size > 1);

	/** What tells backup from the others, in one line. */
	function describe(backup: LinkedWorldBackup): string {
		return [
			formatInstant(backup.created_at),
			backupAge(backup.created_at, Date.now()),
			backup.trigger?.replaceAll('_', ' '),
			severalWorlds && backup.world_name,
			backup.size_bytes && formatBytes(backup.size_bytes),
			!backup.consistent && 'best-effort',
			backup.available === false && 'unavailable',
			backup.fits_game === false && `${game || 'the game'} cannot read it`
		]
			.filter(Boolean)
			.join(' · ');
	}
</script>

<!-- The world backups a rollback can restore, those that suit it best first. It takes one line for any number. -->
<NativeSelect
	class="w-full max-w-xl"
	aria-label="World backup to restore"
	data-testid="rollback-worlds"
	bind:value
>
	<option value="" disabled>Choose a backup</option>
	{#each worldGroups(backups) as group (group.label)}
		<optgroup label={group.label}>
			{#each group.backups as backup (backup.id)}
				<option value={backup.id} disabled={!restorable(backup)}>{describe(backup)}</option>
			{/each}
		</optgroup>
	{/each}
</NativeSelect>
