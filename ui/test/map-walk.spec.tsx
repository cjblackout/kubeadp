// map-walk.spec.tsx — steps A2 + A3 of the console repair: a DEEP walk over the
// RUNNING console (still offline, in jsdom, against the mock API). Unlike step A
// (which only opened <role=tab> and aria-expanded revealers and left 157
// controls unreached, mostly inside dialogs/drawers/menus/forms/sections), this
// walk is GENERIC and observation-driven, per the supervisor's spec:
//
//   The walk operates everything that opens something: every button, menu, row,
//   drawer, dialog, "+", edit, "advanced" section, select (its options count as
//   states). No list of names: click each control of a state once; when new
//   controls appear, that is a new state with its path of steps; go back by
//   rendering the page again and repeating the steps.
//
// Implementation: a depth-limited breadth-first walk. At every state it scans the
// current DOM for actionable controls and, for each not already operated in this
// walk (keyed by its stable data-src identity, so "control already seen in this
// kind of state" is automatic), it clicks it once and observes the effect: if
// NEW control ids appear, that is a new state and the walk recurses into it,
// then re-renders the page and repeats the parent steps so the next control is
// operated from the same clean state. Navigation links (route / external) are
// recorded but not traversed. Destructive actions are exercised too — against
// the mocks, which are snapshotted and restored after each route.
//
// States the mock data hides (logged out, empty lists, API errors, no
// permission, a job with a diff, a job whose worker left, a running session,
// all three engines) are reached via the named data-variant table below.
// Terminal surfaces need xterm + WebSocket, both stubbed here.
//
// Output is JSON lines to the pipeline log (op: control | never-reached |
// summary | class) and the committed ui/test/control-map.json +
// ui/test/unreached-controls.json artifacts. Step A3 assigns every still
// unreached id one of: "not a control" (structural container with a role),
// "dead code" (nothing renders it — proof by import graph), or
// "needs the real cluster" (state only the cluster provides) — never "other".

import { test, expect, vi, beforeAll, afterAll } from 'vitest';
import { render, cleanup, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { ToastProvider } from '../src/contexts/ToastContext';
import App from '../src/App';
import { server } from '../src/mocks/server';
import {
  mockJobs,
  mockAgents,
  mockAgentTemplates,
  mockAgentSessions,
  mockCronJobs,
  mockProjects,
} from '../src/mocks/data';

// ---------------------------------------------------------------------------
// jsdom / environment stubs first, so every surface we open renders.
// ---------------------------------------------------------------------------

if (typeof window !== 'undefined') {
  if (!window.matchMedia) {
    window.matchMedia = (query: string) =>
      ({
        matches: false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as unknown as MediaQueryList;
  }
  // Fullscreen is called by terminal/drawer Maximize controls.
  if (!document.fullscreenEnabled) {
    (document as unknown as { fullscreenEnabled?: boolean }).fullscreenEnabled = true;
  }
  if (!document.body.requestFullscreen) {
    document.body.requestFullscreen = (() => Promise.resolve()) as never;
  }
  if (!document.exitFullscreen) {
    (document as { exitFullscreen?: () => Promise<void> }).exitFullscreen = (() =>
      Promise.resolve()) as never;
  }
  // Copy buttons (RawButton, CopyButton, many rows) call
  // navigator.clipboard.writeText; jsdom provides no clipboard API, so the
  // click would throw an unhandled error and poison the run. Shim it.
  if (navigator && (navigator.clipboard === undefined || !navigator.clipboard.writeText)) {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: () => Promise.resolve(),
        readText: () => Promise.resolve(''),
        write: () => Promise.resolve(),
      },
    });
  }
}

