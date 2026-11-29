import { Timestamp } from 'firebase/firestore';
import { describe, expect, it, vi } from 'vitest';

const sdk = vi.hoisted(() => ({ queries: [] as unknown[][] }));

vi.mock('firebase/firestore', async (importOriginal) => ({
    ...(await importOriginal<typeof import('firebase/firestore')>()),
    collection: () => 'pixels',
    where: (field: string, op: string, value: unknown) => ['where', field, op, value],
    orderBy: (field: unknown) => ['orderBy', typeof field === 'string' ? field : 'id'],
    limit: (n: number) => ['limit', n],
    query: (_ref: unknown, ...constraints: unknown[]) => {
        sdk.queries.push(constraints);
        return constraints;
    },
    getDocsFromServer: async () => ({ docs: [] }),
    onSnapshot: () => () => {},
}));

const { FirestorePixelSource } = await import('./FirestorePixelSource');

const ms = (t: unknown) => (t as Timestamp).toMillis();

describe('FirestorePixelSource queries', () => {
    it('loads every doc of the chunks when the canvas was never cleared', async () => {
        sdk.queries.length = 0;
        await new FirestorePixelSource({} as never).fetchPage(['0_0'], null, 10);
        expect(sdk.queries[0]).toEqual([
            ['where', 'chunk', 'in', ['0_0']],
            ['orderBy', 'updated_at'],
            ['orderBy', 'id'],
            ['limit', 10],
        ]);
    });

    it('skips docs written before the last clear', async () => {
        sdk.queries.length = 0;
        await new FirestorePixelSource({} as never, 5_000).fetchPage(['0_0'], null, 10);
        const [, range] = sdk.queries[0] as unknown[][];
        expect(range.slice(0, 3)).toEqual(['where', 'updated_at', '>']);
        expect(ms(range[3])).toBe(5_000);
    });

    it('never listens before the last clear', () => {
        sdk.queries.length = 0;
        const source = new FirestorePixelSource({} as never, 5_000);
        source.listen(['0_0'], 1_000, { next: () => {}, error: () => {} });
        source.listen(['0_0'], 9_000, { next: () => {}, error: () => {} });
        expect(sdk.queries.map((q) => ms((q[1] as unknown[])[3]))).toEqual([5_000, 9_000]);
    });
});
