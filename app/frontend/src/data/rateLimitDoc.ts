import { doc, onSnapshot, type DocumentData } from 'firebase/firestore';
import type { RateDoc } from '../draw/rateBudget';
import { getDb } from './firebase';

const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);

export function parseRateDoc(data: DocumentData | undefined): RateDoc | null {
    if (!data) return null;
    return { window: num(data.window) ?? 0, count: num(data.count) ?? 0, limit: num(data.limit), max: num(data.max) };
}

/** Live ratelimits/{userId}. Missing or unreadable means "no limit known": the queue sends freely. */
export function watchRateLimit(userId: string, cb: (doc: RateDoc | null) => void): () => void {
    try {
        return onSnapshot(doc(getDb(), 'ratelimits', userId), {
            next: (snap) => cb(parseRateDoc(snap.data())),
            error: (e) => {
                console.warn('ratelimits unreadable', e.code);
                cb(null);
            },
        });
    } catch {
        cb(null);
        return () => {};
    }
}