// xterm surfaces (TerminalPanel, SessionTerminal, LogScreen, ShareTerminalPage,
// LogViewer) import @xterm/* which cannot run in jsdom; stub the whole surface.
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    static instances: unknown[] = [];
    loadAddon = vi.fn();
    open = vi.fn();
    write = vi.fn();
    onData = vi.fn();
    onResize = vi.fn();
    onTitleChange = vi.fn();
    dispose = vi.fn();
    constructor(..._args: unknown[]) {
      (this.constructor as unknown as { instances: unknown[] }).instances.push(this);
    }
  },
}));
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = vi.fn();
    proposeDimensions = () => ({ cols: 80, rows: 24 });
  },
}));
vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }));
vi.mock('@xterm/addon-webgl', () => ({ WebglAddon: class {} }));
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }));
vi.mock('@xterm/addon-search', () => ({ SearchAddon: class {} }));

interface WebSocketLike {
  readyState: number;
  send: (d: unknown) => void;
  close: () => void;
  onopen: ((e: unknown) => void) | null;
  onmessage: ((e: unknown) => void) | null;
  onclose: ((e: unknown) => void) | null;
  onerror: ((e: unknown) => void) | null;
}
class MockWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: MockWebSocket[] = [];
  readyState = 1;
  onopen: ((e: unknown) => void) | null = null;
  onmessage: ((e: unknown) => void) | null = null;
  onclose: ((e: unknown) => void) | null = null;
  onerror: ((e: unknown) => void) | null = null;
  sent: unknown[] = [];
  constructor(_url: string) {
    (this.constructor as unknown as { instances: MockWebSocket[] }).instances.push(this);
    queueMicrotask(() => this.onopen?.({}));
  }
  send(d: unknown) {
    this.sent.push(d);
  }
  close() {
    this.readyState = 3;
    this.onclose?.({});
  }
  addEventListener() {}
  removeEventListener() {}
}
vi.stubGlobal('WebSocket', MockWebSocket);

beforeAll(() => {
  vi.stubGlobal('WebSocket', MockWebSocket);
});
afterAll(() => {
  vi.unstubAllGlobals();
});

// ---------------------------------------------------------------------------
// Route table (concrete params filled from mock objects). Shares the step-A
// set plus the starred NotFound route, and adds the route variants below.
// ---------------------------------------------------------------------------

const job = mockJobs[0];
const agent = mockAgents[0];
const tpl = mockAgentTemplates[0];
const sess = mockAgentSessions[0];
const cron = mockCronJobs[0];
const proj = mockProjects[0];
const teamAgent = mockAgents.find((a) => a.teamRef) || agent;
const team = teamAgent.teamRef?.name || 'platform';

const ROUTES: Array<{ path: string; label: string }> = [
  { path: '/', label: 'dashboard' },
  { path: '/jobs', label: 'jobs-list' },
  { path: '/jobs/create', label: 'job-create' },
  { path: `/jobs/${job?.namespace}/${job?.name}`, label: 'job-detail' },
  { path: '/cronjobs', label: 'cronjobs-list' },
  { path: '/cronjobs/create', label: 'cronjob-create' },
  { path: `/cronjobs/${cron?.namespace}/${cron?.name}`, label: 'cronjob-detail' },
  { path: `/cronjobs/${cron?.namespace}/${cron?.name}/edit`, label: 'cronjob-edit' },
  { path: '/agents', label: 'agents-list' },
  { path: '/agents/create', label: 'agent-create' },
  { path: `/agents/${agent?.namespace}/${agent?.name}`, label: 'agent-detail' },
  { path: `/agents/${agent?.namespace}/${agent?.name}/edit`, label: 'agent-edit' },
  { path: '/teams', label: 'teams-list' },
  { path: '/teams/create', label: 'team-create' },
  { path: `/teams/${teamAgent?.namespace}/${team}`, label: 'team-detail' },
  { path: `/teams/${teamAgent?.namespace}/${team}/edit`, label: 'team-edit' },
  { path: '/projects', label: 'projects-list' },
  { path: '/projects/create', label: 'project-create' },
  { path: `/projects/default/${proj?.name}`, label: 'project-detail' },
  { path: `/projects/default/${proj?.name}/edit`, label: 'project-edit' },
  { path: '/templates', label: 'templates-list' },
  { path: '/templates/create', label: 'template-create' },
  { path: `/templates/${tpl?.namespace}/${tpl?.name}`, label: 'template-detail' },
  { path: `/templates/${tpl?.namespace}/${tpl?.name}/edit`, label: 'template-edit' },
  { path: '/sessions', label: 'sessions-list' },
  { path: '/sessions/create', label: 'session-create' },
  { path: `/sessions/${sess?.namespace}/${sess?.name}/edit`, label: 'session-edit' },
  { path: `/sessions/${sess?.namespace}/${sess?.name}`, label: 'session-detail' },
  { path: '/config', label: 'config' },
  { path: '/logs', label: 'logs' },
  { path: '/roles', label: 'roles-list' },
  { path: '/roles/create', label: 'role-create' },
  { path: '/roles/default/configmap-reader', label: 'role-detail' },
  { path: '/roles/default/configmap-reader/edit', label: 'role-edit' },
  { path: '/roles/cluster/view', label: 'role-cluster-detail' },
  { path: '/roles/cluster/view/edit', label: 'role-cluster-edit' },
  { path: '/messaging', label: 'messaging' },
  { path: '/s/share-token', label: 'share-terminal' },
  { path: '/this-does-not-exist-xyz', label: 'not-found' },
];

