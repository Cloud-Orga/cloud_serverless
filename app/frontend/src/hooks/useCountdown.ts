import { useCallback, useSyncExternalStore } from 'react';

const tick = (cb: () => void) => {
    const id = setInterval(cb, 250);
    return () => clearInterval(id);
};
const idle = () => () => {};

/** Whole seconds left until `until` (ms since epoch), 0 once reached or when until is 0 */
export function useCountdown(until: number): number {
    const secondsLeft = useCallback(() => (until > 0 ? Math.max(0, Math.ceil((until - Date.now()) / 1_000)) : 0), [until]);
    return useSyncExternalStore(until > 0 ? tick : idle, secondsLeft);
}
