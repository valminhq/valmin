<script lang="ts">
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { configs } from '#lib/api/configs.js';
	import { ApiError } from '#lib/api/errors.js';
	import type { TextResource } from '#lib/api/client.js';
	import { diffLines, hunks } from '#lib/diff.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import SaveFooter from '#lib/components/save-footer.svelte';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import { unsaved } from '#lib/state/dirty.svelte.js';
	import { latestCall } from '#lib/latest.js';
	import Problem from '#lib/components/problem.svelte';
	import DiffView from '#lib/components/diff-view.svelte';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';

	/**
	 * The file as text, for what the form cannot express. The ETag read with the bytes is held
	 * and sent back as `If-Match`, without which this full replacement would silently overwrite
	 * another editor's save (`11 §1.1`).
	 */
	let {
		id,
		file,
		editable,
		revision,
		onsaved
	}: {
		id: string;
		file: string;
		editable: boolean;
		/** The id of the kept version to diff against, or null for none. Chosen once for the whole
		 * screen so this view and the form compare against the same one. */
		revision: string | null;
		/** Called after a save lands, so the typed form re-reads rather than keeping a schema
		 * parsed from bytes that are gone (F4). */
		onsaved: () => void;
	} = $props();

	let text = $state('');
	let saved = $state('');
	let etag = $state('');
	let loading = $state(true);
	let saving = $state(false);
	let failure = $state<unknown>(null);

	/** What is on disk now, fetched after a refused save. Offered, never merged or written on its
	 * own: which version survives is the operator's call. */
	let conflict = $state<TextResource | null>(null);

	const changed = $derived(text !== saved);
	unsaved(() => changed);

	/** The kept version's own bytes, or null when nothing is being compared. */
	let reference = $state<string | null>(null);

	/** Against the editor rather than the file, so an unsaved edit shows in the diff as what it
	 * will be. Recomputed per keystroke. */
	const groups = $derived(reference === null ? [] : hunks(diffLines(reference, text)));
	const changedLines = $derived(
		groups.reduce((n, group) => n + group.filter((line) => line.kind !== 'same').length, 0)
	);

	$effect(() => {
		void load();
	});

	$effect(() => {
		void loadReference(revision);
	});

	async function loadReference(rev: string | null) {
		if (rev === null) {
			reference = null;
			return;
		}
		const read = await configs.readRawRevision(id, file, rev).catch(() => null);
		// A later choice may have been made while this one was read.
		if (rev === revision) reference = read?.text ?? null;
	}

	function take(read: TextResource) {
		text = read.text;
		saved = read.text;
		etag = read.etag;
		conflict = null;
	}

	const latest = latestCall();

	/** Reads the file and its ETag. Only the newest of overlapping reads lands. */
	async function load() {
		const current = latest();
		loading = true;
		try {
			const read = await configs.readRaw(id, file);
			if (!current()) return;
			take(read);
			failure = null;
		} catch (err) {
			if (current()) failure = err;
		} finally {
			if (current()) loading = false;
		}
	}

	/** Re-reads the file after something else wrote it, unless the editor holds typed text:
	 * that text keeps its ETag, so saving it shows the usual conflict. */
	export function refresh() {
		if (!changed) void load();
	}

	async function save() {
		saving = true;
		failure = null;
		conflict = null;
		try {
			take(await configs.writeRaw(id, file, text, etag));
			onsaved();
		} catch (err) {
			failure = err;
			if (err instanceof ApiError && err.code === 'stale_write') {
				conflict = await configs.readRaw(id, file).catch(() => null);
			}
		} finally {
			saving = false;
		}
	}

	function discard() {
		text = saved;
		failure = null;
	}

	/** Drop this edit and continue from the version that was already on disk. */
	function theirs() {
		if (conflict) take(conflict);
		failure = null;
	}

	/** Save over the other version, having been shown it. A second deliberate write, on the ETag
	 * the conflict supplied. */
	async function mine() {
		if (!conflict) return;
		etag = conflict.etag;
		conflict = null;
		await save();
	}
</script>

<div class="grid gap-3">
	<Problem error={failure} />

	{#if conflict}
		<Alert.Root variant="destructive">
			<TriangleAlert />
			<Alert.Title>Nothing was saved</Alert.Title>
			<Alert.Description class="grid gap-3 [&_p:not(:last-child)]:mb-0">
				<p>
					The file changed after you opened it. Review the saved version below. Discard your edits
					to use that version, or overwrite the saved file with your edits.
				</p>
				<Textarea
					class="h-48 font-mono text-xs md:text-xs"
					readonly
					aria-label="The file as it is on disk now"
					value={conflict.text}
				></Textarea>
				<div class="flex flex-wrap gap-2">
					<Button variant="outline" size="sm" onclick={theirs}>Discard my edits</Button>
					<Button variant="outline" size="sm" onclick={mine}>Overwrite saved file</Button>
				</div>
			</Alert.Description>
		</Alert.Root>
	{/if}

	{#if reference !== null && !loading}
		<!--
			Line by line, unlike the form's by-setting comparison: a changed comment, a reordered
			section or a line the schema never modelled shows up only here.
		-->
		<div class="grid gap-3 rounded-md border p-4">
			<div class="flex flex-wrap items-center justify-between gap-2">
				<p class="text-sm text-muted-foreground">
					{changedLines === 0
						? 'Identical to the version being compared.'
						: `${changedLines} ${changedLines === 1 ? 'line differs' : 'lines differ'} from the version being compared.`}
				</p>
				{#if groups.length > 0}
					<Button
						variant="outline"
						size="sm"
						disabled={!editable}
						onclick={() => (text = reference ?? text)}
					>
						Load compared version
					</Button>
				{/if}
			</div>

			{#if groups.length > 0}
				<DiffView {groups} />
			{/if}
		</div>
	{/if}

	{#if loading}
		<p class="text-sm text-muted-foreground">Loading…</p>
	{:else}
		<!--
			No validation and no widgets. The daemon still refuses the write on a running server and
			still keeps the previous bytes beside the file.
		-->
		<Textarea
			class="h-[32rem] font-mono text-xs whitespace-pre md:text-xs"
			spellcheck="false"
			autocapitalize="off"
			aria-label="{file} as text"
			disabled={!editable}
			bind:value={text}
		></Textarea>

		<SaveFooter
			saveLabel="Save file"
			{changed}
			busy={saving}
			invalid={!editable || !etag}
			ondiscard={discard}
			onsave={save}
		/>
	{/if}
</div>