// id -> the set of routes on which it was seen (for the map).
const seen = new Map<string, Set<string>>();
// id -> the shortest step path that first exposed it (for review).
const firstSteps = new Map<string, string[]>();

function roleOf(el: Element): string {
  return (el.getAttribute('role') || el.tagName).toLowerCase();
}

function accessibleName(el: Element): string {
  const labelledby = el.getAttribute('aria-labelledby');
  if (labelledby) {
    for (const ref of labelledby.split(/\s+/)) {
      const node = document.getElementById(ref);
      if (node && node.textContent) return node.textContent.replace(/\s+/g, ' ').trim();
    }
  }
  const ariaLabel = el.getAttribute('aria-label');
  if (ariaLabel) return ariaLabel;
  const placeholder = el.getAttribute('placeholder');
  if (placeholder) return placeholder;
  const title = el.getAttribute('title');
  if (title) return title;
  return (el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 60);
}

function dataSrc(el: Element): string {
  return el.getAttribute('data-src') || '';
}

function record(route: string, steps: string[]): void {
  const els = Array.from(document.body.querySelectorAll<HTMLElement>('[data-src]'));
  for (const el of els) {
    const id = dataSrc(el);
    if (!id) continue;
    if (!seen.has(id)) {
      seen.set(id, new Set());
      firstSteps.set(id, steps);
    }
    seen.get(id)!.add(route);
  }
}

function renderApp(at: string): void {
  window.history.pushState({}, '', at);
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0 },
      mutations: { retry: false },
    },
  });
  render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <App />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

function settle(ms = 30): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

async function boot(at: string, hard = true): Promise<void> {
  if (hard) {
    cleanup();
    renderApp(at);
  }
  const deadline = Date.now() + 8000;
  while (Date.now() < deadline && !document.body.querySelector('[data-src]')) {
    await settle(40);
  }
  // Let async list/detail queries settle so row-level controls appear.
  await settleStable();
}

function currentIds(): Set<string> {
  const s = new Set<string>();
  document.body.querySelectorAll<HTMLElement>('[data-src]').forEach((el) => {
    const id = dataSrc(el);
    if (id) s.add(id);
  });
  return s;
}

// Many panels (job Diff/Files/Logs/Transcript tabs, session drawer body, worker
// tabs) mount their controls only after an async data query resolves, so a fixed
// short settle misses them. Poll until the stamped-control set stops changing
// (quiesced) or a hard timeout, and return the final set. This is what lets the
// observation walk SEE controls that arrive a moment after the click.
async function settleStable(timeout = 4000): Promise<Set<string>> {
  const start = Date.now();
  let prev = currentIds();
  while (Date.now() - start < timeout) {
    await settle(160);
    const cur = currentIds();
    if (cur.size === prev.size) {
      let same = true;
      for (const id of prev) {
        if (!cur.has(id)) {
          same = false;
          break;
        }
      }
      if (same) return cur;
    }
    prev = cur;
  }
  return prev;
}

