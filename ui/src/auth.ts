// Bearer-token handling for the API. The server validates Kubernetes tokens
// (TokenReview) and, when configured, ID tokens of an external OIDC provider.
// The UI stores the token in localStorage, adds it to same-origin /api/
// requests, refreshes an OIDC token before it expires, and asks for a login
// when the server answers 401.
const KEY = 'kubeadp.token';
const EXP_KEY = 'kubeadp.token.exp';
const REFRESH_HEADER = { 'X-Requested-With': 'kubeadp' };
export const SESSION_EVENT = 'kubeadp-session-changed';
export const FORBIDDEN_EVENT = 'kubeadp-forbidden';
let lastForbidden = 0;
export const AUTH_REQUIRED_EVENT = 'kubeadp-auth-required';

export function getToken(): string {
  try {
    return localStorage.getItem(KEY) ?? '';
  } catch {
    return '';
  }
}

export function setToken(token: string): void {
  try {
    if (token) localStorage.setItem(KEY, token);
    else localStorage.removeItem(KEY);
  } catch {
    /* storage unavailable */
  }
}

function getExp(): number {
  try {
    return Number(localStorage.getItem(EXP_KEY) ?? 0) || 0;
  } catch {
    return 0;
  }
}

/** Stores an OIDC token delivered in the URL fragment after the login redirect. */
export function consumeFragmentToken(): boolean {
  const hash = location.hash.startsWith('#') ? location.hash.slice(1) : '';
  if (!hash.includes('kubeadp_token=')) return false;
  const params = new URLSearchParams(hash);
  const token = params.get('kubeadp_token');
  if (!token) return false;
  setToken(token);
  try {
    localStorage.setItem(EXP_KEY, params.get('exp') ?? '0');
  } catch {
    /* storage unavailable */
  }
  history.replaceState(null, '', location.pathname + location.search);
  return true;
}

export interface OidcInfo {
  enabled: boolean;
  issuer?: string;
  loginPath?: string;
}

let oidcInfo: Promise<OidcInfo> | null = null;

/** Whether the server offers login with an OIDC provider. */
export function getOidcInfo(): Promise<OidcInfo> {
  if (!oidcInfo) {
    oidcInfo = fetch('/auth/config')
      .then((r) => (r.ok ? (r.json() as Promise<OidcInfo>) : { enabled: false }))
      .catch(() => ({ enabled: false }));
  }
  return oidcInfo;
}

/** Starts the OIDC login; the browser returns here with a token in the URL fragment. */
export function startLogin(): void {
  location.assign(`/auth/login?return=${encodeURIComponent(location.pathname + location.search)}`);
}

export interface SessionInfo {
  signedIn: boolean;
  user?: string;
  groups?: string[];
  exp?: number;
}

let session: SessionInfo = { signedIn: false };
let refreshTimer: ReturnType<typeof setTimeout> | undefined;

function setSession(next: SessionInfo): void {
  session = next;
  window.dispatchEvent(new Event(SESSION_EVENT));
  if (refreshTimer) clearTimeout(refreshTimer);
  if (next.signedIn && next.exp) {
    const ms = Math.min(2_000_000_000, Math.max(5_000, (next.exp - 60) * 1000 - Date.now()));
    refreshTimer = setTimeout(() => void refreshToken(), ms);
  }
}

/** Whether the browser holds a login (a cookie session, or a stored bearer token). */
export function isSignedIn(): boolean {
  return session.signedIn || getToken() !== '';
}

export function currentSession(): SessionInfo {
  return session;
}

/** Reads the cookie session of an OIDC login; the token itself stays in an HttpOnly cookie. */
export async function loadSession(): Promise<SessionInfo> {
  if (getToken() !== '') {
    setSession({ signedIn: true, exp: getExp() || undefined });
    return session;
  }
  try {
    const r = await fetch('/auth/session', { credentials: 'same-origin' });
    if (r.ok) {
      const body = (await r.json()) as SessionInfo;
      setSession({ ...body, signedIn: true });
      return session;
    }
  } catch {
    /* offline */
  }
  setSession({ signedIn: false });
  return session;
}

let refreshing: Promise<boolean> | null = null;

/** Exchanges the refresh cookie for a new ID token. Resolves false when there is no session. */
export function refreshToken(): Promise<boolean> {
  if (!refreshing) {
    refreshing = fetch('/auth/refresh', { method: 'POST', headers: REFRESH_HEADER, credentials: 'same-origin' })
      .then(async (r) => {
        if (!r.ok) return false;
        const body = (await r.json()) as { token?: string; exp?: number; user?: string };
        if (body.token) {
          // The token was too large for the cookie: the UI keeps it.
          setToken(body.token);
          try {
            localStorage.setItem(EXP_KEY, String(body.exp ?? 0));
          } catch {
            /* storage unavailable */
          }
        }
        setSession({ signedIn: true, user: body.user ?? session.user, exp: body.exp });
        return true;
      })
      .catch(() => false)
      .finally(() => {
        refreshing = null;
      });
  }
  return refreshing;
}

