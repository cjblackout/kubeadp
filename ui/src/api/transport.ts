import { AUTH_REQUIRED_EVENT, providerDown, refreshToken } from '../auth';
// Transport layer for the kubeadp API client: errors, request helpers, a small
// query-string builder and the API base. Depends only on ../auth.

export const API_BASE = '/api/v1';

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly requestId?: string;
  /** Seconds from a Retry-After response header, when present. */
  retryAfter?: number;

  constructor(status: number, message: string, code?: string, requestId?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

export function isNotFoundError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 404;
  return (error as { status?: number })?.status === 404;
}

export function isForbiddenError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 403;
  return (error as { status?: number })?.status === 403;
}

export function isConflictError(error: unknown): boolean {
  if (error instanceof ApiError) return error.status === 409;
  return (error as { status?: number })?.status === 409;
}

/**
 * The error of a list that is put together from one request per namespace. A
 * namespace the caller may not read is left out; only when all are refused the
 * refusal is the answer.
 */
export function namespacesError(queries: { error: Error | null }[]): Error | null {
  const errors = queries.flatMap((q) => (q.error ? [q.error] : []));
  const failure = errors.find((e) => !isForbiddenError(e));
  if (failure) return failure;
  return errors.length > 0 && errors.length === queries.length ? errors[0] : null;
}

/** Builds a typed ApiError from a failed response, preferring the server's message. */
export async function httpError(res: Response): Promise<ApiError> {
  // The server answers with JSON ({message|error, code}) or, for authorization refusals, plain text.
  const raw = await res.text().catch(() => '');
  const requestId = res.headers?.get('X-Request-Id')?.trim() || undefined;
  let message = '';
  let code: string | undefined;
  try {
    const body = JSON.parse(raw);
    message = body?.message || body?.error || '';
    if (typeof body?.code === 'string') code = body.code;
  } catch {
    message = raw.trim().slice(0, 300);
  }
  return new ApiError(res.status, message || `HTTP ${res.status}`, code, requestId);
}

/** react-query retry policy: never retry a 4xx answer or 501 Not Implemented (nothing will change), retry others twice. */
export function retryUnlessClientError(failureCount: number, error: unknown): boolean {
  const status = (error as { status?: number })?.status;
  if (status !== undefined && ((status >= 400 && status < 500) || status === 501)) return false;
  return failureCount < 2;
}

/** One query-string entry; `includeWhenDefined` includes falsy but defined values (e.g. offset 0). */
export interface QueryEntry {
  key: string;
  value?: unknown;
  includeWhenDefined?: boolean;
}

/** Builds a URLSearchParams query string, omitting empty values unless includeWhenDefined is set. */
export function buildQuery(entries: QueryEntry[]): string {
  const sp = new URLSearchParams();
  for (const entry of entries) {
    if (entry.value === undefined || entry.value === null) continue;
    if (entry.includeWhenDefined || entry.value) {
      sp.set(entry.key, String(entry.value));
    }
  }
  return sp.toString();
}

/** Appends a query string to a path only when there is one. */
export function withQuery(path: string, query: string): string {
  return query ? `${path}?${query}` : path;
}

async function fetchChecked(path: string, options?: RequestInit): Promise<Response> {
  const doFetch = () =>
    fetch(`${API_BASE}${path}`, {
      ...options,
      headers: {
        'Content-Type': 'application/json',
        ...options?.headers,
      },
    });

  let response = await doFetch();

  if (response.status === 401) {
    // One retry with a refreshed OIDC token; the shared refresh also reports a
    // provider outage instead of signing the user out.
    const refreshed = await refreshToken();
    if (refreshed) {
      response = await doFetch();
    }
    if (response.status === 401) {
      // The provider being down is not a sign-out: the session is still valid
      // and the banner explains. A real 401 asks for a login.
      if (providerDown() === null && typeof window !== 'undefined') {
        window.dispatchEvent(new Event(AUTH_REQUIRED_EVENT));
      }
      throw await httpError(response);
    }
  }

  if (!response.ok) {
    const err = await httpError(response);
    // Surface Retry-After (rate-limited refresh endpoints) on the thrown error.
    const retryAfter = response.headers.get('Retry-After');
    if (retryAfter) {
      const secs = Number(retryAfter);
      if (Number.isFinite(secs)) err.retryAfter = secs;
    }
    throw err;
  }

  return response;
}

export async function request<T>(path: string, options?: RequestInit): Promise<T> {
  const response = await fetchChecked(path, options);
  return response.status === 204 ? (undefined as T) : response.json();
}

/** Like request but returns the body as text (for endpoints that answer text/plain). */
export async function requestText(path: string, options?: RequestInit): Promise<string> {
  return (await fetchChecked(path, options)).text();
}

/** Low-level checked fetch for endpoints that read the raw Response themselves. */
export async function fetchCheckedResponse(path: string, options?: RequestInit): Promise<Response> {
  return fetchChecked(path, options);
}