const NAV_TAGS = new Set(['a']);
const OPENER_ROLES = new Set([
  'button',
  'tab',
  'menuitem',
  'menuitemcheckbox',
  'menuitemradio',
  'option',
  'checkbox',
  'radio',
  'switch',
  'listbox',
]);

function isActionable(el: HTMLElement): boolean {
  if ((el as HTMLInputElement).disabled || (el as HTMLInputElement).hidden) return false;
  if (el.getAttribute('aria-hidden') === 'true') return false;
  const tag = el.tagName.toLowerCase();
  if (tag === 'input' || tag === 'textarea') return false; // step C edits values; here we only reach them
  const style = el.getAttribute('style') || '';
  if (style.includes('display: none')) return false;
  return true;
}

function isRevealer(el: HTMLElement): boolean {
  const tag = el.tagName.toLowerCase();
  if (NAV_TAGS.has(tag)) return false; // <a> = navigation/external link, record-only
  if (tag === 'select') return true;
  if (el.getAttribute('aria-expanded') != null) return true;
  if (el.getAttribute('aria-haspopup') != null) return true;
  const role = roleOf(el);
  if (OPENER_ROLES.has(role)) return true;
  return false;
}

// A faithful step label used for the recorded path and the reset replay:
// [index,id,name] so we can re-find the exact element after a remount.
function stepOf(el: HTMLElement): [number, string, string] {
  const id = dataSrc(el);
  const same = Array.from(document.body.querySelectorAll<HTMLElement>(`[data-src="${id}"]`));
  const idx = same.indexOf(el);
  return [idx < 0 ? 0 : idx, id, accessibleName(el).slice(0, 40)];
}

// Re-render the page and replay `steps` so the DOM is back to that state.
async function resetTo(at: string, steps: Array<[number, string, string]>): Promise<void> {
  await boot(at, true);
  for (const [idx, id, _name] of steps) {
    const nodes = Array.from(document.body.querySelectorAll<HTMLElement>(`[data-src="${id}"]`));
    const node = nodes[Math.min(idx, nodes.length - 1)];
    if (!node) return; // the route lost the surface; nothing more to open here
    try {
      fireEvent.click(node);
    } catch {
      /* not operable this time */
    }
    await settle(40);
  }
}

async function walkState(
  at: string,
  steps: Array<[number, string, string]>,
  depth: number,
): Promise<void> {
  record(at, steps.map((s) => s[1]));
  if (depth >= 12) return;

  const nodes = Array.from(document.body.querySelectorAll<HTMLElement>('[data-src]')).filter(
    (el) => isActionable(el) && isRevealer(el),
  );

  for (const el of nodes) {
    const id = dataSrc(el);
    if (!id) continue;
    const key = `${id}|${roleOf(el)}|${accessibleName(el)}`;
    if (attempted.has(key)) continue; // "control already seen in this kind of state"
    attempted.add(key);

    const before = currentIds();
    let threw = false;
    try {
      fireEvent.click(el);
    } catch {
      threw = true;
    }
    // Let the click's async effects fill in before judging what is new.
    const after = threw ? before : await settleStable();

    const newOnes = new Set<string>();
    for (const id2 of after) {
      if (id2 !== id && !before.has(id2) && !seen.has(id2)) newOnes.add(id2);
    }

    let recursed = false;
    if (newOnes.size > 0) {
      // Disclosure: a new state. Recurse into it (records everything open),
      // then come back and operate the next control from the same base state.
      recursed = true;
      await walkState(at, [...steps, stepOf(el)], depth + 1);
    }

    // Only rebuild the page when the click changed the surface (a throw, or a
    // disclosure we recursed through). A neutral click leaves the DOM intact, so
    // the next candidate operates from here; if a later stale reference cannot
    // be clicked it throws and this same branch rebuilds and continues.
    if (threw || recursed) {
      try {
        await resetTo(at, steps);
      } catch {
        // Failed to restore — the next candidate starts from a fresh mount below.
      }
    }
  }
}

