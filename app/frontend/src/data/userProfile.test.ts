import { describe, expect, it } from 'vitest';
import { parseUserProfile } from './userProfile';

describe('parseUserProfile', () => {
    it('reads the name and the avatar', () => {
        expect(parseUserProfile({ name: 'alice', avatar: 'abc' })).toEqual({ name: 'alice', avatar: 'abc' });
        expect(parseUserProfile({ name: 'alice' })).toEqual({ name: 'alice', avatar: null });
    });

    it('treats a missing or malformed document as unknown', () => {
        expect(parseUserProfile(undefined)).toBeNull();
        expect(parseUserProfile({ name: 42 })).toBeNull();
    });
});
