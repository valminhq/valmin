import { compile } from 'svelte/compiler';
import { describe, expect, it } from 'vitest';
import { compilerOptions } from '../../vite.config';

// The build compiles every component in runes mode, so none of these Svelte 4 idioms can be
// written; eslint-plugin-svelte cannot be told to enforce that, so it is held here.
const idioms: Array<[name: string, script: string, markup: string]> = [
	['export let', 'export let name = "x";', '{name}'],
	['a reactive statement', 'let x = 1;\n\t$: doubled = x * 2;', '{doubled}'],
	['$$props', 'const p = $$props;', '{p}']
];

describe('the build compiles components in runes mode', () => {
	it.each(idioms)('rejects %s', (_name, script, markup) => {
		const source = `<script lang="ts">\n\t${script}\n</script>\n\n<p>${markup}</p>\n`;
		expect(() => compile(source, { ...compilerOptions, filename: 'probe.svelte' })).toThrow();
	});

	it('accepts the same component written with runes', () => {
		const source = '<script lang="ts">\n\tlet { name } = $props();\n</script>\n\n<p>{name}</p>\n';
		expect(() => compile(source, { ...compilerOptions, filename: 'probe.svelte' })).not.toThrow();
	});
});
