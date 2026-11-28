// Bearer-token handling for the API. The server validates Kubernetes tokens
// (TokenReview), so the UI stores one in localStorage, adds it to same-origin
// /api/ requests, and asks for it when the server answers 401.
const KEY = 'kubeadp.token';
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

export function installAuthFetch(): void {
  const original = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url =
      typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    const sameOriginApi = url.startsWith('/api/') || url.startsWith(`${location.origin}/api/`);
    const token = getToken();
    let nextInit = init;
    if (sameOriginApi && token) {
      const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
      if (!headers.has('Authorization')) headers.set('Authorization', `Bearer ${token}`);
      nextInit = { ...init, headers };
    }
    const response = await original(input, nextInit);
    if (sameOriginApi && response.status === 401) {
      window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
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
      this.onerror?.();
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
  URL.revokeObjectURL(href);
}
