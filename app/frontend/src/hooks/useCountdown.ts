import { useEffect, useState } from 'react';

/** Whole seconds left until `until` (ms since epoch), refreshed every second; 0 once reached or when until is 0 */
export function useCountdown(until: number): number {
    const [now, setNow] = useState(() => Date.now());
    useEffect(() => {
        if (until <= Date.now()) return;
        const id = setInterval(() => setNow(Date.now()), 1_000);
        return () => clearInterval(id);
    }, [until]);
    return until > now ? Math.ceil((until - now) / 1_000) : 0;
}
