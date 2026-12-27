import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { humanizeError } from './errors';

describe('humanizeError', () => {
  it('keeps underscores in nginx messages', () => {
    const msg = 'unknown directive "proxy_pas" in /storage/webconfig/site.d/a_b.conf:3';
    expect(humanizeError(new Error(msg))).toBe(msg);
  });

  it('spells out bare codes', () => {
    expect(humanizeError(new Error('NOT_FOUND'))).toBe('NOT FOUND');
  });

  it('says what to do about a stale edit', () => {
    expect(humanizeError(new ApiError(409, 'CONFIG_CHANGED', 'x'))).toContain('apply it again');
  });
});
