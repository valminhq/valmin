import type { AddedFilesGroup, AddedFilesKind } from '#lib/api/instances.js';
import { plural } from '#lib/format.js';

/** How many added mods the summary names before it only counts them. */
const maxNamed = 3;

/** Names what groups hold in one line, such as "2 mods you added (Arena, Nordic), files of 3
 * installed mods and 4 other files". Empty when there are none. */
export function addedSummary(groups: readonly AddedFilesGroup[]): string {
	const of = (kind: AddedFilesKind) => groups.filter((group) => group.kind === kind);
	const mods = of('mod');
	const others = of('other').reduce((sum, group) => sum + group.file_count, 0);
	const parts = [
		of('loader').length > 0 ? 'the mod loader you added' : '',
		mods.length > 0 ? `${plural(mods.length, 'mod')} you added (${named(mods)})` : '',
		of('mod_files').length > 0 ? `files of ${plural(of('mod_files').length, 'installed mod')}` : '',
		others > 0 ? plural(others, 'other file') : ''
	].filter((part) => part !== '');
	const last = parts.pop() ?? '';
	return parts.length > 0 ? `${parts.join(', ')} and ${last}` : last;
}

/** The names of the first groups, with how many more there are. */
function named(groups: readonly AddedFilesGroup[]): string {
	const names = groups.slice(0, maxNamed).map((group) => group.name);
	const more = groups.length - names.length;
	return more > 0 ? `${names.join(', ')} and ${more} more` : names.join(', ');
}

/** What one group is called in the list of files. */
export function addedGroupLabel(group: AddedFilesGroup): string {
	const files = plural(group.file_count, 'file');
	switch (group.kind) {
		case 'loader':
			return `Mod loader, ${files}`;
		case 'mod':
			return `${group.name}, ${files}`;
		case 'mod_files':
			return `Files of ${group.name}, ${files}`;
		case 'other':
			return group.name === '' ? `Everything else, ${files}` : `${group.name}, ${files}`;
	}
}
