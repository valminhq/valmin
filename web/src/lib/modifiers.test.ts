import { describe, expect, it } from 'vitest';
import { decodeModifiers, setModifiers } from './modifiers';

describe('world modifiers', () => {
	it.each([
		[undefined, {}],
		['', {}],
		['not json', {}],
		['null', {}],
		['{"combat":"hard"}', { combat: 'hard' }]
	])('reads the column %j', (raw, modifiers) => {
		expect(decodeModifiers(raw)).toEqual(modifiers);
	});

	it('keeps only set values, trimmed, with sorted keys', () => {
		const set = setModifiers({ raids: ' none ', combat: 'hard', portals: '  ' });
		expect(set).toEqual({ combat: 'hard', raids: 'none' });
		expect(Object.keys(set)).toEqual(['combat', 'raids']);
	});
});
