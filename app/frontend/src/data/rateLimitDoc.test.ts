import { describe, expect, it, vi } from 'vitest';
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

describe('watchRateLimit', () => {
    it('keeps the last document on a listener error and subscribes again', async () => {
        vi.resetModules();
        vi.useFakeTimers();
        const observers: { next: (s: unknown) => void; error: (e: { code: string }) => void }[] = [];
        vi.doMock('./firebase', () => ({ getDb: () => ({}) }));
        vi.doMock('firebase/firestore', () => ({
            doc: () => ({}),
            onSnapshot: (_ref: unknown, obs: (typeof observers)[number]) => {
                observers.push(obs);
                return () => {};
            },
        }));
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const { watchRateLimit } = await import('./rateLimitDoc');
        const cb = vi.fn();
        const stop = watchRateLimit('u1', cb);
        observers[0].next({ data: () => ({ window: 1, count: 2, max: 5 }) });
        observers[0].error({ code: 'unavailable' });
        expect(cb).toHaveBeenCalledTimes(1);
        vi.advanceTimersByTime(30_000);
        expect(observers).toHaveLength(2);
        stop();
        vi.useRealTimers();
        vi.doUnmock('./firebase');
        vi.doUnmock('firebase/firestore');
    });
});
