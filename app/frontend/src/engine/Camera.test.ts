import { describe, expect, it } from 'vitest';
import { GRID_SIZE } from '../config';
import { Camera } from './Camera';

function camera(zoom: number, width = 1000, height = 800) {
    const c = new Camera();
    c.setViewport(width, height);
    c.zoomAt(zoom, width / 2, height / 2);
    return c;
}

describe('Camera bounds', () => {
    it('lets a corner reach the middle of the screen when zoomed in', () => {
        const c = camera(20);
        c.pan(1e9, 1e9); // drag the map far to the bottom right
        expect(c.x).toBe(0);
        expect(c.y).toBe(0);
        c.pan(-1e9, -1e9);
        expect(c.x).toBe(GRID_SIZE);
        expect(c.y).toBe(GRID_SIZE);
    });

    it('never goes further than the edge at the middle of the screen', () => {
        const c = camera(20);
        c.flyTo(-500, -500, 20);
        c.finish();
        expect(c.x).toBe(0);
        expect(c.y).toBe(0);
    });

    it('keeps the map centered when the whole grid fits', () => {
        const c = camera(0); // clamped to the min zoom: the grid fits the smaller side
        c.pan(300, 300);
        expect(c.y).toBe(GRID_SIZE / 2);
    });

    it('shrinks the margin continuously as the grid comes into view', () => {
        const height = 800;
        const fitZoom = height / GRID_SIZE;
        const c = camera(fitZoom * 1.01, 1000, height);
        c.pan(0, 1e9);
        const half = height / c.zoom / 2;
        // Near the fit zoom the margin is only what separates the view from the whole grid
        expect(c.y).toBeCloseTo(half - (GRID_SIZE / 2 - half));
    });
});
