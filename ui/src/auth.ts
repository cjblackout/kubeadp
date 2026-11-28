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
