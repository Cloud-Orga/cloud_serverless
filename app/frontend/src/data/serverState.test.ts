import { describe, expect, it } from 'vitest';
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
