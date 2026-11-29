import { beforeEach, describe, expect, it } from 'vitest';
import { useUIStore } from './store';

describe('pause in the UI store', () => {
    beforeEach(() => {
        useUIStore.setState({ selected: null, placing: false, paused: false });
    });

    it('ends the placement in progress when drawing is paused', () => {
        const s = useUIStore.getState();
        s.select(10, 20);
        s.startPlacing();
        s.setPaused(true);
        expect(useUIStore.getState()).toMatchObject({ paused: true, placing: false, selected: { x: 10, y: 20 } });
    });

    it('refuses to start a placement while paused', () => {
        const s = useUIStore.getState();
        s.select(10, 20);
        s.setPaused(true);
        s.startPlacing();
        expect(useUIStore.getState().placing).toBe(false);
    });
});
