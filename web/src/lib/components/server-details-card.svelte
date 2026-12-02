<script lang="ts">
	import * as Card from '#lib/components/ui/card/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import Field from '#lib/components/field.svelte';

	/** The new server's names and password, each with the problem the daemon reported for it. */
	let {
		name = $bindable(),
		serverName = $bindable(),
		worldName = $bindable(),
		password = $bindable(),
		problem
	}: {
		name: string;
		serverName: string;
		worldName: string;
		password: string;
		problem: (field: string) => string | undefined;
	} = $props();
</script>

<Card.Root>
	<Card.Header
		><Card.Title>Server details</Card.Title><Card.Description
			>Choose the names and password for this server.</Card.Description
		></Card.Header
	>
	<Card.Content class="grid gap-4 sm:grid-cols-2">
		<Field
			id="name"
			label="Panel name"
			required
			hint="What this server is called in the panel."
			error={problem('name')}
		>
			{#snippet children(field)}
				<Input id="name" bind:value={name} placeholder="Friday Vikings" {...field} />
			{/snippet}
		</Field>

		<Field
			id="server_name"
			label="Server name"
			required
			hint="What players see in the server browser."
			error={problem('server_name')}
		>
			{#snippet children(field)}
				<Input id="server_name" bind:value={serverName} {...field} />
			{/snippet}
		</Field>

		<Field
			id="world_name"
			label="World name"
			required
			hint="The save to create, or the name of an existing world to import."
			error={problem('world_name')}
		>
			{#snippet children(field)}
				<Input id="world_name" bind:value={worldName} {...field} />
			{/snippet}
		</Field>

		<Field
			id="password"
			label="Server password"
			required
			hint="Players need this to join. It must not appear inside the server or world name."
			error={problem('password')}
		>
			{#snippet children(field)}
				<Input
					id="password"
					type="password"
					autocomplete="new-password"
					bind:value={password}
					{...field}
				/>
			{/snippet}
		</Field>
	</Card.Content>
</Card.Root>
