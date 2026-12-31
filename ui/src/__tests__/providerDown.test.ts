import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
  installAuthFetch,
  loadSession,
  refreshToken,
  providerDown,
  retryProviderNow,
  AUTH_REQUIRED_EVENT,
  PROVIDER_UNAVAILABLE_EVENT,
  PROVIDER_AVAILABLE_EVENT,
  setToken,
} from '../auth';

// A /auth/refresh that answers the provider-outage body.
function outageFetch(extra?: (input: RequestInfo | URL) => Response | undefined) {
  return vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === 'string' ? input : input.toString();
    if (url === '/auth/refresh') {
      return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
    }
    return extra?.(input) ?? new Response(JSON.stringify({ message: 'unauthorized' }), { status: 401 });
  }) as unknown as typeof fetch;
}

describe('identity provider outage', () => {
  beforeEach(() => {
    vi.stubGlobal(
      'localStorage',
      { getItem: () => null, setItem: () => undefined, removeItem: () => undefined }
    );
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('reports the outage and keeps the session instead of signing out', async () => {
    const down = vi.fn();
    window.addEventListener(PROVIDER_UNAVAILABLE_EVENT, down);
    window.fetch = outageFetch() as typeof fetch;

    const ok = await refreshToken();
    expect(ok).toBe(false);
    expect(providerDown()).not.toBeNull();
    expect(down).toHaveBeenCalledTimes(1);
    window.removeEventListener(PROVIDER_UNAVAILABLE_EVENT, down);
  });

  it('does not ask for a login while the provider is down', async () => {
    const required = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, required);
    const original = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof _input === 'string' ? _input : _input.toString();
      if (url === '/auth/refresh') {
        return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
      }
      void init;
      return new Response('no', { status: 401 });
    }) as unknown as typeof fetch;
    window.fetch = original as unknown as typeof fetch;
    installAuthFetch();

    setToken('abc');
    await fetch('/api/v1/jobs');
    expect(providerDown()).not.toBeNull();
    expect(required).not.toHaveBeenCalled();
    window.removeEventListener(AUTH_REQUIRED_EVENT, required);
  });

  it('clears the outage when a refresh succeeds again', async () => {
    const up = vi.fn();
    window.addEventListener(PROVIDER_AVAILABLE_EVENT, up);

    // First: down.
    window.fetch = outageFetch() as typeof fetch;
    await refreshToken();
    expect(providerDown()).not.toBeNull();

    // Then: the provider answers, and the outage is cleared.
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        return new Response(JSON.stringify({ exp: 4102444800 }), { status: 200 });
      }
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;
    const ok = await refreshToken();
    expect(ok).toBe(true);
    expect(providerDown()).toBeNull();
    expect(up).toHaveBeenCalledTimes(1);
    window.removeEventListener(PROVIDER_AVAILABLE_EVENT, up);
  });

  it('retries on growing intervals, capped at 60 s', async () => {
    vi.useFakeTimers();
    let refreshCalls = 0;
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        refreshCalls++;
        return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
      }
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;

    // Initial attempt goes down and schedules the first retry.
    await refreshToken();
    expect(refreshCalls).toBe(1);

    // 5 s, then 10 s, then 20 s, then 40 s, then 60 s (capped).
    await vi.advanceTimersByTimeAsync(5_000);
    expect(refreshCalls).toBe(2);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(refreshCalls).toBe(3);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(refreshCalls).toBe(4);
    await vi.advanceTimersByTimeAsync(40_000);
    expect(refreshCalls).toBe(5);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(refreshCalls).toBe(6);

    vi.useRealTimers();
  });

  it('the Retry button tries again immediately', async () => {
    vi.useFakeTimers();
    let refreshCalls = 0;
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        refreshCalls++;
        return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
      }
      return new Response('{}', { status: 200 });
    }) as unknown as typeof fetch;

    await refreshToken();
    expect(refreshCalls).toBe(1);

    // No timers advanced: a manual retry must happen now, not after the delay.
    retryProviderNow();
    await vi.advanceTimersByTimeAsync(0);
    expect(refreshCalls).toBe(2);

    vi.useRealTimers();
  });

  it('a 401 after a 503 ends the outage, hides the banner and asks for a login once', async () => {
    const required = vi.fn();
    const up = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, required);
    window.addEventListener(PROVIDER_AVAILABLE_EVENT, up);

    let refreshAnswer: 'outage' | 'refused' = 'outage';
    const original = vi.fn(async (_input: RequestInfo | URL) => {
      const url = typeof _input === 'string' ? _input : _input.toString();
      if (url === '/auth/refresh') {
        if (refreshAnswer === 'outage') {
          return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
        }
        return new Response('session expired', { status: 401 });
      }
      if (url === '/auth/session') {
        return new Response(JSON.stringify({ signedIn: true, user: 'u' }), { status: 200 });
      }
      return new Response('no', { status: 401 }); // the API call
    }) as unknown as typeof fetch;
    window.fetch = original as unknown as typeof fetch;
    installAuthFetch();

    setToken('abc');
    await loadSession(); // signed in, so a 401 triggers a refresh

    // First 401 while the provider is down: keep the session (no login prompt), banner on.
    await fetch('/api/v1/jobs');
    expect(providerDown()).not.toBeNull();
    expect(required).not.toHaveBeenCalled();

    // The provider is back but refuses the grant (401). The outage ends, the
    // banner goes, and a login is asked exactly once.
    refreshAnswer = 'refused';
    await fetch('/api/v1/jobs');
    expect(providerDown()).toBeNull();
    expect(up).toHaveBeenCalledTimes(1);
    expect(required).toHaveBeenCalledTimes(1);

    window.removeEventListener(AUTH_REQUIRED_EVENT, required);
    window.removeEventListener(PROVIDER_AVAILABLE_EVENT, up);
  });
});
