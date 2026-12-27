<script lang="ts">
	import type { Backup } from '#lib/api/backups.js';
	import { formatBytes, formatInstant } from '#lib/format.js';
	import { backupAge, worldCheckNote, type RecoveryPoints } from '#lib/backup-points.js';
	import { warningBox } from '#lib/tone.js';

	/**
	 * The newest backup and the newest consistent one, unless the first row already shows both.
	 * firstId is the first row's archive; more is whether older backups are still to load; now is
	 * the clock ages are measured against.
	 */
	let {
		points,
		firstId,
		more,
		canCreate,
		now
	}: {
		points: RecoveryPoints;
		firstId: string | undefined;
		more: boolean;
		canCreate: boolean;
		now: number;
	} = $props();
</script>

{#snippet point(label: string, archive: Backup, note: string)}
	<div class="grid gap-0.5 rounded-lg border bg-muted/40 p-4">
		<span class="text-xs text-muted-foreground">{label}</span>
		<span class="font-medium">
			{formatInstant(archive.created_at)}
			<span class="font-normal text-muted-foreground">
				· {backupAge(archive.created_at, now)}
			</span>
		</span>
		<span class="text-xs text-muted-foreground">
			{note} · {worldCheckNote(archive)} · {formatBytes(archive.size_bytes)} · {archive.trigger.replaceAll(
				'_',
				' '
			)}
		</span>
		{#if archive.confirmed_at}
			<span class="text-xs text-muted-foreground" data-testid="recovery-point-unchanged">
				World unchanged as of {formatInstant(archive.confirmed_at)} · {backupAge(
					archive.confirmed_at,
					now
				)}
			</span>
		{/if}
	</div>
{/snippet}

{#if points.newest && !(points.newestConsistent?.id === points.newest.id && firstId === points.newest.id)}
	<div class="grid gap-3 sm:grid-cols-2" data-testid="recovery-points">
		{@render point(
			'Newest backup',
			points.newest,
			points.newest.consistent ? 'Consistent' : 'Best-effort, copied while running'
		)}
		{#if points.newestConsistent?.id === points.newest.id}
			<!-- The freshest is the consistent one; nothing more to name. -->
		{:else if points.newestConsistent}
			{@render point('Newest consistent backup', points.newestConsistent, 'Consistent')}
		{:else}
			<div
				class={['grid gap-0.5 rounded-lg border p-4', warningBox]}
				data-testid="no-consistent-backup"
			>
				<span class="text-xs">Newest consistent backup</span>
				<span class="font-medium">None</span>
				<span class="text-xs">
					{#if more}
						None among the backups loaded so far. Load older backups to look further.
					{:else}
						Every backup here was copied while the server was running and may not restore.{canCreate
							? ' Use Stop and back up to make one.'
							: ''}
					{/if}
				</span>
			</div>
		{/if}
	</div>
{:else if !points.newest}
	<div class="grid gap-0.5 rounded-lg border bg-muted/40 p-4">
		<span class="text-xs text-muted-foreground">Newest backup</span>
		<span class="font-medium">Nothing has been backed up yet</span>
		<span class="text-xs text-muted-foreground">
			No panel backup archives yet. Check Worlds on disk below for other saved worlds.
		</span>
	</div>
{/if}