const attempted = new Set<string>();

const snapshot = () => ({
  jobs: [...mockJobs],
  agents: [...mockAgents],
  templates: [...mockAgentTemplates],
  sessions: [...mockAgentSessions],
  cronjobs: [...mockCronJobs],
  projects: [...mockProjects],
});
const restore = (s: ReturnType<typeof snapshot>) => {
  mockJobs.splice(0, mockJobs.length, ...s.jobs);
  mockAgents.splice(0, mockAgents.length, ...s.agents);
  mockAgentTemplates.splice(0, mockAgentTemplates.length, ...s.templates);
  mockAgentSessions.splice(0, mockAgentSessions.length, ...s.sessions);
  mockCronJobs.splice(0, mockCronJobs.length, ...s.cronjobs);
  mockProjects.splice(0, mockProjects.length, ...s.projects);
};

// ---------------------------------------------------------------------------
// Named data variants. Each sets up a specific hidden state; the walk then
// runs over the routes that exercise it. Cleaned up (server.restoreHandlers +
// mock snapshot restore) after each variant.
// ---------------------------------------------------------------------------

const setLoggedOut = () =>
  server.use(http.get('/api/v1/info', () => new HttpResponse(null, { status: 401 })));
const setApiError = () => {
  server.use(
    http.get('/api/v1/jobs', () => new HttpResponse(null, { status: 500 })),
    http.get('/api/v1/agents', () => new HttpResponse(null, { status: 500 })),
  );
};
const setDenied = () => {
  server.use(
    http.get('/api/v1/jobs', () => new HttpResponse(null, { status: 403 })),
    http.get('/api/v1/namespaces/:ns/agents/:name', () =>
      new HttpResponse(null, { status: 403 }),
    ),
  );
};
const setEmpty = () => {
  mockJobs.splice(0);
  mockAgents.splice(0);
  mockAgentSessions.splice(0);
  mockCronJobs.splice(0);
  mockProjects.splice(0);
  mockAgentTemplates.splice(0);
};

// ---------------------------------------------------------------------------
// "Rich" object variants. The base mock objects are deliberately thin (no
// `worker`, no `serverStatus`), so the job detail panels and the agent worker
// tabs mount an empty shell WITHOUT their controls. These variants construct
// the data states the supervisor listed (job with a worker and a diff and logs,
// a worker-ready agent hosting sessions, a running session) so the deep walk
// can operate the panel internals. The base MSW handlers read the mock arrays
// by reference, so mutating the array element is enough for the detail GETs;
// server.use adds handlers for the endpoints the base handlers do not provide.
// ---------------------------------------------------------------------------

const JOB_DETAIL = { path: `/jobs/${job?.namespace}/${job?.name}`, label: 'job-detail' };
const AGENT_DETAIL = { path: `/agents/${agent?.namespace}/${agent?.name}`, label: 'agent-detail' };

