import { useSyncExternalStore } from 'react';

const tick = (cb: () => void) => {
    const id = setInterval(cb, 1_000);
    return () => clearInterval(id);
};
const idle = () => () => {};
const currentSecond = () => Math.floor(Date.now() / 1_000);

/** Whole seconds left until `until` (ms since epoch), refreshed every second; 0 once reached or when until is 0 */
export function useCountdown(until: number): number {
    const now = useSyncExternalStore(until > 0 ? tick : idle, currentSecond);
    return until > 0 ? Math.max(0, Math.ceil(until / 1_000 - now)) : 0;
}
