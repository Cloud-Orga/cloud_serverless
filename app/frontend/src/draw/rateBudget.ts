import type { SendBudget } from './DrawQueue';

/** Same threshold as the draw worker: from this limit on, pixels are not counted */
export const UNLIMITED_FROM = 20_000;

/** ratelimits/{user}, written by the draw worker (window, count, max) and admin-cmd (limit) */
export interface RateDoc {
    /** Unix minute (server clock) of the last counted pixel */
    window: number;
    count: number;
    /** Admin override for this user, null = none */
    limit: number | null;
    /** Limit the worker applied to the last counted pixel, null = unknown */
    max: number | null;
}

/**
 * What the draw worker allows this user per minute. The user override wins, then the
 * global limit of config/state, then the last limit the worker applied (it reflects
 * RATE_LIMIT_PER_MINUTE, which the browser cannot read).
 */
export class RateBudget implements SendBudget {
    private doc: RateDoc | null = null;
    private defaultLimit: number | null = null;

    setDoc(doc: RateDoc | null): void {
        this.doc = doc;
    }

    setDefaultLimit(limit: number | null): void {
        this.defaultLimit = limit;
    }

    limit(): number {
        const limit = this.doc?.limit ?? this.defaultLimit ?? this.doc?.max ?? null;
        if (limit === null || limit >= UNLIMITED_FROM) return Infinity;
        return Math.max(0, limit);
    }

    counted(minute: number): number {
        // A window ahead of the client minute means the client clock is late: still this minute
        return this.doc && this.doc.window >= minute ? this.doc.count : 0;
    }
}
