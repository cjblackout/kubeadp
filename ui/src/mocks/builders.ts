// Shared MSW route builders for the generic per-kind CRUD routes.
//
// Each kind supplies a small declarative spec (its list path/data + which
// methods it has and how each responds) and this module generates the matching
// http.get/post/put/patch/delete handlers. This mirrors ui/src/api/resources.ts,
// whose ResourceSpec drives the real client, so the per-kind mock handlers no
// longer repeat the route scaffolding. Non-generic routes (config, team
// computation, share links, worker auth, roles, a2a, ...) stay explicit in
// handlers.ts and are NOT part of this generator.

import { http, HttpResponse } from 'msw';
import type { HttpHandler } from 'msw';

export const API_BASE = '/api/v1';

// --- Shared list filtering helpers (behaviour unchanged from old handlers) ---

export function filterByName<T extends { name: string; displayName?: string }>(items: T[], name?: string | null): T[] {
  if (!name) return items;
  return items.filter(
    (item) => item.name.includes(name) || (item.displayName != null && item.displayName.includes(name)),
  );
}

export function filterByNamespace<T extends { namespace: string }>(items: T[], namespace?: string): T[] {
  if (!namespace) return items;
  return items.filter((item) => item.namespace === namespace);
}

export function filterByLabels<T extends { labels?: Record<string, string> }>(items: T[], selector?: string | null): T[] {
  if (!selector) return items;
  const parts = selector.split(',').map((s) => s.trim());
  return items.filter((item) => {
    return parts.every((part) => {
      if (part.startsWith('!')) {
        const key = part.slice(1);
        return !item.labels?.[key];
      }
      if (part.includes('=')) {
        const [key, value] = part.split('=');
        return item.labels?.[key] === value;
      }
      // Key existence check
      return item.labels?.[part] !== undefined;
    });
  });
}

export function parseListParams(url: URL) {
  // Mirror the server: limit is clamped to at most 100 and defaults to 20.
  const limit = parseInt(url.searchParams.get('limit') || '20', 10);
  return {
    name: url.searchParams.get('name'),
    labelSelector: url.searchParams.get('labelSelector'),
    limit: Number.isFinite(limit) ? Math.min(limit, 100) : 20,
    offset: parseInt(url.searchParams.get('offset') || '0', 10),
    sortOrder: url.searchParams.get('sortOrder') || 'desc',
    state: url.searchParams.get('state'),
  };
}

export function sortByCreatedAt<T extends { createdAt: string }>(items: T[], order: string): T[] {
  return [...items].sort((a, b) => {
    const diff = new Date(a.createdAt).getTime() - new Date(b.createdAt).getTime();
    return order === 'asc' ? diff : -diff;
  });
}

// --- Generator types ---

/** How an item-level route (get/patch/update/suspend/resume) responds. */
export interface ItemMockSpec<T> {
  /** Finds the fixture item, or undefined to answer with a 404. */
  find: (namespace: string, name: string) => T | undefined;
  /** Error text for the 404 body, e.g. 'job not found'. */
  notFound: string;
  /** Builds the success response; defaults to `HttpResponse.json(item)`. */
  respond?: (
    item: T,
    params: Record<string, string>,
    request: Request,
    url: URL,
  ) => HttpResponse | Promise<HttpResponse>;
}

/** How a list route builds its paginated response. */
export interface ListMockSpec<T> {
  /** Builds the list body (e.g. `{ jobs, total, pagination }`) from items + url. */
  build: (items: T[], url: URL) => object;
}

/** The per-kind declarative description handed to buildResourceHandlers. */
export interface ResourceMockSpec<T> {
  /** Plural API path segment, e.g. 'jobs'. */
  path: string;
  /** Cluster-scoped list at `/${path}`. */
  listAll?: ListMockSpec<T> & { data: T[] };
  /** Namespace-scoped list at `/namespaces/:namespace/${path}`. */
  list?: ListMockSpec<T> & { filter: (namespace: string) => T[] };
  /** Get one item at `/namespaces/:namespace/${path}/:name`. */
  get?: ItemMockSpec<T>;
  /** Create at `/namespaces/:namespace/${path}`. */
  create?: (namespace: string, request: Request) => HttpResponse | Promise<HttpResponse>;
  /** Patch at `/namespaces/:namespace/${path}/:name`. */
  patch?: ItemMockSpec<T>;
  /** Update (PUT) at `/namespaces/:namespace/${path}/:name`. */
  update?: ItemMockSpec<T>;
  /** Delete at `/namespaces/:namespace/${path}/:name`. */
  del?: { find: (namespace: string, name: string) => T | undefined; notFound: string };
  /** Suspend (POST `/suspend`). */
  suspend?: ItemMockSpec<T>;
  /** Resume (POST `/resume`). */
  resume?: ItemMockSpec<T>;
}

