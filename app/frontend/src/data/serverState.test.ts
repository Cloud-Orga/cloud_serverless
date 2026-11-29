import { describe, expect, it, vi } from 'vitest';
import { parseServerState } from './serverState';

describe('parseServerState', () => {
    it('reads the paused flag', () => {
        expect(parseServerState({ paused: true })).toEqual({ paused: true });
    });

    it('falls back to the defaults for a missing or malformed document', () => {
        expect(parseServerState(undefined)).toEqual({ paused: false });
        expect(parseServerState({ paused: 'yes' })).toEqual({ paused: false });
    });
});

describe('watchServerState', () => {
    it('falls back to the defaults when the read is refused', async () => {
        vi.resetModules();
        vi.doMock('./firebase', () => ({ getDb: () => ({}) }));
        vi.doMock('firebase/firestore', () => ({
            doc: () => ({}),
            onSnapshot: (_ref: unknown, obs: { error: (e: { code: string }) => void }) => {
                obs.error({ code: 'permission-denied' });
                return () => {};
            },
        }));
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const { watchServerState: watch } = await import('./serverState');
        const cb = vi.fn();
        watch(cb);
        expect(cb).toHaveBeenCalledWith({ paused: false });
        vi.doUnmock('./firebase');
        vi.doUnmock('firebase/firestore');
    });
});