/** Forgets the token and the server-side session, then leaves through the provider's logout if it has one. */
export async function logout(): Promise<void> {
  let endSession = '';
  try {
    const r = await fetch('/auth/logout', {
      method: 'POST',
      headers: { ...REFRESH_HEADER, 'Content-Type': 'application/json' },
      body: JSON.stringify({ idToken: getToken() }),
      credentials: 'same-origin',
    });
    if (r.ok) endSession = ((await r.json()) as { endSession?: string }).endSession ?? '';
  } catch {
    /* offline: still forget the token */
  }
  setToken('');
  setSession({ signedIn: false });
  try {
    localStorage.removeItem(EXP_KEY);
  } catch {
    /* storage unavailable */
  }
  if (endSession) location.assign(endSession);
  else location.reload();
}

export function installAuthFetch(): void {
  const original = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url =
      typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    const sameOriginApi = url.startsWith('/api/') || url.startsWith(`${location.origin}/api/`);
    // An OIDC token is refreshed shortly before it expires.
    const exp = getExp();
    if (sameOriginApi && exp > 0 && exp - Date.now() / 1000 < 60) {
      await refreshToken();
    }
    const token = getToken();
    let nextInit = init;
    if (sameOriginApi) {
      const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
      // Marks the request as made by the app (required with the session cookie for writes).
      headers.set('X-Requested-With', 'kubeadp');
      if (token && !headers.has('Authorization')) headers.set('Authorization', `Bearer ${token}`);
      nextInit = { ...init, headers };
    }
    let response = await original(input, nextInit);
    if (sameOriginApi && response.status === 401) {
      // One retry with a refreshed OIDC token before asking for a login.
      if ((getExp() > 0 || session.signedIn) && (await refreshToken())) {
        const headers = new Headers(nextInit?.headers ?? (input instanceof Request ? input.headers : undefined));
        if (getToken()) headers.set('Authorization', `Bearer ${getToken()}`);
        response = await original(input, { ...nextInit, headers });
      }
      if (response.status === 401) window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
    }
    if (sameOriginApi && response.status === 403 && Date.now() - lastForbidden > 10_000) {
      // Signed in, but Kubernetes RBAC refuses: say so instead of showing empty lists.
      lastForbidden = Date.now();
      const text = await response.clone().text().catch(() => '');
      window.dispatchEvent(new CustomEvent(FORBIDDEN_EVENT, { detail: text.trim() }));
    }
    return response;
  };
}

/**
 * EventSource replacement that sends the bearer token (the native EventSource
 * cannot set headers). Implements the subset the UI uses: onopen, onmessage,
 * onerror and close. It does not auto-reconnect; callers retry on error.
 */
export class AuthEventSource {
  onopen: (() => void) | null = null;
  onmessage: ((event: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  private controller = new AbortController();

  constructor(url: string) {
    void this.run(url);
  }

  close(): void {
    this.controller.abort();
  }

  private async run(url: string): Promise<void> {
    try {
      const response = await fetch(url, {
        headers: { Accept: 'text/event-stream' },
        signal: this.controller.signal,
      });
      if (!response.ok || !response.body) {
        this.onerror?.();
        return;
      }
      this.onopen?.();
      const reader = response.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let idx: number;
        while ((idx = buffer.search(/\r?\n\r?\n/)) >= 0) {
          const block = buffer.slice(0, idx);
          buffer = buffer.slice(idx).replace(/^\r?\n\r?\n/, '');
          const data = block
            .split(/\r?\n/)
            .filter((l) => l.startsWith('data:'))
            .map((l) => l.slice(5).replace(/^ /, ''))
            .join('\n');
          if (data) this.onmessage?.({ data });
        }
      }
      if (!this.controller.signal.aborted) this.onerror?.();
    } catch {
      if (!this.controller.signal.aborted) this.onerror?.();
    }
  }
}

/** Downloads an authenticated API resource as a file. */
export async function downloadFile(url: string, filename: string): Promise<void> {
  const response = await fetch(url);
  if (!response.ok) {
    let message = `HTTP ${response.status}`;
    try {
      const body = await response.json();
      if (body?.message) message = body.message;
    } catch {
      /* not JSON */
    }
    throw new Error(message);
  }
  const blob = await response.blob();
  const href = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = href;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
