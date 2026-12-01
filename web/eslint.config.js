import prettier from 'eslint-config-prettier';
import path from 'node:path';
import js from '@eslint/js';
import svelte from 'eslint-plugin-svelte';
import { defineConfig, includeIgnoreFile } from 'eslint/config';
import globals from 'globals';
import ts from 'typescript-eslint';

const gitignorePath = path.resolve(import.meta.dirname, '.gitignore');

export default defineConfig(
	includeIgnoreFile(gitignorePath),
	js.configs.recommended,
	ts.configs.strict,
	ts.configs.stylistic,
	svelte.configs.recommended,
	prettier,
	svelte.configs.prettier,
	{
		languageOptions: { globals: { ...globals.browser, ...globals.node } },
		rules: {
			// typescript-eslint strongly recommend that you do not use the no-undef lint rule on TypeScript projects.
			// see: https://typescript-eslint.io/troubleshooting/faqs/eslint/#i-get-errors-from-the-no-undef-rule-about-global-variables-not-being-defined-even-though-there-are-no-typescript-errors
			'no-undef': 'off',
			'@typescript-eslint/no-unused-vars': [
				'error',
				{ argsIgnorePattern: '^_', varsIgnorePattern: '^_' }
			],
			eqeqeq: ['error', 'smart'],
			'@typescript-eslint/consistent-type-imports': ['error', { disallowTypeAnnotations: false }],
			'@typescript-eslint/no-non-null-assertion': 'error',
			// Deleting a key from a $state record is how a reactive record drops an entry.
			'@typescript-eslint/no-dynamic-delete': 'off',
			// No-op defaults for optional callbacks are intended.
			'@typescript-eslint/no-empty-function': 'off',
			// api.del<void>() types a request that answers with no body.
			'@typescript-eslint/no-invalid-void-type': 'off',
			'svelte/prefer-const': 'error',
			'svelte/no-target-blank': 'error',
			'no-restricted-syntax': [
				'error',
				{
					selector: 'TSEnumDeclaration',
					message: 'Use an as const table and a union derived from it.'
				}
			],
			// The browser's dialog cannot say what is lost in the panel's words or style.
			'no-restricted-globals': [
				'error',
				{ name: 'confirm', message: 'Confirm with <DestructiveConfirm> instead.' }
			],
			// Over plain HTTP the clipboard is refused, and only CopyButton shows that.
			'no-restricted-properties': [
				'error',
				...['window', 'globalThis', 'self'].map((object) => ({
					object,
					property: 'confirm',
					message: 'Confirm with <DestructiveConfirm> instead.'
				})),
				{ property: 'clipboard', message: 'Copy with <CopyButton> instead.' }
			]
		}
	},
	{
		// The unsaved-changes guard must answer before a Back or Forward navigation continues,
		// which only the browser's own dialog can do.
		files: ['src/routes/+layout.svelte'],
		rules: { 'no-restricted-globals': 'off' }
	},
	{
		files: ['src/lib/components/copy-button.svelte', '**/*.test.ts'],
		rules: { 'no-restricted-properties': 'off' }
	},
	{
		// A test asserts what it set up, so a non-null assertion there states a fact.
		files: ['**/*.test.ts'],
		rules: { '@typescript-eslint/no-non-null-assertion': 'off' }
	},
	{
		files: ['**/*.svelte', '**/*.svelte.ts', '**/*.svelte.js'],
		languageOptions: {
			parserOptions: {
				projectService: true,
				extraFileExtensions: ['.svelte'],
				parser: ts.parser
			}
		},
		rules: {
			// Runes-only syntax is not checked here: eslint-plugin-svelte cannot be told the
			// compiler runs in runes mode. src/lib/lint-guard.test.ts holds it instead.
			'svelte/valid-compile': 'error',
			'svelte/button-has-type': 'error',
			'svelte/no-useless-mustaches': 'error',
			'svelte/require-each-key': 'error'
		}
	},
	{
		// The shadcn-svelte components are copied in from upstream and reconciled with its CLI,
		// so they keep upstream's style rather than this project's.
		files: ['src/lib/components/ui/**'],
		rules: {
			'svelte/button-has-type': 'off',
			'svelte/no-navigation-without-resolve': 'off',
			'@typescript-eslint/no-explicit-any': 'off'
		}
	}
);
