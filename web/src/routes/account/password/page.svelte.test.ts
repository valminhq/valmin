import { fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { User } from '#lib/api/types.js';
import { session } from '#lib/state/session.svelte.js';
import { FakeDaemon, envelope } from '#lib/testing/daemon.js';
import { click } from '#lib/testing/interact.js';
import { goto } from '$app/navigation';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/socket/index.svelte.js', () => import('#lib/testing/socket.js'));

let daemon: FakeDaemon;

const ada: User = {
	id: 'u-1',
	username: 'ada',
	role: 'admin',
	disabled: false,
	owner: true,
	created_at: '2026-09-01T00:00:00Z',
	last_login_at: null,
	password_change_required: false,
	timezone: '',
	hour_cycle: '',
	date_order: ''
};

beforeEach(() => {
	daemon = new FakeDaemon();
	daemon.install();
	session.user = ada;
});

afterEach(() => {
	session.user = null;
	vi.mocked(goto).mockClear();
	vi.unstubAllGlobals();
});

async function fill(current: string, next: string, repeat: string) {
	await fireEvent.input(screen.getByLabelText('Current password'), { target: { value: current } });
	await fireEvent.input(screen.getByLabelText('New password'), { target: { value: next } });
	await fireEvent.input(screen.getByLabelText('Confirm new password'), {
		target: { value: repeat }
	});
}

const submit = () => screen.getByRole('button', { name: 'Change password' }) as HTMLButtonElement;

describe('the change password screen', () => {
	it('sends both passwords, confirms, clears the form and stays signed in', async () => {
		daemon.on('POST', '/me/password', () => new Response(null, { status: 204 }));
		render(Page);

		await fill('old-password', 'a-brand-new-password', 'a-brand-new-password');
		await click(submit());

		expect(await screen.findByText('Password changed')).toBeTruthy();
		const [sent] = daemon.requests('POST', '/me/password');
		expect(sent.body).toEqual({
			current_password: 'old-password',
			new_password: 'a-brand-new-password'
		});
		expect((screen.getByLabelText('Current password') as HTMLInputElement).value).toBe('');
		expect((screen.getByLabelText('New password') as HTMLInputElement).value).toBe('');
		expect(daemon.requests('POST', '/auth/logout')).toHaveLength(0);
		expect(session.user?.username).toBe('ada');
		expect(goto).not.toHaveBeenCalled();
	});

	it('holds the submit until the confirmation matches', async () => {
		render(Page);
		expect(submit().disabled).toBe(true);

		await fill('old-password', 'a-brand-new-password', 'a-brand-new-passwor');
		expect(screen.getByText('The passwords do not match.')).toBeTruthy();
		expect(submit().disabled).toBe(true);

		await fireEvent.input(screen.getByLabelText('Confirm new password'), {
			target: { value: 'a-brand-new-password' }
		});
		expect(screen.queryByText('The passwords do not match.')).toBeNull();
		expect(submit().disabled).toBe(false);
		expect(daemon.requests('POST', '/me/password')).toHaveLength(0);
	});

	it('reports a wrong current password and empties that field for another try', async () => {
		daemon.on('POST', '/me/password', () =>
			envelope(401, 'invalid_credentials', 'The current password is incorrect.')
		);
		render(Page);

		await fill('not-it', 'a-brand-new-password', 'a-brand-new-password');
		await click(submit());

		expect(await screen.findByText('The current password is incorrect.')).toBeTruthy();
		expect(screen.queryByText('Password changed')).toBeNull();
		expect((screen.getByLabelText('Current password') as HTMLInputElement).value).toBe('');
		expect((screen.getByLabelText('New password') as HTMLInputElement).value).toBe(
			'a-brand-new-password'
		);
	});

	it('names the field a validation failure rejected', async () => {
		daemon.on('POST', '/me/password', () =>
			envelope(422, 'validation_failed', 'Some values are invalid.', [
				{
					field: 'new_password',
					code: 'too_short',
					message: 'Password must be at least 8 characters.'
				}
			])
		);
		render(Page);

		await fill('old-password', 'short', 'short');
		await click(submit());

		expect(await screen.findByText(/Password must be at least 8 characters\./)).toBeTruthy();
		expect(screen.queryByText('Password changed')).toBeNull();
	});

	// An account whose password an administrator chose is told why it was sent here. Once the
	// password is replaced the request is cleared in this tab and the server list opens.
	it('asks for a password of one’s own when an administrator chose the current one', async () => {
		session.user = { ...ada, password_change_required: true };
		daemon.on('POST', '/me/password', () => new Response(null, { status: 204 }));
		render(Page);
		expect(screen.getByText('Choose your own password')).toBeTruthy();

		await fill('given-password', 'a-brand-new-password', 'a-brand-new-password');
		await click(submit());

		await waitFor(() => expect(goto).toHaveBeenCalledWith('/', { replace: true }));
		expect(session.user?.password_change_required).toBe(false);
		expect(screen.queryByText('Choose your own password')).toBeNull();
	});

	it('says nothing of the kind for an account that chose its own password', () => {
		render(Page);
		expect(screen.queryByText('Choose your own password')).toBeNull();
	});
});
