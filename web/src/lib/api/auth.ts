import { api } from './client';
import type { MyPermissions, User } from './types';

/** Signing in and out, the signed-in account and what it may do, and first-run setup. */
export const auth = {
	login: (username: string, password: string) =>
		api.post<User>('/auth/login', { username, password }),
	/** The reverse proxy's own logout page, when the panel sits behind one that names it. */
	logout: () => api.post<{ redirect_url?: string } | undefined>('/auth/logout'),
	me: () => api.get<User>('/auth/me'),
	permissions: () => api.get<MyPermissions>('/me/permissions'),
	updateMe: (body: Partial<User>) => api.patch<User>('/me', body),
	changePassword: (current: string, next: string) =>
		api.post<void>('/me/password', { current_password: current, new_password: next }),
	/** Creates the first administrator with the token printed by the installer. */
	setup: (token: string, username: string, password: string) =>
		api.post<User>('/setup', { token, username, password })
};
