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

    await fetch('/api/v1/jobs');
    expect(seen[0]).toBeNull();
    expect(required).toHaveBeenCalledTimes(1);

    setToken('abc');
    expect(getToken()).toBe('abc');
    await fetch('/api/v1/jobs');
    expect(seen[1]).toBe('Bearer abc');

    await fetch('https://example.com/other');
    expect(seen[2]).toBeNull();
  });
});

describe('oidc token handling', () => {
  beforeEach(() => {
    const store = new Map<string, string>();
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });
  });

  it('stores a token from the URL fragment and clears the fragment', async () => {
    const { consumeFragmentToken } = await import('../auth');
    window.location.hash = '#kubeadp_token=abc.def.ghi&exp=4102444800';
    expect(consumeFragmentToken()).toBe(true);
    expect(getToken()).toBe('abc.def.ghi');
    expect(window.location.hash).toBe('');
    expect(consumeFragmentToken()).toBe(false);
  });

  it('refreshes an expired token once and retries the request', async () => {
    setToken('old');
    localStorage.setItem('kubeadp.token.exp', String(Math.floor(Date.now() / 1000) + 1000));
    const calls: string[] = [];
    const original = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === 'string' ? input : input.toString();
      calls.push(`${init?.method ?? 'GET'} ${url} ${new Headers(init?.headers).get('Authorization') ?? ''}`);
      if (url === '/auth/refresh') {
        return new Response(JSON.stringify({ token: 'fresh', exp: 4102444800 }), { status: 200 });
      }
      const auth = new Headers(init?.headers).get('Authorization');
      return new Response('x', { status: auth === 'Bearer fresh' ? 200 : 401 });
    });
    window.fetch = original as unknown as typeof fetch;
    installAuthFetch();
    const required = vi.fn();
    window.addEventListener(AUTH_REQUIRED_EVENT, required);

    const res = await fetch('/api/v1/jobs');
    expect(res.status).toBe(200);
    expect(required).not.toHaveBeenCalled();
    expect(getToken()).toBe('fresh');
    expect(calls.some((c) => c.startsWith('POST /auth/refresh'))).toBe(true);
  });
});

describe('forbidden notice', () => {
  it('announces a 403 once with the server message', async () => {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined, removeItem: () => undefined });
    window.fetch = vi.fn(async () => new Response('Forbidden: missing permission list on jobs', { status: 403 })) as unknown as typeof fetch;
    installAuthFetch();
    const { FORBIDDEN_EVENT } = await import('../auth');
    const seen: string[] = [];
    window.addEventListener(FORBIDDEN_EVENT, (e) => seen.push((e as CustomEvent<string>).detail));
    await fetch('/api/v1/namespaces/default/jobs/my-job');
    await fetch('/api/v1/namespaces/default/jobs/my-job');
    expect(seen).toEqual(['Forbidden: missing permission list on jobs']);
  });

  it('does not announce a refusal to list (the page names the missing right)', async () => {
    vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => undefined, removeItem: () => undefined });
    window.fetch = vi.fn(async () => new Response('{"message":"roles.kubeadp.io is forbidden"}', { status: 403 })) as unknown as typeof fetch;
    installAuthFetch();
    const { FORBIDDEN_EVENT } = await import('../auth');
    const seen: string[] = [];
    window.addEventListener(FORBIDDEN_EVENT, (e) => seen.push((e as CustomEvent<string>).detail));
    await fetch('/api/v1/namespaces/default/roles');
    await fetch('/api/v1/teams?limit=100');
    expect(seen).toEqual([]);
    await fetch('/api/v1/namespaces/default/roles/viewer');
    expect(seen).toEqual(['roles.kubeadp.io is forbidden']);
  });
});
