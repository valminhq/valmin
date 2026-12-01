<!-- The fields of one grant being given: base access with what it includes, the extra
     capabilities with their risk, and the access both allow together. Roles, capabilities and
     what each implies come from the daemon's vocabulary. -->
<script lang="ts">
	import {
		actionLabel,
		capitalise,
		describeAccess,
		describeGrant,
		impliedActions,
		roleActions,
		roleLabel,
		withPerm,
		type GrantVocabulary
	} from '#lib/access.js';
	import type { GrantRole } from '#lib/api/grants.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Label } from '#lib/components/ui/label/index.js';

	let {
		vocabulary,
		id,
		role = $bindable(),
		perms = $bindable([])
	}: {
		vocabulary: GrantVocabulary;
		/** The base access select's id, which its label points at. */
		id: string;
		/** The chosen base role; left unset, it starts as the first, narrowest role the daemon lists. */
		role: GrantRole | undefined;
		perms: string[];
	} = $props();

	$effect.pre(() => {
		if (role === undefined) role = vocabulary.roles[0]?.role;
	});

	const implied = $derived(impliedActions(vocabulary.extra_capabilities, perms));
</script>

<div class="grid gap-2">
	<Label for={id}>Base access</Label>
	<Select.Root type="single" bind:value={role}>
		<Select.Trigger {id} class="sm:max-w-xs">{roleLabel(role ?? '')}</Select.Trigger>
		<Select.Content>
			{#each vocabulary.roles as option (option.role)}
				<Select.Item value={option.role}>{roleLabel(option.role)}</Select.Item>
			{/each}
		</Select.Content>
	</Select.Root>
	<p class="text-sm text-muted-foreground">{describeAccess(roleActions(vocabulary, role ?? ''))}</p>
</div>

<fieldset class="grid gap-3">
	<legend class="text-sm font-medium">Extra capabilities</legend>
	{#each vocabulary.extra_capabilities as extra (extra.action)}
		<Label class="items-start gap-3 font-normal">
			<input
				type="checkbox"
				class="mt-1 size-4 accent-primary"
				checked={perms.includes(extra.action) || implied.includes(extra.action)}
				disabled={implied.includes(extra.action)}
				onchange={(event) => (perms = withPerm(perms, extra.action, event.currentTarget.checked))}
			/>
			<span class="grid gap-1">
				<span>{capitalise(actionLabel(extra.action))}</span>
				<span class="text-xs text-muted-foreground">{extra.risk}</span>
			</span>
		</Label>
	{/each}
</fieldset>

<p class="text-sm" aria-live="polite">
	<span class="font-medium">Effective access:</span>
	{describeGrant(vocabulary, role ?? '', perms)}
</p>
