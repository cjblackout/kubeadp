// map-walk.spec.ts — Step A of the console repair: build the control map from
// the RUNNING console, not from source. It renders the whole App (ui/src/App)
// against the mock API (ui/src/mocks) in jsdom at every route, breadth-first
// opens every tab / collapsible section / dialog it finds (each state once),
// and stamps are supplied by the mark-controls plugin (data-src="<file> <Tag>#<n>").
//
// For every stamped control it prints one JSON line to stdout:
//   {"op":"control","id":...,"route":...,"steps":[...],"role":...,"name":...}
// and at the end a summary plus the never-reached set (source inventory ids
// that no rendered state ever shows — either a mock-data gap or dead code).
//
// The output is taken from the ui-gates pipeline log on hydra. Nothing here
// touches product code at runtime; the plugin is test-only and the spec runs
// on hydra, not in this pod.

import { test, expect } from 'vitest';
import { render, cleanup, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../src/contexts/ToastContext';
import App from '../src/App';
import {
  mockJobs,
  mockAgents,
  mockAgentTemplates,
  mockAgentSessions,
  mockCronJobs,
  mockProjects,
} from '../src/mocks/data';

interface Ctrl {
  id: string;
  route: string;
  steps: string[];
  role: string;
  name: string;
}

// jsdom does not implement window.matchMedia (needed by LogScreen and a few
// reactive components); polyfill it so those routes render instead of falling
// into the PageErrorBoundary that hides the very controls we are mapping.
if (typeof window !== 'undefined' && !window.matchMedia) {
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

const job = mockJobs[0];
const agent = mockAgents[0];
const tpl = mockAgentTemplates[0];
const sess = mockAgentSessions[0];
const cron = mockCronJobs[0];
const proj = mockProjects[0];
const teamAgent = mockAgents.find((a) => a.teamRef) || agent;
const team = teamAgent.teamRef?.name || 'platform';

// Concrete routes (params filled from the mock objects so every detail page
// loads). Names mirror src/App.tsx; the mock handlers in src/mocks serve them.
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
  { path: '/messaging', label: 'messaging' },
  { path: '/s/share-token', label: 'share-terminal' },
  { path: '/roles/cluster/view', label: 'role-cluster-detail' },
  { path: '/roles/cluster/view/edit', label: 'role-cluster-edit' },
];

// id -> every occurrence we saw (a control can show on many routes).
const seen = new Map<string, Ctrl[]>();

function roleOf(el: Element): string {
  return (el.getAttribute('role') || el.tagName).toLowerCase();
}

// A faithful-enough accessible name: aria-labelledby, aria-label, placeholder,
// then flattened text. The browser suite (step B) recomputes names with the
// real a11y tree; here we only need a stable human key and a prefix.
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
  return (el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 80);
}

function record(route: string, steps: string[]): void {
  const els = Array.from(document.body.querySelectorAll<HTMLElement>('[data-src]'));
  for (const el of els) {
    const id = el.getAttribute('data-src')!;
    // Keep one entry per (id, route): the same control shows on many routes and
    // is re-recorded by every breathe step, so dedupe or the log explodes.
    const prev = seen.get(id);
    if (prev && prev.some((o) => o.route === route)) {
      continue;
    }
    const ctrl: Ctrl = { id, route, steps, role: roleOf(el), name: accessibleName(el) };
    if (!seen.has(id)) seen.set(id, []);
    seen.get(id)!.push(ctrl);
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

// Open the expandable controls of the current page breadth-first. Only controls
// that reveal more content are clicked (tabs, aria-expanded buttons, role=...)
// — never navigation/action buttons — so we collect the full surface without
// leaving the route. Each (id, role, name) is expanded at most once per route.
async function breathe(route: string, budget: number): Promise<void> {
  const attempted = new Set<string>();
  for (let depth = 0; depth < budget; depth++) {
    const expanders = Array.from(
      document.body.querySelectorAll<HTMLElement>('[data-src]'),
    ).filter((el) => {
      const tag = el.tagName.toLowerCase();
      // Raw form fields are not expanders; clicking an input/select/option in
      // jsdom also raises Text.getClientRects errors. Only open revealers:
      // tabs, menus, and aria-expanded toggles (accordions/details).
      if (tag === 'input' || tag === 'select' || tag === 'textarea') return false;
      const role = el.getAttribute('role') || '';
      if (role === 'tab') return true;
      if (el.getAttribute('aria-expanded') != null) return true;
      if (role === 'menuitem' || role === 'option') return true;
      return false;
    });
    let clicked = false;
    for (const el of expanders) {
      const id = el.getAttribute('data-src')!;
      const key = `${id}|${roleOf(el)}|${accessibleName(el)}`;
      if (attempted.has(key)) continue;
      attempted.add(key);
      // Already-expanded elements have nothing new to reveal after one click.
      if (el.getAttribute('aria-expanded') === 'true') continue;
      try {
        fireEvent.click(el);
      } catch {
        // A control we cannot drive (e.g. jsdom cannot expand it) is skipped;
        // the map still records its reachable surface.
      }
      await new Promise((r) => setTimeout(r, 60));
      record(route, [route, id]);
      clicked = true;
      break;
    }
    if (!clicked) break;
  }
}

test('build the console control map from the running app', async () => {
  // 34 full App mounts (heavy tables/editors) in jsdom exceed the 60 s default,
  // so this test sets its own budget (third argument to test()).
  for (const r of ROUTES) {
    cleanup();
    renderApp(r.path);
    // The AuthGate mounts the admin console once /api/v1/info resolves and the
    // Layout renders (its buttons carry data-src). A route may legitimately
    // render no stamped control at all (e.g. the standalone share terminal), so
    // poll softly instead of letting waitFor throw and abort the whole map.
    const bootDeadline = Date.now() + 10000;
    while (Date.now() < bootDeadline && !document.body.querySelector('[data-src]')) {
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
    // Let the list/detail queries settle so row-level controls render.
    await new Promise((resolve) => setTimeout(resolve, 180));
    record(r.path, [r.path]);
    await breathe(r.path, 60);
  }
  cleanup();

  // Dump the map as JSON lines so the pipeline log carries it.
  for (const [id, occurrences] of seen) {
    for (const o of occurrences) {
      // eslint-disable-next-line no-console
      console.log(
        JSON.stringify({ op: 'control', id, route: o.route, steps: o.steps, role: o.role, name: o.name }),
      );
    }
  }

  const inv = (await import('mark-controls-inventory')).default as Array<{ id: string }>;
  const inventoryIds = new Set(inv.map((e) => e.id));
  const neverReached = Array.from(inventoryIds).filter((id) => !seen.has(id));

  const routesReached = new Set<string>();
  for (const [, occ] of seen) for (const o of occ) routesReached.add(o.route);

  // eslint-disable-next-line no-console
  console.log(
    JSON.stringify({
      op: 'summary',
      routes: ROUTES.length,
      routesWithControls: routesReached.size,
      controlsTotal: seen.size,
      occurrences: Array.from(seen.values()).reduce((n, o) => n + o.length, 0),
      neverReached: neverReached.length,
    }),
  );
  for (const id of neverReached) {
    // eslint-disable-next-line no-console
    console.log(JSON.stringify({ op: 'never-reached', id, verdict: 'dead-or-missing-mock-state' }));
  }

  // The walk itself always completes; the map numbers are the deliverable.
  expect(seen.size).toBeGreaterThan(0);
}, 900_000);
