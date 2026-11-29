import { doc, onSnapshot, type DocumentData } from 'firebase/firestore';
import { getDb } from './firebase';

/** Admin-controlled state shared by every client: config/state */
export interface ServerState {
    paused: boolean;
}

export const DEFAULT_SERVER_STATE: ServerState = { paused: false };

export function parseServerState(data: DocumentData | undefined): ServerState {
    return { paused: data?.paused === true };
}

/**
 * Live config/state. A missing document, or a read refused before the rules are
 * deployed, means the defaults: drawing must never be blocked by a broken listener.
 */
export function watchServerState(cb: (state: ServerState) => void): () => void {
    try {
        return onSnapshot(doc(getDb(), 'config', 'state'), {
            next: (snap) => cb(parseServerState(snap.data())),
            error: (e) => {
                console.warn('config/state unreadable', e.code);
                cb(DEFAULT_SERVER_STATE);
            },
        });
    } catch {
        cb(DEFAULT_SERVER_STATE);
        return () => {};
    }
}
