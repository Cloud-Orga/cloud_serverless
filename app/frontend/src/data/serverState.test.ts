import { describe, expect, it, vi } from 'vitest';
import { Timestamp } from 'firebase/firestore';
import { parseServerState } from './serverState';

describe('parseServerState', () => {
    it('reads the paused flag and the last clear', () => {
        expect(parseServerState({ paused: true, cleared_at: Timestamp.fromMillis(1234), default_limit: 30 })).toEqual({ paused: true, clearedAtMs: 1234, defaultLimit: 30 });
    });

    it('falls back to the defaults for a missing or malformed document', () => {
        expect(parseServerState(undefined)).toEqual({ paused: false, clearedAtMs: 0, defaultLimit: null });
        expect(parseServerState({ paused: 'yes', cleared_at: 'hier', default_limit: '30' })).toEqual({ paused: false, clearedAtMs: 0, defaultLimit: null });
    });
});

describe('watchServerState', () => {
    it('falls back to the defaults when the read is refused', async () => {
        vi.resetModules();
        vi.doMock('./firebase', () => ({ getDb: () => ({}) }));
        vi.doMock('firebase/firestore', () => ({
            doc: () => ({}),
            onSnapshot: (_ref: unknown, _opts: unknown, obs: { error: (e: { code: string }) => void }) => {
                obs.error({ code: 'permission-denied' });
                return () => {};
            },
        }));
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const { watchServerState: watch } = await import('./serverState');
        const cb = vi.fn();
        watch(cb);
        expect(cb).toHaveBeenCalledWith({ paused: false, clearedAtMs: 0, defaultLimit: null });
        vi.doUnmock('./firebase');
        vi.doUnmock('firebase/firestore');
    });
});

describe('watchServerState after a clear', () => {
    it('keeps the last clear when the listener fails later', async () => {
        vi.resetModules();
        let observer: { next: (snap: unknown) => void; error: (e: { code: string }) => void } | null = null;
        vi.doMock('./firebase', () => ({ getDb: () => ({}) }));
        vi.doMock('firebase/firestore', async (importOriginal) => ({
            ...(await importOriginal<typeof import('firebase/firestore')>()),
            doc: () => ({}),
            onSnapshot: (_ref: unknown, _opts: unknown, obs: typeof observer) => {
                observer = obs;
                return () => {};
            },
        }));
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const { Timestamp: Ts } = await import('firebase/firestore');
        const { watchServerState: watch } = await import('./serverState');
        const cb = vi.fn();
        watch(cb);
        observer!.next({ data: () => ({ paused: true, cleared_at: Ts.fromMillis(42) }), exists: () => true, metadata: { fromCache: false } });
        observer!.next({ data: () => undefined, exists: () => false, metadata: { fromCache: true } }); // offline cache: ignored
        observer!.error({ code: 'unavailable' });
        expect(cb).toHaveBeenCalledTimes(2);
        expect(cb).toHaveBeenLastCalledWith({ paused: false, clearedAtMs: 42, defaultLimit: null });
        vi.doUnmock('./firebase');
        vi.doUnmock('firebase/firestore');
    });
});
