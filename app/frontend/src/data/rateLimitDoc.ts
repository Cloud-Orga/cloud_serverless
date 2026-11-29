import { doc, onSnapshot, type DocumentData } from 'firebase/firestore';
import type { RateDoc } from '../draw/rateBudget';
import { getDb } from './firebase';

const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);

export function parseRateDoc(data: DocumentData | undefined): RateDoc | null {
    if (!data) return null;
    return { window: num(data.window) ?? 0, count: num(data.count) ?? 0, limit: num(data.limit), max: num(data.max) };
}

const RETRY_MS = 30_000;

/**
 * Live ratelimits/{userId}. Missing means "no limit known": the queue sends freely. A listener
 * error keeps the last known document (throttling must not turn off) and subscribes again later.
 */
export function watchRateLimit(userId: string, cb: (doc: RateDoc | null) => void): () => void {
    let unsub: (() => void) | null = null;
    let retry: ReturnType<typeof setTimeout> | null = null;
    let stopped = false;

    const subscribe = () => {
        retry = null;
        if (stopped) return;
        try {
            unsub = onSnapshot(doc(getDb(), 'ratelimits', userId), {
                next: (snap) => cb(parseRateDoc(snap.data())),
                error: (e) => {
                    console.warn('ratelimits unreadable', e.code);
                    unsub = null;
                    retry = setTimeout(subscribe, RETRY_MS);
                },
            });
        } catch {
            // getDb() throws when Firestore is not configured: nothing to read
        }
    };
    subscribe();

    return () => {
        stopped = true;
        if (retry) clearTimeout(retry);
        unsub?.();
    };
}
