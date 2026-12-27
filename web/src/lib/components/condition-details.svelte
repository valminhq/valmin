<script lang="ts">
	import { resolve } from '$app/paths';
	import type { InboxItem, InboxKind } from '#lib/api/inbox.js';
	import { CONDITION_SENTENCE, conditionAgeWords, conditionDetail } from '#lib/conditions.js';
	import { serverSections } from '#lib/nav.js';
	import { session } from '#lib/state/session.svelte.js';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	let { items }: { items: InboxItem[] } = $props();

	/** The server tab a condition is acted on, for the kinds that have one. */
	const tabs: Partial<Record<InboxKind, { segment: 'backups' | 'mods'; label: string }>> = {
		stale_backup: { segment: 'backups', label: 'Open backups' },
		backup_attention: { segment: 'backups', label: 'Open backups' },
		mods_failed: { segment: 'mods', label: 'Open mods' },
		world_not_loaded: { segment: 'backups', label: 'Open backups' }
	};

	/** Where a condition is acted on, or null when there is nowhere to go or the reader does not
	 * have that tab. The rest are read on the server's own page, which the card already links to. */
	function destination(item: InboxItem): { href: string; label: string } | null {
		const id = item.instance_id;
		if (!id) return null;
		if (item.kind === 'update_available') {
			return { href: resolve('/instances/[id]', { id }), label: 'Open the server' };
		}
		const tab = tabs[item.kind];
		const held = serverSections(session.allowed(id));
		if (!tab || !held.some((section) => section.segment === tab.segment)) return null;
		return { href: resolve(`/instances/[id]/${tab.segment}`, { id }), label: tab.label };
	}
</script>

<!-- What each condition chip on a server's card means, with its numbers and its age. -->
<ul class="grid max-w-3xl gap-2 text-sm">
	{#each items as item (item.kind)}
		{@const detail = conditionDetail(item)}
		{@const link = destination(item)}
		<li class="flex gap-2">
			{#if item.severity === 'critical'}
				<TriangleAlert class="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
			{/if}
			<span class="grid gap-0.5">
				<!-- The separator is written out because the whitespace around a block tag is
				     trimmed, and a sentence running into its detail is what that produces. -->
				<span
					>{CONDITION_SENTENCE[item.kind]}{#if detail}{' · ' + detail}{/if}</span
				>
				<span class="text-xs text-muted-foreground">
					open {conditionAgeWords(item)}
					{#if link}
						·
						<!-- Already resolved by destination(), which the rule cannot see through. -->
						<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -->
						<a class="underline" href={link.href}>{link.label}</a>
					{/if}
				</span>
			</span>
		</li>
	{/each}
</ul>
