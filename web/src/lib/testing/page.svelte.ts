/**
 * Stands in for `$app/state` in a screen test: a reactive page whose params the test sets, so
 * changing them re-runs what the screen derives from them, as a navigation would.
 */
export const page = $state({ params: {} as Record<string, string> });
