import { describe, expect, it } from 'vitest';
import { parseRateDoc } from './rateLimitDoc';

describe('parseRateDoc', () => {
    it('reads the worker and admin fields', () => {
        expect(parseRateDoc({ window: 7, count: 2, limit: 5, max: 5 })).toEqual({ window: 7, count: 2, limit: 5, max: 5 });
    });

    it('treats missing or malformed fields as unknown', () => {
        expect(parseRateDoc(undefined)).toBeNull();
        expect(parseRateDoc({ count: 'x', limit: null })).toEqual({ window: 0, count: 0, limit: null, max: null });
    });
});
