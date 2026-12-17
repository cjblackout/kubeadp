import { describe, it, expect } from 'vitest';
import { ApiError, retryUnlessClientError } from '../client';

describe('retryUnlessClientError', () => {
  it.each([400, 401, 403, 404, 409, 422, 429])(
    'does not retry 4xx status %i',
    (status) => {
      const err = new ApiError(status, `HTTP ${status}`);
      expect(retryUnlessClientError(0, err)).toBe(false);
      expect(retryUnlessClientError(1, err)).toBe(false);
    },
  );

  it('does not retry 501 Not Implemented (unsupported feature)', () => {
    const err = new ApiError(501, 'engine does not support this feature', 'unsupported');
    expect(retryUnlessClientError(0, err)).toBe(false);
    expect(retryUnlessClientError(1, err)).toBe(false);
  });

  it.each([500, 502, 503, 504])(
    'retries transient 5xx status %i twice',
    (status) => {
      const err = new ApiError(status, `HTTP ${status}`);
      expect(retryUnlessClientError(0, err)).toBe(true);
      expect(retryUnlessClientError(1, err)).toBe(true);
      expect(retryUnlessClientError(2, err)).toBe(false);
    },
  );

  it('retries network errors without an HTTP status twice', () => {
    const err = new TypeError('Failed to fetch');
    expect(retryUnlessClientError(0, err)).toBe(true);
    expect(retryUnlessClientError(1, err)).toBe(true);
    expect(retryUnlessClientError(2, err)).toBe(false);
  });
});
