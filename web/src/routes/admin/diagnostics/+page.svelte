<script lang="ts">
	import { formatBytes } from '#lib/format.js';
	import PageHeader from '#lib/components/page-header.svelte';
	import { pageWide } from '#lib/layout.js';
	import { formatInstant } from '#lib/api/schedules.js';
	import { resolve } from '$app/paths';
	import { untrack } from 'svelte';
	import {
		diagnostics,
		type DiagnosticCheck,
		type DiagnosticInstance,
		type DiagnosticsReport
	} from '#lib/api/admin.js';
	import { api } from '#lib/api/client.js';
	import type { Job } from '#lib/api/types.js';
	import { actions } from '#lib/api/instances.js';
	import { session } from '#lib/state/session.svelte.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import { successText, warningText } from '#lib/tone.js';
	import JobDetail from '#lib/components/job-detail.svelte';
	import JobProgress from '#lib/components/job-progress.svelte';
	import Problem from '#lib/components/problem.svelte';
	import Download from '@lucide/svelte/icons/download';
	import RefreshCw from '@lucide/svelte/icons/refresh-cw';

	let problemsOnly = $state(false);
	let selectedJob = $state<Job | null>(null);
	let jobFailure = $state<unknown>(null);
	let jobLoading = $state(false);
	let report = $state<DiagnosticsReport | null>(null);
	let loading = $state(true);
	let jobId = $state<string | null>(null);
	let deepRunning = $state(false);
	let failure = $state<unknown>(null);

	// Rendered from allowed_actions, never from a role name (F3).
	const allowed = $derived(session.allowedGlobally().includes(actions.panelSettings));
	const statusLabels = { ok: 'Passed', warn: 'Warning', fail: 'Failed', unknown: 'Not measured' };
	const sourceLabels = {
		live: 'Live check',
		startup: 'Checked at startup',
		job: 'Background check',
		config: 'Configuration'
	};

	// Grouped in the backend's order, each group's problems apart from its passing checks.
	const groups = $derived.by(() => {
		const out: Array<{ name: string; problems: DiagnosticCheck[]; passing: DiagnosticCheck[] }> =
			[];
		for (const check of report?.checks ?? []) {
			let bucket = out.find((group) => group.name === check.group);
			if (!bucket) out.push((bucket = { name: check.group, problems: [], passing: [] }));
			(check.status === 'ok' ? bucket.passing : bucket.problems).push(check);
		}
		return problemsOnly ? out.filter((group) => group.problems.length > 0) : out;
	});

	const counts = $derived.by(() => {
		const tally = { ok: 0, warn: 0, fail: 0, unknown: 0 };
		for (const check of report?.checks ?? []) tally[check.status]++;
		return tally;
	});

	const serversWithProblems = $derived(
		(report?.instances ?? []).filter((row) => serverHasProblems(row)).length
	);
	const visibleServers = $derived(
		(report?.instances ?? []).filter((row) => !problemsOnly || serverHasProblems(row))
	);
	/** One line for the whole report: what needs attention first, then what passed. */
	const verdict = $derived.by(() => {
		const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;
		const issues = [
			counts.fail && `${counts.fail} failing`,
			counts.warn && plural(counts.warn, 'warning'),
			counts.unknown && `${counts.unknown} not measured`,
			serversWithProblems && `${plural(serversWithProblems, 'server')} with problems`
		].filter(Boolean);
		if (!report?.checks.length) return 'This report holds no checks.';
		if (issues.length === 0) return `Everything passing: ${plural(counts.ok, 'check')}.`;
		return `${issues.join(', ')}; ${plural(counts.ok, 'check')} passing.`;
	});
	const verdictTone = $derived(
		counts.fail
			? 'text-destructive'
			: counts.warn || counts.unknown || serversWithProblems
				? warningText
				: report?.checks.length
					? successText
					: 'text-muted-foreground'
	);

	function serverHasProblems(row: DiagnosticInstance): boolean {
		return !!(
			row.state === 'error' ||
			row.restart_required ||
			row.mods_error ||
			row.inspection_error ||
			row.port_issue ||
			row.image_issue ||
			row.runtime_issue ||
			row.oom_killed ||
			(row.exit_code != null && row.exit_code !== 0) ||
			(row.restart_count ?? 0) > 0 ||
			(row.running && (!row.log_reader_attached || row.server_free_bytes == null)) ||
			report?.failed_jobs?.some((job) => job.instance_id === row.id)
		);
	}
	function bytes(value: number | null) {
		if (value == null) return 'Not measured';
		return formatBytes(value);
	}
	async function openJob(id: string) {
		selectedJob = null;
		jobFailure = null;
		jobLoading = true;
		try {
			selectedJob = await api.get<Job>(`/jobs/${encodeURIComponent(id)}`);
		} catch (err) {
			jobFailure = err;
		} finally {
			jobLoading = false;
		}
	}

	async function load() {
		failure = null;
		loading = true;
		try {
			report = await diagnostics.read();
		} catch (err) {
			failure = err;
		} finally {
			loading = false;
		}
	}

	async function runDeep() {
		failure = null;
		deepRunning = true;
		try {
			jobId = (await diagnostics.run()).job_id;
		} catch (err) {
			failure = err;
			deepRunning = false;
		}
	}

	function onDeepFinished() {
		deepRunning = false;
		void load();
	}

	function badge(status: DiagnosticCheck['status']) {
		if (status === 'fail') return 'destructive';
		if (status === 'warn') return 'warning';
		return 'outline';
	}

	function when(at: string | undefined) {
		if (!at) return 'Not measured';
		const date = new Date(at);
		if (Number.isNaN(date.getTime())) return 'Not measured';
		return formatInstant(date, { second: '2-digit' });
	}

	$effect(() => {
		if (allowed) void load();
		else loading = false;
	});
