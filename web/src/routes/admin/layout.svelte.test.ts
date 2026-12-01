import { render, screen } from '@testing-library/svelte';
import { createRawSnippet, flushSync } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { adminPages } from '#lib/admin-pages.js';
import { actions } from '#lib/api/instances.js';
import { session } from '#lib/state/session.svelte.js';
import { permissions } from '#lib/testing/daemon.js';
import Layout from './+layout.svelte';

const app = vi.hoisted(() => ({ page: { url: new URL('http://localhost/admin/users') } }));

vi.mock('$app/state', () => app);

const children = createRawSnippet(() => ({ render: () => '<p>Admin page</p>' }));

/** Points the mocked page at an admin path segment. */
function at(segment: string) {
	app.page.url = new URL(`http://localhost/admin/${segment}`);
}

afterEach(() => {
	session.permissions = null;
	at('users');
});

describe('the admin layout', () => {
	// The daemon answers 404 to a member; the page must not render its forms around that.
	it.each(adminPages.map((p) => [p.route.slice('/admin/'.length), p.action]))(
		'renders %s only for a holder of %s',
		(segment, action) => {
			at(segment);
			const other = action === actions.auditRead ? actions.usersManage : actions.auditRead;
			session.permissions = permissions('inst-a', [actions.statsRead], [other]);
			const { unmount } = render(Layout, { children });
			expect(screen.getByText('Page not found')).toBeTruthy();
			expect(screen.queryByText('Admin page')).toBeNull();
			unmount();

			session.permissions = permissions('', [], [action]);
			render(Layout, { children });
			expect(screen.getByText('Admin page')).toBeTruthy();
		}
	);

	it('answers not found for an admin path it does not know', () => {
		at('nowhere');
		session.permissions = permissions(
			'',
			[],
			adminPages.map((p) => p.action)
		);
		render(Layout, { children });
		expect(screen.getByText('Page not found')).toBeTruthy();
	});

	// A failed permissions re-read must not unmount a form that is being edited.
	it('keeps the page while a permissions re-read has failed', () => {
		session.permissions = permissions('', [], [actions.usersManage]);
		render(Layout, { children });
		const shown = screen.getByText('Admin page');

		session.permissions = null;
		flushSync();
		expect(screen.getByText('Admin page')).toBe(shown);

		session.permissions = permissions('', [], [actions.usersManage]);
		flushSync();
		expect(screen.getByText('Admin page'), 'the same page, not a remount').toBe(shown);
	});

	it('knows the action every admin page needs', () => {
		const routes = Object.keys(import.meta.glob('./*/+page.svelte')).map(
			(path) => path.split('/')[1]
		);
		expect(routes.length).toBeGreaterThan(0);
		expect(adminPages.map((p) => p.route.slice('/admin/'.length)).sort()).toEqual(routes.sort());
	});
});
