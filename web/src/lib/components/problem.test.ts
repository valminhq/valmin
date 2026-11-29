import { describe, expect, it } from 'vitest';
import { render } from 'svelte/server';
import { ApiError, NetworkError } from '#lib/api/errors.js';
import Problem from './problem.svelte';

describe('visible errors', () => {
	it('renders validation details without a support reference', () => {
		const error = new ApiError(422, {
			code: 'validation_failed',
			message: 'Some values are invalid. Check the validation details.',
			details: {
				fields: [
					{ field: 'server_name', code: 'required', message: 'Enter a server name.' },
					{ field: 'password', code: 'too_short', message: 'Use at least 5 characters.' }
				]
			},
			request_id: 'req-validation'
		});
		const { body } = render(Problem, { props: { error } });
		expect(body).toContain('server name:');
		expect(body).toContain('Enter a server name.');
		expect(body).toContain('Use at least 5 characters.');
		expect(body).not.toContain('Request ID:');
	});

	it('gives a server error a support reference and a refusal none', () => {
		const failed = new ApiError(500, {
			code: 'internal',
			message: 'Valmin could not complete the action.',
			request_id: 'req-internal'
		});
		expect(render(Problem, { props: { error: failed } }).body).toContain('req-internal');

		const refused = new ApiError(409, {
			code: 'invalid_state',
			message: 'This server has no world on disk.',
			request_id: 'req-refused'
		});
		const { body } = render(Problem, { props: { error: refused } });
		expect(body).toContain('This server has no world on disk.');
		expect(body).not.toContain('Request ID:');
	});

	it('explains connection failures without exposing their cause', () => {
		const error = new NetworkError(new Error('private proxy details'));
		const { body } = render(Problem, { props: { error } });
		expect(body).toContain('Cannot connect to Valmin.');
		expect(body).not.toContain('private proxy details');
		expect(body).not.toContain('Request ID:');
	});

	it('keeps unexpected errors generic', () => {
		const { body } = render(Problem, { props: { error: new Error('/private/path') } });
		expect(body).toContain('Valmin could not complete the action.');
		expect(body).not.toContain('/private/path');
	});

	it('renders no alert without an error', () => {
		const { body } = render(Problem, { props: { error: null } });
		expect(body).not.toContain('role="alert"');
		expect(body).not.toContain('Request ID:');
	});
});
