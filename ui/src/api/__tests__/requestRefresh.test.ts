import { describe, it, expect, vi, beforeEach } from 'vitest';
import { ApiError, api, request } from '../client';
import { AUTH_REQUIRED_EVENT } from '../../auth';

describe('request() 401 refresh and error classification', () => {
  const originalFetch = window.fetch;

  beforeEach(() => {
    window.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('refreshes on 401 and retries the original request once', async () => {
    let apiCalls = 0;
    let refreshCalls = 0;
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        refreshCalls++;
        return new Response('{}', { status: 200 });
      }
      apiCalls++;
      if (apiCalls === 1) {
        return new Response(JSON.stringify({ message: 'expired' }), { status: 401 });
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    }) as unknown as typeof fetch;

    const result = await request<{ ok: boolean }>('/agents');
    expect(result).toEqual({ ok: true });
    expect(refreshCalls).toBe(1);
    expect(apiCalls).toBe(2);
  });

  it('signals signed-out when refresh fails on 401', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        return new Response('', { status: 401 });
      }
      return new Response(JSON.stringify({ message: 'unauthorized' }), { status: 401 });
    }) as unknown as typeof fetch;

    await expect(request('/agents')).rejects.toMatchObject({ status: 401 });
    expect(authRequired).toHaveBeenCalledTimes(1);
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });

  it('coalesces concurrent 401s into a single /auth/refresh call', async () => {
    let refreshCalls = 0;
    const seen = new Map<string, number>();

    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        refreshCalls++;
        await new Promise((r) => setTimeout(r, 10));
        return new Response('{}', { status: 200 });
      }
      const n = (seen.get(url) ?? 0) + 1;
      seen.set(url, n);
      if (n === 1) {
        return new Response('unauthorized', { status: 401 });
      }
      return new Response(JSON.stringify({ path: url }), { status: 200 });
    }) as unknown as typeof fetch;

    const [a, b, c] = await Promise.all([
      request<{ path: string }>('/agents'),
      request<{ path: string }>('/jobs'),
      request<{ path: string }>('/config'),
    ]);

    expect(refreshCalls).toBe(1);
    expect(a.path).toBe('/api/v1/agents');
    expect(b.path).toBe('/api/v1/jobs');
    expect(c.path).toBe('/api/v1/config');
  });

  it('preserves 404 as ApiError(404) without calling refresh or signing out', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    const fetchSpy = vi.fn(async () =>
      new Response(JSON.stringify({ message: 'agent not found' }), { status: 404 })
    );
    window.fetch = fetchSpy as unknown as typeof fetch;

    try {
      await request('/namespaces/default/agents/missing');
      expect.unreachable('should have thrown');
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      expect((err as ApiError).status).toBe(404);
    }
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(authRequired).not.toHaveBeenCalled();
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });

  it('keeps the session (no sign-out) when the provider is down', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        return new Response(JSON.stringify({ code: 'identity_provider_unavailable' }), { status: 503 });
      }
      return new Response(JSON.stringify({ message: 'unauthorized' }), { status: 401 });
    }) as unknown as typeof fetch;

    await expect(request('/agents')).rejects.toMatchObject({ status: 401 });
    expect(authRequired).not.toHaveBeenCalled();
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });

  it('text getters (getJobDiff) refresh on 401 and retry', async () => {
    let apiCalls = 0;
    let refreshCalls = 0;
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        refreshCalls++;
        return new Response('{}', { status: 200 });
      }
      apiCalls++;
      if (apiCalls === 1) {
        return new Response(JSON.stringify({ message: 'expired' }), { status: 401 });
      }
      return new Response('diff --git a/x b/x', { status: 200, headers: { 'Content-Type': 'text/plain' } });
    }) as unknown as typeof fetch;

    const text = await api.getJobDiff('default', 'job-1');
    expect(text).toBe('diff --git a/x b/x');
    expect(refreshCalls).toBe(1);
    expect(apiCalls).toBe(2);
  });

  it('text getters (getJobDiff) signal signed-out when the refresh fails', async () => {
    const authRequired = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, authRequired);

    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') {
        return new Response('', { status: 401 });
      }
      return new Response(JSON.stringify({ message: 'unauthorized' }), { status: 401 });
    }) as unknown as typeof fetch;

    await expect(api.getJobDiff('default', 'job-1')).rejects.toMatchObject({ status: 401 });
    expect(authRequired).toHaveBeenCalledTimes(1);
    window.removeEventListener(AUTH_REQUIRED_EVENT, authRequired);
  });

  it('refreshAgentQuota surfaces Retry-After on the error', async () => {
    window.fetch = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url === '/auth/refresh') return new Response('{}', { status: 200 });
      return new Response(JSON.stringify({ message: 'rate limited' }), {
        status: 429,
        headers: { 'Retry-After': '7' },
      });
    }) as unknown as typeof fetch;

    try {
      await api.refreshAgentQuota('default', 'worker-1');
      expect.unreachable('should have thrown');
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      expect((err as ApiError).status).toBe(429);
      expect((err as ApiError).retryAfter).toBe(7);
    }
  });
});
