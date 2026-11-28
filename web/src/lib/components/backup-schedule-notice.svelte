<script lang="ts">
	import { resolve } from '$app/paths';
	import { actions, type Instance } from '#lib/api/instances.js';
	import { dailyBackup, schedules, type Schedule } from '#lib/api/schedules.js';
	import { latestCall } from '#lib/latest.js';
	import { session } from '#lib/state/session.svelte.js';
	import { socket } from '#lib/socket/index.svelte.js';
	import { topics } from '#lib/socket/messages.js';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Problem from '#lib/components/problem.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	let { instance }: { instance: Pick<Instance, 'id' | 'backup_on_restart' | 'test_of'> } = $props();

	/** This server's schedules, or null until they have been read. */
	let own = $state<Schedule[] | null>(null);
	let busy = $state(false);
	let failure = $state<unknown>(null);
	const id = $derived(instance.id);
	const canBackUp = $derived(session.allowed(id).includes(actions.backupsCreate));
	// Only someone who could act on the notice, on a server that is not a test copy, reads them.
	const watching = $derived(canBackUp && !instance.test_of);

	const latest = latestCall();

	/** Reads this server's schedules. A failed read keeps the last answer, or none. */
	async function load(id: string) {
		const current = latest();
		try {
			const page = await schedules.list();
			if (current()) own = page.items.filter((s) => s.instance_id === id);
		} catch {
			// Retried on the next signal or reconnect.
		}
	}

	$effect(() => {
		if (!watching) return;
		own = null;
		failure = null;
		const off = socket.subscribe(topics.state(id), (m) => {
			if (m.type === 'maintenance') void load(id);
		});
		const unhook = socket.onConnected(() => void load(id));
		void load(id);
		return () => {
			off();
			unhook();
		};
	});

	/** Whether s takes a backup of this server when it runs. */
	function backsUp(s: Schedule): boolean {
		if (!s.enabled) return false;
		const steps = s.steps ?? [];
		if (s.kind === 'backup' || steps.some((step) => step.type === 'backup')) return true;
		return (
			instance.backup_on_restart &&
			(s.kind === 'restart' ||
				steps.some((step) => step.type === 'stop' || step.type === 'restart'))
		);
	}

	const shown = $derived(watching && own !== null && !own.some(backsUp));

	/** Adds the daily backup schedule the notice offers. */
	async function add() {
		const target = id;
		busy = true;
		failure = null;
		try {
			const created = await schedules.create(dailyBackup(target));
			if (id !== target) return;
			// A read still in flight may predate the new row.
			latest();
			own = [...(own ?? []), created];
		} catch (err) {
			if (id === target) failure = err;
		} finally {
			busy = false;
		}
	}
</script>

{#if shown}
	<Alert.Root>
		<TriangleAlert />
		<Alert.Title>No automatic backups</Alert.Title>
		<Alert.Description class="[&_p:not(:last-child)]:mb-0">
			<div class="grid gap-3">
				<p>If the world breaks, only a backup made by hand can bring it back.</p>
				<Problem error={failure} />
				<div class="flex flex-wrap items-center gap-3">
					<Button size="sm" disabled={busy} onclick={add}>Back up every day at 04:00</Button>
					<span class="text-sm text-muted-foreground">
						Waits until nobody is playing. Change it under
						<a class="underline" href={resolve('/instances/[id]/maintenance', { id })}
							>Maintenance</a
						>.
					</span>
				</div>
			</div>
		</Alert.Description>
	</Alert.Root>
{/if}
