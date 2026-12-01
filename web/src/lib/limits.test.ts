import { describe, expect, it } from 'vitest';
import { cpuProblem, memoryProblem } from './limits';

describe('container limits', () => {
	it.each([
		[4096, 4096, undefined],
		[8192, undefined, undefined],
		[2048, 4096, 'Use at least 4096 MB.'],
		[4096.5, 4096, 'Enter a whole number of megabytes.'],
		[undefined, 4096, 'Enter a whole number of megabytes.'],
		[null, undefined, 'Enter a whole number of megabytes.']
	])('memory %s MB with a minimum of %s', (megabytes, minimum, problem) => {
		expect(memoryProblem(megabytes, minimum)).toBe(problem);
	});

	it.each([
		[null, undefined],
		[undefined, undefined],
		[1.5, undefined],
		[0, 'Use a number greater than 0, or leave this blank.'],
		[-1, 'Use a number greater than 0, or leave this blank.'],
		[Number.NaN, 'Use a number greater than 0, or leave this blank.']
	])('CPU %s cores', (cores, problem) => {
		expect(cpuProblem(cores)).toBe(problem);
	});
});
