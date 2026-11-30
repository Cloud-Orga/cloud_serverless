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
        const fitZoom = height / GRID_SIZE;            // the whole height fits
        const crossover = (2 * height) / GRID_SIZE;    // from here on, the edge can reach the middle
        const lowestCenter = (zoom: number) => {
            const c = camera(zoom, 1000, height);
            c.pan(0, 1e9);
            return c.y;
        };

        expect(lowestCenter(crossover)).toBe(0);
        expect(lowestCenter(crossover * 4)).toBe(0);
        expect(lowestCenter(fitZoom)).toBe(GRID_SIZE / 2);

        let previous = lowestCenter(fitZoom);
        for (let zoom = fitZoom; zoom <= crossover * 1.5; zoom *= 1.002) {
            const y = lowestCenter(zoom);
            expect(Math.abs(y - previous)).toBeLessThan(30); // no jump while zooming
            expect(y).toBeLessThanOrEqual(previous + 1e-6);   // the margin only grows when zooming in
            previous = y;
        }
    });
});