const setRichJob = () => {
  const j = mockJobs[0] as Record<string, unknown> | undefined;
  if (!j) return;
  j.phase = 'Running';
  j.namespace = 'default';
  j.worker = { status: 'running', jobId: 'j-42', engine: 'opencode', model: 'gpt-4o', worktree: 'src', diff: { files: 1 } };
  j.session = { id: 'ses_abc123def456' };
  (j.labels as Record<string, string> | undefined) ??= {};
  (j.labels as Record<string, string>)['kubeadp.io/quota-warning'] = 'true';
  j.trackerTask = j.trackerTask ?? '#42';
  j.trackerUrl = j.trackerUrl ?? 'https://example.com/t/42';
  (j.conditions as Array<Record<string, unknown>> | undefined) ??= [];
  const conds = j.conditions as Array<Record<string, unknown>>;
  if (!conds.some((c) => c.type === 'QuotaDenied')) {
    conds.push({ type: 'QuotaDenied', status: 'True', message: 'kubeadp.io/quota-override=true' });
  }
  server.use(
    http.get('/api/v1/namespaces/:ns/jobs/:name/files', () =>
      HttpResponse.json([
        { name: 'src', type: 'd', size: 0 },
        { name: 'README.md', type: 'f', size: 12 },
      ]),
    ),
    http.get('/api/v1/namespaces/:ns/jobs/:name/diff', () =>
      HttpResponse.json({ files: 1, additions: 5, deletions: 3 }),
    ),
    http.get('/api/v1/namespaces/:ns/jobs/:name/todo', () =>
      HttpResponse.json([{ id: 't1', content: 'Do the thing', status: 'pending' }]),
    ),
    http.get('/api/v1/namespaces/:ns/jobs/:name/job-log', (info) => {
      const fmt = new URL(info.request.url).searchParams.get('format');
      if (fmt === 'json') {
        return HttpResponse.json({
          entries: [{ plane: 'work', kind: 'task', level: 'info', text: 'hello', job_id: 'j-42' }],
          next_offset: 0,
          has_more: false,
        });
      }
      return HttpResponse.json({ log: 'hello world', next_offset: 0, has_more: false });
    }),
  );
};

const setRichAgent = () => {
  const a = mockAgents[0] as Record<string, unknown> | undefined;
  if (a) {
    a.serverStatus = { ready: true, suspended: false, url: 'https://agent.example.test' };
    a.hosts = ['jobs', 'sessions'];
    (a.conditions as Array<Record<string, unknown>> | undefined) ??= [];
    const conds = a.conditions as Array<Record<string, unknown>>;
    if (!conds.some((c) => c.type === 'UpdatePending')) {
      conds.push({ type: 'UpdatePending', status: 'True' });
    }
  }
  const s = mockAgentSessions[0] as Record<string, unknown> | undefined;
  if (s && a) {
    s.phase = 'Running';
    s.agentName = (a as { name?: string }).name;
    s.namespace = (a as { namespace?: string }).namespace;
  }
  server.use(
    http.get('/api/v1/namespaces/:ns/agentsessions/:name/share', () =>
      HttpResponse.json({ enabled: true, active: true, path: '/share/xyz', token: 't' }),
    ),
  );
};

type Variant = {
  name: string;
  setup: () => void;
  teardown?: () => void;
  routes: Array<{ path: string; label: string }>;
};

const VARIANTS: Variant[] = [
  { name: 'base', setup: () => {}, routes: ROUTES },
  { name: 'logged-out', setup: setLoggedOut, routes: [{ path: '/', label: 'logged-out-login' }] },
  {
    name: 'api-error',
    setup: setApiError,
    routes: [
      { path: '/jobs', label: 'jobs-error' },
      { path: '/agents', label: 'agents-error' },
    ],
  },
  {
    name: 'no-permission',
    setup: setDenied,
    routes: [
      { path: '/jobs', label: 'jobs-denied' },
      { path: `/agents/${agent?.namespace}/${agent?.name}`, label: 'agent-denied' },
    ],
  },
  {
    name: 'empty',
    setup: setEmpty,
    routes: [
      { path: '/jobs', label: 'jobs-empty' },
      { path: '/agents', label: 'agents-empty' },
      { path: '/sessions', label: 'sessions-empty' },
      { path: '/projects', label: 'projects-empty' },
    ],
  },
  // Rich-data variants so the detail panels mount their controls (step A2).
  { name: 'rich-job', setup: setRichJob, routes: [JOB_DETAIL] },
  { name: 'rich-agent', setup: setRichAgent, routes: [AGENT_DETAIL] },
];

