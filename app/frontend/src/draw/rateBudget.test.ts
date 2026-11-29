import { describe, expect, it } from 'vitest';
import { RateBudget } from './rateBudget';

const doc = (over: Partial<{ window: number; count: number; limit: number | null; max: number | null }> = {}) =>
    ({ window: 100, count: 3, limit: null, max: null, ...over });

describe('RateBudget', () => {
    it('is unlimited until something says otherwise', () => {
        expect(new RateBudget().limit()).toBe(Infinity);
    });

    it('prefers the user override, then the global limit, then the last applied limit', () => {
        const b = new RateBudget();
        b.setDoc(doc({ max: 20 }));
        expect(b.limit()).toBe(20);
        b.setDefaultLimit(30);
        expect(b.limit()).toBe(30);
        b.setDoc(doc({ max: 20, limit: 5 }));
        expect(b.limit()).toBe(5);
    });

    it('treats the worker threshold as unlimited and keeps 0 as blocked', () => {
        const b = new RateBudget();
        b.setDefaultLimit(20_000);
        expect(b.limit()).toBe(Infinity);
        b.setDoc(doc({ limit: 0 }));
        expect(b.limit()).toBe(0);
    });

    it('counts only the current minute', () => {
        const b = new RateBudget();
        b.setDoc(doc({ window: 100, count: 3 }));
        expect(b.counted(100)).toBe(3);
        expect(b.counted(101)).toBe(0);
        expect(b.counted(99)).toBe(0);
    });
});