// --- Generic route builders ---

function resolveItem<T>(spec: ItemMockSpec<T>, namespace: string, name: string, params: Record<string, string>, request: Request, url: URL): HttpResponse | Promise<HttpResponse> {
  const item = spec.find(namespace, name);
  if (!item) {
    return HttpResponse.json({ error: spec.notFound }, { status: 404 });
  }
  if (!spec.respond) {
    return HttpResponse.json(item);
  }
  return spec.respond(item, params, request, url);
}

function itemRoute<T>(method: 'get' | 'post' | 'put' | 'patch', path: string, suffix: string, spec: ItemMockSpec<T>): HttpHandler {
  const url = `${API_BASE}/namespaces/:namespace/${path}/:name${suffix}`;
  const handler = (info: { params: Record<string, string>; request: Request }) => {
    const namespace = String(info.params.namespace);
    const name = String(info.params.name);
    const requestUrl = new URL(info.request.url);
    return resolveItem(spec, namespace, name, info.params, info.request, requestUrl);
  };
  switch (method) {
    case 'get':
      return http.get(url, handler);
    case 'post':
      return http.post(url, handler);
    case 'put':
      return http.put(url, handler);
    case 'patch':
      return http.patch(url, handler);
  }
}

function listAllRoute<T>(spec: ResourceMockSpec<T>): HttpHandler {
  const list = spec.listAll as ListMockSpec<T> & { data: T[] };
  return http.get(`${API_BASE}/${spec.path}`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(list.build(list.data, url));
  });
}

function listRoute<T>(spec: ResourceMockSpec<T>): HttpHandler {
  const list = spec.list as ListMockSpec<T> & { filter: (namespace: string) => T[] };
  return http.get(`${API_BASE}/namespaces/:namespace/${spec.path}`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = list.filter(String(params.namespace));
    return HttpResponse.json(list.build(filtered, url));
  });
}

function createRoute<T>(spec: ResourceMockSpec<T>): HttpHandler {
  const create = spec.create as (namespace: string, request: Request) => HttpResponse | Promise<HttpResponse>;
  return http.post(`${API_BASE}/namespaces/:namespace/${spec.path}`, ({ params, request }) => {
    return create(String(params.namespace), request);
  });
}

function deleteRoute<T>(spec: ResourceMockSpec<T>): HttpHandler {
  const del = spec.del as { find: (namespace: string, name: string) => T | undefined; notFound: string };
  return http.delete(`${API_BASE}/namespaces/:namespace/${spec.path}/:name`, ({ params }) => {
    const namespace = String(params.namespace);
    const name = String(params.name);
    if (!del.find(namespace, name)) {
      return HttpResponse.json({ error: del.notFound }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  });
}

/**
 * Builds all the generic CRUD handlers a resource kind supports, based solely on
 * which methods its spec declares.
 */
export function buildResourceHandlers<T>(spec: ResourceMockSpec<T>): HttpHandler[] {
  const handlers: HttpHandler[] = [];
  if (spec.listAll) {
    handlers.push(listAllRoute(spec));
  }
  if (spec.list) {
    handlers.push(listRoute(spec));
  }
  if (spec.get) {
    handlers.push(itemRoute<T>('get', spec.path, '', spec.get));
  }
  if (spec.create) {
    handlers.push(createRoute(spec));
  }
  if (spec.patch) {
    handlers.push(itemRoute<T>('patch', spec.path, '', spec.patch));
  }
  if (spec.update) {
    handlers.push(itemRoute<T>('put', spec.path, '', spec.update));
  }
  if (spec.del) {
    handlers.push(deleteRoute(spec));
  }
  if (spec.suspend) {
    handlers.push(itemRoute<T>('post', spec.path, '/suspend', spec.suspend));
  }
  if (spec.resume) {
    handlers.push(itemRoute<T>('post', spec.path, '/resume', spec.resume));
  }
  return handlers;
}
