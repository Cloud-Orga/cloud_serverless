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

// One read per author and session: a name rarely changes, and inspecting pixels must stay cheap
const cache = new Map<string, Promise<UserProfile | null>>();

/** Author shown in the pixel inspector; null when unknown (older pixels, read refused) */
export function fetchUserProfile(userId: string): Promise<UserProfile | null> {
    let pending = cache.get(userId);
    if (!pending) {
        pending = getDoc(doc(getDb(), 'users', userId))
            .then((snap) => parseUserProfile(snap.data()))
            .catch(() => {
                cache.delete(userId); // a failed read is tried again on the next inspection
                return null;
            });
        cache.set(userId, pending);
    }
    return pending;
}