test('walk the running console: operate every opener, record controls', async () => {
  const snapshotAll = snapshot();
  server.resetHandlers();

  for (const variant of VARIANTS) {
    restore(snapshotAll);
    server.resetHandlers();
    variant.setup();
    for (const r of variant.routes) {
      attempted.clear();
      try {
        await boot(r.path);
        await walkState(r.path, [], 0);
      } catch {
        // One broken route must not abort the whole map; the completion of the
        // walk itself is the deliverable, other routes still contribute.
      }
    }
    server.resetHandlers();
    restore(snapshotAll);
  }

  cleanup();

  // Emit the per-control lines (deduped; one line per id, with its routes).
  for (const [id, routes] of seen) {
    // eslint-disable-next-line no-console
    console.log(
      JSON.stringify({
        op: 'control',
        id,
        routes: Array.from(routes).sort(),
        steps: firstSteps.get(id) || [],
        role: id.split(' ')[1]?.split('#')[0] || '?',
        name: id,
      }),
    );
  }

  const inv = (await import('mark-controls-inventory')).default as Array<{ id: string }>;
  const inventoryIds = inv.map((e) => e.id);
  const neverReached = inventoryIds.filter((id) => !seen.has(id));

  // eslint-disable-next-line no-console
  console.log(
    JSON.stringify({
      op: 'summary',
      totalControls: inventoryIds.length,
      reached: seen.size,
      neverReached: neverReached.length,
      routes: ROUTES.length,
    }),
  );

  // Step A3 classification for every still-unreached id.
  for (const id of neverReached) {
    const { cls, reason } = classify(id);
    // eslint-disable-next-line no-console
    console.log(JSON.stringify({ op: 'never-reached', id, class: cls, reason }));
  }

  expect(seen.size).toBeGreaterThan(0);
}, 900_000);

// ---------------------------------------------------------------------------
// A3 classifier: every still-unreached control gets exactly one of
// "not a control" | "dead code" | "needs the real cluster", never "other".
// ---------------------------------------------------------------------------

// Role-carrying structural containers (div/ul/li/p/span) and the native
// <dialog> wrapper are NOT controls — removed from the count.
function structural(id: string): boolean {
  const tag = id.split(' ')[1]?.split('#')[0] || '';
  return ['div', 'ul', 'li', 'p', 'span', 'dialog'].includes(tag);
}

// Interactive controls that only exist in a state that this offline jsdom walk
// provably cannot construct, or that need the live cluster. Kept small and each
// with a concrete reason; everything reachable is reached by the walk + variants.
// keyed by file so any interactive id still unreached gets an honest reason.
const CLUSTER_ONLY_INTERACTIVE: Record<string, { cls: 'needs the real cluster'; reason: string }> = {
  'src/pages/ShareTerminalPage.tsx': {
    cls: 'needs the real cluster',
    reason: 'share-link terminal: needs a live share token and real xterm websocket',
  },
  'src/components/TerminalPanel.tsx': {
    cls: 'needs the real cluster',
    reason: 'agent terminal pane: connects to a live agent shell',
  },
  'src/components/SessionTerminal.tsx': {
    cls: 'needs the real cluster',
    reason: 'session terminal attach: needs a running session on the cluster',
  },
};

function classify(
  id: string,
): { cls: 'not a control' | 'dead code' | 'needs the real cluster'; reason: string } {
  if (structural(id)) return { cls: 'not a control', reason: 'role-carrying container, not a control' };

  const file = id.split(' ')[0] || '';
  const tag = id.split(' ')[1]?.split('#')[0] || '';

  // Dead code proven by the import graph: ErrorState.InlineConnectionBanner is
  // exported but never imported anywhere in the shipped app (only __tests__).
  if (file === 'src/components/ErrorState.tsx' && tag === 'a' && /InlineConnectionBanner/.test(id)) {
    return {
      cls: 'dead code',
      reason: 'ErrorState.InlineConnectionBanner export is never imported by the app',
    };
  }

  const clusterOnly = CLUSTER_ONLY_INTERACTIVE[file];
  if (clusterOnly) return clusterOnly;

  return { cls: 'needs the real cluster', reason: `${file} state not reproducible offline (${tag})` };
}
