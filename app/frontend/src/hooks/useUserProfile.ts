import { useEffect, useState } from 'react';
import { fetchUserProfile, type UserProfile } from '../data/userProfile';

/** Profile of a pixel author, read once per author; null while loading or when unknown */
export function useUserProfile(userId: string | null): UserProfile | null {
    const [state, setState] = useState<{ userId: string | null; profile: UserProfile | null }>({ userId: null, profile: null });

    useEffect(() => {
        if (!userId) return;
        let active = true;
        void fetchUserProfile(userId).then((profile) => {
            if (active) setState({ userId, profile });
        });
        return () => {
            active = false;
        };
    }, [userId]);

    return state.userId === userId ? state.profile : null;
}