</script>

{#snippet checkRow(check: DiagnosticCheck)}
	<div class="grid gap-1 py-3">
		<div class="flex flex-wrap items-center gap-2">
			<Badge variant={badge(check.status)}>{statusLabels[check.status]}</Badge>
			<span class="text-sm font-medium">{check.title}</span>
			<span class="ml-auto text-xs text-muted-foreground">
				{sourceLabels[check.source]}{#if check.measured_at}
					{' · ' + when(check.measured_at)}{/if}
			</span>
		</div>
		<p class="text-sm">{check.detail}</p>
		{#if check.last_successful_sync_at}
			<p class="text-sm">Last successful sync: {when(check.last_successful_sync_at)}</p>
		{/if}
		{#if check.diagnostic}
			<pre
				class="overflow-x-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">{check.diagnostic}</pre>
		{/if}
		{#if check.remedy}
			<p class="text-sm text-muted-foreground">{check.remedy}</p>
		{/if}
		{#if check.docs}
			<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -->
			<a class="text-sm underline" href={check.docs} target="_blank" rel="noreferrer"
				>How to fix this</a
			>
		{/if}
	</div>
{/snippet}

<main class={pageWide}>
	<PageHeader title="Diagnostics">
		What this panel can and cannot reach, and the settings that decide whether it works. Every row
		says where its answer came from.
	</PageHeader>

	<Problem error={failure} />

	{#if !allowed}
		<p class="text-sm text-muted-foreground">Diagnostics are not available to you.</p>
	{:else}
		<p class={['font-medium', verdictTone]} aria-live="polite">{report ? verdict : ''}</p>
		<div class="flex flex-wrap items-center gap-3">
			<Button variant="outline" size="sm" onclick={load} disabled={loading}>
				<RefreshCw /> Refresh
			</Button>
			<Button variant="outline" size="sm" onclick={runDeep} disabled={deepRunning}>
				<RefreshCw /> Run deep checks
			</Button>
			<Button variant="outline" size="sm" href={diagnostics.bundleUrl()}>
				<Download /> Download support bundle
			</Button>
			<label class="flex items-center gap-2 text-sm">
				<input type="checkbox" class="size-4 accent-primary" bind:checked={problemsOnly} /> Show problems
				only
			</label>
		</div>

		<p class="text-sm text-muted-foreground">
			The deep checks start a throwaway container each to re-prove the host data root, the game
			network and Steam, and to test whether game servers can reach the cloud metadata service or
			your LAN, so they run as a job rather than on page load.
		</p>

		{#if jobId}
			<JobProgress {jobId} onfinish={onDeepFinished} />
		{/if}

		{#if loading && !report}
			<p class="text-sm text-muted-foreground">Loading…</p>
		{:else if report}
			{#if problemsOnly && groups.length === 0 && visibleServers.length === 0 && !report.failed_jobs?.length}
				<p class="text-sm text-muted-foreground">No problems found in this report.</p>
			{/if}
			{#if report.failed_jobs?.length}
				<Card.Root>
					<Card.Header
						><Card.Title>Failed operations</Card.Title><Card.Description
							>Latest failed job for each server and operation type.</Card.Description
						></Card.Header
					>
					<Card.Content class="grid gap-3">
						{#each report.failed_jobs as job (job.id)}
							<div class="flex flex-wrap items-center gap-3">
								<Button
									variant="outline"
									size="sm"
									disabled={jobLoading}
									onclick={() => openJob(job.id)}
									>View {job.kind.replaceAll('_', ' ')} failure</Button
								>
								{#if job.instance_id}
									<a
										class="text-sm underline"
										href={resolve('/instances/[id]', { id: job.instance_id })}
										>{report.instances.find((row) => row.id === job.instance_id)?.name ??
											'Open server'}</a
									>
								{/if}
							</div>
						{/each}
						<Problem error={jobFailure} />
						{#if jobLoading}<p class="text-sm text-muted-foreground">Loading job details…</p>{/if}
						{#if selectedJob}
							<div class="grid gap-2 rounded border p-3 text-sm" aria-live="polite">
								<p>{selectedJob.kind.replaceAll('_', ' ')} · {selectedJob.status}</p>
								<JobDetail job={selectedJob} />
							</div>
						{/if}
					</Card.Content>
				</Card.Root>
			{/if}
			{#if groups.length}
				<Card.Root>
					<Card.Header>
						<Card.Title>Checks</Card.Title>
					</Card.Header>
					<Card.Content class="grid gap-5">
						{#each groups as group, i (group.name)}
							<section class="grid gap-1" aria-labelledby={`check-group-${i}`}>
								<h3 id={`check-group-${i}`} class="text-sm font-semibold">{group.name}</h3>
								{#if group.problems.length}
									<ul class="divide-y">
										{#each group.problems as check (check.id)}
											<li>{@render checkRow(check)}</li>
										{/each}
									</ul>
								{/if}
								{#if group.passing.length && !problemsOnly}
									<details>
										<summary class="cursor-pointer py-1 text-sm text-muted-foreground">
											{group.passing.length} passing
										</summary>
										<ul class="divide-y">
											{#each group.passing as check (check.id)}
												<li>{@render checkRow(check)}</li>
											{/each}
										</ul>
									</details>
								{/if}
							</section>
						{/each}
					</Card.Content>
				</Card.Root>
			{/if}

			<Card.Root>
				<Card.Header>
					<Card.Title>Servers</Card.Title>
					<Card.Description>
						UDP ports as allocated against what the container engine publishes. This does not test
						reachability from the internet.
					</Card.Description>
				</Card.Header>
				<Card.Content>
					{#if visibleServers.length === 0}
						<p class="text-sm text-muted-foreground">
							{problemsOnly ? 'No server problems found.' : 'No servers yet.'}
						</p>
					{:else}
						<Table.Root>
							<Table.Header>
								<Table.Row>
									<Table.Head>Server</Table.Head>
									<Table.Head>State</Table.Head>
									<Table.Head>Allocated</Table.Head>
									<Table.Head>Published</Table.Head>
									<Table.Head>Mods</Table.Head>
									<Table.Head>Console</Table.Head>
								</Table.Row>
							</Table.Header>
							<Table.Body>
								{#each visibleServers as row (row.id)}
									<Table.Row class="align-top">
										<Table.Cell
											><a class="underline" href={resolve('/instances/[id]', { id: row.id })}
												>{row.name}</a
											>
											{#if row.image_issue}
												<div class="text-destructive">{row.image_issue}</div>
											{/if}
											{#if row.runtime_issue}
												<div class="text-destructive">{row.runtime_issue}</div>
											{/if}</Table.Cell
										>
										<Table.Cell>
											{row.state.charAt(0).toUpperCase() + row.state.slice(1).replaceAll('_', ' ')}
											{#if row.restart_required}
												<Badge variant="secondary">restart required</Badge>
											{:else if row.pending_restart}
												<Badge variant="outline">pending restart</Badge>
											{/if}
										</Table.Cell>
										<Table.Cell class="tabular-nums">{row.expected_ports.join(', ')}</Table.Cell>
										<Table.Cell class="tabular-nums">
											{row.inspection_error
												? 'Could not check'
												: row.bound_ports?.length
													? row.bound_ports.join(', ')
													: 'None'}
											{#if row.port_issue}
												<span class="text-destructive">{row.port_issue}</span>
											{/if}
										</Table.Cell>
										<Table.Cell class="tabular-nums"
											>{row.mods_error ? 'Could not check' : row.mods.toLocaleString()}</Table.Cell
										>
										<Table.Cell>
											{row.running ? (row.log_reader_attached ? 'attached' : 'not attached') : '—'}
										</Table.Cell>
									</Table.Row>
									<Table.Detail colspan={6}>
										<!-- Opened once, when the row appears: a refresh keeps what the reader chose. -->
										<details
											{@attach (el) => {
												el.open = untrack(() => serverHasProblems(row));
											}}
										>
											<summary class="cursor-pointer text-muted-foreground">
												Free space, restarts and links <span class="sr-only">for {row.name}</span>
											</summary>
											<dl class="mt-1 grid gap-x-6 gap-y-1 sm:grid-cols-[auto_1fr]">
												<dt class="text-muted-foreground">Last reported free space</dt>
												<dd>{bytes(row.server_free_bytes)}</dd>
												<dt class="text-muted-foreground">Container restarts</dt>
												<dd>
													{row.inspection_error
														? 'Could not check'
														: (row.restart_count?.toLocaleString() ?? 'Not measured')}
												</dd>
												<dt class="text-muted-foreground">Last exit</dt>
												<dd>
													{row.inspection_error
														? 'Could not check'
														: row.exit_code == null
															? 'No exit recorded'
															: `Code ${row.exit_code}${row.oom_killed ? ' · Out of memory' : ''} · ${when(row.finished_at)}`}
												</dd>
											</dl>
											{#if row.mods_error}<p class="mt-2 break-words text-destructive">
													Could not read installed mods: {row.mods_error}
												</p>{/if}
											{#if row.inspection_error}<p class="mt-2 break-words text-destructive">
													Could not inspect container: {row.inspection_error}
												</p>{/if}
											<div class="mt-2 flex flex-wrap gap-x-4">
												<a class="underline" href={resolve('/instances/[id]', { id: row.id })}
													>Open server and console</a
												>
												<a
													class="underline"
													href={resolve('/instances/[id]/backups', { id: row.id })}>Open backups</a
												>
												<a class="underline" href={resolve('/instances/[id]/mods', { id: row.id })}
													>Open mods</a
												>
											</div>
										</details>
									</Table.Detail>
								{/each}
							</Table.Body>
						</Table.Root>
					{/if}
				</Card.Content>
			</Card.Root>

			{#if !problemsOnly}
				<Card.Root>
					<Card.Header>
						<Card.Title>Build</Card.Title>
					</Card.Header>
					<Card.Content class="text-sm">
						<dl class="grid gap-x-6 gap-y-2 sm:grid-cols-[auto_1fr]">
							<dt class="text-muted-foreground">Version</dt>
							<dd>{report.build.version}</dd>
							<dt class="text-muted-foreground">Commit</dt>
							<dd class="font-mono" title={report.build.commit}>
								{report.build.commit ? report.build.commit.slice(0, 12) : 'Not available'}
							</dd>
							<dt class="text-muted-foreground">Go version</dt>
							<dd>{report.build.go.replace(/^go/, '')}</dd>
							<dt class="text-muted-foreground">Started</dt>
							<dd>{when(report.started_at)}</dd>
							<dt class="text-muted-foreground">Report generated</dt>
							<dd>{when(report.generated_at)}</dd>
							<dt class="text-muted-foreground">Database migrations</dt>
							<dd>{report.migrations.length.toLocaleString()} applied</dd>
						</dl>
					</Card.Content>
				</Card.Root>
			{/if}
		{/if}
	{/if}
</main>
