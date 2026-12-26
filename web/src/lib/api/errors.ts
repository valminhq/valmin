// The error envelope of `11 §2.1`, as the SPA sees it. The codes are a closed registry
// (`11 §2.5`, ADR-034); the frontend never invents one and never parses `message` to decide
// what happened.

/** One entry of `details.fields` on a 422 (`11 §2.4`). */
export interface FieldError {
	field: string;
	code: string;
	message: string;
}

export interface ErrorEnvelope {
	error: {
		code: string;
		message: string;
		details?: Record<string, unknown>;
		request_id: string;
	};
}

/** The codes the SPA branches on. The daemon sends more; any other is shown as it came. */
export const errorCodes = [
	'invalid_credentials',
	'job_in_progress',
	'mod_unowned_files',
	'not_found',
	'setup_required',
	'stale_write',
	'unauthenticated',
	'validation_failed',
	'world_too_new'
] as const;
export type ErrorCode = (typeof errorCodes)[number];

/**
 * A failed request, carrying the envelope the panel sent.
 *
 * A server error's message is generic; the chain that explains it is in the daemon's log
 * under `requestId`, which is shown with it so an operator reporting "it said something went
 * wrong" can be answered.
 */
export class ApiError extends Error {
	readonly status: number;
	readonly code: string;
	readonly details: Record<string, unknown>;
	readonly requestId: string;
	/** Seconds the panel asked the client to wait before trying again, or 0 when it named none. */
	readonly retryAfterSeconds: number;

	constructor(status: number, envelope: ErrorEnvelope['error'], retryAfterSeconds = 0) {
		super(envelope.message);
		this.name = 'ApiError';
		this.status = status;
		this.code = envelope.code;
		this.details = envelope.details ?? {};
		this.requestId = envelope.request_id;
		this.retryAfterSeconds = retryAfterSeconds;
	}

	/** The per-field problems of a 422, or the one field another refusal names in
	 * `details.field` (a 409 `name_taken`), or an empty array. */
	get fields(): FieldError[] {
		const fields = this.details.fields;
		if (Array.isArray(fields)) return fields as FieldError[];
		const field = this.details.field;
		return typeof field === 'string' ? [{ field, code: this.code, message: this.message }] : [];
	}

	/** The message for one field, if this failure named it. */
	field(name: string): string | undefined {
		return this.fields.find((f) => f.field === name)?.message;
	}
}

/**
 * A request that never reached the panel — offline, DNS, a proxy that dropped it. It is
 * deliberately a different type from ApiError: there is no code, no request id, and
 * nothing to look up in a log.
 */
export class NetworkError extends Error {
	constructor(cause: unknown) {
		super(
			'Cannot connect to Valmin. Check your connection and the panel status before trying again.'
		);
		this.name = 'NetworkError';
		this.cause = cause;
	}
}

/** Whether err is a refusal the daemon sent with code. */
export function hasCode(err: unknown, code: ErrorCode): err is ApiError {
	return err instanceof ApiError && err.code === code;
}
