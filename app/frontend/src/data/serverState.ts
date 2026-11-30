import { doc, onSnapshot, type DocumentData } from 'firebase/firestore';
import { getDb } from './firebase';
import { timestampToMillis } from './FirestorePixelSource';

/** Admin-controlled state shared by every client: config/state */
export interface ServerState {
    paused: boolean;
    /** Last /admin clear (server ms), 0 = never: older pixels count as empty */
    clearedAtMs: number;
    /** Global per-minute limit set by /admin ratelimit, null = the worker's default */
    defaultLimit: number | null;
}

export const DEFAULT_SERVER_STATE: ServerState = { paused: false, clearedAtMs: 0, defaultLimit: null };

export function parseServerState(data: DocumentData | undefined): ServerState {
    const limit: unknown = data?.default_limit;
    return {
        paused: data?.paused === true,
        clearedAtMs: timestampToMillis(data?.cleared_at),
        defaultLimit: typeof limit === 'number' && Number.isFinite(limit) ? limit : null,
    };
}

/**
 * Live config/state. A missing document, or a read refused before the rules are
 * deployed, means "not paused": drawing must never be blocked by a broken listener.
 * A clear already seen is kept: pixels older than it must not come back.
 */
export function watchServerState(cb: (state: ServerState) => void): () => void {
    let clearedAtMs = 0;
    try {
        return onSnapshot(doc(getDb(), 'config', 'state'), {
            next: (snap) => {
                const state = parseServerState(snap.data());
                clearedAtMs = state.clearedAtMs;
                cb(state);
            },
            error: (e) => {
                console.warn('config/state unreadable', e.code);
                cb({ ...DEFAULT_SERVER_STATE, clearedAtMs });
            },
        });
    } catch {
        cb(DEFAULT_SERVER_STATE);
        return () => {};
    }
}
