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
	ts.configs.recommended,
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
			'svelte/prefer-const': 'error',
			'svelte/no-target-blank': 'error'
		}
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
