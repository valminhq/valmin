/** What is wrong with a container memory limit in megabytes, or undefined when it is valid. */
export function memoryProblem(
	megabytes: number | null | undefined,
	minimum: number | undefined
): string | undefined {
	if (megabytes == null || !Number.isInteger(megabytes))
		return 'Enter a whole number of megabytes.';
	if (minimum !== undefined && megabytes < minimum) return `Use at least ${minimum} MB.`;
	return undefined;
}

/** What is wrong with a container CPU limit in cores, or undefined when it is valid. A missing
 * limit is valid: the container then has none. */
export function cpuProblem(cores: number | null | undefined): string | undefined {
	if (cores != null && (!Number.isFinite(cores) || cores <= 0)) {
		return 'Use a number greater than 0, or leave this blank.';
	}
	return undefined;
}
