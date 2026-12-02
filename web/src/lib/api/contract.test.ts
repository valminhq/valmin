import { describe, expect, it } from 'vitest';
import type { Backup } from '#lib/api/backups.js';
import type { Instance } from '#lib/api/instances.js';
import type { Job, MyPermissions, Page, User } from '#lib/api/types.js';
import { backup, instance, job } from '#lib/testing/daemon.js';
import api from './contract/api.json';

// The response types checked against what the daemon sends. The Go tests write ./contract
// (`make contract`): `full` carries every key a view can send, `zero` what an empty row sends.
// These assignments are checked by svelte-check, which names the field that no longer matches:
// - a full or zero view not assignable: a type or nullability mismatch, or a required field
//   the daemon can leave out;
// - a key in the Record: a field the daemon never sends, or one it always sends that the type
//   marks optional.

/** T as JSON carries it: literal unions widened to their primitive. */
type Wire<T> = T extends string
	? string
	: T extends number
		? number
		: T extends boolean
			? boolean
			: T extends readonly (infer U)[]
				? Wire<U>[]
				: T extends object
					? { [K in keyof T]: Wire<T[K]> }
					: T;

/** Keys of T the daemon never sends, and keys it always sends that T marks optional. */
type Drift<T, Full, Zero> =
	| Exclude<keyof T, keyof Full>
	| { [K in keyof T & keyof Zero]-?: undefined extends T[K] ? K : never }[keyof T & keyof Zero];

type Views = typeof api.views;
type Checked<T, V extends keyof Views> = [
	Wire<T>,
	Wire<T>,
	Record<Drift<T, Views[V]['full'], Views[V]['zero']>, never>
];

const v = api.views;
const _instance: Checked<Instance, 'instance'> = [v.instance.full, v.instance.zero, {}];
const _job: Checked<Job, 'job'> = [v.job.full, v.job.zero, {}];
const _user: Checked<User, 'user'> = [v.user.full, v.user.zero, {}];
const _permissions: Checked<MyPermissions, 'permissions'> = [
	v.permissions.full,
	v.permissions.zero,
	{}
];
const _backup: Checked<Backup, 'backup'> = [v.backup.full, v.backup.zero, {}];
const _page: Checked<Page<unknown>, 'page'> = [v.page.full, v.page.zero, {}];

describe('screen test builders', () => {
	it.each([
		['instance', instance(), v.instance.full],
		['job', job(), v.job.full],
		['backup', backup(), v.backup.full]
	])('%s carries only keys the daemon sends', (_name, built, full) => {
		expect(Object.keys(built).filter((key) => !(key in full))).toEqual([]);
	});
});
