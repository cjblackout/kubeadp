import { describe, it, expect, vi, beforeEach } from 'vitest';
import { installAuthFetch, setToken, getToken, AUTH_REQUIRED_EVENT } from '../auth';

describe('auth fetch', () => {
  beforeEach(() => {
    const store = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });
  });

  it('adds the stored token to API requests and signals 401', async () => {
    const seen: Array<string | null> = [];
    const original = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      seen.push(new Headers(init?.headers).get('Authorization'));
      return new Response('no', { status: 401 });
    });
    window.fetch = original as unknown as typeof fetch;
    installAuthFetch();

    const required = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, required);

    await fetch('/api/v1/tasks');
    expect(seen[0]).toBeNull();
    expect(required).toHaveBeenCalledTimes(1);

    setToken('abc');
    expect(getToken()).toBe('abc');
    await fetch('/api/v1/tasks');
    expect(seen[1]).toBe('Bearer abc');

    await fetch('https://example.com/other');
    expect(seen[2]).toBeNull();
  });
});
