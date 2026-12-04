import { doc, getDoc, type DocumentData } from 'firebase/firestore';
import { getDb } from './firebase';

/** users/{id}: the Discord name and avatar of a pixel author, written by the draw worker */
export interface UserProfile {
    name: string;
    avatar: string | null;
}

export function parseUserProfile(data: DocumentData | undefined): UserProfile | null {
    const name: unknown = data?.name;
    if (typeof name !== 'string' || !name) return null;
    const avatar: unknown = data?.avatar;
    return { name, avatar: typeof avatar === 'string' && avatar ? avatar : null };
}

// One read per author: a name rarely changes, and inspecting pixels must stay cheap. An unknown author
// (no users doc yet) is asked again after a minute: they may have drawn since.
const PROFILE_TTL_MS = 10 * 60_000;
const UNKNOWN_TTL_MS = 60_000;
const cache = new Map<string, { expires: number; pending: Promise<UserProfile | null> }>();

/** Author shown in the pixel inspector; null when unknown (older pixels, read refused) */
export function fetchUserProfile(userId: string): Promise<UserProfile | null> {
    const now = Date.now();
    const hit = cache.get(userId);
    if (hit && now < hit.expires) return hit.pending;

    const entry = { expires: now + PROFILE_TTL_MS, pending: Promise.resolve<UserProfile | null>(null) };
    entry.pending = Promise.resolve()
        .then(() => getDoc(doc(getDb(), 'users', userId)))
        .then((snap) => {
            const profile = parseUserProfile(snap.data());
            if (!profile) entry.expires = Date.now() + UNKNOWN_TTL_MS;
            return profile;
        })
        .catch(() => {
            entry.expires = 0; // a failed read is tried again on the next inspection
            return null;
        });
    cache.set(userId, entry);
    return entry.pending;
}
