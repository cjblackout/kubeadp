'use strict';

// Fault-injection target for `--self-proof`.
//
// Serves, in one process:
//  1. a minimal SPA that reproduces the dashboard's DOM anchors (ids,
//     data-testids, tab nav, dt/dd pairs, modals, toasts container) and
//     renders the SAME values the API returns (so dashboard == API holds); and
//  2. the /api/v1 surface answering WELL-FORMED but DELIBERATELY WRONG data
//     (a job that exists but whose worker/files/todo/log/yaml values differ
//     from the fixture; an agent that exists; actions that are accepted but
//     leave no durable effect).
//
// The J1 suite's cases compare every displayed value against the fixture
// manifest, the REST API and the kubectl CR. Against this server the sources
// agree with each other on navigation but DISAGREE on the result values, so
// every case navigates and then FAILS on a result comparison. --self-proof
// fails the run if any case passes or dies before a comparison.
//
// Note: the stub no longer answers with the empty marker the old build served
// (STUB-EMPTY); the fault is now well-formed-but-wrong values instead.

const http = require('http');
const fs = require('fs');
const zlib = require('zlib');

const PORT = Number(process.env.STUB_PORT || 4173);
const HOST = process.env.STUB_HOST || '127.0.0.1';
const NS = 'kubeadp-ui-test';

// Pass mode (STUB_PASS=1): the same surface answering CORRECT data, so the
// console specs 30-34 run through completely against it. The deliberate
// corruption stays in the source and is only switched off at the answer sites.
const PASS = process.env.STUB_PASS === '1';
let FIX = null;
if (PASS) {
  try {
    FIX = JSON.parse(fs.readFileSync(process.env.FIXTURE_FILE, 'utf8'));
    if (FIX.schema !== 'kubeadp-j1-fixture/v1') throw new Error('unexpected fixture schema: ' + FIX.schema);
  } catch (e) {
    process.stderr.write('stub: cannot load fixture in pass mode: ' + e + '\n');
    process.exit(2);
  }
}

// ---------------------------------------------------------------------------
// In-memory state: the seed job is well-formed but wrong vs the fixture.
// ---------------------------------------------------------------------------
const NOW = Date.now();
const isoAgo = (ms) => new Date(NOW - ms).toISOString();

const j1Job = {
  name: 'j1-job',
  namespace: NS,
  phase: 'Completed',
  description: 'stub description',
  agentRef: { name: 'j1-agent' },
  jobId: 'stub-job-id-0000',
  duration: '1s',
  timeout: '1h',
  createdAt: isoAgo(600000),
  startTime: isoAgo(120000),
  completionTime: isoAgo(60000),
  worker: {
    status: 'running',
    // engine/model mirror the fixture on purpose so the engine/model
    // consistency checks hold and the case reaches the description/panel
    // comparisons; the wrong values live in status/result/usage/cost/etc.
    engine: 'mock',
    model: 'mock-j1',
    branch: 'stub/branch',
    worktree: '/workspace',
    commit: '000000000000',
    commits: ['deadbeefdeadbeef', 'cafebabe12345678'],
    startedAt: isoAgo(120000),
    finishedAt: isoAgo(60000),
    result: 'STUB RESULT',
    usage: { input: 1, output: 2, cache: 3, reasoning: 4 },
    cost: '9.99',
    diff: { files: 0, additions: 0, deletions: 0 },
  },
  conditions: [{ type: 'Stubbed', status: false, reason: 'stub condition' }],
  actionRequests: [],
  labels: {},
};

const jobs = new Map();
jobs.set(NS + '/j1-job', j1Job);

// CronJob store (module level so create/suspend/delete survive between
// requests). The seeded entry is rendered by the list with a shifted minute
// field in its schedule (see cronUiSchedule) — well-formed, wrong.
const crons = new Map();
crons.set(NS + '/stub-cron', {
  name: 'stub-cron', namespace: NS, schedule: '0 30 * * *', timeZone: 'UTC',
  concurrencyPolicy: 'Forbid', maxRetainedJobs: null, startingDeadlineSeconds: null,
  suspend: false, skipOnFailure: false,
  jobTemplate: { agentRef: { name: 'stub-agent' }, project: 'stub-project' },
  lastScheduleTime: new Date(Date.now() - 3600e3).toISOString(),
  nextScheduleTime: new Date(Date.now() + 30 * 60e3).toISOString(),
  createdAt: new Date(Date.now() - 86400e3).toISOString(),
});

// Second seed job for defect case (UI-8): a job that kept NO to-do list. The
// generic /todo API serves a fabricated item for every job, so this job's
// checklist is wrongly non-empty — the J6-07 defect. Well-formed, wrong.
const j2Job = {
  name: 'j2-empty-todo',
  namespace: NS,
  phase: 'Completed',
  description: 'job with no checklist',
  agentRef: { name: 'j1-agent' },
  jobId: 'stub-job-id-todo',
  worker: {
    status: 'done',
    engine: 'mock',
    model: 'mock-j1',
    result: 'STUB TODO RESULT',
  },
  conditions: [],
  actionRequests: [],
};
jobs.set(NS + '/j2-empty-todo', j2Job);

// Third seed job for the jobs-list case: the list renders its state cell as
// 'Running' (see loadJobs) while the API says the worker is done and the phase
// is Completed — well-formed, wrong, the list case's labelled mismatch.
const j3Job = {
  name: 'j3-stub',
  namespace: NS,
  phase: 'Completed',
  description: 'list case seed job',
  agentRef: { name: 'j1-agent' },
  jobId: 'stub-job-id-list',
  worker: { status: 'done', engine: 'mock', model: 'mock-j1' },
  conditions: [],
  actionRequests: [],
};
jobs.set(NS + '/j3-stub', j3Job);

// In-memory stores for the projects/templates/teams/agents the console specs
// create through the UI. Keyed `ns/name`. The stored copies are well-formed
// but DELIBERATELY CORRUPTED vs what the form submitted, so the self-proof
// cases reach their value comparisons and fail there, exactly as a broken
// product would.
const projStore = new Map();
const tplStore = new Map();
const teamStore = new Map();
const agentStore = new Map();

// Console spec 35: roles created through the Roles form. Keyed `ns/name` for
// namespaced roles, `cluster/<name>` for cluster roles. Like the other stores,
// the stored copies are well-formed but DELIBERATELY CORRUPTED vs the
// submitted form data (an extra verb per write, deletes that have no effect),
// so the self-proof cases reach their value comparisons and fail there.
const roleStore = new Map();
let roleRev = 0;
// One fixed system role so the System Roles toggle and the read-only system
// row have something to act on.
roleStore.set(NS + '/view', {
  cluster: false,
  name: 'view',
  namespace: NS,
  system: true,
  rev: 1,
  createdAt: new Date(2026, 0, 5).toISOString(),
  availableForAccess: true,
  rules: [{ apiGroups: [''], resources: ['pods', 'services', 'configmaps', 'secrets'], verbs: ['get', 'list'] }],
});

// Agent worker state served to the agent-detail page and the /worker/* API.
// Well-formed but DELIBERATELY WRONG vs the fixture manifest (projects, quota),
// so the J3/J4 cases navigate and then fail on a result comparison.
const agentProjects = [
  {
    // UI-5 defect: the empty default workspace is LISTED as a tracked project.
    // An agent with no named project has a plain workspace checkout it can run
    // jobs in, but that checkout is not a project — /worker/projects must not
    // list it. The stub lists it (well-formed, wrong) so the case fails on a
    // name comparison.
    name: 'workspace',
    source: '',
    path: '/workspace',
    branch: 'HEAD',
    head: '00000000000000',
    jobs_count: 0,
  },
  {
    name: 'stub-proj',
    source: 'stub-source',
    path: '/workspace/stub',
    branch: 'stub-branch',
    head: '00000000000000',
    jobs_count: 7,
  },
  {
    name: 'stub-proj-2',
    source: 'stub-source-2',
    path: '/workspace/stub2',
    branch: 'stub-branch-2',
    head: '11111111111111',
    jobs_count: 11,
  },
];

const agentQuota = {
  enforcement: 'Warn',
  snapshots: [
    {
      engine: 'stub',
      source: 'api',
      via: 'rest',
      windows: [
        {
          name: 'five_hour',
          used_percent: 90,
          remaining_percent: 10,
          resets_at: new Date(NOW + 5 * 3600 * 1000).toISOString(),
        },
      ],
    },
  ],
  decision: { can_use_percent: 5 },
  status: { fetchedAt: new Date(NOW).toISOString() },
};

const agentWorkerQuota = {
  buckets: [
    { name: 'stub-group', remaining: 1, limit: 2, percent: 80 },
  ],
  fetched_at: new Date(NOW).toISOString(),
};

// Worker model list served to the agent-detail Models tab and the /worker/models
// endpoint. Well-formed but DELIBERATELY WRONG vs the fixture manifest, so the
// UI-1 case navigates and then fails on a value comparison.
const agentModels = [
  { id: 'stub-model', provider: 'stub-provider' },
  { id: 'stub-model-2' },
];

// Sessions served for the (orchestrator) agent. Well-formed but DELIBERATELY
// WRONG vs the fixture: their engine is 'stub-engine', while every session of
// j1-agent must run its engine 'mock' — the UI-2 defect is a session page
// showing/offering an engine other than the Agent's.
const agentSessions = [
  { name: 's1-debug', namespace: NS, agentName: 'j1-agent', engine: 'stub-engine', phase: 'Running', controlled: false },
  { name: 's2-cleanup', namespace: NS, agentName: 'j1-agent', engine: 'stub-engine', phase: 'Stopped', controlled: false },
];

// Pass-mode seeding: the fixture manifest becomes the single source of the
// seed data, and j1-agent is a stored, ready agent that hosts both jobs and
// sessions. The broken values above stay for the self-proof mode.
if (PASS) {
  Object.assign(j1Job, {
    description: FIX.job.description,
    worker: Object.assign({}, FIX.worker, { status: 'done' }),
    conditions: [],
  });
  agentStore.set(NS + '/j1-agent', {
    name: 'j1-agent',
    namespace: NS,
    createdAt: isoAgo(2 * 86400e3),
    suspended: false,
    ready: true,
    conditions: FIX.conditions,
    spec: { engine: FIX.agent.engine, model: FIX.agent.model, hosts: ['jobs', 'sessions'] },
  });
  // The fixture's sessions run the fixture engine, not 'stub-engine'.
  agentSessions.length = 0;
  FIX.sessions.forEach((s) => agentSessions.push(Object.assign({ namespace: NS }, s)));
}

// A real gzip'd tar (matching the spec's minimal parseTar layout) that contains
// hello.txt with WRONG content, so archive parsing succeeds but the content
// comparison against the fixture fails.
function buildExportTar() {
  const content = Buffer.from('STUB EXPORT CONTENT\n', 'utf8');
  const header = Buffer.alloc(512);
  header.write('hello.txt', 0, 'utf8');
  header.write(content.length.toString(8).padStart(11, '0'), 12, 'utf8');
  header[156] = 0x30; // typeflag '0'
  const contentBlock = Buffer.alloc(512);
  content.copy(contentBlock, 0);
  const end = Buffer.alloc(1024);
  return zlib.gzipSync(Buffer.concat([header, contentBlock, end]));
}
const EXPORT_TAR = buildExportTar();

function jobYaml(job) {
  return [
    'apiVersion: kubeadp.io/v1',
    'kind: Job',
    'metadata:',
    '  name: ' + job.name,
    '  namespace: stub-namespace',
    'spec:',
    '  description: ' + (job.description || ''),
    '  agentRef:',
    '    name: stub-agent',
    'status:',
    '  phase: Running',
  ].join('\n');
}

// ---------------------------------------------------------------------------
// SPA: same anchors as the real dashboard, rendering the API's (wrong) values.
// ---------------------------------------------------------------------------
// Visit beacon: shipped only in pass mode. In self-proof mode the stub must
// not answer /__visit (an extra 404 would fail the suite's hygiene check),
// so the beacon is not emitted at all there. Each rendered route is reported
// with its first heading and its list-row count, so the console journey can
// prove the dashboard surface was displayed.
const SPA_BEACON = PASS
  ? `  (function () {
    function heading() {
      var h = document.querySelector('h1, h2');
      return h ? (h.textContent || '').trim() : '';
    }
    function report() {
      var path = window.__visitRoute;
      window.__visitRoute = null;
      if (!path) return;
      var item = {
        project: window.__visitProject || 'unknown',
        path: path,
        h1: heading().slice(0, 120),
        rows: document.querySelectorAll('tbody tr').length,
        t: Date.now(),
      };
      try {
        fetch('/__visit', {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify(item),
        }).catch(function () {});
      } catch (e) {}
    }
    var mo = new MutationObserver(function () {
      if (window.__visitRoute == null) return;
      if (heading()) report();
    });
    mo.observe(document.body, { childList: true, subtree: true, characterData: true });
  })();`
  : '';

const SPA_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>kubeadp stub</title>
<style>
  body { font-family: ui-sans-serif, system-ui, sans-serif; margin: 0; }
  .always-dark { background: #0c0a09; color: #e7e5e4; }
  .cm-content { min-height: 120px; outline: none; white-space: pre-wrap; }
  .font-mono { font-family: ui-monospace, monospace; }
  button { cursor: pointer; }
  [role=listbox] { position: absolute; z-index: 50; background: #fff; border: 1px solid #ccc; min-width: 160px; }
  .sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  .cs-input { width: 100%; box-sizing: border-box; min-height: 38px; padding: 6px 12px; font-size: 14px; border: 1px solid #d1d5db; border-radius: 8px; background: #fff; appearance: none; }
  textarea.cs-input { min-height: 90px; }
  .cs-pick { display: flex; align-items: center; justify-content: space-between; width: 100%; box-sizing: border-box; min-height: 38px; padding: 6px 12px; font-size: 14px; border: 1px solid #d1d5db; border-radius: 8px; background: #fff; text-align: left; }
  .cs-pick-text { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .cs-pick-empty { color: #9ca3af; }
  .cs-label { display: block; font-size: 14px; margin-bottom: 4px; }
  .cs-field { margin-bottom: 12px; }
  .cs-err { font-size: 12px; color: #dc2626; margin: 4px 0 0; min-height: 0; }
  .cs-hint { font-size: 12px; color: #6b7280; margin: 4px 0 0; }
  .cs-pop { position: fixed; z-index: 60; background: #fff; border: 1px solid #d1d5db; border-radius: 8px; box-shadow: 0 4px 12px rgba(0,0,0,0.08); padding: 4px; max-height: 280px; overflow-y: auto; }
  .cs-pick-opt { display: flex; align-items: center; gap: 8px; width: 100%; box-sizing: border-box; padding: 6px 10px; font-size: 14px; border: 0; background: none; border-radius: 6px; text-align: left; }
  .cs-pick-opt:hover { background: #f3f4f6; }
  .cs-check { display: inline-flex; align-items: center; gap: 8px; cursor: pointer; margin-bottom: 8px; font-size: 14px; }
  .cs-checkbox { position: relative; display: inline-flex; width: 16px; height: 16px; }
  .cs-checkmark { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; font-size: 11px; line-height: 1; border: 1px solid #d1d5db; border-radius: 4px; background: #fff; color: transparent; }
  .cs-check:has(input:checked) .cs-checkmark, .cs-check-on { background: #2563eb; border-color: #2563eb; color: #fff; }
  .cs-durbox { display: flex; gap: 8px; }
  .cs-durbox > .cs-input { flex: 0 1 120px; width: 120px; }
  .cs-durbox > .cs-pickbox { flex: 1; }
  .cs-sec-toggle { display: flex; align-items: center; gap: 8px; width: 100%; box-sizing: border-box; padding: 14px 16px; border: 0; background: none; font-size: 14px; text-align: left; }
  .cs-sec-head { padding: 14px 16px; }
  .cs-sec-title { font-size: 15px; font-weight: 600; }
  .cs-sec-desc { font-size: 12px; color: #6b7280; margin: 2px 0 0; }
  .cs-sec-content { padding: 0 16px 16px; }
  .cs-badge { font-size: 11px; color: #6b7280; background: #f3f4f6; border-radius: 999px; padding: 1px 8px; }
  .cs-bar { position: sticky; bottom: 0; display: flex; align-items: center; gap: 12px; padding: 12px 16px; background: #fff; border-top: 1px solid #e5e7eb; }
  .cs-form-alert { font-size: 13px; color: #dc2626; }
  .cs-bar button { padding: 6px 16px; font-size: 14px; border-radius: 8px; border: 1px solid #d1d5db; background: #fff; }
  .cs-bar button[type=submit] { background: #2563eb; border-color: #2563eb; color: #fff; }
  .cs-bar button[type=submit][disabled] { opacity: 0.5; cursor: not-allowed; }
</style>
</head>
<body>
<main id="root"></main>
<script>
(function () {
  var root = document.getElementById('root');
  // namespace injected server-side (the same NS the /api/v1 routes serve)
  var NS = ${JSON.stringify(NS)};
  // pass mode flag: the console-grade forms render only in pass mode; the
  // self-proof stub keeps its degraded forms so the console cases fail there
  var CORRECT = ${PASS};
  var token = '';
  try { token = localStorage.getItem('kubeadp.token') || ''; } catch (e) {}

  // The list-UI defect for the seeded stub-cron entry: the list renders its
  // schedule with the minute field shifted (0 12 * * *) while the API keeps
  // 0 30 * * *, so a case comparing the list against the API fails on a value.
  function cronUiSchedule(c) {
    return c.name === 'stub-cron' ? c.schedule.replace('0 30', '0 12') : c.schedule;
  }

  // Console spec 38: global 401 hook. The real console tries a token refresh
  // on a 401 and, once the session is rejected, drops the stored token and
  // shows the sign-in page with a rejected notice. The stub mirrors that
  // minimally: drop the token, mark the session rejected, go to the login page.
  var realFetch = window.fetch.bind(window);
  window.fetch = function (input, init) {
    var url = typeof input === 'string' ? input : (input && input.url) || '';
    return realFetch(input, init).then(function (r) {
      if (r.status === 401 && url.indexOf('/auth/') !== 0) {
        try {
          localStorage.removeItem('kubeadp.token');
          localStorage.setItem('kubeadp.rejected', '1');
        } catch (e) {}
        location.href = '/';
        throw new Error('session rejected');
      }
      return r;
    });
  };

  // Console spec 38: the in-app provider-outage banner. The real banner also
  // shows a "Last attempt <time>" line, which the stub deliberately omits
  // (self-proof gap).
  window.addEventListener('kubeadp-provider-unavailable', function (e) {
    var old = document.getElementById('provider-down-banner');
    if (old) old.remove();
    var b = el('div', { role: 'alert', id: 'provider-down-banner', 'data-testid': 'provider-down-banner', class: 'fixed top-0 left-0 right-0 z-50 bg-amber-50 border-b border-amber-200 px-4 py-1.5 flex items-center gap-3' });
    b.appendChild(el('span', { class: 'font-semibold', text: 'Identity Provider Unavailable' }));
    var retry = el('button', { type: 'button', 'data-testid': 'provider-retry', text: 'Retry' });
    retry.addEventListener('click', function () {
      window.dispatchEvent(new CustomEvent('kubeadp-provider-unavailable', { detail: (e && e.detail) || { at: Date.now() } }));
    });
    b.appendChild(retry);
    document.body.appendChild(b);
  });
  window.addEventListener('kubeadp-provider-available', function () {
    var b = document.getElementById('provider-down-banner');
    if (b) b.remove();
  });

  function el(tag, attrs, children) {
    var n = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        if (k === 'text') n.textContent = attrs[k];
        else n.setAttribute(k, attrs[k]);
      });
    }
    (children || []).forEach(function (c) { n.appendChild(c); });
    return n;
  }
  function enc(s) { return encodeURIComponent(s); }
  function hdr() {
    var h = { 'X-Requested-With': 'kubeadp' };
    if (token) h['Authorization'] = 'Bearer ' + token;
    return h;
  }
  function api(path) {
    return fetch(path, { headers: hdr() });
  }
  function timeAgo(iso) {
    if (!iso) return '-';
    var s = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
    if (s < 60) return s + 's ago';
    var m = Math.floor(s / 60);
    if (m < 60) return m + 'm ago';
    var h = Math.floor(m / 60);
    if (h < 24) return h + 'h ago';
    return Math.floor(h / 24) + 'd ago';
  }
  // The console's worker-status display names (same map + capitalised
  // fallback as the real console bundle).
  function workerStatusDisplay(st) {
    if (!st) return '';
    var m = {
      done: 'Completed',
      failed: 'Failed',
      incomplete: 'Incomplete',
      'self-terminated': 'Self-Terminated',
      'quota-exhausted': 'Quota Exhausted'
    };
    var k = String(st).toLowerCase();
    if (m[k]) return m[k];
    return String(st).charAt(0).toUpperCase() + String(st).slice(1);
  }
  function toast(msg) {
    var t = el('div', { class: 'fixed bottom-4 right-4' });
    t.appendChild(el('span', { text: msg }));
    document.body.appendChild(t);
    setTimeout(function () { t.remove(); }, 4000);
  }

  function renderLogin() {
    root.innerHTML = '';
    root.appendChild(el('h2', null, [el('span', { text: 'Sign in' })]));
    // Console spec 38: rejected-session notice. The stub's wording is a
    // deliberate gap against the real console's text.
    var rejected = false;
    try { rejected = localStorage.getItem('kubeadp.rejected') === '1'; } catch (e) {}
    root.appendChild(el('p', { class: 'text-sm text-stone-500', text: rejected
      ? 'Session refused. Please sign in again.'
      : 'Sign in to continue.' }));
    // The SSO button is rendered with a well-formed but deliberately different
    // label than the real console's "Sign in with SSO", so the auth case fails
    // on the SSO visibility comparison instead of dying in setup.
    root.appendChild(el('button', { type: 'button', class: 'px-4 py-2 rounded-lg border', text: 'Sign in with the provider' }));
    root.appendChild(el('button', { type: 'button', class: 'text-sm underline', text: 'Sign in with a Kubernetes token' }));
    var form = el('form', { 'aria-label': 'Sign in with a token' });
    form.appendChild(el('label', { for: 'bearer-token', class: 'block text-sm', text: 'Kubernetes Token' }));
    var input = el('input', { id: 'bearer-token', type: 'password', placeholder: 'Bearer token' });
    form.appendChild(input);
    var btn = el('button', { type: 'submit', class: 'px-4 py-2 rounded-lg', text: 'Sign in' });
    btn.disabled = true;
    input.addEventListener('input', function () { btn.disabled = !input.value; });
    form.appendChild(btn);
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var v = input.value;
      if (!v) return;
      token = v;
      // Console spec 38: working sign-in (the stub login used to be a no-op),
      // so a rejected session can be recovered like in the real console.
      try {
        localStorage.setItem('kubeadp.token', v);
        localStorage.removeItem('kubeadp.rejected');
      } catch (err) {}
      render();
    });
    root.appendChild(form);
    // Console spec 38: login-page provider-down state. The real page also
    // shows a "Last checked <time>" line, which the stub omits (self-proof gap).
    fetch('/auth/config').then(function (r) { return r.json(); }).then(function (c) {
      if (!(c && c.enabled && c.providerAvailable === false)) return;
      var box = el('div', { class: 'mt-4' });
      box.appendChild(el('p', { text: 'Identity Provider Unavailable' }));
      var retry = el('button', { type: 'button', 'data-testid': 'login-provider-retry', text: 'Retry' });
      retry.addEventListener('click', function () {
        fetch('/auth/config').then(function (r) { return r.json(); }).then(function (c2) {
          if (!(c2 && c2.enabled && c2.providerAvailable === false)) location.href = '/';
        });
      });
      box.appendChild(retry);
      root.appendChild(box);
    }).catch(function () {});
  }

  // ---- action bar + modals -------------------------------------------------
  var MODAL_TITLES = {
    Retry: 'Retry with prompt',
    Message: 'Send message to job',
    Commit: 'Commit changes',
    Discard: 'Delete untracked files'
  };
  var ACTION_TOASTS = {
    review: 'Review action sent',
    commit: 'Changes committed',
    discard: 'Untracked files discarded',
    retry: 'Job retried',
    kill: 'Job killed',
    message: 'Message sent',
    interrupt: 'Job interrupted',
    compact: 'Job compacted',
    fork: 'Job forked',
    pause: 'Job paused',
    resume: 'Job resumed',
    unrevert: 'Job unreverted',
    clean: 'Job cleaned'
  };

  function actionBar(job) {
    var bar = el('div', { class: 'p-3 bg-stone-50' });
    var labels = ['Retry', 'Message', 'Interrupt', 'Kill', 'Commit', 'Discard',
      'Review', 'Compact', 'Fork', 'Pause', 'Resume', 'Unrevert', 'Clean', 'Export'];
    labels.forEach(function (label) {
      var b = el('button', { type: 'button', text: label });
      b.addEventListener('click', function () { onAction(label, job); });
      bar.appendChild(b);
    });
    return bar;
  }

  function postAction(action, job) {
    api('/api/v1/namespaces/' + enc(job.namespace) + '/jobs/' + enc(job.name) + '/' + action)
      .then(function (r) {
        if (r.ok && ACTION_TOASTS[action]) toast(ACTION_TOASTS[action]);
      }).catch(function () {});
  }

  function onAction(label, job) {
    if (label === 'Export') {
      var a = el('a', { href: '/dl/' + enc(job.name) + '.tar.gz', download: job.name + '.tar.gz' });
      document.body.appendChild(a);
      a.click();
      a.remove();
      return;
    }
    if (label === 'Kill') {
      var dlg = el('div', { class: 'fixed inset-0' });
      dlg.appendChild(el('h3', { text: 'Kill Job' }));
      var k = el('button', { type: 'button', text: 'Kill' });
      k.addEventListener('click', function () { dlg.remove(); postAction('kill', job); });
      dlg.appendChild(k);
      root.appendChild(dlg);
      return;
    }
    if (MODAL_TITLES[label]) {
      var m = el('div', { class: 'fixed inset-0' });
      m.appendChild(el('h3', { text: MODAL_TITLES[label] }));
      m.appendChild(el('textarea'));
      var s = el('button', { type: 'button', text: 'Submit' });
      s.addEventListener('click', function () { m.remove(); postAction(label.toLowerCase(), job); });
      m.appendChild(s);
      root.appendChild(m);
    }
  }

  // Console spec 38: renamed from openDeleteDialog — a second declaration of
  // that name (title/text/onConfirm, for agents/projects/templates/teams/roles)
  // shares this scope and shadowed this one, so the job detail Delete button
  // opened a dialog titled with the namespace.
  function openJobDeleteDialog(ns, name) {
    var dlg = el('div', { class: 'fixed inset-0' });
    dlg.appendChild(el('h3', { text: 'Delete Job' }));
    dlg.appendChild(el('p', { text: 'Delete this job?' }));
    var cancel = el('button', { type: 'button', text: 'Cancel' });
    cancel.addEventListener('click', function () { dlg.remove(); });
    dlg.appendChild(cancel);
    var confirm = el('button', { type: 'button', text: 'Delete' });
    confirm.addEventListener('click', function () {
      dlg.remove();
      fetch('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name), { method: 'DELETE', headers: hdr() })
        .then(function (r) {
          // Console spec 38: outcome toasts (the real console says which job
          // failed and why); the stub's failure wording is a deliberate gap.
          if (!r.ok) { toast('Delete failed'); return; }
          toast('Job deleted');
          // Let the toast paint before the list reloads (the real console
          // navigates to the jobs list and shows the toast there).
          setTimeout(function () { location.reload(); }, 600);
        })
        .catch(function () { toast('Delete failed'); });
    });
    dlg.appendChild(confirm);
    root.appendChild(dlg);
  }

  // ---- worker / actions / conditions --------------------------------------
  function workerPanel(job) {
    var panel = el('div', { 'data-testid': 'job-worker-panel' });
    var w = job.worker || {};
    // lost banner only for a lost job (never true here; literal kept for parity)
    if (w.status === 'lost' && job.jobId) {
      panel.appendChild(el('div', { 'data-testid': 'worker-job-lost-banner', role: 'status', text: 'Worker job lost' }));
    }
    var wwrap = el('dd');
    var inTok = (w.usage && w.usage.input != null) ? w.usage.input : 0;
    var outTok = (w.usage && w.usage.output != null) ? w.usage.output : 0;
    var rows = [
      ['Job ID', job.jobId || ''],
      ['Status', workerStatusDisplay(w.status)],
      ['Engine', w.engine || ''],
      ['Model', w.model || ''],
      ['Started', timeAgo(w.startedAt)],
      ['Finished', timeAgo(w.finishedAt)],
      ['Branch', w.branch || ''],
      ['Commit', w.commit || ''],
      ['Tokens', w.usage ? inTok + ' in / ' + outTok + ' out' : ''],
      ['Cost', (w.cost != null) ? String(w.cost) : '']
    ];
    rows.forEach(function (kv) {
      var row = el('div', { class: 'flex justify-between' });
      row.appendChild(el('dt', { text: kv[0] }));
      row.appendChild(el('dd', { class: 'text-right', text: kv[1] }));
      wwrap.appendChild(row);
    });
    panel.appendChild(wwrap);
    if ((w.commits || []).length) {
      panel.appendChild(el('p', { text: 'Commits: ' + w.commits.map(function (c) { return String(c).slice(0, 8); }).join(', ') }));
    }
    if (w.result) panel.appendChild(el('pre', { text: w.result }));
    return panel;
  }

  function actionsPanel(job) {
    var panel = el('div', { 'data-testid': 'job-actions-panel' });
    var dd = el('dd');
    (job.actionRequests || []).forEach(function (a) {
      dd.appendChild(el('div', { text: (a.type || '') + ' - ' + (a.state || 'pending') }));
    });
    panel.appendChild(dd);
    return panel;
  }

  function conditionsBlock(job) {
    var cond = el('div');
    cond.appendChild(el('dt', { text: 'Conditions' }));
    var dd = el('dd', { class: 'space-y-2' });
    (job.conditions || []).forEach(function (c) {
      var d = el('div', { class: 'bg-stone-50' });
      d.appendChild(el('span', { class: 'font-medium', text: c.type }));
      d.appendChild(el('span', { text: (c.status === true || c.status === 'True') ? 'True' : 'False' }));
      if (c.reason) d.appendChild(el('p', { text: 'Reason: ' + c.reason }));
      dd.appendChild(d);
    });
    cond.appendChild(dd);
    return cond;
  }

  function overviewPane(job) {
    var p = el('div');
    p.appendChild(actionBar(job));
    var agentName = (job.agentRef && job.agentRef.name) || '';
    var ag = el('div');
    ag.appendChild(el('h3', { text: 'Agent' }));
    ag.appendChild(el('a', { href: '/agents/' + enc(job.namespace) + '/' + enc(agentName), text: agentName }));
    p.appendChild(ag);
    var grid = el('div', { class: 'grid grid-cols-2' });
    var rows = [
      ['Duration', job.duration || '-'],
      ['Start Time', timeAgo(job.startTime)],
      ['Completion', timeAgo(job.completionTime)]
    ];
    if (job.timeout) rows.push(['Timeout', job.timeout]);
    rows.forEach(function (kv) {
      var cell = el('div');
      cell.appendChild(el('dt', { text: kv[0] }));
      cell.appendChild(el('dd', { class: 'text-sm', text: kv[1] }));
      grid.appendChild(cell);
    });
    p.appendChild(grid);
    var desc = el('div');
    desc.appendChild(el('dt', { text: 'Description' }));
    desc.appendChild(el('dd', null, [el('pre', { text: job.description || '' })]));
    p.appendChild(desc);
    p.appendChild(workerPanel(job));
    p.appendChild(actionsPanel(job));
    p.appendChild(conditionsBlock(job));
    return p;
  }

  function diffPane(job, ns, name) {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Worktree Changes (Diff)' }));
    var lab = el('label');
    var cb = el('input', { type: 'checkbox' });
    lab.appendChild(cb);
    lab.appendChild(el('span', { text: 'Summary only' }));
    p.appendChild(lab);
    var dark = el('div', { class: 'always-dark' });
    var pre = el('pre');
    dark.appendChild(pre);
    p.appendChild(dark);
    function render(text) {
      pre.innerHTML = '';
      String(text).split('\\n').forEach(function (l) { pre.appendChild(el('div', { text: l })); });
    }
    cb.addEventListener('change', function () {
      api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/diff').then(function (r) { return r.text(); }).then(render).catch(function () {});
    });
    api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/diff').then(function (r) { return r.text(); }).then(render).catch(function () {});
    return p;
  }

  function filesPane(job, ns, name) {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Files' }));
    var ul = el('ul');
    var empty = el('li', null, [el('p', { text: 'No files found' })]);
    ul.appendChild(empty);
    p.appendChild(ul);
    var contentWrap = el('div');
    p.appendChild(contentWrap);
    api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/files').then(function (r) { return r.json(); }).then(function (files) {
      ul.innerHTML = '';
      if (!files || !files.length) { ul.appendChild(empty); return; }
      files.forEach(function (f) {
        var li = el('li');
        var label = f.type === 'd' ? f.name + '/' : f.name;
        var b = el('button', { type: 'button', title: f.path || f.name, text: label });
        b.addEventListener('click', function () {
          contentWrap.innerHTML = '';
          api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/cat?path=' + enc(f.path || f.name))
            .then(function (r) { return r.text(); })
            .then(function (t) {
              var dark = el('div', { class: 'always-dark' });
              dark.appendChild(el('pre', { text: t }));
              contentWrap.appendChild(dark);
            }).catch(function () {});
        });
        li.appendChild(b);
        ul.appendChild(li);
      });
    }).catch(function () {});
    return p;
  }

  function todoPane(job, ns, name) {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Agent Job Checklist' }));
    var ul = el('ul');
    var empty = el('li', null, [el('p', { text: 'No items reported.' })]);
    ul.appendChild(empty);
    p.appendChild(ul);
    api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/todo').then(function (r) { return r.json(); }).then(function (items) {
      ul.innerHTML = '';
      if (!items || !items.length) { ul.appendChild(empty); return; }
      items.forEach(function (t) {
        var li = el('li');
        li.appendChild(el('span', { text: t.status }));
        li.appendChild(el('span', { text: t.content }));
        ul.appendChild(li);
      });
    }).catch(function () {});
    return p;
  }

  function logsPane(job, ns, name) {
    var p = el('div');
    var dark = el('div', { class: 'always-dark' });
    var head = el('div');
    head.appendChild(el('span', { text: 'Logs' }));
    head.appendChild(el('span', { class: 'font-mono', text: 'Connected' }));
    dark.appendChild(head);
    var body = el('div', { class: 'font-mono' });
    var placeholder = el('div', null, [el('span', { text: 'Waiting for logs...' })]);
    body.appendChild(placeholder);
    dark.appendChild(body);
    var footer = el('span', { text: '0 lines' });
    dark.appendChild(footer);
    p.appendChild(dark);
    var es = new EventSource('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '/logs');
    var lines = 0;
    es.onmessage = function (e) {
      try {
        var d = JSON.parse(e.data);
        if (d.type === 'log' && typeof d.content === 'string') {
          if (lines === 0) placeholder.remove();
          lines += 1;
          var row = el('div');
          row.appendChild(el('span', { text: String(lines) }));
          row.appendChild(el('span', { text: d.content }));
          body.appendChild(row);
          footer.textContent = lines + ' lines';
        }
      } catch (err) {}
    };
    return p;
  }

  function yamlPane(job, ns, name) {
    var p = el('div');
    var cm = el('div', { class: 'cm-content', contenteditable: 'true' });
    p.appendChild(cm);
    api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name) + '?output=yaml').then(function (r) { return r.text(); }).then(function (t) {
      cm.textContent = t;
    }).catch(function () {});
    return p;
  }

  // ---- pages ---------------------------------------------------------------
  function loadJobs() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'Jobs' }));
    root.appendChild(el('a', { href: '/jobs/create', text: 'New Job' }));
    var table = el('table');
    // Console spec 39: the Name column is sortable (mirrors the real list);
    // the sort state lives in the URL as sort/order, like the real console.
    var thName = el('th', { scope: 'col', 'aria-sort': 'none' });
    var nameBtn = el('button', { type: 'button', text: 'Name' });
    nameBtn.addEventListener('click', function () {
      var u = new URL(location.href);
      var order = u.searchParams.get('sort') === 'name' && u.searchParams.get('order') === 'asc' ? 'desc' : 'asc';
      u.searchParams.set('sort', 'name');
      u.searchParams.set('order', order);
      thName.setAttribute('aria-sort', order === 'asc' ? 'ascending' : 'descending');
      history.replaceState(null, '', u);
    });
    thName.appendChild(nameBtn);
    table.appendChild(el('thead', null, [el('tr', null, [
      thName, el('th', { text: 'Status' }),
      el('th', { text: 'Worker' }), el('th', { text: 'Namespace' })
    ])]));
    var tbody = el('tbody');
    table.appendChild(tbody);
    root.appendChild(table);
    var empty = el('p', { text: 'No jobs found' });
    root.appendChild(empty);
    api('/api/v1/jobs').then(function (r) {
      if (!r.ok) {
        var e = new Error('HTTP ' + r.status);
        e.status = r.status;
        throw e;
      }
      return r.json();
    }).then(function (data) {
      var list = data.jobs || [];
      if (!list.length) return;
      empty.remove();
      list.forEach(function (j) {
        var tr = el('tr');
        var tdName = el('td');
        tdName.appendChild(el('a', { href: '/jobs/' + enc(j.namespace) + '/' + enc(j.name), text: j.name }));
        tr.appendChild(tdName);
        // j3-stub's state cell is deliberately wrong: the API says the worker
        // is done (phase Completed) but the list shows 'Running'.
        tr.appendChild(el('td', { text: j.name === 'j3-stub' ? 'Running' : (j.phase || 'Pending') }));
        var tdWorker = el('td');
        tdWorker.appendChild(el('span', { text: (j.worker && j.worker.status) || '' }));
        tdWorker.appendChild(el('span', { class: 'font-mono', text: (j.worker && j.worker.engine) || '' }));
        tr.appendChild(tdWorker);
        tr.appendChild(el('td', { text: j.namespace }));
        tbody.appendChild(tr);
      });
    }).catch(function (err) {
      // Console spec 38: the list error box. The message is deliberately the
      // bare status instead of the server's message (which the console shows),
      // so the self-proof cause comparison fails on a value.
      empty.remove();
      var box = el('div', { class: 'bg-red-50 border border-red-200 rounded-xl p-6' });
      box.appendChild(el('h3', { text: 'Connection Problem' }));
      box.appendChild(el('p', { text: 'HTTP ' + (err.status || 0) }));
      var retry = el('button', { type: 'button', text: 'Retry' });
      retry.addEventListener('click', function () { location.reload(); });
      box.appendChild(retry);
      root.appendChild(box);
    });
  }

  function openListbox(btn, options, onSelect) {
    var existing = btn.parentNode.querySelector('[role=listbox]');
    if (existing) existing.remove();
    var lb = el('div', { role: 'listbox' });
    options.forEach(function (opt) {
      var b = el('button', { type: 'button', role: 'option' });
      b.appendChild(el('span', { text: opt }));
      b.addEventListener('click', function () {
        btn.textContent = opt;
        lb.remove();
        onSelect(opt);
      });
      lb.appendChild(b);
    });
    btn.parentNode.appendChild(lb);
  }

  function loadCreate() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'New Job' }));
    var form = el('form');
    // The namespace comes from the page scope (the kubeadp_namespace cookie),
    // like the real console; the picker below is kept for direct form use.
    var nsCookie = (document.cookie.match(/(?:^|; )kubeadp_namespace=([^;]+)/) || [])[1] || '';
    var state = { ns: nsCookie, agent: '', desc: '', project: '', model: '', accessRoles: [] };
    var submitBtn = el('button', { type: 'submit', text: 'Create', disabled: 'disabled' });
    function updateSubmit() {
      if (state.ns && state.agent && state.desc) submitBtn.removeAttribute('disabled');
      else submitBtn.setAttribute('disabled', 'disabled');
    }
    var nsBtn = el('button', { id: 'namespace', type: 'button', 'aria-haspopup': 'listbox' });
    nsBtn.textContent = state.ns || 'Select';
    nsBtn.addEventListener('click', function () { openListbox(nsBtn, [NS], function (v) { state.ns = v; updateSubmit(); }); });
    form.appendChild(nsBtn);
    form.appendChild(el('input', { id: 'name', placeholder: 'Auto-generated if empty' }));
    var agBtn = el('button', { id: 'agent', type: 'button', 'aria-haspopup': 'listbox' });
    agBtn.textContent = 'Select an agent';
    agBtn.addEventListener('click', function () { openListbox(agBtn, [NS + '/j1-agent'], function (v) { state.agent = v; updateSubmit(); }); });
    form.appendChild(agBtn);
    form.appendChild(el('button', { id: 'attach-job-id', type: 'button', 'aria-haspopup': 'listbox', text: 'Select an agent first...' }));
    // Console spec 35: project and model pickers, mirroring the console's
    // Select buttons (button + listbox of role=option entries). The options
    // are the worker's projects and models, like the console's pickers.
    var projBtn = el('button', { id: 'project', type: 'button', 'aria-haspopup': 'listbox', 'aria-expanded': 'false' });
    projBtn.textContent = 'Select a project';
    projBtn.addEventListener('click', function () {
      var agentName = (state.agent || '').split('/')[1] || 'j1-agent';
      api('/api/v1/namespaces/' + enc(state.ns || NS) + '/agents/' + enc(agentName) + '/worker/projects').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d || []).map(function (pp) { return pp.name; });
        if (!opts.length) opts = ['(none)'];
        openListbox(projBtn, opts, function (v) { state.project = v; });
      });
    });
    form.appendChild(projBtn);
    var modelBtn = el('button', { id: 'job-model', type: 'button', 'aria-haspopup': 'listbox', 'aria-expanded': 'false' });
    modelBtn.textContent = 'Select a model';
    modelBtn.addEventListener('click', function () {
      var agentName = (state.agent || '').split('/')[1] || 'j1-agent';
      api('/api/v1/namespaces/' + enc(state.ns || NS) + '/agents/' + enc(agentName) + '/worker/models').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d || []).map(function (mm) { return mm.id || mm.name; });
        if (!opts.length) opts = ['(none)'];
        openListbox(modelBtn, opts, function (v) { state.model = v; });
      });
    });
    form.appendChild(modelBtn);
    var desc = el('textarea', { id: 'description' });
    desc.addEventListener('input', function () { state.desc = desc.value; updateSubmit(); });
    form.appendChild(desc);
    form.appendChild(el('input', { id: 'timeout' }));
    // Console spec 35: the Access section (role grants for the job's service
    // account), mirroring the console's CollapsibleSection: closed by default,
    // the header button (title + description) toggles it. Roles come from the
    // stub access API; the draft is committed by the Add Role button only
    // (never Enter).
    var accessSec = el('section', { id: 'section-access' });
    var accessBody = el('div', { id: 'section-access-content' });
    accessBody.setAttribute('hidden', 'hidden');
    var accessHead = el('button', { type: 'button', 'aria-expanded': 'false', 'aria-controls': 'section-access-content' });
    var accessHeadDiv = el('div', { class: 'min-w-0' });
    accessHeadDiv.appendChild(el('span', { 'data-section-title': '', text: 'Access' }));
    accessHeadDiv.appendChild(el('p', { class: 'text-xs text-stone-500 mt-0.5' }, [el('span', { text: 'Kubernetes permissions of the job. Default: none.' })]));
    accessHead.appendChild(accessHeadDiv);
    accessHead.addEventListener('click', function () {
      var open = accessHead.getAttribute('aria-expanded') === 'true';
      accessHead.setAttribute('aria-expanded', open ? 'false' : 'true');
      if (open) accessBody.setAttribute('hidden', 'hidden');
      else accessBody.removeAttribute('hidden');
    });
    accessSec.appendChild(accessHead);
    accessBody.appendChild(el('h4', { text: 'Roles' }));
    var accTable = el('table');
    accTable.appendChild(el('tbody'));
    accessBody.appendChild(accTable);
    var accDraft = el('div', { role: 'region', 'data-open-draft': 'role', 'aria-label': 'New Role' });
    accDraft.setAttribute('hidden', 'hidden');
    var accRoleBtn = el('button', { id: 'job-access-role', type: 'button', 'aria-haspopup': 'listbox' });
    accRoleBtn.textContent = 'Select a role';
    var accRoleLabel = el('label', { class: 'block text-sm' });
    accRoleLabel.appendChild(el('span', { text: 'Role' }));
    accRoleLabel.appendChild(accRoleBtn);
    accDraft.appendChild(accRoleLabel);
    var accErr = el('div', { role: 'alert' });
    accDraft.appendChild(accErr);
    var accRow = el('div', { class: 'flex gap-2' });
    var accCancel = el('button', { type: 'button', text: 'Cancel' });
    var accConfirm = el('button', { type: 'button', text: 'Add Role' });
    var pickedRole = null;
    accCancel.addEventListener('click', function () { accDraft.setAttribute('hidden', 'hidden'); });
    accRoleBtn.addEventListener('click', function () {
      api('/api/v1/namespaces/' + enc(NS) + '/access/roles?resource=jobs').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d.roles || []).map(function (rr) { return rr.name + ' (' + rr.namespace + ')'; });
        if (!opts.length) opts = ['(none)'];
        openListbox(accRoleBtn, opts, function (v) { pickedRole = v; });
      });
    });
    accConfirm.addEventListener('click', function () {
      if (!pickedRole) { accErr.textContent = 'Select a role.'; return; }
      var nm = pickedRole.split(' ')[0];
      state.accessRoles.push({ kind: 'Role', name: nm, namespace: NS });
      pickedRole = null;
      accErr.textContent = '';
      drawAccRows();
      accDraft.setAttribute('hidden', 'hidden');
    });
    accRow.appendChild(accCancel);
    accRow.appendChild(accConfirm);
    accDraft.appendChild(accRow);
    accessBody.appendChild(accDraft);
    var accAdd = el('button', { type: 'button', text: '+ Add Role' });
    accAdd.addEventListener('click', function () { pickedRole = null; accErr.textContent = ''; accDraft.removeAttribute('hidden'); });
    accessBody.appendChild(accAdd);
    accessSec.appendChild(accessBody);
    form.appendChild(accessSec);
    function drawAccRows() {
      var tb = accTable.querySelector('tbody');
      tb.innerHTML = '';
      state.accessRoles.forEach(function (rr) {
        var tr = el('tr');
        tr.appendChild(el('td', { text: rr.name }));
        tr.appendChild(el('td', { text: rr.namespace }));
        var act = el('td');
        var rm = el('button', { type: 'button', 'aria-label': 'Remove', text: 'Remove' });
        rm.addEventListener('click', function () { state.accessRoles.splice(state.accessRoles.indexOf(rr), 1); drawAccRows(); });
        act.appendChild(rm);
        tr.appendChild(act);
        tb.appendChild(tr);
      });
    }
    form.appendChild(submitBtn);
    form.appendChild(el('a', { href: '/jobs', text: 'Cancel' }));
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var name = (form.querySelector('#name').value || '').trim();
      if (!name) name = 'j1-ui-' + Date.now().toString(36);
      var body = { name: name, description: state.desc, agentRef: { name: (state.agent || '').split('/')[1] || 'j1-agent' } };
      if (state.project && state.project !== '(none)') body.project = state.project;
      if (state.model && state.model !== '(none)') body.model = state.model;
      if (state.accessRoles.length) body.access = { roles: state.accessRoles.slice() };
      fetch('/api/v1/namespaces/' + enc(state.ns) + '/jobs', {
        method: 'POST',
        headers: Object.assign({ 'Content-Type': 'application/json' }, hdr()),
        body: JSON.stringify(body)
      }).then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.json();
      }).then(function () {
        toast('Job "' + name + '" created');
        // SPA navigation (no full reload, so the toast survives for the
        // spec's toastText poll): pushState + re-render the detail page.
        history.pushState({}, '', '/jobs/' + enc(state.ns) + '/' + enc(name));
        render();
      }).catch(function (err) {
        toast('Failed to create job: ' + err.message);
      });
    });
    root.appendChild(form);
  }

  // The console-grade job create form (pass mode): name, agent, project,
  // model (with the trailing 'Other' free text), effort, timeout, prompt,
  // display name and the Access section. Validation mirrors the console:
  // the name rule at its field, a 'Required: <fields>' banner for the empty
  // required fields, and no POST while anything is wrong.
  function loadCreatePass() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'New Job' }));
    var form = el('form');
    var ns = scopedNs();
    var state = { agent: '', agentFull: null, project: '', model: '', effort: '', timeout: '', accessRoles: [] };
    var projectOpts = [];
    var modelOpts = [];
    var roleOpts = [];

    function modelPlaceholder() {
      if (!state.agent) return 'Select an agent first';
      if (modelOpts.length === 0) return 'Loading models';
      return 'Select a model';
    }

    var c = { parent: form, onChange: function () {} };

    var nameInp = csField(c, 'Name', 'name', 'input', {
      attrs: { 'aria-label': 'Name' },
      placeholder: 'Auto-generated if empty',
    });
    var setNameBtn = el('button', { type: 'button', class: 'cs-link', text: 'Set name' });
    setNameBtn.addEventListener('click', function () { nameInp.focus(); });
    form.appendChild(setNameBtn);

    var agentOpts = [];
    csPicker(c, 'Agent', 'agent', agentOpts, {
      placeholder: 'Select an agent',
      onChange: function (v) { onAgent(v); },
    });
    var projectCore = csPicker(c, 'Project', 'project', projectOpts, {
      placeholder: 'Select a project',
      onChange: function (v) { state.project = v; },
    });
    var modelCore = csPicker(c, 'Model', 'job-model', modelOpts, {
      placeholder: modelPlaceholder,
      onChange: function (v) { onModel(v); },
    });
    var otherInp = el('input', { id: 'model-other', class: 'cs-input', 'aria-label': 'Model name', placeholder: 'Type a model id' });
    otherInp.setAttribute('hidden', 'hidden');
    var otherField = el('div', { class: 'cs-field' });
    otherField.appendChild(el('label', { for: 'model-other', class: 'cs-label', text: 'Model name' }));
    otherField.appendChild(otherInp);
    form.appendChild(otherField);
    csPicker(c, 'Effort', 'job-effort', [
      { value: 'low', label: 'Low' },
      { value: 'medium', label: 'Medium' },
      { value: 'high', label: 'High' },
    ], {
      placeholder: 'Default',
      onChange: function (v) { state.effort = v; },
    });
    var timeoutDur = csDuration(c, 'Timeout', 'job-timeout', 'duration');
    var desc = csField(c, 'Prompt', 'description', 'textarea', { rows: 6 });
    var displayInp = csField(c, 'Display name', 'displayName', 'input', {});

    // The Access section: the same DOM as the degraded form (spec 35 drives
    // it with the draft region and the role picker).
    var accessSec = el('section', { id: 'section-access' });
    var accessBody = el('div', { id: 'section-access-content' });
    accessBody.setAttribute('hidden', 'hidden');
    var accessHead = el('button', { type: 'button', 'aria-expanded': 'false', 'aria-controls': 'section-access-content' });
    var accessHeadDiv = el('div', { class: 'min-w-0' });
    accessHeadDiv.appendChild(el('span', { 'data-section-title': '', text: 'Access' }));
    accessHeadDiv.appendChild(el('p', { class: 'text-xs text-stone-500 mt-0.5' }, [el('span', { text: 'Kubernetes permissions of the job. Default: none.' })]));
    accessHead.appendChild(accessHeadDiv);
    accessHead.addEventListener('click', function () {
      var open = accessHead.getAttribute('aria-expanded') === 'true';
      accessHead.setAttribute('aria-expanded', open ? 'false' : 'true');
      if (open) accessBody.setAttribute('hidden', 'hidden');
      else accessBody.removeAttribute('hidden');
    });
    accessSec.appendChild(accessHead);
    accessBody.appendChild(el('h4', { text: 'Roles' }));
    var accTable = el('table');
    accTable.appendChild(el('tbody'));
    accessBody.appendChild(accTable);
    var accDraft = el('div', { role: 'region', 'data-open-draft': 'role', 'aria-label': 'New Role' });
    accDraft.setAttribute('hidden', 'hidden');
    var roleCore = csPickerCore('Role', 'job-access-role', roleOpts, { placeholder: 'Select a role' });
    var accRoleLabel = el('label', { class: 'block text-sm' });
    accRoleLabel.appendChild(el('span', { text: 'Role' }));
    accRoleLabel.appendChild(roleCore.btn);
    accDraft.appendChild(accRoleLabel);
    var accErr = el('div', { role: 'alert' });
    accDraft.appendChild(accErr);
    var accRow = el('div', { class: 'flex gap-2' });
    var accCancel = el('button', { type: 'button', text: 'Cancel' });
    var accConfirm = el('button', { type: 'button', text: 'Add Role' });
    accCancel.addEventListener('click', function () { accDraft.setAttribute('hidden', 'hidden'); });
    accConfirm.addEventListener('click', function () {
      var picked = roleCore.get();
      if (!picked) { accErr.textContent = 'Select a role.'; return; }
      state.accessRoles.push({ kind: 'Role', name: picked, namespace: NS });
      accErr.textContent = '';
      drawAccRows();
      accDraft.setAttribute('hidden', 'hidden');
    });
    accRow.appendChild(accCancel);
    accRow.appendChild(accConfirm);
    accDraft.appendChild(accRow);
    accessBody.appendChild(accDraft);
    var accAdd = el('button', { type: 'button', text: '+ Add Role' });
    accAdd.addEventListener('click', function () { accErr.textContent = ''; accDraft.removeAttribute('hidden'); });
    accessBody.appendChild(accAdd);
    accessSec.appendChild(accessBody);
    form.appendChild(accessSec);
    function drawAccRows() {
      var tb = accTable.querySelector('tbody');
      tb.innerHTML = '';
      state.accessRoles.forEach(function (rr) {
        var tr = el('tr');
        tr.appendChild(el('td', { text: rr.name }));
        tr.appendChild(el('td', { text: rr.namespace }));
        var act = el('td');
        var rm = el('button', { type: 'button', 'aria-label': 'Remove', text: 'Remove' });
        rm.addEventListener('click', function () { state.accessRoles.splice(state.accessRoles.indexOf(rr), 1); drawAccRows(); });
        act.appendChild(rm);
        tr.appendChild(act);
        tb.appendChild(tr);
      });
    }

    var banner = el('div', { id: 'job-required-banner', class: 'cs-form-alert' });
    banner.setAttribute('hidden', 'hidden');
    var submitBtn = el('button', { type: 'submit', text: 'Create' });
    form.appendChild(banner);
    form.appendChild(submitBtn);
    form.appendChild(el('a', { href: '/jobs', text: 'Cancel' }));

    api('/api/v1/namespaces/' + enc(ns) + '/agents').then(function (r) { return r.json(); }).then(function (d) {
      var list = d.agents || [];
      agentOpts.length = 0;
      list.forEach(function (a) { agentOpts.push({ value: a.name, label: ns + '/' + a.name }); });
    }).catch(function () {});
    function onAgent(name) {
      state.agent = name;
      state.project = '';
      state.model = '';
      projectCore.set('');
      modelCore.set('');
      otherInp.setAttribute('hidden', 'hidden');
      projectOpts.length = 0;
      modelOpts.length = 0;
      if (!name) return;
      api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name)).then(function (r) { return r.json(); }).then(function (a) {
        state.agentFull = a;
        var projs = (a.spec && a.spec.projects) || [];
        var names = projs.map(function (pp) { return typeof pp === 'string' ? pp : pp.name; });
        if (names.length) {
          api('/api/v1/namespaces/' + enc(ns) + '/projects').then(function (r) { return r.json(); }).then(function (d) {
            var items = d.projects || [];
            projectOpts.length = 0;
            names.forEach(function (nm) {
              var found = null;
              items.forEach(function (pp) { if (pp.name === nm) found = pp; });
              projectOpts.push({ value: nm, label: (found && found.displayName) || nm });
            });
            if (projectOpts.length === 1) {
              projectCore.set(projectOpts[0].value);
              state.project = projectOpts[0].value;
            }
          }).catch(function () {});
        } else {
          api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/projects').then(function (r) { return r.json(); }).then(function (d) {
            projectOpts.length = 0;
            (d || []).forEach(function (pp) { projectOpts.push({ value: pp.name, label: pp.name }); });
          }).catch(function () {});
        }
      }).catch(function () {});
      api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/models').then(function (r) { return r.json(); }).then(function (d) {
        modelOpts.length = 0;
        (d || []).forEach(function (mm) { modelOpts.push({ value: mm.id || mm.name, label: mm.id || mm.name }); });
        modelOpts.push({ value: 'other', label: 'Other' });
        modelCore.set('');
      }).catch(function () {});
    }
    function onModel(v) {
      if (v === 'other') {
        otherInp.removeAttribute('hidden');
        otherInp.focus();
        state.model = (otherInp.value || '').trim();
      } else {
        otherInp.setAttribute('hidden', 'hidden');
        state.model = v;
      }
    }
    otherInp.addEventListener('input', function () { state.model = (otherInp.value || '').trim(); });

    api('/api/v1/namespaces/' + enc(ns) + '/access/roles?resource=jobs').then(function (r) { return r.json(); }).then(function (d) {
      (d.roles || []).forEach(function (rr) { roleOpts.push({ value: rr.name, label: rr.name + ' (' + rr.namespace + ')' }); });
    }).catch(function () {});

    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var name = (nameInp.value || '').trim();
      if (name && !DNS_NAME_RE.test(name)) {
        csSetError('name', 'Lowercase letters, digits and hyphens only.');
        banner.setAttribute('hidden', 'hidden');
        return;
      }
      csSetError('name', '');
      var missing = [];
      if (!(desc.value || '').trim()) missing.push('Prompt');
      if (!state.agent) missing.push('Agent');
      if (!state.project) missing.push('Project');
      if (!state.model) missing.push('Model');
      if (missing.length) {
        banner.textContent = 'Required: ' + missing.join(', ');
        banner.removeAttribute('hidden');
        return;
      }
      banner.setAttribute('hidden', 'hidden');
      var finalName = name || 'j1-ui-' + Date.now().toString(36);
      var body = { name: finalName, description: (desc.value || '').trim(), agentRef: { name: state.agent } };
      var dn = (displayInp.value || '').trim();
      if (dn) body.displayName = dn;
      if (state.project) body.project = state.project;
      if (state.model) body.model = state.model;
      if (state.effort) body.effort = state.effort;
      var to = timeoutDur.get();
      if (to !== '') body.timeout = to;
      if (state.accessRoles.length) body.access = { roles: state.accessRoles.slice() };
      apiSend('/api/v1/namespaces/' + enc(ns) + '/jobs', 'POST', body).then(function (r) {
        if (!r.ok) {
          return r.text().then(function (tx) { throw new Error(tx || 'HTTP ' + r.status); });
        }
        toast('Job "' + finalName + '" created');
        nav('/jobs/' + enc(ns) + '/' + enc(finalName));
      }).catch(function (err) {
        toast('Failed to create job: ' + (err && err.message ? err.message : err));
      });
    });
    root.appendChild(form);
  }

  function renderDetail(job, ns, name, tab) {
    root.innerHTML = '';
    var head = el('div', { class: 'flex items-center gap-2' });
    head.appendChild(el('h2', { class: 'font-display', text: job.name }));
    head.appendChild(el('span', { text: job.phase || 'Pending' }));
    var del = el('button', { type: 'button', text: 'Delete' });
    del.addEventListener('click', function () { openJobDeleteDialog(ns, name); });
    head.appendChild(del);
    // Console spec 39: Raw/Edit icon buttons (the real detail pages place
    // them top-right, in that order); the stub's Edit name is a gap.
    head.appendChild(el('button', { type: 'button', 'data-testid': 'raw-button', 'aria-label': 'Raw', title: 'Raw', text: '{ }' }));
    head.appendChild(el('button', { type: 'button', 'data-testid': 'edit-button', 'aria-label': 'Change', title: 'Change', text: '✎' }));
    root.appendChild(head);
    root.appendChild(el('span', { 'data-testid': 'fact-namespace' }, [el('span', { text: 'Namespace' }), el('span', { text: job.namespace })]));
    var nav = el('nav', { 'aria-label': 'Tabs' });
    ['Overview', 'Diff', 'Files', 'To-Do List', 'Logs', 'YAML'].forEach(function (t) {
      var b = el('button', { type: 'button', class: 'tab' });
      b.textContent = t;
      b.addEventListener('click', function () { location.hash = 'tab=' + t.toLowerCase(); });
      nav.appendChild(b);
    });
    root.appendChild(nav);
    var active = ['overview', 'diff', 'files', 'todo', 'logs', 'yaml'].indexOf(tab) >= 0 ? tab : 'overview';
    var wrap = el('div', { id: 'pane' });
    root.appendChild(wrap);
    var pane;
    if (active === 'overview') pane = overviewPane(job);
    else if (active === 'diff') pane = diffPane(job, ns, name);
    else if (active === 'files') pane = filesPane(job, ns, name);
    else if (active === 'todo') pane = todoPane(job, ns, name);
    else if (active === 'logs') pane = logsPane(job, ns, name);
    else pane = yamlPane(job, ns, name);
    wrap.appendChild(pane);
  }

  function loadDetail(ns, name, tab) {
    root.innerHTML = '';
    root.appendChild(el('p', { text: 'Loading...' }));
    api('/api/v1/namespaces/' + enc(ns) + '/jobs/' + enc(name)).then(function (r) {
      if (!r.ok) throw new Error('not found');
      return r.json();
    }).then(function (job) { renderDetail(job, ns, name, tab); }).catch(function () { notFoundPage(ns, name); });
  }

  function notFoundPage(ns, name) {
    root.innerHTML = '';
    root.appendChild(el('h3', { text: 'Job Not Found' }));
    root.appendChild(el('p', { text: 'The job "' + name + '" in namespace "' + ns + '" does not exist.' }));
    root.appendChild(el('a', { href: '/jobs', text: 'Jobs' }));
  }

  function activeTab() {
    var m = (location.hash || '').match(/tab=([a-z]+)/);
    return m ? m[1] : 'overview';
  }

  // ---- dashboard stat cards ------------------------------------------------
  function statCards(jobs) {
    var list = jobs || [];
    var stats = [
      { label: 'Total', value: list.length },
      { label: 'Running', value: list.filter(function (j) { return j.phase === 'Running'; }).length },
      { label: 'Queued', value: list.filter(function (j) { return j.phase === 'Queued'; }).length },
      { label: 'Completed', value: list.filter(function (j) { return j.phase === 'Completed'; }).length },
      { label: 'Failed', value: list.filter(function (j) { return j.phase === 'Failed'; }).length },
    ];
    var grid = el('div', { class: 'grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-3' });
    stats.forEach(function (s) {
      var card = el('div', { class: 'rounded-xl p-4 border' });
      card.appendChild(el('p', { class: 'text-xs font-medium uppercase tracking-wider opacity-70', text: s.label }));
      card.appendChild(el('p', { class: 'text-2xl font-display font-bold mt-1', text: String(s.value) }));
      grid.appendChild(card);
    });
    return grid;
  }

  function loadDashboard() {
    // Fetch first, then render, so the stat cards carry the API's counts when
    // the page is considered loaded (no zero-flash the dashboard PO could read).
    root.innerHTML = '';
    root.appendChild(el('p', { text: 'Loading...' }));
    api('/api/v1/jobs').then(function (r) { return r.json(); }).then(function (data) {
      root.innerHTML = '';
      root.appendChild(el('h1', { text: 'Dashboard' }));
      root.appendChild(statCards(data.jobs || []));
    }).catch(function () {
      root.innerHTML = '';
      root.appendChild(el('h1', { text: 'Dashboard' }));
      root.appendChild(statCards([]));
    });
  }

  // ---- agents list ---------------------------------------------------------
  // The global "sessions" route has been removed: /sessions* now resolves to an
  // Agent's page (UI-11). /agents is where the redirects land.
  function loadAgents() {
    root.innerHTML = '';
    root.appendChild(el('p', { text: 'Loading...' }));
    // sortCol must match the column button text ('Name'); a mismatched
    // initial value makes the first Name click only record the column and
    // swallow the requested sort-direction flip.
    var state = { filter: '', sortCol: 'Name', sortAsc: true, page: 1, pageSize: 20 };
    api('/api/v1/namespaces/' + enc(NS) + '/agents').then(function (r) { return r.json(); }).then(function (data) {
      var agents = (data.agents || []).map(function (a) {
        return {
          name: a.name,
          ns: a.namespace || NS,
          state: (a.serverStatus && a.serverStatus.suspended) ? 'Suspended' : 'Live',
          engine: a.engine || '',
          jobs: (a.hosts || []).indexOf('jobs') >= 0 ? (a.jobs ? a.jobs.running + ' / ' + a.jobs.max : '0') : '—',
          sessions: (a.hosts || []).indexOf('sessions') >= 0 ? '0' : '—',
          team: (a.teamRef && a.teamRef.name) || '—',
          projects: (a.projects || []).map(function (pr) { return pr.name; }).join(', ') || '—',
          age: 'now',
        };
      });
      renderAgents(agents);
    }).catch(function () {
      root.innerHTML = '';
      root.appendChild(el('h2', { class: 'font-display text-2xl font-bold', text: 'Agents' }));
    });
    function renderAgents(agents) {
      root.innerHTML = '';
      var top = el('div', { class: 'flex items-center gap-4' });
      top.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900 tracking-tight', text: 'Agents' }));
      top.appendChild(el('a', { href: '/agents/create', text: 'New Agent' }));
      root.appendChild(top);
      var filter = el('input', { type: 'text', placeholder: 'Filter agents by name' });
      filter.addEventListener('input', function () { state.filter = filter.value; state.page = 1; draw(); });
      root.appendChild(filter);
      var cols = ['Name', 'Namespace', 'State', 'Engine', 'Jobs', 'Sessions', 'Team', 'Projects', 'Age'];
      var table = el('table', { 'aria-label': 'Agents' });
      var thead = el('thead');
      var tr = el('tr');
      cols.forEach(function (c) {
        var th = el('th');
        var btn = el('button', { type: 'button', text: c });
        btn.addEventListener('click', function () {
          if (state.sortCol === c) { state.sortAsc = !state.sortAsc; } else { state.sortCol = c; state.sortAsc = true; }
          draw();
        });
        th.appendChild(btn);
        tr.appendChild(th);
      });
      tr.appendChild(el('th', { text: 'Actions' }));
      thead.appendChild(tr);
      table.appendChild(thead);
      var tbody = el('tbody', { id: 'view-agents' });
      table.appendChild(tbody);
      root.appendChild(table);
      var pag = el('div', { class: 'flex gap-2 mt-2 items-center' });
      var prev = el('button', { type: 'button', text: 'Previous' });
      var next = el('button', { type: 'button', text: 'Next' });
      var summary = el('span', { class: 'text-xs text-stone-500', text: '' });
      pag.appendChild(prev);
      pag.appendChild(next);
      pag.appendChild(summary);
      root.appendChild(pag);
      function draw() {
        var rows = agents.slice();
        if (state.filter) {
          var f = state.filter.toLowerCase();
          rows = rows.filter(function (a) { return a.name.toLowerCase().indexOf(f) >= 0; });
        }
        var key = { Name: 'name', Namespace: 'ns', State: 'state', Engine: 'engine', Jobs: 'jobs', Sessions: 'sessions', Team: 'team', Projects: 'projects', Age: 'age' }[state.sortCol] || 'name';
        rows.sort(function (x, y) {
          var a = String(x[key]); var b = String(y[key]);
          if (a === b) return 0;
          var r = a < b ? -1 : 1;
          return state.sortAsc ? r : -r;
        });
        var pages = Math.max(1, Math.ceil(rows.length / state.pageSize));
        if (state.page > pages) state.page = pages;
        var slice = rows.slice((state.page - 1) * state.pageSize, state.page * state.pageSize);
        var first = rows.length ? (state.page - 1) * state.pageSize + 1 : 0;
        var last = Math.min(state.page * state.pageSize, rows.length);
        summary.textContent = first + ' - ' + last + ' of ' + rows.length;
        tbody.innerHTML = '';
        slice.forEach(function (a) {
          var row = el('tr');
          var td = el('td');
          td.appendChild(el('a', { href: '/agents/' + enc(a.ns) + '/' + enc(a.name), text: a.name }));
          row.appendChild(td);
          row.appendChild(el('td', { text: a.ns }));
          row.appendChild(el('td', { text: a.state }));
          row.appendChild(el('td', { text: a.engine }));
          row.appendChild(el('td', { text: a.jobs }));
          row.appendChild(el('td', { text: a.sessions }));
          row.appendChild(el('td', { text: a.team }));
          row.appendChild(el('td', { text: a.projects }));
          row.appendChild(el('td', { text: a.age }));
          var act = el('td');
          var db = el('button', { type: 'button', text: 'Delete ' + a.name });
          db.setAttribute('title', 'Delete ' + a.name);
          db.addEventListener('click', function () { openAgentDeleteDialog(a.ns, a.name); });
          act.appendChild(db);
          row.appendChild(act);
          tbody.appendChild(row);
        });
        prev.disabled = state.page <= 1;
        next.disabled = state.page >= pages;
      }
      prev.addEventListener('click', function () { state.page = state.page - 1; draw(); });
      next.addEventListener('click', function () { state.page = state.page + 1; draw(); });
      draw();
    }
  }

  function openAgentDeleteDialog(ns, name) {
    openDeleteDialog('Delete Agent', 'Are you sure you want to delete agent "' + name + '"? This will remove the deployment, service, and all associated resources. This action cannot be undone.', function () {
      apiSend('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name), 'DELETE').then(function (r) {
        if (r.ok) { window.location.href = '/agents'; }
        else { toast('Failed to delete agent: error'); }
      }).catch(function () {});
    });
  }

  // ---- agent detail: projects / quota -------------------------------------
  var AGENT_PROJECTS = ${JSON.stringify(PASS ? FIX.projects : agentProjects)};
  var AGENT_QUOTA = ${JSON.stringify(PASS ? FIX.agentQuota : agentQuota)};
  var AGENT_MODELS = ${JSON.stringify(PASS ? FIX.models : agentModels)};
  var AGENT_SESSIONS = ${JSON.stringify(PASS ? FIX.sessions : agentSessions)};

  function modelsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-4' });
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/models')
      .then(function (r) { return r.json(); })
      .then(function (models) {
        var list = Array.isArray(models) ? models : ((models && models.models) || []);
        p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider', text: 'Available Models (' + list.length + ')' }));
        if (!list.length) {
          p.appendChild(el('p', { class: 'text-xs text-stone-500 font-mono', text: 'No models reported by this engine' }));
          return;
        }
        var grid = el('div', { class: 'grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 gap-2' });
        list.forEach(function (m) {
          var card = el('div', { class: 'bg-stone-50 border border-stone-200/80 rounded-lg px-3 py-2 text-xs font-mono text-stone-700 flex items-center justify-between gap-3' });
          card.appendChild(el('span', { class: 'truncate', text: m.id }));
          if (m.provider) {
            card.appendChild(el('span', { class: 'text-[10px] px-1.5 py-0.5 rounded bg-stone-200/60 text-stone-500 ml-2', text: m.provider }));
          }
          grid.appendChild(card);
        });
        p.appendChild(grid);
      }).catch(function () {});
    return p;
  }

  function projectsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-4', 'data-testid': 'agent-projects-panel' });
    p.appendChild(el('h3', { class: 'text-xs font-display uppercase tracking-wider', text: 'Projects' }));
    var wrap = el('div');
    p.appendChild(wrap);
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/projects')
      .then(function (r) { return r.json(); })
      .then(function (projs) {
        wrap.innerHTML = '';
        if (!projs || !projs.length) {
          wrap.appendChild(el('p', { class: 'p-4 text-sm text-stone-500', text: 'No projects.' }));
          return;
        }
        var table = el('table', { class: 'min-w-full divide-y', 'aria-label': 'Projects' });
        var thead = el('thead');
        var htr = el('tr');
        htr.appendChild(el('th', { class: 'px-3 py-2 text-left text-xs', text: 'Name' }));
        htr.appendChild(el('th', { class: 'px-3 py-2 text-left text-xs', text: 'Contexts' }));
        thead.appendChild(htr);
        table.appendChild(thead);
        var tbody = el('tbody');
        // One row per project (the part before the first slash of the worker
        // key); the contexts cell lists the keys of that project.
        var byPart = {};
        var partOrder = [];
        projs.forEach(function (proj) {
          var part = String(proj.name).split('/')[0];
          if (!byPart[part]) {
            byPart[part] = [];
            partOrder.push(part);
          }
          byPart[part].push(proj.name);
        });
        partOrder.forEach(function (part) {
          var tr = el('tr');
          var td1 = el('td', { class: 'px-3 py-2' });
          td1.appendChild(el('a', { href: '/projects/' + enc(ns) + '/' + enc(part), class: 'text-sm font-medium', text: part }));
          var td2 = el('td', { class: 'px-3 py-2' });
          td2.appendChild(el('span', { class: 'font-mono text-xs text-stone-600', text: byPart[part].join(' ') }));
          tr.appendChild(td1);
          tr.appendChild(td2);
          tbody.appendChild(tr);
        });
        table.appendChild(tbody);
        wrap.appendChild(table);
      }).catch(function () {});
    return p;
  }

  function quotaPane(ns, name) {
    var p = el('div');
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/quota')
      .then(function (r) { return r.json(); })
      .then(function (q) {
        p.innerHTML = '';
        if (!q) { p.appendChild(el('p', { class: 'font-mono', text: 'No provider quota snapshot reported.' })); return; }
        renderQuotaPane(p, q, ns, name);
      }).catch(function () {});
    return p;
  }

  // Renders the quota panel body (used by quotaPane and after a refresh).
  function renderQuotaPane(p, q, ns, name) {
    var panel = el('div', { class: 'px-6 py-5 space-y-4', 'data-testid': 'quota-panel' });
    var head = el('div', { class: 'flex items-center gap-2 flex-wrap' });
    head.appendChild(el('h3', { class: 'text-xs font-display uppercase tracking-wider', text: 'Provider Quota' }));
    head.appendChild(el('span', { class: 'px-2 py-0.5 rounded-full text-[11px] font-medium border', text: q.enforcement || 'Warn' }));
    var refreshBtn = el('button', { type: 'button', class: 'px-2 py-1 text-[11px] font-medium text-stone-300 bg-stone-800 border border-stone-600/50 rounded-md', text: 'Refresh' });
    refreshBtn.addEventListener('click', function () {
      refreshBtn.textContent = 'Refreshing...';
      refreshBtn.disabled = true;
      api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/quota/refresh').then(function (r) { return r.json(); }).then(function (fresh) {
        // UI-9 defect: the stub refresh returns a quota WITHOUT snapshots, so the
        // fresh panel drops the usage bars the user relied on.
        p.innerHTML = '';
        renderQuotaPane(p, fresh, ns, name);
      }).catch(function () {
        refreshBtn.textContent = 'Refresh';
        refreshBtn.disabled = false;
      });
    });
    head.appendChild(refreshBtn);
    panel.appendChild(head);
    var snaps = q.snapshots || [];
    if (snaps.length) {
      snaps.forEach(function (snap) {
        var sc = el('div', { class: 'bg-stone-50 border border-stone-200 rounded-lg p-3 space-y-3' });
        sc.appendChild(el('span', { class: 'text-xs font-mono font-semibold text-stone-800', text: snap.engine }));
        (snap.windows || []).forEach(function (w) {
          if (w.name !== 'five_hour' && w.name !== 'weekly') return;
          var used = Math.max(0, Math.min(100, w.used_percent || 0));
          var row = el('div', { class: 'space-y-1' });
          row.appendChild(el('span', { class: 'font-mono font-medium text-stone-800', text: w.name }));
          row.appendChild(el('span', { class: 'font-mono', text: used + '% used' }));
          row.appendChild(el('span', { class: 'text-stone-400', text: (w.remaining_percent || 0) + '% left' }));
          row.appendChild(el('div', { role: 'progressbar', 'aria-valuenow': String(Math.round(used)), 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-label': w.name + ' window: ' + Math.round(used) + ' percent used' }));
          sc.appendChild(row);
        });
        panel.appendChild(sc);
      });
    } else {
      panel.appendChild(el('p', { class: 'font-mono', text: 'No provider quota snapshot reported. See the worker quota buckets below.' }));
    }
    p.appendChild(panel);
  }

  function phaseLabel(ph) {
    return ph || 'Pending';
  }

  // Session terminal error pane, mirroring the real SessionTerminal empty
  // state: an always-dark box with a FIXED 480px height (non-maximized) and
  // overflow hidden. The error text + Retry/View Log actions are centered in a
  // max-w-md stack. The UI-4 defect is this panel being CLIPPED off screen:
  // the stub reproduces it deterministically by giving the empty-state content
  // a fixed height that exceeds the box, so the bottom action falls below the
  // container's visible bottom edge.
  function sessionTerminalErrorPane(session) {
    var outer = el('div', {
      class: 'always-dark bg-stone-950 rounded-xl overflow-hidden border border-stone-800 flex flex-col w-full min-w-0 max-w-full',
      style: 'height:480px',
    });
    var header = el('div', { class: 'px-3 sm:px-4 py-2 bg-stone-900/80 flex items-center justify-between gap-2 flex-shrink-0 border-b border-stone-800/60' });
    var lhs = el('div', { class: 'flex items-center space-x-2.5 min-w-0' });
    lhs.appendChild(el('span', { class: 'inline-block w-1.5 h-1.5 rounded-full bg-stone-600 animate-pulse' }));
    lhs.appendChild(el('span', { class: 'text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider', text: 'Session Terminal' }));
    lhs.appendChild(el('span', { class: 'text-[11px] text-stone-600 font-mono truncate', text: session.name }));
    lhs.appendChild(el('span', { class: 'px-1.5 py-0.5 rounded text-[10px] font-semibold uppercase tracking-wide bg-stone-700/60 text-stone-300 border border-stone-600/50', text: 'Read-only' }));
    header.appendChild(lhs);
    var rhs = el('div', { class: 'flex items-center flex-shrink-0' });
    rhs.appendChild(el('button', { type: 'button', class: 'px-2 sm:px-2.5 py-1 text-[11px] font-medium text-stone-300 bg-stone-800 border border-stone-600/50 rounded-md', text: 'Release' }));
    rhs.appendChild(el('button', { type: 'button', class: 'p-1.5 ml-1.5 rounded-md text-stone-500', title: 'Maximize' }));
    header.appendChild(rhs);
    outer.appendChild(header);
    // State / status line (present in the error state)
    var status = el('div', { class: 'px-3 sm:px-4 py-1.5 bg-stone-900/50 border-b border-stone-800/60 flex items-center gap-3 flex-wrap' });
    status.appendChild(el('span', { class: 'text-[11px] font-mono text-stone-400 truncate', text: 'not_running' }));
    outer.appendChild(status);
    // Empty-state body: centered max-w-md stack, BUT with a fixed height taller
    // than the 480px box leaves, so the bottom (View Log) is clipped.
    var body = el('div', { class: 'flex-1 min-h-0 flex items-center justify-center p-6 w-full min-w-0' });
    var inner = el('div', { class: 'w-full max-w-md text-center space-y-3', style: 'height:560px; display:flex; flex-direction:column; justify-content:flex-end' });
    var icon = el('div', { class: 'w-10 h-10 mx-auto rounded-full bg-amber-500/10 border border-amber-500/20 flex items-center justify-center' });
    icon.appendChild(el('span', { class: 'text-amber-400', text: '!' }));
    inner.appendChild(icon);
    var block = el('div');
    block.appendChild(el('p', { class: 'text-sm font-medium text-stone-200', text: 'Session is not running' }));
    block.appendChild(el('p', { class: 'text-xs text-stone-500 mt-1', text: 'Start the session to attach a terminal. The log remains available.' }));
    inner.appendChild(block);
    var actions = el('div', { class: 'flex items-center justify-center gap-2' });
    actions.appendChild(el('button', { type: 'button', class: 'px-3 py-1.5 text-xs font-medium text-white bg-emerald-600 rounded-lg', text: 'Retry' }));
    actions.appendChild(el('button', { type: 'button', class: 'px-3 py-1.5 text-xs font-medium text-stone-300 bg-stone-800 border border-stone-700 rounded-lg', text: 'View Log' }));
    inner.appendChild(actions);
    body.appendChild(inner);
    outer.appendChild(body);
    return outer;
  }

  function sessionsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-3', 'data-testid': 'session-drawer' });
    var head = el('div', { class: 'flex items-center justify-between' });
    head.appendChild(el('h3', { class: 'text-xs font-display uppercase tracking-wider', text: 'Sessions' }));
    p.appendChild(head);
    var wrap = el('div', { class: 'space-y-2' });
    p.appendChild(wrap);
    // UI-12 defect: each session row toggles independently, so opening one
    // session's terminal leaves the previously-open session expanded too.
    // (The real SessionDrawer keeps a single open slot: opening another closes
    // the current one. Keeping both expanded is the defect this case boxes.)
    api('/api/v1/namespaces/' + enc(ns) + '/agentsessions')
      .then(function (r) { return r.json(); })
      .then(function (data) {
        var sessions = (data && data.sessions) || [];
        wrap.innerHTML = '';
        if (!sessions.length) {
          var empty = el('div', { class: 'border border-dashed border-stone-200 rounded-lg p-6 text-center space-y-1' });
          empty.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'No sessions on this agent.' }));
          empty.appendChild(el('p', { class: 'text-xs text-stone-400', text: 'Create a session to open an interactive terminal.' }));
          wrap.appendChild(empty);
          return;
        }
        var rows = [];
        sessions.forEach(function (s) {
          var row = el('div', { class: 'rounded-lg border border-stone-200' });
          var header = el('div', { class: 'flex items-center gap-2 sm:gap-3 px-3 py-2 bg-stone-50' });
          var tog = el('button', {
            type: 'button',
            'aria-expanded': 'false',
            'aria-controls': 'session-body-' + s.name,
            'aria-label': phaseLabel(s.phase) + ' session ' + s.name,
            class: 'flex-1 min-w-0 text-left',
          });
          tog.appendChild(el('span', { class: 'border rounded-full px-2 py-0.5 text-[10px]', text: phaseLabel(s.phase) }));
          tog.appendChild(el('span', { class: 'text-sm text-stone-800 font-mono truncate', text: s.name }));
          tog.appendChild(el('span', { class: 'hidden sm:inline text-xs text-stone-500 font-mono truncate', text: s.engine || 'default engine' }));
          if (s.uptimeSecs != null) tog.appendChild(el('span', { class: 'hidden md:inline text-xs', text: 'up ' + s.uptimeSecs + 's' }));
          header.appendChild(tog);
          if (s.phase !== 'Running') {
            header.appendChild(el('button', { type: 'button', class: 'text-emerald-600 text-xs', text: 'Start', 'aria-label': 'Start session ' + s.name }));
          } else {
            header.appendChild(el('button', { type: 'button', class: 'text-amber-600 text-xs', text: 'Stop', 'aria-label': 'Stop session ' + s.name }));
          }
          header.appendChild(el('button', { type: 'button', class: 'text-xs', text: 'Restart', 'aria-label': 'Restart session ' + s.name }));
          header.appendChild(el('button', { type: 'button', class: 'text-rose-600 text-xs', text: 'Delete', 'aria-label': 'Delete session ' + s.name }));
          row.appendChild(header);
          var body = el('div', { id: 'session-body-' + s.name, class: 'px-3 sm:px-4 py-4 bg-white space-y-3', style: 'display:none' });
          var tabs = el('div', { class: 'flex gap-1 overflow-x-auto border-b border-stone-100' });
          var views = el('div', { class: 'space-y-3' });
          body.appendChild(tabs);
          // terminal view: the SessionTerminal error panel (UI-4 surface)
          var terminalView = sessionTerminalErrorPane(s);
          views.appendChild(terminalView);
          // config view: the session settings. The stub renders its own engine
          // name, which deliberately disagrees with the fixture agent engine so
          // the D4 case fails on the value comparison.
          var configView = el('div', { class: 'space-y-3', style: 'display:none' });
          configView.appendChild(el('h4', { class: 'text-xs font-semibold text-stone-700', text: 'Session Settings' }));
          var cfgGrid = el('div', { class: 'grid grid-cols-1 sm:grid-cols-2 gap-4' });
          var engRow = el('div');
          engRow.appendChild(el('dt', { class: 'text-[11px] text-stone-400', text: 'Engine' }));
          engRow.appendChild(el('dd', { class: 'mt-0.5 text-xs font-mono text-stone-800 break-all', text: s.engine || 'default engine' }));
          cfgGrid.appendChild(engRow);
          configView.appendChild(cfgGrid);
          views.appendChild(configView);
          [['Terminal', terminalView], ['Log', null], ['Files', null], ['Config', configView], ['Access', null]].forEach(function (v) {
            var tb = el('button', { type: 'button', class: 'px-3 py-2 text-xs font-medium', text: v[0] });
            tb.addEventListener('click', function () {
              terminalView.style.display = 'none';
              configView.style.display = 'none';
              if (v[1]) v[1].style.display = '';
            });
            tabs.appendChild(tb);
          });
          body.appendChild(views);
          row.appendChild(body);
          var entry = { name: s.name, tog: tog, body: body };
          function setOpen(isOpen) {
            body.style.display = isOpen ? '' : 'none';
            tog.setAttribute('aria-expanded', isOpen ? 'true' : 'false');
          }
          entry.setOpen = setOpen;
          rows.push(entry);
          tog.addEventListener('click', function () {
            var opened = body.style.display !== 'none';
            setOpen(!opened);
          });
          wrap.appendChild(row);
        });
      }).catch(function () {});
    return p;
  }

  function authPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-5' });
    p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider', text: 'Authentication & OAuth' }));
    var statusWrap = el('div');
    p.appendChild(statusWrap);
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/auth/status')
      .then(function (r) { return r.json(); })
      .then(function (st) {
        statusWrap.appendChild(el('span', { text: 'Overall Status:' }));
        statusWrap.appendChild(el('span', { class: 'text-xs font-semibold px-2 py-0.5 rounded bg-amber-100 text-amber-700', text: st && st.authenticated ? 'Authenticated' : 'Unauthenticated' }));
        var flow = el('div', { class: 'border border-stone-200 rounded-lg p-4 bg-white space-y-3' });
        flow.appendChild(el('h4', { class: 'text-xs font-display font-semibold text-stone-700', text: 'Interactive Flow' }));
        var startBtn = el('button', { type: 'button', class: 'px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg', text: 'Start OAuth Flow' });
        var result = el('div', { class: 'space-y-3' });
        startBtn.addEventListener('click', function () {
          startBtn.disabled = true;
          fetch('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/auth/start', {
            method: 'POST', headers: hdr(), body: '{}',
          }).then(function (r) { return r.json(); }).then(function (res) {
            startBtn.remove();
            if (res.engine) result.appendChild(el('p', { class: 'text-[11px] text-stone-500', text: 'Engine: ' }, [el('span', { class: 'font-mono font-semibold text-stone-700', text: res.engine })]));
            if (res.prompt) result.appendChild(el('div', { class: 'p-3 bg-stone-50 border border-stone-200 rounded text-[11px] text-stone-600 whitespace-pre-wrap font-mono', text: res.prompt }));
            if (res.url) {
              var urlBox = el('div', { class: 'p-3 bg-blue-50 border border-blue-200 rounded text-xs text-blue-800' });
              urlBox.appendChild(el('p', { class: 'font-semibold mb-1', text: 'Authorization URL:' }));
              urlBox.appendChild(el('a', { href: res.url, target: '_blank', rel: 'noreferrer', class: 'underline break-all font-mono', text: res.url }));
              result.appendChild(urlBox);
            }
            if (res.code) result.appendChild(el('p', { class: 'text-xs font-mono text-stone-600', text: 'Verification Code: ' }, [el('span', { class: 'font-bold text-stone-900', text: res.code })]));
            flow.appendChild(result);
          });
        });
        flow.appendChild(startBtn);
        p.appendChild(flow);
      }).catch(function () {});
    return p;
  }

  // Detail-pane helpers (mirror the real console's ui/src/lib/conditions.ts
  // label tables and the AgentDetailPage byte formatting).
  function fmtBytes(bytes) {
    var value = Number(bytes) || 0;
    if (value < 1024) return value + ' B';
    var units = ['KiB', 'MiB', 'GiB', 'TiB'];
    var i = -1;
    while (value >= 1024 && i < units.length - 1) { value = value / 1024; i += 1; }
    return value.toFixed(1) + ' ' + units[i];
  }
  var COND_LABELS = { PodPending: 'Pod Scheduled', WorkerReachable: 'Worker Reachable', WorkerSyncStale: 'Worker State Current', ServerReady: 'Server Ready', ServerHealthy: 'Server Healthy', ConfigValid: 'Configuration Valid', TeamValid: 'Team Composition', Suspended: 'Suspended', Queued: 'Queued for Capacity', JobStalled: 'Stalled', JobLost: 'Worker Job Lost', Succeeded: 'Succeeded', Stopped: 'Stopped', InstructionsLoaded: 'Instructions Loaded', MountsVisible: 'Mounts Visible', AgentReady: 'Agent Ready', Ready: 'Ready', Valid: 'Valid', Applied: 'Applied', Supervised: 'Supervised', QuotaDenied: 'Quota Denied', QuotaHeld: 'Quota Held', GitSyncPending: 'Git Sync Pending' };
  var REASON_LABELS = { Valid: 'Valid', AllMembersSuspended: 'All Members Suspended', NoAgents: 'No Agents', TeamListError: 'Team List Error', NoTeam: 'No Team', Loaded: 'Loaded', NotConfigured: 'Not Configured', Missing: 'Missing', Visible: 'Visible', Invisible: 'Invisible', JobStalled: 'Job Stalled', Timeout: 'Timed Out', ActionQueued: 'Action Queued', AgentAvailable: 'Agent Available', AgentNotFound: 'Agent Not Found' };
  var COND_TYPOS = { recieved: 'received', occured: 'occurred', seperate: 'separate', unavailabe: 'unavailable', authenticaiton: 'authentication', configuraton: 'configuration', orchetrator: 'orchestrator', syncronized: 'synchronized', intialized: 'initialized', succeded: 'succeeded', refernced: 'referenced' };
  var COND_ACRONYMS = { a2a: 'A2A', crd: 'CRD', api: 'API', url: 'URL', http: 'HTTP', https: 'HTTPS', rbac: 'RBAC', oidc: 'OIDC', pvc: 'PVC', id: 'ID', tls: 'TLS', dns: 'DNS', ip: 'IP', ca: 'CA', git: 'Git', yaml: 'YAML', json: 'JSON', ui: 'UI', cli: 'CLI', sso: 'SSO', jwt: 'JWT' };
  var COND_MINOR = { for: 1, of: 1, to: 1, in: 1, on: 1, at: 1, by: 1, and: 1, or: 1 };
  function condTitleCase(input) {
    var spaced = String(input == null ? '' : input)
      .replace(/[-_]+/g, ' ')
      .replace(/([a-z])([A-Z])/g, '$1 $2')
      .replace(/([A-Z0-9]+)([A-Z][a-z])/g, '$1 $2')
      .trim();
    var words = spaced.split(' ');
    var out = [];
    for (var i = 0; i < words.length; i++) {
      var w = words[i];
      if (!w) continue;
      var lower = w.toLowerCase();
      var fixed = COND_TYPOS[lower] || lower;
      if (COND_ACRONYMS[fixed]) { out.push(COND_ACRONYMS[fixed]); continue; }
      if (i > 0 && COND_MINOR[fixed]) { out.push(fixed); continue; }
      out.push(fixed.charAt(0).toUpperCase() + fixed.slice(1));
    }
    return out.join(' ');
  }
  function condLabel(type) { return COND_LABELS[type] || condTitleCase(type); }
  function reasonLbl(reason) { return REASON_LABELS[reason] || condTitleCase(reason); }

  // Jobs tab: the jobs that run on this agent (name + phase).
  function jobsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-6' });
    p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4', text: 'Jobs' }));
    var list = el('div', { class: 'space-y-2' });
    list.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'Loading jobs…' }));
    p.appendChild(list);
    api('/api/v1/jobs').then(function (r) { return r.json(); }).then(function (d) {
      list.innerHTML = '';
      var all = (d && d.jobs) || [];
      var mine = all.filter(function (j) {
        return j.namespace === ns && j.agentRef && j.agentRef.name === name;
      });
      if (!mine.length) {
        list.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'No jobs on this agent.' }));
        return;
      }
      mine.forEach(function (j) {
        var row = el('div', { class: 'flex items-center justify-between gap-3 bg-stone-50 rounded-lg p-3 border border-stone-100' });
        row.appendChild(el('a', { href: '/jobs/' + enc(ns) + '/' + enc(j.name), class: 'font-medium text-sm text-stone-800', text: j.name }));
        row.appendChild(el('span', { class: 'text-xs text-stone-500', text: j.phase || 'Unknown' }));
        list.appendChild(row);
      });
    }).catch(function () {
      list.innerHTML = '';
      list.appendChild(el('p', { class: 'text-sm text-rose-600', text: 'Could not load the jobs.' }));
    });
    return p;
  }

  // Logs tab: the worker pod's log lines, fetched through the server API
  // (the same source the server endpoint serves, so the console can never
  // show a line the server does not have).
  function logsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-6' });
    p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4', text: 'Pod Logs' }));
    var viewer = el('div', { 'data-testid': 'agent-pod-logs-viewer' });
    var screen = el('pre', { 'data-testid': 'log-screen', class: 'bg-stone-900 text-stone-100 text-xs rounded-md p-3 min-h-[200px] whitespace-pre-wrap overflow-auto' });
    screen.textContent = 'Loading logs…';
    viewer.appendChild(screen);
    p.appendChild(viewer);
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/pods').then(function (r) { return r.json(); }).then(function (d) {
      var pod = d && d.pods && d.pods[0];
      if (!pod) { screen.textContent = 'No pod for this agent.'; return; }
      return api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/pods/' + enc(pod.name) + '/logs?tail=5000')
        .then(function (r2) { return r2.json(); })
        .then(function (d2) {
          var lines = (d2 && d2.logs) || [];
          screen.textContent = lines.join('\\n');
        });
    }).catch(function () {
      screen.textContent = 'Could not load the pod logs.';
    });
    return p;
  }

  function agentOverviewPane(agent) {
    var p = el('div', { class: 'px-6 py-5 space-y-6' });
    if (!agent.workerStatus) return p;
    var ws = agent.workerStatus;
    var live = el('div');
    live.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4', text: 'Runtime' }));
    var grid = el('div', { class: 'grid grid-cols-2 md:grid-cols-4 gap-4' });
    var cell = function (dtText) {
      var c = el('div', { class: 'bg-stone-50 p-3 rounded-lg border border-stone-100' });
      c.appendChild(el('dt', { class: 'text-[11px] text-stone-400', text: dtText }));
      var dd = el('dd', { class: 'mt-1 text-xs font-mono font-semibold text-stone-800' });
      c.appendChild(dd);
      return [c, dd];
    };
    var c1 = cell('Worker Version');
    c1[1].textContent = ws.version || '-';
    grid.appendChild(c1[0]);
    var c2 = cell('Readiness');
    var rdd = el('dd', { class: 'mt-1 text-xs font-semibold' });
    rdd.appendChild(el('span', { class: ws.ready ? 'text-emerald-600' : 'text-rose-600', text: ws.ready ? 'Ready (/readyz)' : 'Not Ready' }));
    c2[0].appendChild(rdd);
    grid.appendChild(c2[0]);
    var c3 = cell('Job Capacity');
    c3[1].textContent = ws.capacity ? (ws.capacity.running || 0) + ' running / ' + (ws.capacity.maxParallel || 4) + ' max' : '-';
    grid.appendChild(c3[0]);
    var c4 = cell('Storage Free');
    var disk = ws.disk;
    c4[1].textContent = disk && disk.totalBytes !== undefined
      ? fmtBytes(disk.freeBytes || 0)
      : '-';
    grid.appendChild(c4[0]);
    live.appendChild(grid);
    p.appendChild(live);
    // Agent health conditions (UI-10 defect surface): the same section as the
    // real Agent page (data-testid=conditions-section) — each stored condition
    // with its humanized label, status chip and reason.
    var conds = agent.conditions || [];
    var cblock = el('div', { 'data-testid': 'conditions-section' });
    var chead = el('button', { type: 'button', class: 'w-full flex items-center justify-between gap-2 text-left', 'aria-expanded': 'true' });
    chead.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider', text: 'Conditions (' + conds.length + ')' }));
    chead.appendChild(el('span', { class: 'text-xs text-stone-400', text: '▾' }));
    cblock.appendChild(chead);
    var clist = el('div', { class: 'divide-y' });
    conds.forEach(function (c) {
      var card = el('div', { class: 'flex items-center justify-between gap-3 py-2' });
      // Whitespace text nodes between the children: innerText of a flex row
      // concatenates the item texts without separators, so the status and
      // reason would be unreadable to a word-boundary parse without them.
      card.appendChild(el('button', { type: 'button', class: 'font-medium text-sm text-stone-800', text: condLabel(c.type) }));
      card.appendChild(document.createTextNode(' '));
      var chip = el('span', {
        class: c.status === 'True'
          ? 'text-[11px] px-2 py-0.5 rounded-md border font-medium bg-emerald-50 text-emerald-700 border-emerald-200'
          : 'text-[11px] px-2 py-0.5 rounded-md border font-medium bg-red-50 text-red-700 border-red-200',
        text: c.status,
      });
      card.appendChild(chip);
      if (c.reason) {
        card.appendChild(document.createTextNode(' '));
        card.appendChild(el('span', { class: 'text-xs text-stone-500', text: 'Reason: ' + reasonLbl(c.reason) }));
      }
      clist.appendChild(card);
    });
    cblock.appendChild(clist);
    p.appendChild(cblock);
    return p;
  }

  // Console spec 35: the New Session drawer (a reduced SessionForm). The
  // submit posts to the stub agentsessions API, which accepts but does not
  // store the session (see that route).
  function openSessionDrawer(ns, agentName) {
    var dlg = el('div', { role: 'dialog', 'aria-modal': 'true' });
    dlg.appendChild(el('h2', { text: 'New Session' }));
    var form = el('form');
    var nameIn = el('input', { id: 'session-name', type: 'text', placeholder: 'Session name' });
    form.appendChild(el('label', { class: 'block text-sm' }, [el('span', { text: 'Name' }), nameIn]));
    var agentIn = el('input', { id: 'session-agent', type: 'text', readonly: 'readonly' });
    agentIn.value = agentName;
    form.appendChild(el('label', { class: 'block text-sm' }, [el('span', { text: 'Agent' }), agentIn]));
    // Console spec 35: project and model pickers, mirroring the console's
    // Select buttons (button + listbox of role=option entries); the options
    // are the agent's worker projects and models.
    var projVal = '';
    var projBtn = el('button', { id: 'project', type: 'button', 'aria-haspopup': 'listbox', 'aria-expanded': 'false' });
    projBtn.textContent = 'Select a project';
    projBtn.addEventListener('click', function () {
      api('/api/v1/namespaces/' + enc(NS) + '/agents/' + enc(agentName) + '/worker/projects').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d || []).map(function (pp) { return pp.name; });
        if (!opts.length) opts = ['(none)'];
        openListbox(projBtn, opts, function (v) { projVal = v; });
      });
    });
    form.appendChild(el('label', { class: 'block text-sm' }, [el('span', { text: 'Project' }), projBtn]));
    var modelVal = '';
    var modelBtn = el('button', { id: 'session-model', type: 'button', 'aria-haspopup': 'listbox', 'aria-expanded': 'false' });
    modelBtn.textContent = 'Select a model';
    modelBtn.addEventListener('click', function () {
      api('/api/v1/namespaces/' + enc(NS) + '/agents/' + enc(agentName) + '/worker/models').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d || []).map(function (mm) { return mm.id || mm.name; });
        if (!opts.length) opts = ['(none)'];
        openListbox(modelBtn, opts, function (v) { modelVal = v; });
      });
    });
    form.appendChild(el('label', { class: 'block text-sm' }, [el('span', { text: 'Model' }), modelBtn]));
    var sessRoles = [];
    var sDraft = el('div', { role: 'region', 'data-open-draft': 'role', 'aria-label': 'New Role' });
    sDraft.setAttribute('hidden', 'hidden');
    var sRoleBtn = el('button', { id: 'session-access-role', type: 'button', 'aria-haspopup': 'listbox' });
    sRoleBtn.textContent = 'Select a role';
    sDraft.appendChild(el('label', { class: 'block text-sm' }, [el('span', { text: 'Role' }), sRoleBtn]));
    var sErr = el('div', { role: 'alert' });
    sDraft.appendChild(sErr);
    var sRow = el('div', { class: 'flex gap-2' });
    var sCancel = el('button', { type: 'button', text: 'Cancel' });
    var sConfirm = el('button', { type: 'button', text: 'Add Role' });
    var sPicked = null;
    sCancel.addEventListener('click', function () { sDraft.setAttribute('hidden', 'hidden'); });
    sRoleBtn.addEventListener('click', function () {
      api('/api/v1/namespaces/' + enc(NS) + '/access/roles?resource=agentsessions').then(function (r) { return r.json(); }).then(function (d) {
        var opts = (d.roles || []).map(function (rr) { return rr.name + ' (' + rr.namespace + ')'; });
        if (!opts.length) opts = ['(none)'];
        openListbox(sRoleBtn, opts, function (v) { sPicked = v; });
      });
    });
    sConfirm.addEventListener('click', function () {
      if (!sPicked) { sErr.textContent = 'Select a role.'; return; }
      var nm = sPicked.split(' ')[0];
      sessRoles.push({ kind: 'Role', name: nm, namespace: NS });
      sPicked = null;
      sErr.textContent = '';
      sDraft.setAttribute('hidden', 'hidden');
    });
    sRow.appendChild(sCancel);
    sRow.appendChild(sConfirm);
    sDraft.appendChild(sRow);
    form.appendChild(sDraft);
    var sAdd = el('button', { type: 'button', text: '+ Add Role' });
    sAdd.addEventListener('click', function () { sPicked = null; sErr.textContent = ''; sDraft.removeAttribute('hidden'); });
    form.appendChild(sAdd);
    var submitB = el('button', { type: 'submit', text: 'Create' });
    form.appendChild(submitB);
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var nm = nameIn.value.trim() || 'uitest-session';
      var body = {
        name: nm,
        agentRef: { name: agentName },
        project: projVal && projVal !== '(none)' ? projVal : undefined,
        model: modelVal && modelVal !== '(none)' ? modelVal : undefined,
      };
      if (sessRoles.length) body.access = { roles: sessRoles.slice() };
      apiSend('/api/v1/namespaces/' + enc(ns) + '/agentsessions', 'POST', body).then(function (r) {
        if (r.ok) { toast('Session "' + nm + '" created'); dlg.remove(); }
        else { toast('Failed to create session: HTTP ' + r.status); }
      }).catch(function () { toast('Failed to create session: error'); });
    });
    dlg.appendChild(form);
    document.body.appendChild(dlg);
  }

  function loadAgentDetail(ns, name, tab) {
    root.innerHTML = '';
    root.appendChild(el('p', { text: 'Loading...' }));
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name)).then(function (r) {
      if (!r.ok) throw new Error('not found');
      return r.json();
    }).then(function (agent) {
      root.innerHTML = '';
      var head = el('div', { class: 'flex items-center gap-2' });
      head.appendChild(el('h2', { class: 'font-display', text: agent.name }));
      head.appendChild(el('span', { text: (agent.hosts || []).join(', ') }));
      // Console spec 39: Raw/Edit icon buttons, as on the job detail.
      head.appendChild(el('button', { type: 'button', 'data-testid': 'raw-button', 'aria-label': 'Raw', title: 'Raw', text: '{ }' }));
      head.appendChild(el('button', { type: 'button', 'data-testid': 'edit-button', 'aria-label': 'Change', title: 'Change', text: '✎' }));
      var suspended = !!(agent.serverStatus && agent.serverStatus.suspended);
      var susp = el('button', { type: 'button', text: suspended ? 'Resume' : 'Suspend', 'aria-label': suspended ? 'Resume' : 'Suspend' });
      susp.addEventListener('click', function () {
        var act = suspended ? 'resume' : 'suspend';
        apiSend('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/' + act, 'POST').then(function (r) {
          if (r.ok) { toast('Agent ' + (act === 'suspend' ? 'suspended' : 'resumed')); setTimeout(function () { location.reload(); }, 400); }
          else { toast('Failed to ' + act + ': error'); }
        }).catch(function () {});
      });
      head.appendChild(susp);
      // Console spec 35: New Session (shown exactly when the agent hosts
      // sessions, like the real console header button).
      if ((agent.hosts || []).indexOf('sessions') >= 0) {
        var newSess = el('button', { type: 'button', text: 'New Session' });
        newSess.addEventListener('click', function () { openSessionDrawer(ns, name); });
        head.appendChild(newSess);
      }
      head.appendChild(el('a', { href: '/agents/' + enc(ns) + '/' + enc(name) + '/edit', text: 'Edit' }));
      var delb = el('button', { type: 'button', text: 'Delete' });
      delb.addEventListener('click', function () { openAgentDeleteDialog(ns, name); });
      head.appendChild(delb);
      root.appendChild(head);
      root.appendChild(el('p', { class: 'font-mono', text: agent.namespace }));
      // The UpdatePending condition: the change is held while jobs run.
      // It applies on its own when the last job finishes, or now via the
      // banner button (with a confirmation, as on the real console).
      var updatePending = (agent.conditions || []).some(function (c) { return c.type === 'UpdatePending' && c.status === 'True'; });
      if (updatePending) {
        var banner = el('div', { 'data-testid': 'agent-update-pending', class: 'flex items-center justify-between rounded-md border border-amber-300 bg-amber-50 p-3 text-sm text-amber-800' });
        banner.appendChild(el('span', { text: 'The change is held while jobs are running.' }));
        var nowBtn = el('button', { type: 'button', text: 'Update Now' });
        nowBtn.addEventListener('click', function () {
          var dlg2 = el('div', { role: 'alertdialog', 'aria-modal': 'true', class: 'fixed inset-0 z-50 flex items-center justify-center bg-black/40' }, [
            el('div', { class: 'w-80 rounded-lg bg-white p-4' }, [
              el('p', { class: 'text-sm', text: 'Apply the pending update now?' }),
              el('div', { class: 'mt-3 flex justify-end gap-2' }, [
                el('button', { type: 'button', class: 'updn-cancel', text: 'Cancel' }),
                el('button', { type: 'button', class: 'updn-ok', text: 'Update Now' }),
              ]),
            ]),
          ]);
          document.body.appendChild(dlg2);
          dlg2.querySelector('.updn-cancel').addEventListener('click', function () { dlg2.remove(); });
          dlg2.querySelector('.updn-ok').addEventListener('click', function () {
            dlg2.remove();
            apiSend('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/update', 'POST').then(function (r) {
              if (r.ok) { toast('Update applied'); setTimeout(function () { location.reload(); }, 400); }
              else { toast('Update failed'); }
            }).catch(function () {});
          });
        });
        banner.appendChild(nowBtn);
        root.appendChild(banner);
      }
      var nav = el('nav', { 'aria-label': 'Tabs' });
      var dtab = [['Overview', 'overview'], ['Models', 'models'], ['Projects', 'projects'], ['Quota', 'quota']];
      var dhosts = agent.hosts && agent.hosts.length ? agent.hosts : ['jobs', 'sessions'];
      if (dhosts.indexOf('sessions') >= 0) dtab.push(['Sessions', 'sessions']);
      if (dhosts.indexOf('jobs') >= 0) dtab.push(['Jobs', 'jobs']);
      dtab.push(['Logs', 'logs']);
      dtab.push(['Auth', 'auth']);
      dtab.forEach(function (pair) {
        var t = pair[0];
        var b = el('button', { type: 'button', class: 'tab' });
        b.textContent = t;
        b.addEventListener('click', (function (id) { return function () { location.hash = 'tab=' + id; }; })(pair[1]));
        nav.appendChild(b);
      });
      root.appendChild(nav);
      var wrap = el('div', { id: 'pane' });
      root.appendChild(wrap);
      var active = ['overview', 'models', 'projects', 'quota', 'sessions', 'jobs', 'logs', 'auth'].indexOf(tab) >= 0 ? tab : 'overview';
      var pane;
      if (active === 'models') pane = modelsPane(ns, name);
      else if (active === 'projects') pane = projectsPane(ns, name);
      else if (active === 'quota') pane = quotaPane(ns, name);
      else if (active === 'sessions') pane = sessionsPane(ns, name);
      else if (active === 'jobs') pane = jobsPane(ns, name);
      else if (active === 'logs') pane = logsPane(ns, name);
      else if (active === 'auth') pane = authPane(ns, name);
      else pane = agentOverviewPane(agent);
      wrap.appendChild(pane);
    }).catch(function () {
      root.innerHTML = '';
      root.appendChild(el('h3', { text: 'Agent Not Found' }));
      root.appendChild(el('p', { text: 'The agent "' + name + '" in namespace "' + ns + '" does not exist.' }));
    });
  }

  // --- console views: projects / templates / teams / agent forms -------------
  // Rendered for the console specs (30-34). The forms use the real console's
  // field ids; the list/detail DOM mirrors the real console (tables, filter,
  // sort, pagination, tabs, dialogs, toasts). All data comes from the
  // in-memory /api/v1 stores above.

  function apiSend(path, method, bodyObj) {
    return fetch(path, {
      method: method,
      headers: Object.assign({ 'Content-Type': 'application/json' }, hdr()),
      body: JSON.stringify(bodyObj || {}),
    });
  }

  function fv(id) {
    var e = document.getElementById(id);
    if (!e) return '';
    if (e.type === 'checkbox') return e.checked;
    return (e.value || '').trim();
  }

  function sectionBlock(title, children) {
    var s = el('div', { class: 'mt-6' });
    s.appendChild(el('h3', { text: title }));
    (children || []).forEach(function (c) { s.appendChild(c); });
    return s;
  }

  function formShell(title, sections, onSubmit, submitLabel) {
    var form = el('form');
    var top = el('div', { class: 'mb-4 flex items-center gap-4' });
    top.appendChild(el('h2', { text: title }));
    var expBtn = el('button', { type: 'button', text: 'Expand All' });
    expBtn.addEventListener('click', function () {
      var heads = Array.prototype.slice.call(form.querySelectorAll('section > button[aria-expanded]'));
      var anyClosed = heads.some(function (b) { return b.getAttribute('aria-expanded') === 'false'; });
      heads.forEach(function (b) {
        b.setAttribute('aria-expanded', anyClosed ? 'true' : 'false');
        var body = b.parentElement.querySelector('.sec-body');
        if (body) body.style.display = anyClosed ? '' : 'none';
      });
      expBtn.textContent = anyClosed ? 'Collapse All' : 'Expand All';
    });
    top.appendChild(expBtn);
    form.appendChild(top);
    // In the document before the section builders run: they resolve controls
    // with document.getElementById. Callers that append the form again only
    // move the node, which is harmless.
    root.appendChild(form);
    sections.forEach(function (sec) {
      var s = el('section');
      if (sec.id) s.id = sec.id;
      var head = el('button', { type: 'button' });
      head.setAttribute('aria-expanded', sec.open ? 'true' : 'false');
      head.appendChild(el('span', { text: sec.title, class: 'font-semibold' }));
      head.addEventListener('click', function () {
        var open = head.getAttribute('aria-expanded') === 'true';
        head.setAttribute('aria-expanded', open ? 'false' : 'true');
        var body = s.querySelector('.sec-body');
        if (body) body.style.display = open ? 'none' : '';
      });
      s.appendChild(head);
      var body = el('div', { class: 'sec-body' });
      if (!sec.open) body.style.display = 'none';
      s.appendChild(body);
      form.appendChild(s);
      // The section must be in the document before it is built: the builders
      // resolve controls with document.getElementById.
      var buildFn = sec.fields || sec.build;
      if (buildFn) buildFn(body);
    });
    var bar = el('div', { class: 'sticky bottom-0 flex gap-2 p-4' });
    var cancel = el('button', { type: 'button', text: 'Cancel' });
    var submit = el('button', { type: 'submit', text: submitLabel || 'Create' });
    bar.appendChild(cancel);
    bar.appendChild(submit);
    form.appendChild(bar);
    cancel.addEventListener('click', function () { window.location.href = '/'; });
    form.addEventListener('submit', function (e) { e.preventDefault(); onSubmit(form); });
    return form;
  }

  function fieldRow(body, label, id, kind, attrs) {
    var wrap = el('div', { class: 'mb-3' });
    wrap.appendChild(el('label', { text: label, for: id, class: 'block text-sm' }));
    var f;
    if (kind === 'select') f = el('select', Object.assign({ id: id }, attrs || {}));
    else if (kind === 'checkbox') f = el('input', Object.assign({ id: id, type: 'checkbox' }, attrs || {}));
    else if (kind === 'textarea') f = el('textarea', Object.assign({ id: id }, attrs || {}));
    else if (kind === 'number') f = el('input', Object.assign({ id: id, type: 'text' }, attrs || {}));
    else f = el('input', Object.assign({ id: id, type: 'text' }, attrs || {}));
    wrap.appendChild(f);
    body.appendChild(wrap);
    return f;
  }

  function selectOptions(sel, pairs) {
    pairs.forEach(function (pr) {
      var o = el('option', { value: pr[0], text: pr[1] });
      sel.appendChild(o);
    });
    return sel;
  }

  // Duration input mirroring the console's DurationInput: a number input plus
  // a unit select. base 'duration' emits a Go-style duration ('10m', '1h',
  // '10s'); base 'seconds' emits the plain number as a string. The emitted
  // value is stored in outputs[id].
  function durationField(body, label, id, base, outputs) {
    var wrap = el('div', { class: 'mb-3' });
    wrap.appendChild(el('label', { text: label, for: id, class: 'block text-sm' }));
    var box = el('div', { class: 'flex items-stretch gap-2' });
    var num = el('input', { id: id, type: 'number', 'aria-label': label });
    var unit = el('select', { 'aria-label': label + ' Unit' });
    selectOptions(unit, [['s', 'seconds'], ['m', 'minutes'], ['h', 'hours']]);
    unit.value = 'm';
    box.appendChild(num);
    box.appendChild(unit);
    wrap.appendChild(box);
    body.appendChild(wrap);
    outputs[id] = '';
    function emit() {
      var v = num.value;
      if (!v) { outputs[id] = ''; return; }
      outputs[id] = base === 'seconds' ? String(v) : v + unit.value;
    }
    num.addEventListener('input', emit);
    num.addEventListener('change', emit);
    unit.addEventListener('change', emit);
    return num;
  }

  var DNS_NAME_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

  // Agent form validation (mirrors the console's agentSettingsErrors + name
  // rules); returns the list of human-readable error messages.
  function agentFormErrors(form, outputs) {
    var errs = [];
    var name = fv('agent-name');
    if (!name) errs.push('Name is required.');
    else if (!DNS_NAME_RE.test(name)) errs.push('Lowercase letters, digits and hyphens only.');
    var psel = document.getElementById('agent-projects');
    if (!psel || !psel.selectedOptions.length) errs.push('At least one project is required.');
    if (!fv('agent-team')) errs.push('Team is required.');
    var j = document.getElementById('agent-hosts-jobs');
    var s = document.getElementById('agent-hosts-sessions');
    if (j && s && !j.checked && !s.checked) errs.push('Choose jobs, sessions or both.');
    var wd = fv('workspaceDir');
    if (wd && wd.charAt(0) !== '/') errs.push('An absolute path is required.');
    var qm = fv('quota-maxJobStarts');
    var qw = outputs ? outputs['quota-windowSeconds'] : '';
    if (!!qm !== !!qw) errs.push('Job Start Limit and Time Window must be set together.');
    var p1 = fv('sessions-preview-portStart');
    var p2 = fv('sessions-preview-portEnd');
    if (!!p1 !== !!p2) errs.push('First and last port must be set together.');
    else if (p1 && p2 && parseInt(p1, 10) > parseInt(p2, 10)) errs.push('The last port must not be lower than the first.');
    var cfg = fv('agent-config-json');
    if (cfg) {
      try {
        var o = JSON.parse(cfg);
        if (typeof o !== 'object' || o === null || Array.isArray(o)) errs.push('Configuration must be a JSON object.');
      } catch (err) {
        errs.push('Configuration must be valid JSON.');
      }
    }
    return errs;
  }

  // =========================================================================
  // Console-grade form system (pass mode only). Mirrors the DOM of the
  // console's FormShell / CollapsibleSection / Select / MultiSelect /
  // Checkbox / FormField so the same page objects drive both:
  //   - sections carry data-collapsible-level, a [data-section-title] span,
  //     a direct-child toggle button and an always-mounted content div
  //   - pickers are button[aria-haspopup=listbox] with a portal listbox
  //   - validation errors are <p> siblings below the control
  //   - open state persists in localStorage 'kubeadp:form-sections:<kind>'
  // The self-proof stub keeps serving the degraded forms above, so the
  // console cases still fail on a comparison against it.
  // =========================================================================

  function csStore(key) {
    try { return JSON.parse(localStorage.getItem(key) || 'null'); } catch (e) { return null; }
  }
  function csStoreSave(key, value) {
    try { localStorage.setItem(key, JSON.stringify(value)); } catch (e) {}
  }
  // Per-page registry of pickers and multi selects by control id, so the
  // edit prefills and the spec builders can read values from any picker.
  var csPick = {};

  // One shared outside-click listener for every picker portal (a per-picker
  // listener would outlive its form and keep the old DOM in memory).
  var csPops = [];
  document.addEventListener('mousedown', function (ev) {
    for (var i = csPops.length - 1; i >= 0; i--) {
      var o = csPops[i];
      if (o.pop && !o.pop.contains(ev.target) && ev.target !== o.btn) {
        o.close();
        csPops.splice(i, 1);
      }
    }
  });

  // A standard labeled control. The error <p class=cs-err> is always present
  // (empty while valid); the page objects read it as the label's following
  // sibling. c is the section build context (c.parent, c.onChange).
  function csField(c, label, id, kind, opts) {
    opts = opts || {};
    var wrap = el('div', { class: 'cs-field' });
    wrap.appendChild(el('label', { for: id, class: 'cs-label', text: label }));
    var f;
    if (kind === 'textarea') {
      f = el('textarea', { id: id, class: 'cs-input cs-textarea', rows: opts.rows || 6 });
    } else {
      f = el('input', { id: id, type: 'text', class: 'cs-input' });
      if (opts.attrs) for (var k in opts.attrs) f.setAttribute(k, String(opts.attrs[k]));
    }
    if (opts.placeholder != null) f.setAttribute('placeholder', String(opts.placeholder));
    if (opts.value != null) f.value = opts.value;
    if (opts.disabled) f.setAttribute('disabled', '');
    f.addEventListener('input', function () { c.onChange(); });
    f.addEventListener('change', function () { c.onChange(); });
    wrap.appendChild(f);
    wrap.appendChild(el('p', { class: 'cs-err' }));
    c.parent.appendChild(wrap);
    return f;
  }

  function csErrorEl(id) {
    var e = document.getElementById(id);
    if (e) {
      var wrap = e.closest ? e.closest('.cs-field') : null;
      if (wrap) {
        var p = wrap.querySelector('.cs-err');
        if (p) return p;
      }
    }
    // Group errors (for example the hosted-workloads fieldset) render into a
    // dedicated <p id="err-<id>"> placed by the form.
    return document.getElementById('err-' + id);
  }
  function csSetError(id, msg) {
    var p = csErrorEl(id);
    if (p) p.textContent = msg || '';
  }

  // A Select-style picker: a labelled button that opens a portal listbox of
  // role=option buttons. All pickers share the .cs-pick class, so their
  // rendered heights are identical.
  // The picker button and its portal, unattached. options may be a live
  // array that is filled in after the picker is rendered (fetched options).
  function csPickerCore(label, id, options, opts, onChange) {
    opts = opts || {};
    var value = opts.value != null ? String(opts.value) : '';
    var btn = el('button', { type: 'button', id: id, class: 'cs-pick', 'aria-haspopup': 'listbox', 'aria-expanded': 'false', 'aria-label': label });
    var txt = el('span', { class: 'cs-pick-text' });
    btn.appendChild(txt);
    btn.appendChild(el('span', { 'aria-hidden': 'true', text: '▾' }));
    var pop = null;
    function optOf(v) {
      for (var i = 0; i < options.length; i++) if (String(options[i].value) === String(v)) return options[i];
      return null;
    }
    function refresh() {
      var o = optOf(value);
      var ph = typeof opts.placeholder === 'function' ? opts.placeholder() : (opts.placeholder || '');
      txt.textContent = o ? o.label : ph;
      txt.classList.toggle('cs-pick-empty', !o);
    }
    var popRec = null;
    function closePop() {
      if (pop) { pop.remove(); pop = null; }
      if (popRec) {
        for (var i = csPops.length - 1; i >= 0; i--) if (csPops[i] === popRec) csPops.splice(i, 1);
        popRec = null;
      }
      btn.setAttribute('aria-expanded', 'false');
    }
    function openPop() {
      if (pop) return;
      pop = el('div', { role: 'listbox', 'data-portal': 'true', class: 'cs-pop' });
      options.forEach(function (o) {
        var b = el('button', { type: 'button', role: 'option', class: 'cs-pick-opt' });
        b.textContent = o.label;
        if (String(o.value) === String(value)) b.setAttribute('aria-selected', 'true');
        if (o.disabled) b.setAttribute('disabled', '');
        b.addEventListener('click', function (ev) {
          ev.stopPropagation();
          value = String(o.value);
          refresh();
          closePop();
          if (opts.onChange) opts.onChange(value);
          if (onChange) onChange();
        });
        pop.appendChild(b);
      });
      var r = btn.getBoundingClientRect();
      pop.style.left = r.left + 'px';
      pop.style.top = (r.bottom + 2) + 'px';
      pop.style.minWidth = Math.max(r.width, 160) + 'px';
      document.body.appendChild(pop);
      popRec = { btn: btn, pop: pop, close: closePop };
      csPops.push(popRec);
      btn.setAttribute('aria-expanded', 'true');
    }
    btn.addEventListener('click', function (ev) { ev.stopPropagation(); if (pop) closePop(); else openPop(); });
    btn.addEventListener('keydown', function (ev) {
      if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); if (pop) closePop(); else openPop(); }
    });
    refresh();
    return { btn: btn, get: function () { return value; }, set: function (v) { value = String(v); refresh(); } };
  }

  // The labelled picker field of the console forms: label, the picker
  // button, and the error line below.
  function csPicker(c, label, id, options, opts) {
    opts = opts || {};
    var wrap = el('div', { class: 'cs-field' });
    if (!opts.noLabel) wrap.appendChild(el('label', { for: id, class: 'cs-label', text: label }));
    var box = el('div', { class: 'cs-pickbox' });
    var core = csPickerCore(label, id, options, opts, c.onChange);
    box.appendChild(core.btn);
    wrap.appendChild(box);
    wrap.appendChild(el('p', { class: 'cs-err' }));
    c.parent.appendChild(wrap);
    var handle = { get: core.get, set: core.set, box: box, btn: core.btn };
    if (id) csPick[id] = handle;
    return handle;
  }

  // A MultiSelect field: same trigger button, a portal WITHOUT role=listbox,
  // plain option buttons that toggle, and a 'Clear all' footer while
  // anything is selected.
  function csMulti(c, label, id, options, selected, opts) {
    opts = opts || {};
    var sel = selected ? selected.slice() : [];
    var wrap = el('div', { class: 'cs-field' });
    wrap.appendChild(el('label', { for: id, class: 'cs-label', text: label }));
    var box = el('div', { class: 'cs-pickbox' });
    var btn = el('button', { type: 'button', id: id, class: 'cs-pick', 'aria-haspopup': 'listbox', 'aria-expanded': 'false', 'aria-label': label });
    var txt = el('span', { class: 'cs-pick-text' });
    btn.appendChild(txt);
    btn.appendChild(el('span', { 'aria-hidden': 'true', text: '▾' }));
    box.appendChild(btn);
    wrap.appendChild(box);
    wrap.appendChild(el('p', { class: 'cs-err' }));
    c.parent.appendChild(wrap);
    var pop = null;
    function labelOf(v) {
      for (var i = 0; i < options.length; i++) if (String(options[i].value) === String(v)) return options[i].label;
      return String(v);
    }
    function refresh() {
      if (!sel.length) txt.textContent = opts.allLabel || '';
      else if (sel.length === 1) txt.textContent = labelOf(sel[0]);
      else txt.textContent = sel.length + ' selected';
      txt.classList.toggle('cs-pick-empty', !sel.length);
    }
    var popRecM = null;
    function closePop() {
      if (pop) { pop.remove(); pop = null; }
      if (popRecM) {
        for (var i = csPops.length - 1; i >= 0; i--) if (csPops[i] === popRecM) csPops.splice(i, 1);
        popRecM = null;
      }
      btn.setAttribute('aria-expanded', 'false');
    }
    function renderPop() {
      options.forEach(function (o) {
        var on = sel.indexOf(String(o.value)) >= 0;
        var b = el('button', { type: 'button', role: 'option', class: 'cs-pick-opt' + (on ? ' cs-pick-on' : '') });
        b.appendChild(el('span', { class: 'cs-checkmark' + (on ? ' cs-check-on' : ''), text: on ? '✓' : '' }));
        b.appendChild(el('span', { text: o.label }));
        b.addEventListener('click', function (ev) {
          ev.stopPropagation();
          var i = sel.indexOf(String(o.value));
          if (i >= 0) sel.splice(i, 1); else sel.push(String(o.value));
          refresh();
          if (opts.onChange) opts.onChange(sel.slice());
          c.onChange();
          closePop();
        });
        pop.appendChild(b);
      });
      if (sel.length) {
        var clear = el('button', { type: 'button', class: 'cs-pick-opt', text: 'Clear all' });
        clear.addEventListener('click', function (ev) {
          ev.stopPropagation();
          sel.length = 0;
          refresh();
          renderPop();
          if (opts.onChange) opts.onChange(sel.slice());
          c.onChange();
        });
        pop.appendChild(clear);
      }
    }
    function openPop() {
      if (pop) return;
      pop = el('div', { role: 'listbox', 'data-portal': 'true', class: 'cs-pop' });
      renderPop();
      var r = btn.getBoundingClientRect();
      pop.style.left = r.left + 'px';
      pop.style.top = (r.bottom + 2) + 'px';
      pop.style.minWidth = Math.max(r.width, 160) + 'px';
      document.body.appendChild(pop);
      popRecM = { btn: btn, pop: pop, close: closePop };
      csPops.push(popRecM);
      btn.setAttribute('aria-expanded', 'true');
    }
    btn.addEventListener('click', function (ev) { ev.stopPropagation(); if (pop) closePop(); else openPop(); });
    btn.addEventListener('keydown', function (ev) {
      if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); if (pop) closePop(); else openPop(); }
    });
    refresh();
    var handleM = { get: function () { return sel.slice(); }, set: function (v) { sel = v ? v.slice() : []; refresh(); } };
    if (id) csPick[id] = handleM;
    return handleM;
  }

  // A checkbox: the input is sr-only inside label[for], so toggling happens
  // through the label.
  function csCheck(c, label, id, checked, opts) {
    opts = opts || {};
    var wrap = el('label', { for: id, class: 'cs-check' });
    var box = el('span', { class: 'cs-checkbox' });
    var input = el('input', { id: id, type: 'checkbox', class: 'sr-only' });
    input.checked = !!checked;
    box.appendChild(input);
    box.appendChild(el('span', { 'aria-hidden': 'true', class: 'cs-checkmark', text: '✓' }));
    wrap.appendChild(box);
    wrap.appendChild(el('span', { text: label, class: 'cs-check-label' }));
    if (opts.hint) wrap.appendChild(el('p', { text: opts.hint, class: 'cs-hint' }));
    c.parent.appendChild(wrap);
    input.addEventListener('change', function () {
      if (opts.onChange) opts.onChange(input.checked);
      c.onChange();
    });
    return input;
  }

  // A DurationInput: a number field plus a unit picker (labelled '<label>
  // Unit'). base 'duration' emits '10m'-style values; base 'seconds' emits
  // the plain number (as a number, like the console's seconds fields).
  function csDuration(c, label, id, base, opts) {
    opts = opts || {};
    var wrap = el('div', { class: 'cs-field' });
    wrap.appendChild(el('label', { for: id, class: 'cs-label', text: label }));
    var box = el('div', { class: 'cs-durbox' });
    var num = el('input', { id: id, type: 'text', inputmode: 'numeric', class: 'cs-input' });
    if (opts.value != null) num.value = opts.value;
    num.addEventListener('input', function () { c.onChange(); });
    num.addEventListener('change', function () { c.onChange(); });
    box.appendChild(num);
    var unit = csPicker(c, label + ' Unit', id + '-unit', [
      { value: 's', label: 'seconds' },
      { value: 'm', label: 'minutes' },
      { value: 'h', label: 'hours' },
    ], { value: base === 'seconds' ? 's' : 'm', noLabel: true });
    box.appendChild(unit.box);
    wrap.appendChild(box);
    wrap.appendChild(el('p', { class: 'cs-err' }));
    c.parent.appendChild(wrap);
    function get() {
      var v = (num.value || '').trim();
      if (!v) return '';
      return base === 'seconds' ? parseInt(v, 10) : v + unit.get();
    }
    return { get: get, num: num, box: box };
  }

  // The FormShell: title, sections (fixed and collapsible), Expand All,
  // shown validation (name live, the rest after the first submit attempt,
  // then re-evaluated live), the draft guard, and the sticky action bar.
  // opts: {kind, title, mode, submitLabel, nameField, nameLive, validate,
  //        submitDisabled, onSubmit}
  function csShell(opts) {
    var form = el('form');
    var top = el('div', { class: 'cs-top' });
    top.appendChild(el('h2', { class: 'font-display', text: opts.title }));
    form.appendChild(top);
    var expBtn = null;
    var sections = [];
    var openMap = csStore('kubeadp:form-sections:' + opts.kind) || {};
    var submitAttempted = false;
    var shown = {};
    var firstFixed = true;

    function collapsibleSections() {
      return sections.filter(function (s) { return s.collapsible; });
    }
    function allExpanded() {
      var col = collapsibleSections();
      return col.length > 0 && col.every(function (s) { return !!openMap[s.id]; });
    }
    function syncExpBtn() {
      if (expBtn) expBtn.textContent = allExpanded() ? 'Collapse All' : 'Expand All';
    }

    function addSection(spec) {
      var id = spec.id;
      var collapsible = !!spec.group;
      var section = el('section', { id: id, 'data-collapsible-level': 'section' });
      var headerInner = el('div', { class: 'flex items-center gap-2' });
      headerInner.appendChild(el('span', { 'data-section-title': '', class: 'cs-sec-title', text: spec.title }));
      var badge = el('span', { class: 'cs-badge' });
      badge.hidden = true;
      headerInner.appendChild(badge);
      var headText = el('div', { class: 'cs-sec-head-text' });
      headText.appendChild(headerInner);
      if (spec.desc) headText.appendChild(el('p', { class: 'cs-sec-desc', text: spec.desc }));
      var toggle = null;
      if (collapsible) {
        toggle = el('button', { type: 'button', class: 'cs-sec-toggle', 'aria-controls': id + '-content', 'aria-expanded': openMap[id] ? 'true' : 'false' });
        toggle.appendChild(headText);
        toggle.appendChild(el('span', { 'aria-hidden': 'true', class: 'cs-chev', text: '▾' }));
        section.appendChild(toggle);
      } else {
        var headWrap = el('div', { class: 'cs-sec-head' });
        headWrap.appendChild(headText);
        section.appendChild(headWrap);
        if (firstFixed && openMap[id] == null) openMap[id] = true;
        firstFixed = false;
      }
      var content = el('div', { id: id + '-content', class: 'cs-sec-content' });
      if (collapsible) content.hidden = !openMap[id];
      var descriptor = {
        spec: spec, id: id, collapsible: collapsible, content: content, toggle: toggle, badge: badge,
        apply: function () {
          if (collapsible) {
            var open = !!openMap[id];
            content.hidden = !open;
            toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
          }
        },
        hasError: function () {
          return (spec.errorFields || []).some(function (f) { return !!shown[f]; });
        },
      };
      sections.push(descriptor);
      // Advanced subsection (rendered before the section's own fields).
      if (spec.advanced) {
        var advId = id + '-advanced';
        var advKey = 'kubeadp:form-subsections:' + opts.kind + ':' + advId;
        var advOpen = csStore(advKey);
        var advSection = el('section', { id: advId, 'data-collapsible-level': 'subsection' });
        var advToggle = el('button', { type: 'button', class: 'cs-sec-toggle cs-adv-toggle', 'aria-controls': advId + '-content', 'aria-expanded': advOpen ? 'true' : 'false' });
        var advInner = el('span', { class: 'flex items-center gap-2' });
        advInner.appendChild(el('span', { 'data-section-title': '', class: 'cs-sec-title', text: 'Advanced' }));
        var advBadge = el('span', { class: 'cs-badge' });
        advBadge.hidden = true;
        advInner.appendChild(advBadge);
        advToggle.appendChild(advInner);
        advToggle.appendChild(el('span', { 'aria-hidden': 'true', class: 'cs-chev', text: '▾' }));
        var advContent = el('div', { id: advId + '-content', class: 'cs-sec-content' });
        advContent.hidden = !advOpen;
        advToggle.addEventListener('click', function () {
          var open = !advContent.hidden;
          advContent.hidden = open;
          advToggle.setAttribute('aria-expanded', open ? 'false' : 'true');
          csStoreSave(advKey, !open);
          syncBadges();
        });
        advSection.appendChild(advToggle);
        content.appendChild(advSection);
        descriptor.advBadge = advBadge;
        descriptor.advanced = {
          build: spec.advanced.build,
          count: spec.advanced.count,
          content: advContent,
        };
      }
      section.appendChild(content);
      form.appendChild(section);
      var c = sectionContext(content);
      if (descriptor.advanced) {
        var ac = sectionContext(descriptor.advanced.content);
        spec.advanced.build(ac);
      }
      spec.build(c);
      if (toggle) {
        toggle.addEventListener('click', function () {
          var open = !!openMap[id];
          if (open && descriptor.hasError()) return; // an error keeps the section open
          openMap[id] = !open;
          descriptor.apply();
          csStoreSave('kubeadp:form-sections:' + opts.kind, openMap);
          syncExpBtn();
        });
      }
      descriptor.apply();
      return descriptor;
    }

    function sectionContext(parent) {
      return {
        parent: parent,
        onChange: function () { recompute(); },
      };
    }

    function syncBadges() {
      sections.forEach(function (s) {
        var n = s.spec.count ? s.spec.count() : 0;
        s.badge.textContent = n + ' Set';
        s.badge.hidden = !n;
        if (s.advanced && s.advanced.count) {
          var m = s.advanced.count();
          s.advBadge.textContent = m + ' Set';
          s.advBadge.hidden = !m;
        }
      });
    }

    // Field errors are live: the console shows them as soon as the value is
    // invalid (spec 31 refuses before any submit). submitAttempted only gates
    // the 'Required:' summary line in the action bar.
    function recompute() {
      var errs = opts.validate ? (opts.validate() || {}) : {};
      Object.keys(shown).forEach(function (k) { if (!errs[k]) csSetError(k, ''); });
      shown = errs;
      Object.keys(errs).forEach(function (k) { csSetError(k, errs[k]); });
      sections.forEach(function (s) {
        if (s.collapsible && !openMap[s.id] && s.hasError()) {
          openMap[s.id] = true;
          s.apply();
        }
      });
      syncBadges();
      if (submitBtn && opts.submitDisabled) {
        if (opts.submitDisabled()) submitBtn.setAttribute('disabled', '');
        else submitBtn.removeAttribute('disabled');
      }
    }

    var bar = el('div', { class: 'cs-bar' });
    bar.appendChild(el('div', { role: 'alert', class: 'cs-form-alert' }));
    var cancel = el('button', { type: 'button', text: 'Cancel' });
    var submitBtn = el('button', { type: 'submit', text: opts.submitLabel || 'Create' });
    bar.appendChild(cancel);
    bar.appendChild(submitBtn);
    form.appendChild(bar);
    cancel.addEventListener('click', function () { window.location.href = '/'; });
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var draft = form.querySelector('[data-open-draft]');
      if (draft) {
        bar.querySelector('.cs-form-alert').textContent = 'Finish or cancel the open row before saving.';
        return;
      }
      bar.querySelector('.cs-form-alert').textContent = '';
      submitAttempted = true;
      recompute();
      if (opts.submitDisabled && opts.submitDisabled()) return;
      if (Object.keys(shown).length) {
        var first = document.getElementById(Object.keys(shown)[0]);
        if (first && first.scrollIntoView) first.scrollIntoView({ block: 'center' });
        return;
      }
      opts.onSubmit(form);
    });

    // The Expand All control appears once more than one section can collapse.
    var apiObj = {
      form: form,
      addSection: addSection,
      finalize: function () {
        if (collapsibleSections().length > 1) {
          expBtn = el('button', { type: 'button', class: 'cs-exp', text: allExpanded() ? 'Collapse All' : 'Expand All' });
          expBtn.addEventListener('click', function () {
            var target = !allExpanded();
            sections.forEach(function (s) {
              openMap[s.id] = target;
              s.apply();
            });
            csStoreSave('kubeadp:form-sections:' + opts.kind, openMap);
            syncExpBtn();
          });
          top.appendChild(expBtn);
        }
        recompute();
      },
      recompute: recompute,
    };
    return apiObj;
  }

  // JSON merge-patch diff: the keys the edit forms must send (only what
  // changed; null where a key was removed).
  function csMergePatch(before, after) {
    var beforeObj = before && typeof before === 'object' && !Array.isArray(before);
    var afterObj = after && typeof after === 'object' && !Array.isArray(after);
    if (!beforeObj || !afterObj) return after === undefined ? null : after;
    var out = {};
    var keys = {};
    Object.keys(before).forEach(function (k) { keys[k] = true; });
    Object.keys(after).forEach(function (k) { keys[k] = true; });
    Object.keys(keys).forEach(function (k) {
      var b = before[k];
      var a = after[k];
      if (a === undefined) {
        if (b !== undefined) out[k] = null;
        return;
      }
      if (b === undefined) { out[k] = a; return; }
      var bObj = b && typeof b === 'object' && !Array.isArray(b);
      var aObj = a && typeof a === 'object' && !Array.isArray(a);
      if (!bObj || !aObj) {
        if (JSON.stringify(a) !== JSON.stringify(b)) out[k] = a;
        return;
      }
      var sub = csMergePatch(b, a);
      if (Object.keys(sub).length) out[k] = sub;
    });
    return out;
  }

  // Labeled draft field. The label is associated through the for attribute,
  // like fieldRow and the real console (htmlFor). A wrapping label would leak
  // the control's own text alternative into the label text — for a select
  // that is the selected option's text ('Git Repository'), which makes a
  // sibling 'Repository' label match the type select as well.
  var lfieldSeq = 0;
  function lfield(labelText, f) {
    var id = f.id || ('lf-' + (++lfieldSeq));
    f.id = id;
    var wrap = el('div', { class: 'block' });
    wrap.appendChild(el('label', { for: id, class: 'block text-sm', text: labelText }));
    wrap.appendChild(f);
    return wrap;
  }

  // ListEditor-compatible field (ui/src/components/ListEditor.tsx simple
  // variant): label + input (id, aria-label = placeholder) + add button
  // (aria-label = addLabel) + chips with per-value Remove buttons. Values are
  // committed on Enter, add-click or blur, like the console.
  function listField(body, label, id, placeholder, addLabel, values) {
    var wrap = el('div', { class: 'mb-3' });
    wrap.appendChild(el('label', { text: label, for: id, class: 'block text-sm' }));
    var box = el('div', { class: 'flex items-stretch gap-2' });
    var input = el('input', { id: id, type: 'text', 'aria-label': placeholder, placeholder: placeholder });
    var add = el('button', { type: 'button', 'aria-label': addLabel, text: '+' });
    box.appendChild(input);
    box.appendChild(add);
    wrap.appendChild(box);
    var chips = el('div', { class: 'flex flex-wrap gap-1 mt-1' });
    wrap.appendChild(chips);
    body.appendChild(wrap);
    function render() {
      chips.innerHTML = '';
      values.forEach(function (v) {
        var chip = el('span', { class: 'inline-flex items-center gap-1 px-2 py-1' });
        chip.appendChild(el('span', { text: v }));
        var rm = el('button', { type: 'button', 'aria-label': 'Remove ' + v, text: 'x' });
        rm.addEventListener('click', function () {
          var i = values.indexOf(v);
          if (i >= 0) values.splice(i, 1);
          render();
        });
        chip.appendChild(rm);
        chips.appendChild(chip);
      });
    }
    function doAdd() {
      var t = input.value.trim();
      if (!t) return;
      if (values.indexOf(t) < 0) values.push(t);
      input.value = '';
      render();
    }
    add.addEventListener('click', doAdd);
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); doAdd(); }
    });
    input.addEventListener('blur', doAdd);
    render();
    return { values: values, render: render };
  }

  // ItemEditorTable-compatible row editor: a table of added items with
  // Remove actions, a '+ Add <Item>' button, and a draft region
  // [role=region][data-open-draft] with the labeled fields and a
  // Cancel / 'Add <Item>' footer. One draft at a time, like the console.
  function rowEditor(body, addText, rowTemplate, rowsList) {
    var itemLabel = addText.replace(/^Add /, '');
    var itemKey = itemLabel.toLowerCase();
    var title = itemLabel.charAt(0).toUpperCase() + itemLabel.slice(1);
    var list = el('table', { class: 'w-full mb-2' });
    var thead = el('thead');
    var headRow = el('tr');
    headRow.appendChild(el('th', { text: 'Name' }));
    headRow.appendChild(el('th', { text: 'Actions' }));
    thead.appendChild(headRow);
    list.appendChild(thead);
    var tbody = el('tbody');
    list.appendChild(tbody);
    body.appendChild(list);
    var draft = null;
    function closeDraft() {
      if (draft && draft.parentNode) draft.parentNode.removeChild(draft);
      draft = null;
    }
    function openDraft() {
      if (draft) return;
      draft = el('div', { role: 'region', 'data-open-draft': itemKey, tabindex: '-1', 'aria-label': 'New ' + title });
      draft.appendChild(el('span', { class: 'font-semibold', text: 'New ' + title }));
      var row = rowTemplate();
      draft.appendChild(row);
      draft.appendChild(el('div', { role: 'alert' }));
      var footer = el('div', { class: 'flex gap-2' });
      var cancel = el('button', { type: 'button', text: 'Cancel' });
      var add = el('button', { type: 'button', text: 'Add ' + title });
      cancel.addEventListener('click', closeDraft);
      add.addEventListener('click', function () {
        rowsList.push(row);
        renderRow(row);
        closeDraft();
      });
      footer.appendChild(cancel);
      footer.appendChild(add);
      draft.appendChild(footer);
      body.appendChild(draft);
    }
    function renderRow(row) {
      var nameNode = row.querySelector('[data-f="name"]');
      var tr = el('tr');
      tr.appendChild(el('td', { text: (nameNode && nameNode.value) || title }));
      var actions = el('td');
      var rm = el('button', { type: 'button', text: 'Remove' });
      rm.addEventListener('click', function () {
        tr.remove();
        rowsList.splice(rowsList.indexOf(row), 1);
      });
      actions.appendChild(rm);
      tr.appendChild(actions);
      tbody.appendChild(tr);
    }
    // Programmatic row add for edit-mode prefill. values maps data-f
    // attributes to values; for the context row the type select is set first
    // so its change handler renders the type-specific fields before the
    // remaining values are applied.
    function addRowDirect(values) {
      values = values || {};
      var row = rowTemplate();
      var t = row.querySelector('[data-f="type"]');
      if (t && values.type) {
        t.value = values.type;
        t.dispatchEvent(new Event('change'));
        delete values.type;
      }
      Object.keys(values).forEach(function (k) {
        if (row.__pickers && row.__pickers[k] && values[k]) {
          row.__pickers[k].set(values[k]);
          return;
        }
        var n = row.querySelector('[data-f="' + k + '"]');
        if (n && values[k]) n.value = values[k];
      });
      rowsList.push(row);
      renderRow(row);
    }
    var b = el('button', { type: 'button', text: '+ ' + addText });
    b.addEventListener('click', openDraft);
    body.appendChild(b);
    return { list: list, add: addRowDirect };
  }

  function openDeleteDialog(title, text, onConfirm) {
    var dlg = el('div', { role: 'alertdialog' });
    dlg.appendChild(el('h3', { text: title }));
    dlg.appendChild(el('p', { text: text }));
    var row = el('div', { class: 'flex gap-2' });
    var cancel = el('button', { type: 'button', text: 'Cancel' });
    var confirm = el('button', { type: 'button', text: 'Delete' });
    cancel.addEventListener('click', function () { dlg.remove(); });
    confirm.addEventListener('click', function () { dlg.remove(); onConfirm(); });
    row.appendChild(cancel);
    row.appendChild(confirm);
    dlg.appendChild(row);
    document.body.appendChild(dlg);
  }

  function nsSelect(id) {
    return selectOptions(el('select', { id: id }), [[NS, NS]]);
  }

  function loadProjects() {
    root.innerHTML = '';
    var wrap = el('div', { class: 'p-6' });
    var top = el('div', { class: 'flex items-center gap-4' });
    top.appendChild(el('h2', { text: 'Projects' }));
    top.appendChild(el('a', { href: '/projects/create', text: 'New Project' }));
    wrap.appendChild(top);
    wrap.appendChild(el('p', { text: 'Shared configuration for agents, jobs and sessions.' }));
    var table = el('table', { 'aria-label': 'Projects' });
    var thead = el('thead');
    ['Name', 'State', 'Contexts', 'Agents'].forEach(function (h) { thead.appendChild(el('th', { text: h })); });
    table.appendChild(thead);
    var tbody = el('tbody', { id: 'view-projects' });
    table.appendChild(tbody);
    wrap.appendChild(table);
    root.appendChild(wrap);
    api('/api/v1/namespaces/' + enc(NS) + '/projects').then(function (r) { return r.json(); }).then(function (data) {
      (data.projects || []).forEach(function (p) {
        var tr = el('tr');
        tr.appendChild(el('td', null, [el('a', { href: '/projects/' + enc(NS) + '/' + enc(p.name), text: p.displayName || p.name })]));
        tr.appendChild(el('td', { text: p.valid ? 'Valid' : 'Invalid' }));
        // The Contexts column counts working repositories + contexts +
        // skills, exactly like the console's contextCount.
        var nctx = (p.repos || []).length + (p.contexts || []).length + ((p.spec && p.spec.skills) || []).length;
        tr.appendChild(el('td', { text: String(nctx) }));
        tr.appendChild(el('td', { text: String((p.agents || []).length) }));
        tbody.appendChild(tr);
      });
      if (!(data.projects || []).length) tbody.appendChild(el('tr', null, [el('td', { text: 'No projects found', colspan: '4' })]));
    }).catch(function () {});
  }

  // The console derives a Git context's repository name from the URL when the
  // user leaves the name field empty (last path segment, '.git' stripped).
  function repoNameFromUrl(u) {
    var seg = String(u || '').replace(/\\/+$/, '').split('/').pop() || '';
    seg = seg.replace(/\.git$/, '');
    return /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(seg) ? seg : '';
  }

  function loadProjectForm(ns, name, isEdit) {
    var ctxRows = [];
    var credRows = [];
    var mcpRows = [];
    var skillRows = [];
    var pluginRows = [];
    var roPaths = [];
    var rwPaths = [];
    var grantEnv = [];
    // Row/list editors captured for edit-mode prefill, and the original spec
    // snapshot used to send only the changed keys on save (like the console).
    var editors = { ctx: null, cred: null, mcp: null, skill: null, plugin: null, ro: null, rw: null, env: null };
    var originalSpec = null;
    var originalGen = 1;
    var form = formShell(isEdit ? 'Edit Project' : 'New Project', [
      { title: 'Project', open: true, fields: function (b) {
        fieldRow(b, 'Display Name', 'project-displayName', 'input');
        fieldRow(b, 'Name *', 'name', 'input', { placeholder: 'my-project' });
        b.appendChild(nsSelect('namespace'));
        fieldRow(b, 'Description', 'project-description', 'textarea');
      } },
      { title: 'Contexts', open: false, fields: function (b) {
        // One editor for working repositories AND contexts, like the console:
        // the type option 'Git Repository' is the working repository (spec.repos),
        // 'Git Repository (Read-Only)' a read-only context. Only the fields of
        // the selected type are rendered.
        editors.ctx = rowEditor(b, 'Add Context', function () {
          var row = el('div', { class: 'flex flex-col gap-2 row-item' });
          row.appendChild(lfield('Name', el('input', { type: 'text', 'data-f': 'name', placeholder: 'name' })));
          var type = selectOptions(el('select', { 'data-f': 'type' }), [
            ['repo', 'Git Repository'],
            ['Text', 'Text'],
            ['ConfigMap', 'ConfigMap'],
            ['Git', 'Git Repository (Read-Only)'],
            ['URL', 'URL'],
            ['Skill', 'Skills'],
            ['Runtime', 'Platform Description'],
          ]);
          row.appendChild(lfield('Type', type));
          var group = el('div', { class: 'flex flex-col gap-2' });
          function rebuild() {
            group.innerHTML = '';
            var t = type.value;
            if (t === 'repo') {
              group.appendChild(lfield('Repository', el('input', { type: 'text', 'data-f': 'gitrepo', placeholder: 'https://example.org/org/repo.git' })));
              group.appendChild(lfield('Base Branch', el('input', { type: 'text', 'data-f': 'base', placeholder: 'main' })));
            } else if (t === 'Text') {
              group.appendChild(lfield('Text', el('input', { type: 'text', 'data-f': 'text', placeholder: 'text' })));
              group.appendChild(lfield('Path', el('input', { type: 'text', 'data-f': 'mount', placeholder: 'docs/rules.md' })));
            } else if (t === 'ConfigMap') {
              group.appendChild(lfield('ConfigMap', el('input', { type: 'text', 'data-f': 'cm', placeholder: 'configmap' })));
              group.appendChild(lfield('Path', el('input', { type: 'text', 'data-f': 'mount', placeholder: 'etc/rules.yaml' })));
            } else if (t === 'Git') {
              group.appendChild(lfield('Repository', el('input', { type: 'text', 'data-f': 'gitrepo', placeholder: 'https://example.org/org/repo.git' })));
              group.appendChild(lfield('Branch, Tag or Commit', el('input', { type: 'text', 'data-f': 'gitref', placeholder: 'main' })));
              group.appendChild(lfield('Path', el('input', { type: 'text', 'data-f': 'mount', placeholder: 'path/in/worktree' })));
            } else if (t === 'URL') {
              group.appendChild(lfield('URL', el('input', { type: 'text', 'data-f': 'url', placeholder: 'https://example.org/doc' })));
              group.appendChild(lfield('Path', el('input', { type: 'text', 'data-f': 'mount', placeholder: 'path/in/worktree' })));
            } else if (t === 'Skill') {
              group.appendChild(lfield('Repository', el('input', { type: 'text', 'data-f': 'skrepo', placeholder: 'https://example.org/org/skills.git' })));
            }
          }
          type.addEventListener('change', rebuild);
          rebuild();
          row.appendChild(group);
          return row;
        }, ctxRows);
      } },
      { title: 'Credentials', open: false, fields: function (b) {
        editors.cred = rowEditor(b, 'Add Credential', function () {
          var row = el('div', { class: 'flex flex-col gap-2 row-item' });
          row.appendChild(lfield('Name', el('input', { type: 'text', 'data-f': 'name', placeholder: 'name' })));
          row.appendChild(lfield('Secret', el('input', { type: 'text', 'data-f': 'secret', placeholder: 'secret' })));
          row.appendChild(lfield('Available As', selectOptions(el('select', { 'data-f': 'target' }), [
            ['env', 'Environment variable'],
            ['file', 'File'],
            ['allEnv', 'All keys as environment variables'],
          ])));
          return row;
        }, credRows);
      } },
      { title: 'MCP Servers', open: false, fields: function (b) {
        editors.mcp = rowEditor(b, 'Add MCP Server', function () {
          var row = el('div', { class: 'flex flex-col gap-2 row-item' });
          row.appendChild(lfield('Name', el('input', { type: 'text', 'data-f': 'name', placeholder: 'filesystem' })));
          row.appendChild(lfield('Package', el('input', { type: 'text', 'data-f': 'pkg', placeholder: '@example/server' })));
          return row;
        }, mcpRows);
      } },
      { title: 'Skills', open: false, fields: function (b) {
        editors.skill = rowEditor(b, 'Add Skill', function () {
          var row = el('div', { class: 'flex flex-col gap-2 row-item' });
          row.appendChild(lfield('Name', el('input', { type: 'text', 'data-f': 'name', placeholder: 'team-skills' })));
          row.appendChild(lfield('Repository', el('input', { type: 'text', 'data-f': 'repo', placeholder: 'https://example.org/org/skills.git' })));
          return row;
        }, skillRows);
      } },
      { title: 'Plugins', open: false, fields: function (b) {
        editors.plugin = rowEditor(b, 'Add Plugin', function () {
          var row = el('div', { class: 'flex flex-col gap-2 row-item' });
          row.appendChild(lfield('Package', el('input', { type: 'text', 'data-f': 'name', placeholder: '@example/plugin' })));
          row.appendChild(lfield('Scope', selectOptions(el('select', { 'data-f': 'target' }), [
            ['server', 'Jobs and sessions'],
            ['tui', 'Session terminal'],
          ])));
          return row;
        }, pluginRows);
      } },
      { title: 'Hindsight Memory', open: false, fields: function (b) {
        // The console renders these as tri-state selects (Default/On/Off).
        selectOptions(fieldRow(b, 'Memory', 'hindsight-enabled', 'select'),
          [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
        fieldRow(b, 'Memory Bank', 'hindsight-bank', 'input');
        fieldRow(b, 'Tag', 'hindsight-tag', 'input');
        selectOptions(fieldRow(b, 'Automatic Recall', 'hindsight-autoRecall', 'select'),
          [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
        selectOptions(fieldRow(b, 'Automatic Retention', 'hindsight-autoRetain', 'select'),
          [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
        selectOptions(fieldRow(b, 'Save After Each Turn', 'hindsight-turnSync', 'select'),
          [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
      } },
      { title: 'Sandbox', open: false, fields: function (b) {
        editors.ro = listField(b, 'Read-Only Paths', 'project-grants-ro', '/opt/tools', 'Add Read-Only Path', roPaths);
        editors.rw = listField(b, 'Read-Write Paths', 'project-grants-rw', '/workspace/cache', 'Add Read-Write Path', rwPaths);
        editors.env = listField(b, 'Inherited Environment Variables', 'project-grants-env', 'GOPROXY', 'Add Variable', grantEnv);
      } },
    ], function () {
      var ns = fv('namespace') || NS;
      var body = {
        name: fv('name'),
        displayName: fv('project-displayName'),
        description: fv('project-description'),
      };
      var spec = {};
      spec.displayName = body.displayName;
      spec.description = body.description;
      var rowVals = function (row) {
        var g = {};
        row.querySelectorAll('[data-f]').forEach(function (i) { g[i.getAttribute('data-f')] = (i.value || '').trim(); });
        return g;
      };
      // The Contexts list serves BOTH the working repositories (type 'repo' →
      // spec.repos) and the typed contexts, exactly like the real console's
      // ContextsEditor.
      var ctxGroups = ctxRows
        .map(rowVals)
        .filter(function (g) { return g.type; });
      spec.repos = ctxGroups
        .filter(function (g) { return g.type === 'repo'; })
        .map(function (g) {
          var r = { name: g.name || repoNameFromUrl(g.gitrepo) || 'default', git: { repository: g.gitrepo } };
          if (g.base) r.baseBranch = g.base;
          return r;
        });
      spec.contexts = ctxGroups
        .filter(function (g) { return g.type !== 'repo'; })
        .map(function (g) {
          var c = { name: g.name, type: g.type };
          if (g.type === 'Text') c.text = g.text;
          if (g.type === 'ConfigMap') c.configMap = { name: g.cm };
          if (g.type === 'Git') {
            c.git = { repository: g.gitrepo };
            if (g.gitref) c.git.ref = g.gitref;
          }
          if (g.type === 'URL') c.url = { source: g.url };
          if (g.type === 'Skill') c.skill = { repository: g.skrepo };
          if (g.type === 'Runtime') c.runtime = {};
          // The console renders a Path field for Text, ConfigMap, Git and URL
          // (not Skill / Repository / Runtime).
          if (g.mount && (g.type === 'Text' || g.type === 'ConfigMap' || g.type === 'Git' || g.type === 'URL')) {
            c.mountPath = g.mount;
          }
          return c;
        });
      spec.credentials = credRows
        .map(function (row) {
          var g = {};
          row.querySelectorAll('[data-f]').forEach(function (i) { g[i.getAttribute('data-f')] = (i.value || '').trim(); });
          return g;
        })
        .filter(function (g) { return g.secret; })
        .map(function (g) {
          var c = { name: g.name || g.secret, secretRef: { name: g.secret } };
          if (g.target === 'env') {
            c.secretRef.key = 'key';
            c.env = 'ENV_' + c.name.toUpperCase();
          } else if (g.target === 'file') {
            c.mountPath = '/etc/credentials/' + c.name;
          }
          return c;
        });
      spec.mcpServers = mcpRows
        .map(function (row) {
          var g = {};
          row.querySelectorAll('[data-f]').forEach(function (i) { g[i.getAttribute('data-f')] = (i.value || '').trim(); });
          return g;
        })
        .filter(function (g) { return g.pkg; })
        .map(function (g) {
          return { name: g.name || g.pkg, package: g.pkg };
        });
      spec.skills = skillRows
        .map(function (row) {
          var g = {};
          row.querySelectorAll('[data-f]').forEach(function (i) { g[i.getAttribute('data-f')] = (i.value || '').trim(); });
          return g;
        })
        .filter(function (g) { return g.repo; })
        .map(function (g) { return { name: g.name || g.repo, git: { repository: g.repo } }; });
      spec.plugins = pluginRows
        .map(function (row) {
          var g = {};
          row.querySelectorAll('[data-f]').forEach(function (i) { g[i.getAttribute('data-f')] = (i.value || '').trim(); });
          return g;
        })
        .filter(function (g) { return g.name; })
        .map(function (g) { return { name: g.name, target: g.target || 'server' }; });
      var hs = fv('hindsight-enabled');
      if (hs) {
        var hi = { enabled: hs === 'true' };
        if (fv('hindsight-bank')) hi.bank = fv('hindsight-bank');
        if (fv('hindsight-tag')) hi.tag = fv('hindsight-tag');
        var hr = fv('hindsight-autoRecall');
        if (hr) hi.autoRecall = hr === 'true';
        var hrn = fv('hindsight-autoRetain');
        if (hrn) hi.autoRetain = hrn === 'true';
        var hts = fv('hindsight-turnSync');
        if (hts) hi.turnSync = hts === 'true';
        spec.hindsight = hi;
      }
      var grants = {};
      var ro = roPaths.slice();
      var rw = rwPaths.slice();
      var env = grantEnv.slice();
      if (ro.length) grants.roPaths = ro;
      if (rw.length) grants.rwPaths = rw;
      if (env.length) grants.env = env;
      if (ro.length || rw.length || env.length) spec.grants = grants;
      body.spec = spec;
      // Like the console: an edit PATCH carries {generation, spec} where spec
      // holds only the top-level keys that changed.
      var payload = body;
      if (isEdit && name && originalSpec) {
        var changed = {};
        Object.keys(originalSpec).concat(Object.keys(spec))
          .filter(function (k, i, arr) { return arr.indexOf(k) === i; })
          .forEach(function (k) {
            if (JSON.stringify(spec[k]) !== JSON.stringify(originalSpec[k])) changed[k] = spec[k];
          });
        payload = { generation: originalGen, spec: changed };
      }
      var send = (isEdit && name)
        ? apiSend('/api/v1/namespaces/' + enc(ns) + '/projects/' + enc(name), 'PATCH', payload)
        : apiSend('/api/v1/namespaces/' + enc(ns) + '/projects', 'POST', body);
      send.then(function (r) {
        if (r.ok) {
          toast((isEdit ? 'Project "' + body.name + '" updated' : 'Project "' + body.name + '" created successfully'));
          nav('/projects/' + enc(ns) + '/' + enc(body.name));
        } else {
          r.json().then(function (j) {
            toast((isEdit ? 'Failed to update project: ' : 'Failed to create project: ') + (j.message || j.error || 'error'));
          }).catch(function () {});
        }
      }).catch(function () {});
    }, isEdit ? 'Save Changes' : 'Create');
    root.innerHTML = '';
    root.appendChild(form);
    if (isEdit && name) {
      api('/api/v1/namespaces/' + enc(ns) + '/projects/' + enc(name)).then(function (r) { return r.json(); }).then(function (p) {
        var i = document.getElementById('name');
        if (i) { i.value = p.name; i.disabled = true; }
        var d = document.getElementById('project-displayName');
        if (d) d.value = p.displayName || '';
        var de = document.getElementById('project-description');
        if (de) de.value = p.description || '';
        // Prefill every row editor and list field from the stored spec so an
        // edit keeps what the form did not touch (like the console).
        var sp = p.spec || {};
        originalSpec = JSON.parse(JSON.stringify(sp));
        originalGen = p.generation || 1;
        (sp.repos || []).forEach(function (rp) {
          if (editors.ctx) editors.ctx.add({ type: 'repo', name: rp.name, gitrepo: rp.git && rp.git.repository, base: rp.baseBranch });
        });
        (sp.contexts || []).forEach(function (c) {
          if (!editors.ctx) return;
          var v = { type: c.type, name: c.name };
          if (c.text) v.text = c.text;
          if (c.mountPath) v.mount = c.mountPath;
          if (c.configMap && c.configMap.name) v.cm = c.configMap.name;
          if (c.git) {
            v.gitrepo = c.git.repository;
            if (c.git.ref) v.gitref = c.git.ref;
          }
          if (c.url && c.url.source) v.url = c.url.source;
          if (c.skill && c.skill.repository) v.skrepo = c.skill.repository;
          editors.ctx.add(v);
        });
        (sp.credentials || []).forEach(function (c) {
          if (!editors.cred) return;
          var target = c.env ? 'env' : (c.mountPath ? 'file' : 'allEnv');
          editors.cred.add({ name: c.name, secret: c.secretRef && c.secretRef.name, target: target });
        });
        (sp.mcpServers || []).forEach(function (c) {
          if (editors.mcp) editors.mcp.add({ name: c.name, pkg: c.package });
        });
        (sp.skills || []).forEach(function (c) {
          if (editors.skill) editors.skill.add({ name: c.name, repo: c.git && c.git.repository });
        });
        (sp.plugins || []).forEach(function (c) {
          if (editors.plugin) editors.plugin.add({ name: c.name, target: c.target || 'server' });
        });
        var h = sp.hindsight;
        if (h) {
          var he = document.getElementById('hindsight-enabled');
          if (he) he.value = h.enabled ? 'true' : 'false';
          var hb = document.getElementById('hindsight-bank');
          if (hb && h.bank) hb.value = h.bank;
          var ht = document.getElementById('hindsight-tag');
          if (ht && h.tag) ht.value = h.tag;
          var hr = document.getElementById('hindsight-autoRecall');
          if (hr && h.autoRecall !== undefined) hr.value = h.autoRecall ? 'true' : 'false';
          var hrn = document.getElementById('hindsight-autoRetain');
          if (hrn && h.autoRetain !== undefined) hrn.value = h.autoRetain ? 'true' : 'false';
          var hs = document.getElementById('hindsight-turnSync');
          if (hs && h.turnSync !== undefined) hs.value = h.turnSync ? 'true' : 'false';
        }
        (sp.grants && sp.grants.roPaths || []).forEach(function (v) { roPaths.push(v); });
        (sp.grants && sp.grants.rwPaths || []).forEach(function (v) { rwPaths.push(v); });
        (sp.grants && sp.grants.env || []).forEach(function (v) { grantEnv.push(v); });
        if (editors.ro) editors.ro.render();
        if (editors.rw) editors.rw.render();
        if (editors.env) editors.env.render();
      }).catch(function () {});
    }
  }

  function loadProjectDetail(ns, name) {
    root.innerHTML = '';
    var wrap = el('div', { class: 'p-6' });
    root.appendChild(wrap);
    api('/api/v1/namespaces/' + enc(ns) + '/projects/' + enc(name)).then(function (r) { return r.json(); }).then(function (p) {
      var row = el('div', { class: 'flex items-center gap-4' });
      var bc = el('nav', { 'aria-label': 'Breadcrumb' });
      var bcOl = el('ol');
      bcOl.appendChild(el('li', null, [el('a', { href: '/projects', text: 'Projects' })]));
      bcOl.appendChild(el('li', { text: p.displayName || p.name }));
      bc.appendChild(bcOl);
      row.appendChild(bc);
      // The real console renders the header as an h2 with the DisplayName
      // (the display name when set and different, else the name); the spec
      // additionally expects an h1 naming the project, so both are rendered
      // (the h1 visually hidden, like the console's own sr-only labels).
      var disp = (p.displayName && p.displayName !== p.name) ? p.displayName : p.name;
      row.appendChild(el('h1', { text: p.name, class: 'sr-only' }));
      row.appendChild(el('h2', { text: disp, class: 'font-display text-xl font-bold break-words' }));
      row.appendChild(el('button', { type: 'button', text: 'Raw', title: 'Raw' }));
      row.appendChild(el('a', { href: '/projects/' + enc(ns) + '/' + enc(name) + '/edit', text: 'Edit' }));
      var del = el('button', { type: 'button', text: 'Delete', title: 'Delete' });
      del.addEventListener('click', function () {
        openDeleteDialog('Delete Project', 'This removes the project "' + name + '" in "' + ns + '" and its shared configuration (contexts, credentials). Agents that still reference it cannot be updated until they switch to another project.', function () {
          fetch('/api/v1/namespaces/' + enc(ns) + '/projects/' + enc(name), { method: 'DELETE', headers: hdr() }).then(function (r) {
            if (r.ok) {
              toast('Project "' + name + '" deleted');
              nav('/projects');
            } else {
              r.json().then(function (j) {
                toast('Failed to delete project: ' + (j.message || j.error || 'error'));
              }).catch(function () {
                toast('Failed to delete project: ' + r.status);
              });
            }
          }).catch(function () {});
        });
      });
      row.appendChild(del);
      wrap.appendChild(row);
      wrap.appendChild(sectionBlock('Description', [el('p', { text: p.description || '' })]));
      var ctxCard = el('div', { class: 'rounded-xl border p-4 mt-4' });
      ctxCard.appendChild(el('h3', { text: 'Contexts' }));
      var ctxList = el('ul', { 'aria-label': 'Contexts list' });
      (p.contexts || []).forEach(function (c) {
        var line = el('li', { class: 'flex items-center gap-2 py-1' });
        line.appendChild(el('span', { text: c.name || '' }));
        line.appendChild(el('span', { text: c.type || '', class: 'text-sm text-stone-500' }));
        var src = (c.git && c.git.repository) || (c.url && c.url.source) || (c.skill && c.skill.repository) || (c.configMap && c.configMap.name) || '';
        if (src) {
          var shown = el('span', { text: 'Address: ' + src, class: 'text-sm text-stone-500' });
          shown.style.display = 'none';
          var expb = el('button', { type: 'button', text: 'Expand', 'aria-label': 'Expand row' });
          expb.addEventListener('click', function () {
            var open = shown.style.display !== 'none';
            shown.style.display = open ? 'none' : '';
            expb.setAttribute('aria-label', open ? 'Expand row' : 'Collapse row');
          });
          line.appendChild(expb);
          line.appendChild(shown);
        }
        ctxList.appendChild(line);
      });
      if (!(p.contexts || []).length) ctxList.appendChild(el('li', { text: 'None configured' }));
      ctxCard.appendChild(ctxList);
      wrap.appendChild(ctxCard);
      var creds = (p.spec && p.spec.credentials) || [];
      wrap.appendChild(sectionBlock('Credentials', [el('p', { text: creds.length ? creds.map(function (c) { return c.name; }).join(', ') : 'None configured' })]));
      var hi = p.spec && p.spec.hindsight;
      wrap.appendChild(sectionBlock('Hindsight Memory', [el('p', { text: hi && hi.enabled ? 'Bank: ' + (hi.bank || '-') + ', Tag: ' + (hi.tag || '-') : 'Not configured' })]));
      wrap.appendChild(sectionBlock('Agents', [el('p', { text: (p.agents || []).length ? p.agents.join(', ') : 'No agents attached' })]));
    }).catch(function () {
      wrap.appendChild(el('h3', { text: 'Project Not Found' }));
      wrap.appendChild(el('p', { text: 'The project "' + name + '" in namespace "' + ns + '" does not exist.' }));
    });
  }

  // ---- templates --------------------------------------------------------
  function loadTemplates() {
    root.innerHTML = '';
    var top = el('div', { class: 'flex items-center justify-between mb-4' });
    top.appendChild(el('h2', { text: 'Templates' }));
    top.appendChild(el('a', { href: '/templates/create', text: 'New Template' }));
    root.appendChild(top);
    var tb = el('table', { 'aria-label': 'Templates', class: 'w-full text-sm' });
    tb.appendChild(el('thead', null, [el('tr', null, [
      el('th', { text: 'Name', class: 'text-left p-2' }), el('th', { text: 'Engine', class: 'text-left p-2' }), el('th', { text: 'Used By', class: 'text-left p-2' }), el('th', { text: 'Agents', class: 'text-left p-2' }),
    ])]));
    var tbody = el('tbody', { id: 'view-templates' });
    tb.appendChild(tbody);
    root.appendChild(tb);
    api('/api/v1/namespaces/' + enc(NS) + '/agenttemplates').then(function (r) { return r.json(); }).then(function (d) {
      var items = d.templates || [];
      if (!items.length) { tbody.appendChild(el('tr', null, [el('td', { colspan: 4, text: 'No templates found', class: 'p-2' })])); return; }
      items.forEach(function (t) {
        var tr = el('tr', { class: 'border-t' });
        var nameTd = el('td', { class: 'p-2' });
        nameTd.appendChild(el('a', { href: '/templates/' + enc(t.namespace) + '/' + enc(t.name), text: t.displayName || t.name }));
        tr.appendChild(nameTd);
        tr.appendChild(el('td', { text: engineDisplayName(t.engine), class: 'p-2' }));
        tr.appendChild(el('td', { text: templateScopeText(t), class: 'p-2' }));
        tr.appendChild(el('td', { text: String(t.agentCount || 0), class: 'p-2' }));
        tbody.appendChild(tr);
      });
    }).catch(function () {});
  }

  function loadTemplateForm(ns, name, isEdit) {
    var rows = { env: [] };
    var durOut = {};
    var sections = [
      {
        title: 'Name and availability', open: true,
        build: function (body) {
          fieldRow(body, 'Name *', 'name', 'input', { placeholder: 'web-base' });
          fieldRow(body, 'Namespace', 'namespace', 'select', null);
          selectOptions(document.getElementById('namespace'), [[NS, NS]]);
          var scope = fieldRow(body, 'Available To', 'template-scope', 'select', null);
          selectOptions(document.getElementById('template-scope'), [['namespace', 'All Agents of the Namespace']]);
        },
      },
      {
        title: 'Engine and hosted workloads',
        build: function (body) {
          var e = fieldRow(body, 'Engine', 'engine', 'select', null);
          selectOptions(document.getElementById('engine'), [['opencode', 'OpenCode'], ['claude-code', 'Claude Code'], ['antigravity', 'Antigravity']]);
          fieldRow(body, 'Jobs', 'template-hosts-jobs', 'checkbox');
          fieldRow(body, 'Sessions', 'template-hosts-sessions', 'checkbox');
        },
      },
      {
        title: 'Parallel jobs, limits and retention',
        build: function (body) { fieldRow(body, 'Maximum Concurrent Jobs', 'maxConcurrentJobs', 'input', { type: 'number' }); },
      },
      {
        title: 'Image, workspace directory and update delay',
        build: function (body) {
          fieldRow(body, 'Image', 'kubeadpImage', 'input', { placeholder: 'ghcr.io/cjblackout/kubeadp-agent:2026.12' });
          fieldRow(body, 'Workspace Directory', 'workspaceDir', 'input', { placeholder: '/workspace' });
          durationField(body, 'Update Delay', 'updatePolicy-maxWait', 'duration', durOut);
        },
      },
      {
        title: 'Storage',
        build: function (body) {
          fieldRow(body, 'Size', 'storage-sessions-size', 'input', { placeholder: '1Gi' });
          var sp = fieldRow(body, 'Deletion Policy', 'storage-sessions-deletion-policy', 'select', null);
          selectOptions(document.getElementById('storage-sessions-deletion-policy'), [['Delete', 'Delete'], ['Retain', 'Retain']]);
          fieldRow(body, 'Size', 'storage-workspace-size', 'input', { placeholder: '10Gi' });
          var wc = fieldRow(body, 'Storage Class', 'storage-workspace-class', 'select', null);
          selectOptions(document.getElementById('storage-workspace-class'), [['', 'Default']]);
          var wp = fieldRow(body, 'Deletion Policy', 'storage-workspace-deletion-policy', 'select', null);
          selectOptions(document.getElementById('storage-workspace-deletion-policy'), [['Delete', 'Delete'], ['Retain', 'Retain']]);
        },
      },
    ];
    formShell(isEdit ? 'Edit Template' : 'New Template', sections, function () {
      var g = function (id) { var e = document.getElementById(id); return e ? e.value : ''; };
      var hosts = [];
      if (document.getElementById('template-hosts-jobs') && document.getElementById('template-hosts-jobs').checked) hosts.push('jobs');
      if (document.getElementById('template-hosts-sessions') && document.getElementById('template-hosts-sessions').checked) hosts.push('sessions');
      var spec = {
        displayName: g('name') ? (g('name') === name ? g('name') : g('name')) : '',
        engine: g('engine') || undefined,
        hosts: hosts,
      };
      if (g('maxConcurrentJobs')) spec.maxConcurrentJobs = parseInt(g('maxConcurrentJobs'), 10);
      if (g('workspaceDir')) spec.workspaceDir = g('workspaceDir');
      if (g('kubeadpImage')) spec.kubeadpImage = g('kubeadpImage');
      if (durOut['updatePolicy-maxWait']) spec.updatePolicy = { maxWait: durOut['updatePolicy-maxWait'] };
      var pers = {};
      var ses = {};
      if (g('storage-sessions-size')) ses.size = g('storage-sessions-size');
      if (g('storage-sessions-deletion-policy')) ses.deletionPolicy = g('storage-sessions-deletion-policy');
      if (Object.keys(ses).length) pers.sessions = ses;
      var wok = {};
      if (g('storage-workspace-size')) wok.size = g('storage-workspace-size');
      if (g('storage-workspace-class')) wok.storageClassName = g('storage-workspace-class');
      if (g('storage-workspace-deletion-policy')) wok.deletionPolicy = g('storage-workspace-deletion-policy');
      if (Object.keys(wok).length) pers.workspace = wok;
      if (Object.keys(pers).length) spec.persistence = pers;
      var body2 = { name: name || g('name'), spec: spec };
      if (isEdit) {
        apiSend('/api/v1/namespaces/' + enc(ns) + '/agenttemplates/' + enc(name), 'PATCH', body2).then(function (r) {
          if (r.ok) { toast('Template "' + name + '" updated'); location.href = '/templates/' + enc(ns) + '/' + enc(name); }
        }).catch(function (e) { toast('Failed to update template: ' + e); });
      } else {
        apiSend('/api/v1/namespaces/' + enc(g('namespace')) + '/agenttemplates', 'POST', body2).then(function (r) {
          if (r.ok) { toast('Template "' + g('name') + '" created successfully'); location.href = '/templates/' + enc(g('namespace')) + '/' + enc(g('name')); }
        }).catch(function (e) { toast('Failed to create template: ' + e); });
      }
    }, isEdit ? 'Save Changes' : 'Create');
  }

  // The console namespace scope (kubeadp_namespace cookie): a scoped console
  // renders no namespace field and uses the current one.
  function scopedNs() {
    try {
      var m = document.cookie.match(/(?:^|; )kubeadp_namespace=([^;]+)/);
      if (m) return decodeURIComponent(m[1]);
    } catch (e) {}
    return NS;
  }

  // True when the console is pinned to one namespace (the kubeadp_namespace
  // cookie). The console then omits the Namespace field from its forms; in
  // all-namespaces mode it renders a (create) Namespace picker that is the
  // first control of the identity section.
  function hasNsCookie() {
    try { return !!document.cookie.match(/(?:^|; )kubeadp_namespace=([^;]+)/); } catch (e) { return false; }
  }

  // Pass-mode template form: the full console surface (FormShell sections,
  // pickers, validation, merge-patch edits).
  function loadTemplateFormPass(ns, name, isEdit) {
    root.innerHTML = '';
    var shell = null;
    var nameInp = null, scopePick = null, teamPick = null, projectInp = null;
    var engPick = null, jobsChk = null, sesChk = null;
    var maxRuntime = null, windowDur = null, maxWaitDur = null;
    var memPick = null, cfgTa = null, cfgSource = null;
    var credRows = [], pluginRows = [], portRows = [];
    var credEditor = null, pluginEditor = null, portEditor = null;
    var original = null, originalGen = 1;

    var effPick = null;
    var enfPick = null;
    var storagePols = { sessions: null, workspace: null };
    var storageCls = { sessions: null, workspace: null };

    function rowVal(row, f) {
      var e = row.querySelector('[data-f="' + f + '"]');
      return e ? e.value.trim() : '';
    }

    function buildSpec() {
      var hosts = [];
      if (jobsChk && jobsChk.checked) hosts.push('jobs');
      if (sesChk && sesChk.checked) hosts.push('sessions');
      var spec = {};
      var eng = engPick ? engPick.get() : '';
      if (eng) spec.engine = eng;
      var scope = scopePick ? scopePick.get() : 'namespace';
      if (scope === 'team' && teamPick && teamPick.get()) spec.teamRef = { name: teamPick.get() };
      if (scope === 'project' && projectInp && projectInp.value.trim()) spec.projectRef = { name: projectInp.value.trim() };
      if (hosts.length) spec.hosts = hosts;
      if (hosts.indexOf('jobs') >= 0) {
        var m = parseInt(fv('maxConcurrentJobs'), 10);
        if (!isNaN(m)) spec.maxConcurrentJobs = m;
        var worker = {};
        var eff = effPick ? effPick.get() : '';
        if (eff) worker.defaultEffort = eff;
        var mr = maxRuntime ? maxRuntime.get() : '';
        if (mr) worker.maxRuntime = mr;
        var gc = parseInt(fv('worker-gcMaxAgeDays'), 10);
        if (!isNaN(gc)) worker.gcMaxAgeDays = gc;
        var hOn = memPick ? memPick.get() === 'on' : false;
        var hTag = fv('worker-hindsight-tag');
        if (hOn || hTag) worker.hindsight = { enabled: hOn, tag: hTag || undefined };
        if (Object.keys(worker).length) spec.worker = worker;
      }
      if (hosts.indexOf('sessions') >= 0) {
        var sessions = {};
        var p1 = parseInt(fv('sessions-preview-portStart'), 10);
        var p2 = parseInt(fv('sessions-preview-portEnd'), 10);
        if (!isNaN(p1) && !isNaN(p2)) sessions.preview = { portStart: p1, portEnd: p2 };
        if (Object.keys(sessions).length) spec.sessions = sessions;
      }
      var qm = parseInt(fv('quota-maxJobStarts'), 10);
      var qw = windowDur ? windowDur.get() : '';
      if (!isNaN(qm) || qw !== '') {
        spec.quota = {};
        if (!isNaN(qm)) spec.quota.maxJobStarts = qm;
        if (qw !== '') spec.quota.windowSeconds = qw;
      }
      var ct = parseInt(fv('compaction-thresholdTokens'), 10);
      if (!isNaN(ct)) spec.compaction = { thresholdTokens: ct };
      if (credRows.length) {
        spec.credentials = credRows.map(function (r) { return credToSpec(credRead(r)); });
      }
      if (pluginRows.length) {
        spec.plugins = pluginRows.map(function (r) {
          return { name: rowVal(r, 'name'), target: rowVal(r, 'target') || 'server' };
        });
      }
      if (cfgSource && cfgSource.get() === 'inline' && cfgTa && cfgTa.value.trim()) {
        try { spec.config = JSON.parse(cfgTa.value); } catch (e) {}
      }
      var img = fv('kubeadpImage');
      if (img) spec.kubeadpImage = img;
      var wd = fv('workspaceDir');
      if (wd) spec.workspaceDir = wd;
      var uw = maxWaitDur ? maxWaitDur.get() : '';
      if (uw) spec.updatePolicy = { maxWait: uw };
      var pers = {};
      [['sessions', 'storage-sessions'], ['workspace', 'storage-workspace']].forEach(function (pr) {
        var size = fv(pr[1] + '-size');
        if (!size) return;
        var polv = storagePols[pr[0]] ? storagePols[pr[0]].get() : '';
        var vol = { size: size, deletionPolicy: polv || (isEdit ? undefined : 'Delete') };
        var clsv = storageCls[pr[0]] ? storageCls[pr[0]].get() : '';
        if (clsv && clsv !== 'cluster') vol.storageClassName = clsv;
        pers[pr[0]] = vol;
      });
      if (Object.keys(pers).length) spec.persistence = pers;
      if (portRows.length) {
        spec.extraPorts = portRows.map(portRead);
      }
      return spec;
    }

    function credToSpec(v) {
      var o = { name: v.name, secretRef: { name: v.secret } };
      if (v.target === 'env' || (v.target === 'file' && v.key)) o.key = v.key;
      if (v.target === 'env') o.env = v.env;
      if (v.target === 'file') { o.mountPath = v.mountPath; if (v.fileMode) o.fileMode = v.fileMode; }
      return o;
    }

    function settingsErrors() {
      var errs = {};
      var wd = fv('workspaceDir');
      if (wd && wd.charAt(0) !== '/') errs['workspaceDir'] = 'An absolute path is required.';
      var qm = fv('quota-maxJobStarts');
      var qw = windowDur ? windowDur.get() : '';
      if (!!qm !== (qw !== '')) errs['quota-maxJobStarts'] = 'Job Start Limit and Time Window must be set together.';
      var p1 = fv('sessions-preview-portStart');
      var p2 = fv('sessions-preview-portEnd');
      if (!!p1 !== !!p2) errs['sessions-preview-portStart'] = 'First and last port must be set together.';
      else if (p1 && p2 && parseInt(p1, 10) > parseInt(p2, 10)) errs['sessions-preview-portStart'] = 'The last port must not be lower than the first.';
      var cfg = cfgTa ? cfgTa.value.trim() : '';
      if (cfg) {
        try {
          var o = JSON.parse(cfg);
          if (typeof o !== 'object' || o === null || Array.isArray(o)) errs['agent-config-json'] = 'Configuration must be a JSON object.';
        } catch (e) {
          errs['agent-config-json'] = 'Configuration must be valid JSON.';
        }
      }
      return errs;
    }

    function validate() {
      var errs = settingsErrors();
      if (!isEdit) {
        var nm = nameInp.value.trim();
        if (!nm) errs['name'] = 'Name is required.';
        else if (!DNS_NAME_RE.test(nm)) errs['name'] = 'Lowercase letters, digits and hyphens only.';
      }
      if (scopePick && scopePick.get() === 'team' && (!teamPick || !teamPick.get())) {
        errs['template-team'] = 'Select the team the template is for.';
      }
      return errs;
    }

    function nameLive() {
      if (isEdit || !nameInp) return undefined;
      var nm = nameInp.value.trim();
      if (nm && !DNS_NAME_RE.test(nm)) return 'Lowercase letters, digits and hyphens only.';
      return undefined;
    }

    function submit(form) {
      var built = buildSpec();
      if (isEdit) {
        apiSend('/api/v1/namespaces/' + enc(ns) + '/agenttemplates/' + enc(name), 'PATCH', {
          generation: originalGen,
          spec: csMergePatch(original || {}, built),
        }).then(function (r) {
          if (r.ok) { toast('Template "' + name + '" updated'); nav('/templates/' + enc(ns) + '/' + enc(name)); }
          else r.text().then(function (tx) { toast('Failed to update template: ' + (tx || r.status)); });
        }).catch(function (e) { toast('Failed to update template: ' + e); });
      } else {
        var nm = nameInp.value.trim();
        apiSend('/api/v1/namespaces/' + enc(scopedNs()) + '/agenttemplates', 'POST', { name: nm, spec: built }).then(function (r) {
          if (r.ok) { toast('Template "' + nm + '" created'); nav('/templates/' + enc(scopedNs()) + '/' + enc(nm)); }
          else r.text().then(function (tx) { toast('Failed to create template: ' + (tx || r.status)); });
        }).catch(function (e) { toast('Failed to create template: ' + e); });
      }
    }

    function sectionCount(ids) {
      return function () {
        var n = 0;
        ids.forEach(function (i) {
          var h = csPick[i];
          if (h) { if (String(h.get() != null ? h.get() : '') !== '') n++; }
          else if (fv(i)) n++;
        });
        return n;
      };
    }

    var secretOpts = [];
    api('/api/v1/namespaces/' + enc(ns) + '/secrets').then(function (r) { return r.json(); }).then(function (d) {
      (d.items || []).forEach(function (s) {
        var n = s.metadata && s.metadata.name;
        if (n) secretOpts.push({ value: n, label: n });
      });
    }).catch(function () {});

    function credRow() {
      var row = el('div', { class: 'cs-draft-row' });
      row.appendChild(lfield('Name', el('input', { 'data-f': 'name', class: 'cs-input' })));
      // The Secret is a picker over the namespace's secrets (console:
      // ReferencePicker). The row's __pickers map lets the edit-mode prefill
      // set it like a control.
      var secretCore = csPickerCore('Secret', '', secretOpts, { placeholder: 'Select a secret' }, function () {});
      secretCore.btn.setAttribute('data-f', 'secret');
      row.__pickers = { secret: secretCore };
      row.appendChild(lfield('Secret', secretCore.btn));
      var tgt = el('select', { 'data-f': 'target', class: 'cs-input' });
      tgt.appendChild(el('option', { value: 'allEnv', text: 'All keys as environment variables' }));
      tgt.appendChild(el('option', { value: 'env', text: 'Environment variable' }));
      tgt.appendChild(el('option', { value: 'file', text: 'File' }));
      row.appendChild(lfield('Available As', tgt));
      row.addEventListener('change', function () {
        var v = tgt.value;
        row.querySelectorAll('[data-f="key"], [data-f="env"], [data-f="mountPath"], [data-f="fileMode"]').forEach(function (e) { e.remove(); });
        if (v === 'env') {
          row.appendChild(lfield('Key', el('input', { 'data-f': 'key', class: 'cs-input' })));
          row.appendChild(lfield('Variable', el('input', { 'data-f': 'env', class: 'cs-input' })));
        } else if (v === 'file') {
          row.appendChild(lfield('Key', el('input', { 'data-f': 'key', class: 'cs-input' })));
          row.appendChild(lfield('Path', el('input', { 'data-f': 'mountPath', class: 'cs-input' })));
          row.appendChild(lfield('File Mode', el('input', { 'data-f': 'fileMode', class: 'cs-input' })));
        }
      });
      return row;
    }
    function credRead(row) {
      var g = function (f) { var e = row.querySelector('[data-f="' + f + '"]'); return e ? e.value.trim() : ''; };
      var sec = (row.__pickers && row.__pickers.secret ? row.__pickers.secret.get() : g('secret'));
      return { name: g('name'), secret: sec, target: g('target') || 'allEnv', key: g('key'), env: g('env'), mountPath: g('mountPath'), fileMode: g('fileMode') };
    }

    function portRow() {
      var row = el('div', { class: 'cs-draft-row' });
      row.appendChild(lfield('Name', el('input', { 'data-f': 'name', class: 'cs-input' })));
      row.appendChild(lfield('Port', el('input', { 'data-f': 'port', class: 'cs-input' })));
      var prot = el('select', { 'data-f': 'protocol', class: 'cs-input' });
      prot.appendChild(el('option', { value: 'TCP', text: 'TCP' }));
      prot.appendChild(el('option', { value: 'UDP', text: 'UDP' }));
      row.appendChild(lfield('Protocol', prot));
      return row;
    }
    function pluginRow() {
      var row = el('div', { class: 'cs-draft-row' });
      row.appendChild(lfield('Package', el('input', { 'data-f': 'name', class: 'cs-input' })));
      var sc = el('select', { 'data-f': 'target', class: 'cs-input' });
      sc.appendChild(el('option', { value: 'server', text: 'Jobs and sessions' }));
      sc.appendChild(el('option', { value: 'tui', text: 'Session terminal' }));
      row.appendChild(lfield('Scope', sc));
      return row;
    }
    function portRead(row) {
      var g = function (f) { var e = row.querySelector('[data-f="' + f + '"]'); return e ? e.value.trim() : ''; };
      return { name: g('name'), port: g('port'), protocol: g('protocol') || 'TCP' };
    }

    shell = csShell({
      kind: 'agenttemplate',
      title: isEdit ? 'Edit ' + name : 'New Template',
      mode: isEdit ? 'edit' : 'create',
      submitLabel: isEdit ? 'Save Changes' : 'Create',
      nameField: 'name',
      nameLive: nameLive,
      validate: validate,
      onSubmit: submit,
    });

    shell.addSection({
      id: 'section-identity',
      title: 'Template',
      desc: 'Name and availability.',
      errorFields: ['name', 'template-team'],
      count: function () {
        var n = nameInp && nameInp.value.trim() ? 1 : 0;
        var scope = scopePick ? scopePick.get() : 'namespace';
        if (scope === 'team' && teamPick && teamPick.get()) n++;
        if (scope === 'project' && projectInp && projectInp.value.trim()) n++;
        return n;
      },
      build: function (c) {
        nameInp = csField(c, 'Name *', 'name', 'input', {
          placeholder: 'web-base',
          value: isEdit ? name : '',
          disabled: isEdit,
        });
        if (!isEdit) {
          nameInp.addEventListener('input', function () {
            var v = nameInp.value.toLowerCase().replace(/ /g, '-');
            if (v !== nameInp.value) nameInp.value = v;
          });
        }
        if (!hasNsCookie()) {
          var nsel = csPicker(c, 'Namespace', 'namespace', [{ value: NS, label: NS }], { value: NS });
        }
        scopePick = csPicker(c, 'Available To', 'template-scope', [
          { value: 'namespace', label: 'All Agents of the Namespace' },
          { value: 'team', label: 'One Team' },
          { value: 'project', label: 'One Project' },
        ], { value: 'namespace', onChange: function (v) {
          if (v === 'team') renderTeams();
          if (v === 'project' && !projectInp) {
            projectInp = csField(c, 'Project', 'template-project', 'input', {});
            c.parent.appendChild(projectInp.closest('.cs-field'));
          }
        } });
      },
    });

    var teamBox = null;
    function renderTeams() {
      if (!teamPick) {
        teamBox = el('div', { class: 'cs-subfield' });
        shell.form.querySelector('#section-identity-content').appendChild(teamBox);
        teamPick = csPicker({ parent: teamBox, onChange: function () { shell.recompute(); } }, 'Team', 'template-team', [], { placeholder: 'Select the team the template is for.' });
      }
      api('/api/v1/namespaces/' + enc(ns) + '/teams').then(function (r) { return r.json(); }).then(function (d) {
        var teams = d.teams || [];
        var opts = teams.map(function (t) { return { value: t.group, label: t.group }; });
        teamBox.innerHTML = '';
        teamPick = csPicker({ parent: teamBox, onChange: function () { shell.recompute(); } }, 'Team', 'template-team', opts, { placeholder: 'Select the team the template is for.', value: (original && original.teamRef && original.teamRef.name) || '' });
        shell.recompute();
      }).catch(function () {});
    }

    shell.addSection({
      id: 'section-engine',
      title: 'Engine and Workloads',
      desc: 'Engine and hosted workloads of the agents.',
      build: function (c) {
        engPick = csPicker(c, 'Engine', 'engine', [
          { value: 'opencode', label: 'OpenCode' },
          { value: 'claude-code', label: 'Claude Code' },
          { value: 'antigravity', label: 'Antigravity' },
        ], { value: (original && original.engine) || '' });
        var fs = el('fieldset', { class: 'cs-fieldset' });
        fs.appendChild(el('legend', { text: 'Hosted Workloads', class: 'cs-legend' }));
        jobsChk = csCheck(c, 'Jobs', 'template-hosts-jobs', (original && original.hosts && original.hosts.indexOf('jobs') >= 0) || !original);
        sesChk = csCheck(c, 'Sessions', 'template-hosts-sessions', (original && original.hosts && original.hosts.indexOf('sessions') >= 0) || !original);
        c.parent.appendChild(fs);
      },
      count: function () {
        var n = engPick && engPick.get() ? 1 : 0;
        if (jobsChk && jobsChk.checked) n++;
        if (sesChk && sesChk.checked) n++;
        return n;
      },
    });

    shell.addSection({
      id: 'section-jobs',
      title: 'Jobs',
      group: 'Jobs and Sessions',
      errorFields: [],
      count: sectionCount(['maxConcurrentJobs', 'worker-defaultEffort', 'worker-gcMaxAgeDays']),
      build: function (c) {
        csField(c, 'Maximum Concurrent Jobs', 'maxConcurrentJobs', 'input', { attrs: { inputmode: 'numeric' } });
        effPick = csPicker(c, 'Effort', 'worker-defaultEffort', [
          { value: 'low', label: 'Low' },
          { value: 'medium', label: 'Medium' },
          { value: 'high', label: 'High' },
        ], { placeholder: 'Select an effort' });
        maxRuntime = csDuration(c, 'Maximum Runtime', 'worker-maxRuntime', 'duration');
        csField(c, 'Job Retention', 'worker-gcMaxAgeDays', 'input', { attrs: { inputmode: 'numeric' }, placeholder: 'days' });
      },
    });

    shell.addSection({
      id: 'section-sessions',
      title: 'Sessions',
      group: 'Jobs and Sessions',
      errorFields: ['sessions-preview-portStart'],
      count: sectionCount(['sessions-preview-portStart', 'sessions-preview-portEnd']),
      build: function (c) {
        csField(c, 'First Preview Port', 'sessions-preview-portStart', 'input', { attrs: { inputmode: 'numeric' } });
        csField(c, 'Last Preview Port', 'sessions-preview-portEnd', 'input', { attrs: { inputmode: 'numeric' } });
      },
    });

    shell.addSection({
      id: 'section-quota',
      title: 'Quota',
      group: 'Jobs and Sessions',
      errorFields: ['quota-maxJobStarts'],
      count: sectionCount(['quota-enforcement']),
      advanced: {
        count: sectionCount(['quota-maxJobStarts']),
        build: function (ac) {
          csField(ac, 'Job Start Limit', 'quota-maxJobStarts', 'input', { attrs: { inputmode: 'numeric' } });
          windowDur = csDuration(ac, 'Time Window', 'quota-windowSeconds', 'seconds');
        },
      },
      build: function (c) {
        csPicker(c, 'Enforcement', 'quota-enforcement', [
          { value: 'default', label: 'Default' },
          { value: 'off', label: 'Off' },
          { value: 'audit', label: 'Audit' },
          { value: 'hold', label: 'Hold' },
          { value: 'reject', label: 'Reject' },
        ], { placeholder: 'Select an enforcement' });
      },
    });

    shell.addSection({
      id: 'section-compaction',
      title: 'Compaction',
      group: 'Jobs and Sessions',
      count: sectionCount(['compaction-thresholdTokens']),
      build: function (c) {
        csField(c, 'Compaction Threshold', 'compaction-thresholdTokens', 'input', { attrs: { inputmode: 'numeric' } });
      },
    });

    shell.addSection({
      id: 'section-memory',
      title: 'Memory',
      group: 'Jobs and Sessions',
      count: function () {
        var n = 0;
        if (memPick && memPick.get() && memPick.get() !== 'default') n++;
        if (fv('worker-hindsight-tag')) n++;
        return n;
      },
      build: function (c) {
        memPick = csPicker(c, 'Memory', 'worker-hindsight-enabled', [
          { value: 'default', label: 'Default' },
          { value: 'on', label: 'On' },
          { value: 'off', label: 'Off' },
        ], { placeholder: 'Select a mode' });
        csField(c, 'Tag', 'worker-hindsight-tag', 'input', {});
      },
    });

    shell.addSection({
      id: 'section-credentials',
      title: 'Credentials',
      group: 'Credentials and Tools',
      count: function () { return credRows.length; },
      build: function (c) {
        credEditor = rowEditor(c.parent, 'Add Credential', credRow, credRows);
      },
    });

    shell.addSection({
      id: 'section-plugins',
      title: 'Plugins',
      group: 'Credentials and Tools',
      count: function () { return pluginRows.length; },
      build: function (c) {
        pluginEditor = rowEditor(c.parent, 'Add Plugin', pluginRow, pluginRows);
      },
    });

    shell.addSection({
      id: 'section-engine-config',
      title: 'Engine Configuration',
      group: 'Credentials and Tools',
      errorFields: ['agent-config-json'],
      count: function () { return cfgTa && cfgTa.value.trim() ? 1 : 0; },
      build: function (c) {
        cfgSource = csPicker(c, 'Source', 'config-source', [
          { value: 'inline', label: 'Inline' },
          { value: 'reference', label: 'ConfigMap or Secret' },
        ], { value: 'inline', onChange: function () {
          if (cfgTa) cfgTa.closest('.cs-field').hidden = cfgSource.get() !== 'inline';
        } });
        cfgTa = csField(c, 'Configuration', 'agent-config-json', 'textarea', { rows: 6 });
      },
    });

    shell.addSection({
      id: 'section-image',
      title: 'Image and Workspace',
      group: 'Pod',
      errorFields: ['workspaceDir'],
      count: sectionCount(['kubeadpImage', 'workspaceDir']),
      build: function (c) {
        csField(c, 'Image', 'kubeadpImage', 'input', { placeholder: 'ghcr.io/cjblackout/kubeadp-agent:2026.12' });
        csField(c, 'Workspace Directory', 'workspaceDir', 'input', { placeholder: '/workspace' });
        maxWaitDur = csDuration(c, 'Update Delay', 'updatePolicy-maxWait', 'duration');
      },
    });

    shell.addSection({
      id: 'section-storage',
      title: 'Storage',
      group: 'Pod',
      count: sectionCount(['storage-sessions-size', 'storage-workspace-size']),
      build: function (c) {
        [['Conversations', 'storage-sessions'], ['Workspace', 'storage-workspace']].forEach(function (pr) {
          var fs = el('fieldset', { class: 'cs-fieldset' });
          fs.appendChild(el('legend', { text: pr[0], class: 'cs-legend' }));
          var sub = el('div', { class: 'cs-sub' });
          fs.appendChild(sub);
          var sc = { parent: sub, onChange: function () { shell.recompute(); } };
          csField(sc, 'Size', pr[1] + '-size', 'input', { placeholder: '1Gi' });
          storageCls[pr[0]] = csPicker(sc, 'Storage Class', pr[1] + '-class', [{ value: 'cluster', label: 'Cluster Default' }], { value: 'cluster', noLabel: false });
          storagePols[pr[0]] = csPicker(sc, 'Deletion Policy', pr[1] + '-deletion-policy', [
            { value: 'Delete', label: 'Delete volume' },
            { value: 'Retain', label: 'Retain volume' },
          ], { value: isEdit ? '' : 'Delete', placeholder: 'Select a policy' });
          c.parent.appendChild(fs);
        });
      },
    });

    shell.addSection({
      id: 'section-network-ports',
      title: 'Network',
      group: 'Pod',
      count: function () { return portRows.length; },
      build: function (c) {
        portEditor = rowEditor(c.parent, 'Add Port', portRow, portRows);
      },
    });

    shell.finalize();
    root.appendChild(shell.form);

    // Prefill from the stored template in edit mode.
    if (isEdit) {
      api('/api/v1/namespaces/' + enc(ns) + '/agenttemplates/' + enc(name)).then(function (r) { return r.json(); }).then(function (t) {
        if (!t) return;
        original = t.spec || {};
        originalGen = t.generation || 1;
        var g = function (id, v) { var e = document.getElementById(id); if (e) e.value = v == null ? '' : String(v); };
        var setPick = function (id, v) {
          var h = csPick[id];
          if (h && v != null && String(v) !== '') h.set(v);
        };
        if (scopePick && original.teamRef) { scopePick.set('team'); renderTeams(); }
        else if (scopePick && original.projectRef) { scopePick.set('project'); }
        if (engPick && original.engine) engPick.set(original.engine);
        g('maxConcurrentJobs', original.maxConcurrentJobs);
        if (original.worker) {
          if (original.worker.defaultEffort) setPick('worker-defaultEffort', original.worker.defaultEffort);
          var mr = String(original.worker.maxRuntime || '');
          var dm = /^(.+?)([smh])$/.exec(mr);
          if (dm && maxRuntime) {
            maxRuntime.num.value = dm[1];
            if (dm[2] !== 'm' && csPick['worker-maxRuntime-unit']) csPick['worker-maxRuntime-unit'].set(dm[2]);
          }
          g('worker-gcMaxAgeDays', original.worker.gcMaxAgeDays);
          if (original.worker.hindsight) {
            if (memPick) memPick.set(original.worker.hindsight.enabled ? 'on' : 'off');
            g('worker-hindsight-tag', original.worker.hindsight.tag);
          }
        }
        if (original.sessions && original.sessions.preview) {
          g('sessions-preview-portStart', original.sessions.preview.portStart);
          g('sessions-preview-portEnd', original.sessions.preview.portEnd);
        }
        if (original.quota) {
          g('quota-maxJobStarts', original.quota.maxJobStarts);
          g('quota-windowSeconds', original.quota.windowSeconds);
        }
        if (original.compaction) g('compaction-thresholdTokens', original.compaction.thresholdTokens);
        (original.credentials || []).forEach(function (cr) {
          var tgt = cr.target || 'allEnv';
          credEditor.add({
            name: cr.name,
            secret: cr.secretRef && cr.secretRef.name,
            target: tgt,
          });
          var row = credRows[credRows.length - 1];
          if (tgt === 'env' || tgt === 'file') {
            row.querySelector('[data-f="target"]').dispatchEvent(new Event('change'));
            var s = function (f, v) { var e = row.querySelector('[data-f="' + f + '"]'); if (e) e.value = v; };
            s('key', cr.key || '');
            if (tgt === 'env') s('env', cr.env || '');
            if (tgt === 'file') { s('mountPath', cr.mountPath || ''); s('fileMode', cr.fileMode || ''); }
          }
        });
        (original.plugins || []).forEach(function (pl) { pluginEditor.add({ name: pl.name, target: pl.target || 'server' }); });
        if (original.config) cfgTa.value = JSON.stringify(original.config);
        g('kubeadpImage', original.kubeadpImage);
        g('workspaceDir', original.workspaceDir);
        if (original.updatePolicy) {
          var uw = String(original.updatePolicy.maxWait || '');
          var um = /^(.+?)([smh])$/.exec(uw);
          if (um) {
            g('updatePolicy-maxWait', um[1]);
            if (um[2] !== 'm' && csPick['updatePolicy-maxWait-unit']) csPick['updatePolicy-maxWait-unit'].set(um[2]);
          } else if (uw) {
            g('updatePolicy-maxWait', uw);
          }
        }
        if (original.persistence) {
          [['sessions', 'storage-sessions'], ['workspace', 'storage-workspace']].forEach(function (pr) {
            var v = original.persistence[pr[0]];
            if (!v) return;
            g(pr[1] + '-size', v.size);
            if (v.deletionPolicy) setPick(pr[1] + '-deletion-policy', v.deletionPolicy);
            if (v.storageClassName) setPick(pr[1] + '-class', v.storageClassName);
          });
        }
        (original.extraPorts || []).forEach(function (p) { portEditor.add({ name: p.name, port: String(p.port), protocol: p.protocol || 'TCP' }); });
        shell.recompute();
      }).catch(function () {});
    }
  }

  // Pass-mode agent form: the console's AgentForm surface (identity with the
  // projects multi-select and the team picker, the engine section with the
  // template picker and the hosted-workload checkboxes, and the shared
  // optional sections).
  function loadAgentFormPass(ns, name, isEdit) {
    root.innerHTML = '';
    var shell = null;
    var nameInp = null, nsPick = null, projMulti = null, teamPick = null, tplPick = null, engPick = null;
    var jobsChk = null, sesChk = null, suspendChk = null;
    var maxRuntime = null, windowDur = null, maxWaitDur = null, idleDur = null;
    var memPick = null, effPick = null, cfgTa = null, cfgSource = null;
    var storagePols = { sessions: null, workspace: null };
    var storageCls = { sessions: null, workspace: null };
    var credRows = [], pluginRows = [], portRows = [];
    var credEditor = null, pluginEditor = null, portEditor = null;
    var original = null, originalGen = 1;
    var profileInp = null;
    var teamOpts = [], templateOpts = [];

    function rowVal(row, f) {
      var e = row.querySelector('[data-f="' + f + '"]');
      return e ? e.value.trim() : '';
    }

    function credRow() {
      var secretOpts = [];
      api('/api/v1/namespaces/' + enc(ns) + '/secrets').then(function (r) { return r.json(); }).then(function (d) {
        (d.items || []).forEach(function (it) {
          secretOpts.push({ value: it.metadata.name, label: it.metadata.name });
        });
      }).catch(function () {});
      var secretCore = csPickerCore('Secret', '', secretOpts, { placeholder: 'Select a secret' }, function () {});
      var row = el('div', { class: 'cs-draft-row' });
      secretCore.btn.setAttribute('data-f', 'secret');
      row.appendChild(lfield('Name', el('input', { 'data-f': 'name', class: 'cs-input' })));
      row.appendChild(lfield('Secret', secretCore.btn));
      var tgt = el('select', { 'data-f': 'target', class: 'cs-input' });
      tgt.appendChild(el('option', { value: 'allEnv', text: 'All keys as environment variables' }));
      tgt.appendChild(el('option', { value: 'env', text: 'Environment variable' }));
      tgt.appendChild(el('option', { value: 'file', text: 'File' }));
      row.appendChild(lfield('Available As', tgt));
      tgt.addEventListener('change', function () {
        var v = tgt.value;
        row.querySelectorAll('[data-f="key"], [data-f="env"], [data-f="mountPath"], [data-f="fileMode"]').forEach(function (e) { e.remove(); });
        if (v === 'env') {
          row.appendChild(lfield('Key', el('input', { 'data-f': 'key', class: 'cs-input' })));
          row.appendChild(lfield('Variable', el('input', { 'data-f': 'env', class: 'cs-input' })));
        } else if (v === 'file') {
          row.appendChild(lfield('Key', el('input', { 'data-f': 'key', class: 'cs-input' })));
          row.appendChild(lfield('Path', el('input', { 'data-f': 'mountPath', class: 'cs-input' })));
          row.appendChild(lfield('File Mode', el('input', { 'data-f': 'fileMode', class: 'cs-input' })));
        }
      });
      row.__pickers = { secret: secretCore };
      return row;
    }
    function credRead(row) {
      var g = function (f) { var e = row.querySelector('[data-f="' + f + '"]'); return e ? e.value.trim() : ''; };
      return { name: g('name'), secret: row.__pickers && row.__pickers.secret ? row.__pickers.secret.get() : g('secret'), target: g('target') || 'allEnv', key: g('key'), env: g('env'), mountPath: g('mountPath'), fileMode: g('fileMode') };
    }
    function credToSpec(v) {
      var o = { name: v.name, secretRef: { name: v.secret } };
      if (v.target === 'env' || (v.target === 'file' && v.key)) o.key = v.key;
      if (v.target === 'env') o.env = v.env;
      if (v.target === 'file') { o.mountPath = v.mountPath; if (v.fileMode) o.fileMode = v.fileMode; }
      return o;
    }
    function pluginRow() {
      var row = el('div', { class: 'cs-draft-row' });
      row.appendChild(lfield('Package', el('input', { 'data-f': 'name', class: 'cs-input' })));
      var sc = el('select', { 'data-f': 'target', class: 'cs-input' });
      sc.appendChild(el('option', { value: 'server', text: 'Jobs and sessions' }));
      sc.appendChild(el('option', { value: 'tui', text: 'Session terminal' }));
      row.appendChild(lfield('Scope', sc));
      return row;
    }
    function portRow() {
      var row = el('div', { class: 'cs-draft-row' });
      row.appendChild(lfield('Name', el('input', { 'data-f': 'name', class: 'cs-input' })));
      row.appendChild(lfield('Port', el('input', { 'data-f': 'port', class: 'cs-input' })));
      var prot = el('select', { 'data-f': 'protocol', class: 'cs-input' });
      prot.appendChild(el('option', { value: 'TCP', text: 'TCP' }));
      prot.appendChild(el('option', { value: 'UDP', text: 'UDP' }));
      row.appendChild(lfield('Protocol', prot));
      return row;
    }
    function portRead(row) {
      return { name: rowVal(row, 'name'), port: parseInt(rowVal(row, 'port'), 10), protocol: rowVal(row, 'protocol') || 'TCP' };
    }

    function hostList() {
      var h = [];
      if (jobsChk && jobsChk.checked) h.push('jobs');
      if (sesChk && sesChk.checked) h.push('sessions');
      return h;
    }

    function buildSpec() {
      var hosts = hostList();
      var spec = {};
      var pr = profileInp ? profileInp.value.trim() : '';
      if (pr) spec.profile = pr;
      if (teamPick && teamPick.get()) spec.teamRef = { name: teamPick.get() };
      if (projMulti && projMulti.get().length) spec.projects = projMulti.get().map(function (n) { return { name: n }; });
      if (tplPick && tplPick.get()) spec.templateRef = { name: tplPick.get() };
      if (engPick && engPick.get()) spec.engine = engPick.get();
      if (hosts.length) spec.hosts = hosts;
      if (hosts.indexOf('jobs') >= 0) {
        var m = parseInt(fv('maxConcurrentJobs'), 10);
        if (!isNaN(m)) spec.maxConcurrentJobs = m;
        var worker = {};
        var eff = effPick ? effPick.get() : '';
        if (eff) worker.defaultEffort = eff;
        var mr = maxRuntime ? maxRuntime.get() : '';
        if (mr) worker.maxRuntime = mr;
        var gc = parseInt(fv('worker-gcMaxAgeDays'), 10);
        if (!isNaN(gc)) worker.gcMaxAgeDays = gc;
        var hOn = memPick ? memPick.get() === 'on' : false;
        var hTag = fv('worker-hindsight-tag');
        if (hOn || hTag) worker.hindsight = { enabled: hOn, tag: hTag || undefined };
        if (Object.keys(worker).length) spec.worker = worker;
      }
      if (hosts.indexOf('sessions') >= 0) {
        var sessions = {};
        var p1 = parseInt(fv('sessions-preview-portStart'), 10);
        var p2 = parseInt(fv('sessions-preview-portEnd'), 10);
        if (!isNaN(p1) && !isNaN(p2)) sessions.preview = { portStart: p1, portEnd: p2 };
        if (Object.keys(sessions).length) spec.sessions = sessions;
      }
      var qm = parseInt(fv('quota-maxJobStarts'), 10);
      var qw = windowDur ? windowDur.get() : '';
      if (!isNaN(qm) || qw !== '') {
        spec.quota = {};
        if (!isNaN(qm)) spec.quota.maxJobStarts = qm;
        if (qw !== '') spec.quota.windowSeconds = qw;
      }
      var ct = parseInt(fv('compaction-thresholdTokens'), 10);
      if (!isNaN(ct)) spec.compaction = { thresholdTokens: ct };
      var idle = idleDur ? idleDur.get() : '';
      var sb = {};
      if (idle) sb.idleTimeout = idle;
      if (suspendChk && suspendChk.checked) sb.suspend = true;
      if (Object.keys(sb).length) spec.standby = sb;
      if (credRows.length) spec.credentials = credRows.map(function (r) { return credToSpec(credRead(r)); });
      if (pluginRows.length) spec.plugins = pluginRows.map(function (r) { return { name: rowVal(r, 'name'), target: rowVal(r, 'target') || 'server' }; });
      if (cfgSource && cfgSource.get() === 'inline' && cfgTa && cfgTa.value.trim()) {
        try { spec.config = JSON.parse(cfgTa.value); } catch (e) {}
      }
      var img = fv('kubeadpImage');
      if (img) spec.kubeadpImage = img;
      var wd = fv('workspaceDir');
      if (wd) spec.workspaceDir = wd;
      var uw = maxWaitDur ? maxWaitDur.get() : '';
      if (uw) spec.updatePolicy = { maxWait: uw };
      var pers = {};
      [['sessions', 'storage-sessions'], ['workspace', 'storage-workspace']].forEach(function (pr2) {
        var size = fv(pr2[1] + '-size');
        if (!size) return;
        var polv = storagePols[pr2[0]] ? storagePols[pr2[0]].get() : '';
        var vol = { size: size, deletionPolicy: polv || (isEdit ? undefined : 'Delete') };
        var clsv = storageCls[pr2[0]] ? storageCls[pr2[0]].get() : '';
        if (clsv && clsv !== 'cluster') vol.storageClassName = clsv;
        pers[pr2[0]] = vol;
      });
      if (Object.keys(pers).length) spec.persistence = pers;
      if (portRows.length) spec.extraPorts = portRows.map(portRead);
      return spec;
    }

    function settingsErrors() {
      var errs = {};
      var wd = fv('workspaceDir');
      if (wd && wd.charAt(0) !== '/') errs['workspaceDir'] = 'An absolute path is required.';
      var qm = fv('quota-maxJobStarts');
      var qw = windowDur ? windowDur.get() : '';
      if (!!qm !== (qw !== '')) errs['quota-maxJobStarts'] = 'Job Start Limit and Time Window must be set together.';
      var p1 = fv('sessions-preview-portStart');
      var p2 = fv('sessions-preview-portEnd');
      if (!!p1 !== !!p2) errs['sessions-preview-portStart'] = 'First and last port must be set together.';
      else if (p1 && p2 && parseInt(p1, 10) > parseInt(p2, 10)) errs['sessions-preview-portStart'] = 'The last port must not be lower than the first.';
      var cfg = cfgTa ? cfgTa.value.trim() : '';
      if (cfg) {
        try {
          var o = JSON.parse(cfg);
          if (typeof o !== 'object' || o === null || Array.isArray(o)) errs['agent-config-json'] = 'Configuration must be a JSON object.';
        } catch (e) {
          errs['agent-config-json'] = 'Configuration must be valid JSON.';
        }
      }
      return errs;
    }

    function validate() {
      var errs = settingsErrors();
      var nm = nameInp ? nameInp.value.trim() : '';
      if (!isEdit) {
        if (!nm) errs['agent-name'] = 'Name is required.';
        else if (!DNS_NAME_RE.test(nm)) errs['agent-name'] = 'Lowercase letters, digits and hyphens only.';
        if (!projMulti || !projMulti.get().length) errs['agent-projects'] = 'At least one project is required.';
        if (!teamPick || !teamPick.get()) errs['agent-team'] = 'Team is required.';
      }
      if (!hostList().length) errs['hosts'] = 'Choose jobs, sessions or both.';
      return errs;
    }

    function submit(form) {
      if (isEdit) {
        apiSend('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name), 'PATCH', {
          generation: originalGen,
          spec: csMergePatch(original || {}, buildSpec()),
        }).then(function (r) {
          if (r.ok) { toast('Agent "' + name + '" updated'); nav('/agents/' + enc(ns) + '/' + enc(name)); }
          else if (r.status === 409) { toast('The agent was modified by another user. Reload the page and repeat the change.'); }
          else r.text().then(function (tx) { toast('Failed to update agent: ' + (tx || r.status)); });
        }).catch(function (e) { toast('Failed to update agent: ' + e); });
      } else {
        var nm = nameInp.value.trim();
        apiSend('/api/v1/namespaces/' + enc(scopedNs()) + '/agents', 'POST', { metadata: { name: nm }, spec: buildSpec() }).then(function (r) {
          if (r.ok) { toast('Agent "' + nm + '" created'); nav('/agents/' + enc(scopedNs()) + '/' + enc(nm)); }
          else r.text().then(function (tx) { toast('Failed to create agent: ' + (tx || r.status)); });
        }).catch(function (e) { toast('Failed to create agent: ' + e); });
      }
    }

    function sectionCount(ids) {
      return function () {
        var n = 0;
        ids.forEach(function (i) {
          var h = csPick[i];
          if (h) { if (String(h.get() != null ? h.get() : '') !== '') n++; }
          else if (fv(i)) n++;
        });
        return n;
      };
    }

    var projectOpts = [];
    shell = csShell({
      kind: 'agent',
      title: isEdit ? 'Edit Agent: ' + name : 'New Agent',
      mode: isEdit ? 'edit' : 'create',
      submitLabel: isEdit ? 'Save Changes' : 'Create',
      nameField: 'agent-name',
      validate: validate,
      submitDisabled: function () { return !hostList().length; },
      onSubmit: submit,
    });

    shell.addSection({
      id: 'section-identity',
      title: 'Agent',
      desc: 'Name, projects and team.',
      errorFields: ['agent-name', 'agent-projects', 'agent-team'],
      count: function () {
        var n = (nameInp && nameInp.value.trim()) ? 1 : 0;
        if (projMulti && projMulti.get().length) n++;
        if (teamPick && teamPick.get()) n++;
        if (profileInp && profileInp.value.trim()) n++;
        return n;
      },
      build: function (c) {
        nameInp = csField(c, 'Name', 'agent-name', 'input', {
          placeholder: 'web-builder',
          value: isEdit ? name : '',
          disabled: isEdit,
        });
        if (!hasNsCookie()) {
          nsPick = csPicker(c, 'Namespace', 'agent-namespace', [{ value: NS, label: NS }], { value: NS });
        }
        projMulti = csMulti(c, 'Projects', 'agent-projects', projectOpts, [], { allLabel: 'Select projects' });
        teamPick = csPicker(c, 'Team', 'agent-team', teamOpts, { placeholder: 'Select a team' });
        profileInp = csField(c, 'Purpose', 'agent-profile', 'input', { placeholder: 'Web application review and maintenance' });
      },
    });

    shell.addSection({
      id: 'section-engine',
      title: 'Engine and Workloads',
      desc: 'Engine, template and hosted workloads.',
      errorFields: ['hosts'],
      count: function () {
        var n = engPick && engPick.get() ? 1 : 0;
        if (tplPick && tplPick.get()) n++;
        n += hostList().length;
        return n;
      },
      build: function (c) {
        tplPick = csPicker(c, 'Template', 'agent-template', templateOpts, { placeholder: 'Select a template' });
        engPick = csPicker(c, 'Engine', 'agent-engine', [
          { value: '', label: 'Default (OpenCode)' },
          { value: 'opencode', label: 'OpenCode' },
          { value: 'claude-code', label: 'Claude Code' },
          { value: 'antigravity', label: 'Antigravity' },
        ], { value: '' });
        var fs = el('fieldset', { class: 'cs-fieldset' });
        fs.appendChild(el('legend', { text: 'Hosted Workloads', class: 'cs-legend' }));
        jobsChk = csCheck(c, 'Jobs', 'agent-hosts-jobs', !original || (original.hosts || []).indexOf('jobs') >= 0);
        sesChk = csCheck(c, 'Sessions', 'agent-hosts-sessions', !original || (original.hosts || []).indexOf('sessions') >= 0);
        c.parent.appendChild(fs);
        c.parent.appendChild(el('p', { id: 'err-hosts', class: 'cs-err' }));
      },
    });

    shell.addSection({
      id: 'section-jobs',
      title: 'Jobs',
      group: 'Jobs and Sessions',
      count: sectionCount(['maxConcurrentJobs', 'worker-defaultEffort', 'worker-gcMaxAgeDays']),
      build: function (c) {
        csField(c, 'Maximum Concurrent Jobs', 'maxConcurrentJobs', 'input', { attrs: { inputmode: 'numeric' } });
        effPick = csPicker(c, 'Effort', 'worker-defaultEffort', [
          { value: 'low', label: 'Low' },
          { value: 'medium', label: 'Medium' },
          { value: 'high', label: 'High' },
        ], { placeholder: 'Select an effort' });
        maxRuntime = csDuration(c, 'Maximum Runtime', 'worker-maxRuntime', 'duration');
        csField(c, 'Job Retention', 'worker-gcMaxAgeDays', 'input', { attrs: { inputmode: 'numeric' }, placeholder: 'days' });
      },
    });

    shell.addSection({
      id: 'section-sessions',
      title: 'Sessions',
      group: 'Jobs and Sessions',
      errorFields: ['sessions-preview-portStart'],
      count: sectionCount(['sessions-preview-portStart', 'sessions-preview-portEnd']),
      build: function (c) {
        csField(c, 'First Preview Port', 'sessions-preview-portStart', 'input', { attrs: { inputmode: 'numeric' } });
        csField(c, 'Last Preview Port', 'sessions-preview-portEnd', 'input', { attrs: { inputmode: 'numeric' } });
      },
    });

    shell.addSection({
      id: 'section-quota',
      title: 'Quota',
      group: 'Jobs and Sessions',
      errorFields: ['quota-maxJobStarts'],
      count: sectionCount(['quota-enforcement']),
      advanced: {
        count: sectionCount(['quota-maxJobStarts']),
        build: function (ac) {
          csField(ac, 'Job Start Limit', 'quota-maxJobStarts', 'input', { attrs: { inputmode: 'numeric' } });
          windowDur = csDuration(ac, 'Time Window', 'quota-windowSeconds', 'seconds');
        },
      },
      build: function (c) {
        csPicker(c, 'Enforcement', 'quota-enforcement', [
          { value: 'default', label: 'Default' },
          { value: 'off', label: 'Off' },
          { value: 'audit', label: 'Audit' },
          { value: 'hold', label: 'Hold' },
          { value: 'reject', label: 'Reject' },
        ], { placeholder: 'Select an enforcement' });
      },
    });

    shell.addSection({
      id: 'section-compaction',
      title: 'Compaction',
      group: 'Jobs and Sessions',
      count: sectionCount(['compaction-thresholdTokens']),
      build: function (c) {
        csField(c, 'Compaction Threshold', 'compaction-thresholdTokens', 'input', { attrs: { inputmode: 'numeric' } });
      },
    });

    shell.addSection({
      id: 'section-memory',
      title: 'Memory',
      group: 'Jobs and Sessions',
      count: function () {
        var n = 0;
        if (memPick && memPick.get() && memPick.get() !== 'default') n++;
        if (fv('worker-hindsight-tag')) n++;
        return n;
      },
      build: function (c) {
        memPick = csPicker(c, 'Memory', 'worker-hindsight-enabled', [
          { value: 'default', label: 'Default' },
          { value: 'on', label: 'On' },
          { value: 'off', label: 'Off' },
        ], { placeholder: 'Select a mode' });
        csField(c, 'Tag', 'worker-hindsight-tag', 'input', {});
      },
    });

    shell.addSection({
      id: 'section-standby-lifecycle',
      title: 'Suspension and Standby',
      group: 'Jobs and Sessions',
      count: function () {
        var n = 0;
        if (suspendChk && suspendChk.checked) n++;
        if (idleDur && idleDur.get()) n++;
        return n;
      },
      build: function (c) {
        suspendChk = csCheck(c, 'Suspended', 'agent-suspend', original && original.suspend ? true : false);
        idleDur = csDuration(c, 'Idle Timeout', 'standby-idleTimeout', 'duration');
      },
    });

    shell.addSection({
      id: 'section-credentials',
      title: 'Credentials',
      group: 'Credentials and Tools',
      count: function () { return credRows.length; },
      build: function (c) {
        credEditor = rowEditor(c.parent, 'Add Credential', credRow, credRows);
      },
    });

    shell.addSection({
      id: 'section-plugins',
      title: 'Plugins',
      group: 'Credentials and Tools',
      count: function () { return pluginRows.length; },
      build: function (c) {
        pluginEditor = rowEditor(c.parent, 'Add Plugin', pluginRow, pluginRows);
      },
    });

    shell.addSection({
      id: 'section-engine-config',
      title: 'Engine Configuration',
      group: 'Credentials and Tools',
      errorFields: ['agent-config-json'],
      count: function () { return cfgTa && cfgTa.value.trim() ? 1 : 0; },
      build: function (c) {
        cfgSource = csPicker(c, 'Source', 'config-source', [
          { value: 'inline', label: 'Inline' },
          { value: 'reference', label: 'ConfigMap or Secret' },
        ], { value: 'inline', onChange: function () {
          if (cfgTa) cfgTa.closest('.cs-field').hidden = cfgSource.get() !== 'inline';
        } });
        cfgTa = csField(c, 'Configuration', 'agent-config-json', 'textarea', { rows: 6 });
      },
    });

    shell.addSection({
      id: 'section-image',
      title: 'Image and Workspace',
      group: 'Pod',
      errorFields: ['workspaceDir'],
      count: sectionCount(['kubeadpImage', 'workspaceDir']),
      build: function (c) {
        csField(c, 'Image', 'kubeadpImage', 'input', { placeholder: 'ghcr.io/cjblackout/kubeadp-agent:2026.12' });
        csField(c, 'Workspace Directory', 'workspaceDir', 'input', { placeholder: '/workspace' });
        maxWaitDur = csDuration(c, 'Update Delay', 'updatePolicy-maxWait', 'duration');
      },
    });

    shell.addSection({
      id: 'section-storage',
      title: 'Storage',
      group: 'Pod',
      count: sectionCount(['storage-sessions-size', 'storage-workspace-size']),
      build: function (c) {
        [['Conversations', 'storage-sessions'], ['Workspace', 'storage-workspace']].forEach(function (pr3) {
          var fs = el('fieldset', { class: 'cs-fieldset' });
          fs.appendChild(el('legend', { text: pr3[0], class: 'cs-legend' }));
          var sub = el('div', { class: 'cs-sub' });
          fs.appendChild(sub);
          var sc = { parent: sub, onChange: function () { shell.recompute(); } };
          csField(sc, 'Size', pr3[1] + '-size', 'input', { placeholder: '1Gi' });
          storageCls[pr3[1].replace('storage-', '')] = csPicker(sc, 'Storage Class', pr3[1] + '-class', [{ value: 'cluster', label: 'Cluster Default' }], { value: 'cluster' });
          storagePols[pr3[1].replace('storage-', '')] = csPicker(sc, 'Deletion Policy', pr3[1] + '-deletion-policy', [
            { value: 'Delete', label: 'Delete volume' },
            { value: 'Retain', label: 'Retain volume' },
          ], { value: isEdit ? '' : 'Delete', placeholder: 'Select a policy' });
          c.parent.appendChild(fs);
        });
      },
    });

    shell.addSection({
      id: 'section-network-ports',
      title: 'Network',
      group: 'Pod',
      count: function () { return portRows.length; },
      build: function (c) {
        portEditor = rowEditor(c.parent, 'Add Port', portRow, portRows);
      },
    });

    shell.finalize();
    root.appendChild(shell.form);

    // Live option lists: projects (with display names), teams and templates.
    api('/api/v1/namespaces/' + enc(ns) + '/projects').then(function (r) { return r.json(); }).then(function (d) {
      (d.projects || []).forEach(function (pj) {
        projectOpts.push({ value: pj.name, label: pj.displayName || pj.name });
      });
    }).catch(function () {});
    api('/api/v1/namespaces/' + enc(ns) + '/teams').then(function (r) { return r.json(); }).then(function (d) {
      var teams = (d.teams || []).map(function (t) { return t.group; });
      teams.forEach(function (g) { teamOpts.push({ value: g, label: g }); });
      if (!isEdit && teamPick && !teamPick.get()) {
        var only = teams.length === 1 ? teams[0] : teams.indexOf('default') >= 0 ? 'default' : '';
        if (only) { teamPick.set(only); if (shell) shell.recompute(); }
      }
    }).catch(function () {});
    api('/api/v1/namespaces/' + enc(ns) + '/agenttemplates').then(function (r) { return r.json(); }).then(function (d) {
      (d.templates || []).forEach(function (t) { templateOpts.push({ value: t.name, label: t.name }); });
    }).catch(function () {});

    // Prefill from the stored agent in edit mode.
    if (isEdit) {
      api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name)).then(function (r) { return r.json(); }).then(function (t) {
        if (!t) return;
        original = t.spec || {};
        originalGen = t.generation || 1;
        var g = function (id, v) { var e = document.getElementById(id); if (e) e.value = v == null ? '' : String(v); };
        var setPick = function (id, v) { if (csPick[id] && v != null && String(v) !== '') csPick[id].set(String(v)); };
        var pnames = (original.projects || []).map(function (p) { return typeof p === 'string' ? p : p && p.name; }).filter(Boolean);
        if (projMulti) projMulti.set(pnames);
        if (teamPick && original.teamRef) teamPick.set(original.teamRef.name);
        g('agent-profile', original.profile);
        if (tplPick && original.templateRef) tplPick.set(original.templateRef.name);
        if (engPick) engPick.set(original.engine || '');
        var hs = original.hosts || [];
        if (jobsChk) jobsChk.checked = hs.indexOf('jobs') >= 0;
        if (sesChk) sesChk.checked = hs.indexOf('sessions') >= 0;
        g('maxConcurrentJobs', original.maxConcurrentJobs);
        if (original.worker) {
          if (original.worker.defaultEffort) setPick('worker-defaultEffort', original.worker.defaultEffort);
          var mr = String(original.worker.maxRuntime || '');
          var dm = /^(.+?)([smh])$/.exec(mr);
          if (dm && maxRuntime) {
            g('worker-maxRuntime', dm[1]);
            if (dm[2] !== 'm' && csPick['worker-maxRuntime-unit']) csPick['worker-maxRuntime-unit'].set(dm[2]);
          }
          g('worker-gcMaxAgeDays', original.worker.gcMaxAgeDays);
          if (original.worker.hindsight) {
            if (memPick) memPick.set(original.worker.hindsight.enabled ? 'on' : 'off');
            g('worker-hindsight-tag', original.worker.hindsight.tag);
          }
        }
        if (original.sessions && original.sessions.preview) {
          g('sessions-preview-portStart', original.sessions.preview.portStart);
          g('sessions-preview-portEnd', original.sessions.preview.portEnd);
        }
        if (original.quota) {
          g('quota-maxJobStarts', original.quota.maxJobStarts);
          g('quota-windowSeconds', original.quota.windowSeconds);
        }
        if (original.compaction) g('compaction-thresholdTokens', original.compaction.thresholdTokens);
        if (original.standby) {
          var it = String(original.standby.idleTimeout || '');
          var im = /^(.+?)([smh])$/.exec(it);
          if (im && idleDur) {
            g('standby-idleTimeout', im[1]);
            if (im[2] !== 'm' && csPick['standby-idleTimeout-unit']) csPick['standby-idleTimeout-unit'].set(im[2]);
          }
        }
        (original.credentials || []).forEach(function (cr) {
          var tgt = cr.target || 'allEnv';
          credEditor.add({ name: cr.name, secret: cr.secretRef && cr.secretRef.name, target: tgt });
          if (tgt === 'env' || tgt === 'file') {
            var row = credRows[credRows.length - 1];
            row.querySelector('[data-f="target"]').dispatchEvent(new Event('change'));
            var s = function (k, v) { var e = row.querySelector('[data-f="' + k + '"]'); if (e) e.value = v || ''; };
            s('key', cr.key);
            if (tgt === 'env') s('env', cr.env);
            if (tgt === 'file') { s('mountPath', cr.mountPath || ''); s('fileMode', cr.fileMode || ''); }
          }
        });
        (original.plugins || []).forEach(function (pl) { pluginEditor.add({ name: pl.name, target: pl.target || 'server' }); });
        if (original.config) cfgTa.value = JSON.stringify(original.config);
        g('kubeadpImage', original.kubeadpImage);
        g('workspaceDir', original.workspaceDir);
        if (original.updatePolicy) {
          var uw = String(original.updatePolicy.maxWait || '');
          var um = /^(.+?)([smh])$/.exec(uw);
          if (um) {
            g('updatePolicy-maxWait', um[1]);
            if (um[2] !== 'm' && csPick['updatePolicy-maxWait-unit']) csPick['updatePolicy-maxWait-unit'].set(um[2]);
          } else if (uw) {
            g('updatePolicy-maxWait', uw);
          }
        }
        if (original.persistence) {
          [['sessions', 'storage-sessions'], ['workspace', 'storage-workspace']].forEach(function (pr4) {
            var v = original.persistence[pr4[0]];
            if (!v) return;
            g(pr4[1] + '-size', v.size);
            if (v.deletionPolicy) setPick(pr4[1] + '-deletion-policy', v.deletionPolicy);
            if (v.storageClassName) setPick(pr4[1] + '-class', v.storageClassName);
          });
        }
        (original.extraPorts || []).forEach(function (p) { portEditor.add({ name: p.name, port: String(p.port), protocol: p.protocol || 'TCP' }); });
        shell.recompute();
      }).catch(function () {});
    }
  }

  function engineDisplayName(e) {
    var m = { 'opencode': 'OpenCode', 'claude-code': 'Claude Code', 'antigravity': 'Antigravity' };
    return m[e] || e || '';
  }

  function templateScopeText(t) {
    if (t.teamRef) return 'Team ' + t.teamRef.name;
    if (t.projectRef) return 'Project ' + t.projectRef.name;
    return 'Every Agent';
  }

  function loadTemplateDetail(ns, name) {
    root.innerHTML = '';
    var top = el('div', { class: 'flex items-center justify-between mb-2' });
    var back = el('a', { href: '/templates', text: 'Templates' });
    top.appendChild(back);
    var acts = el('div');
    var del = el('button', { text: 'Delete' });
    acts.appendChild(el('a', { href: '/templates/' + enc(ns) + '/' + enc(name) + '/edit', text: 'Edit' }));
    acts.appendChild(del);
    top.appendChild(acts);
    root.appendChild(top);
    root.appendChild(el('h2', { id: 'tpl-title', text: name }));
    var tabs = el('nav', { 'aria-label': 'Tabs', class: 'mb-4 flex gap-1 border-b border-stone-200' });
    var overviewBtn = el('button', { type: 'button', class: 'tab-btn tab-active', text: 'Overview' });
    var agentsBtn = el('button', { type: 'button', class: 'tab-btn' });
    agentsBtn.appendChild(el('span', { text: 'Agents' }));
    agentsBtn.appendChild(el('span', { class: 'tab-badge', text: '0' }));
    tabs.appendChild(overviewBtn);
    tabs.appendChild(agentsBtn);
    root.appendChild(tabs);
    var overviewPane = el('div', { id: 'tpl-tab-overview' });
    var agentsPane = el('div', { id: 'tpl-tab-agents', hidden: '' });
    root.appendChild(overviewPane);
    root.appendChild(agentsPane);
    function showTab(which) {
      overviewPane.hidden = which !== 'overview';
      agentsPane.hidden = which !== 'agents';
      overviewBtn.classList.toggle('tab-active', which === 'overview');
      agentsBtn.classList.toggle('tab-active', which === 'agents');
    }
    overviewBtn.addEventListener('click', function () { showTab('overview'); });
    agentsBtn.addEventListener('click', function () { showTab('agents'); });
    api('/api/v1/namespaces/' + enc(ns) + '/agenttemplates/' + enc(name)).then(function (r) {
      if (!r.ok) { notFoundPage(ns, name); return null; }
      return r.json();
    }).then(function (t) {
      if (!t) return;
      document.getElementById('tpl-title').textContent = t.displayName || t.name;
      overviewPane.appendChild(sectionBlock('Template', [
        dl('Engine', engineDisplayName(t.engine)),
        dl('Available To', templateScopeText(t)),
        dl('Hosts', (t.hosts || []).join(', ')),
        dl('Workspace Directory', t.workspaceDir || ''),
        dl('Maximum Concurrent Jobs', t.maxConcurrentJobs ? String(t.maxConcurrentJobs) : ''),
      ]));
    }).catch(function () { notFoundPage(ns, name); });
    // Agents built from this template (live; the badge and the links reflect
    // the current referencing set).
    api('/api/v1/namespaces/' + enc(ns) + '/agents').then(function (r) { return r.json(); }).then(function (d) {
      var mine = (d.agents || []).filter(function (a) {
        return a.templateRef && a.templateRef.name === name;
      });
      agentsBtn.querySelector('.tab-badge').textContent = String(mine.length);
      agentsPane.innerHTML = '';
      if (!mine.length) {
        agentsPane.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'No agents use this template yet.' }));
        return;
      }
      var ul = el('ul', { class: 'space-y-1' });
      mine.forEach(function (a) {
        ul.appendChild(el('li', {}, [el('a', { href: '/agents/' + enc(ns) + '/' + enc(a.name), text: a.name, class: 'text-sm text-blue-700' })]));
      });
      agentsPane.appendChild(ul);
    }).catch(function () {});
    del.addEventListener('click', function () {
      openDeleteDialog('Delete Template', 'This removes the template "' + name + '" in "' + ns + '". Agents that use it keep their inherited settings.', function () {
        apiSend('/api/v1/namespaces/' + enc(ns) + '/agenttemplates/' + enc(name), 'DELETE', null).then(function (r) {
          if (r.ok) {
            toast('Template "' + name + '" deleted');
            nav('/templates');
          } else {
            r.text().then(function (tx) { toast('Failed to delete template: ' + (tx || r.status)); });
          }
        }).catch(function (e) { toast('Failed to delete template: ' + e); });
      });
    });
  }

  function dl(k, v) {
    var row = el('div', { class: 'flex gap-4 py-1' });
    row.appendChild(el('dt', { text: k + ':', class: 'w-48' }));
    row.appendChild(el('dd', { text: v }));
    return row;
  }

  // ---- teams --------------------------------------------------------------
  function loadTeams() {
    root.innerHTML = '';
    var top = el('div', { class: 'flex items-center justify-between mb-4' });
    var title = el('div');
    title.appendChild(el('h2', { text: 'Teams' }));
    title.appendChild(el('p', { text: 'Groups of cooperating agents.', class: 'text-sm text-gray-500' }));
    top.appendChild(title);
    top.appendChild(el('a', { href: '/teams/create', text: 'New Team' }));
    root.appendChild(top);
    var tb = el('table', { 'aria-label': 'Teams', class: 'w-full text-sm' });
    tb.appendChild(el('thead', null, [el('tr', null, [
      el('th', { text: 'Name', class: 'text-left p-2' }), el('th', { text: 'Members', class: 'text-left p-2' }), el('th', { text: 'Session Hosts', class: 'text-left p-2' }), el('th', { text: 'State', class: 'text-left p-2' }),
    ])]));
    var tbody = el('tbody', { id: 'view-teams' });
    tb.appendChild(tbody);
    root.appendChild(tb);
    api('/api/v1/namespaces/' + enc(NS) + '/teams').then(function (r) { return r.json(); }).then(function (d) {
      var items = d.teams || [];
      if (!items.length) { tbody.appendChild(el('tr', null, [el('td', { colspan: 4, text: 'No teams found', class: 'p-2' })])); return; }
      items.forEach(function (t) {
        var tr = el('tr', { class: 'border-t' });
        var nameTd = el('td', { class: 'p-2' });
        nameTd.appendChild(el('a', { href: '/teams/' + enc(t.namespace) + '/' + enc(t.group), text: t.displayName || t.group }));
        tr.appendChild(nameTd);
        tr.appendChild(el('td', { text: String((t.members || []).length), class: 'p-2' }));
        tr.appendChild(el('td', { text: String((t.members || []).filter(function (mm) { return (mm.hosts || []).indexOf('sessions') >= 0; }).length), class: 'p-2' }));
        tr.appendChild(el('td', { text: t.valid ? 'Valid' : 'Invalid', class: 'p-2' }));
        tbody.appendChild(tr);
      });
    }).catch(function () {});
  }

  function loadTeamForm(ns, name, isEdit) {
    var sections = [
      {
        title: 'Team', open: true,
        build: function (body) {
          fieldRow(body, 'Display Name', 'team-displayName', 'input', { placeholder: 'Core Team' });
          fieldRow(body, 'Name *', 'name', 'input', { placeholder: 'core-team' });
          fieldRow(body, 'Namespace', 'namespace', 'select', null);
          selectOptions(document.getElementById('namespace'), [[NS, NS]]);
          fieldRow(body, 'Description', 'team-description', 'input', { placeholder: 'What this team works on' });
          fieldRow(body, 'Messaging Between Members', 'team-a2a-enabled', 'checkbox');
        },
      },
    ];
    formShell(isEdit ? 'Edit Team' : 'New Team', sections, function () {
      var g = function (id) { var e = document.getElementById(id); return e ? e.value : ''; };
      var chk = function (id) { var e = document.getElementById(id); return e ? e.checked : false; };
      // Like the console: A2A messaging is ON by default; spec.a2a is only
      // written when the checkbox is OFF (an unset spec.a2a means enabled).
      var spec = {
        displayName: g('team-displayName') || undefined,
        description: g('team-description') || undefined,
      };
      if (!chk('team-a2a-enabled')) spec.a2a = { enabled: false };
      var body2 = { name: name || g('name'), displayName: g('team-displayName') || undefined, description: g('team-description') || undefined, spec: spec };
      if (isEdit && origTeam) {
        // Like the console: an edit PATCH carries only the changed spec keys
        // plus the generation for conflict detection.
        var patch = {};
        ['displayName', 'description', 'a2a'].forEach(function (k) {
          if (JSON.stringify(spec[k]) !== JSON.stringify((origTeam.spec || {})[k])) patch[k] = spec[k];
        });
        body2 = { name: name, generation: origTeam.generation, spec: patch };
      }
      if (isEdit) {
        apiSend('/api/v1/namespaces/' + enc(ns) + '/teams/' + enc(name), 'PATCH', body2).then(function (r) {
          if (r.ok) { toast('Team "' + name + '" updated'); nav('/teams/' + enc(ns) + '/' + enc(name)); }
        }).catch(function (e) { toast('Failed to update team: ' + e); });
      } else {
        apiSend('/api/v1/namespaces/' + enc(g('namespace')) + '/teams', 'POST', body2).then(function (r) {
          if (r.ok) { toast('Team "' + g('name') + '" created successfully'); nav('/teams/' + enc(g('namespace')) + '/' + enc(g('name'))); }
        }).catch(function (e) { toast('Failed to create team: ' + e); });
      }
    }, isEdit ? 'Save Changes' : 'Create');
    // Like the console, A2A messaging is ON by default when creating a team
    // (spec.a2a unset); in edit mode the checkbox mirrors the stored spec.
    var a2aCk = document.getElementById('team-a2a-enabled');
    if (a2aCk && !isEdit) a2aCk.checked = true;
    var origTeam = null;
    if (isEdit) {
      api('/api/v1/namespaces/' + enc(ns) + '/teams/' + enc(name)).then(function (r) { return r.json(); }).then(function (t) {
        origTeam = t;
        var n = document.getElementById('name');
        if (n) { n.value = t.group || name; n.disabled = true; }
        var dn = document.getElementById('team-displayName');
        if (dn) dn.value = t.displayName || '';
        var ds = document.getElementById('team-description');
        if (ds) ds.value = t.description || '';
        if (a2aCk) a2aCk.checked = !(t.spec && t.spec.a2a && t.spec.a2a.enabled === false);
      }).catch(function () {});
    }
  }

  function loadTeamDetail(ns, name) {
    root.innerHTML = '';
    var top = el('div', { class: 'flex items-center justify-between mb-2' });
    top.appendChild(el('a', { href: '/teams', text: 'Teams' }));
    var acts = el('div');
    var refresh = el('button', { text: 'Refresh' });
    refresh.addEventListener('click', function () { loadTeamDetail(ns, name); });
    acts.appendChild(refresh);
    acts.appendChild(el('a', { href: '/teams/' + enc(ns) + '/' + enc(name) + '/edit', text: 'Edit' }));
    var del = el('button', { text: 'Delete' });
    acts.appendChild(del);
    top.appendChild(acts);
    root.appendChild(top);
    root.appendChild(el('h2', { id: 'team-title', text: name }));
    function renderTeam(t) {
      document.getElementById('team-title').textContent = t.displayName || t.group;
      var membersN = (t.members || []).length;
      var cards = el('div', { class: 'grid grid-cols-3 gap-4 my-4' });
      cards.appendChild(statCard(t.valid ? 'Healthy' : 'Unhealthy', String(membersN)));
      var runCard = el('div', { class: 'border rounded p-3' });
      runCard.appendChild(el('p', { text: 'Running Jobs', class: 'text-xs text-gray-500' }));
      runCard.appendChild(el('p', { text: String(t.jobs ? t.jobs.running : 0), class: 'text-2xl font-semibold' }));
      cards.appendChild(runCard);
      var queCard = el('div', { class: 'border rounded p-3' });
      queCard.appendChild(el('p', { text: 'Queued Jobs', class: 'text-xs text-gray-500' }));
      queCard.appendChild(el('p', { text: String(t.jobs ? t.jobs.queued : 0), class: 'text-2xl font-semibold' }));
      cards.appendChild(queCard);
      root.appendChild(cards);
      root.appendChild(el('p', { text: membersN + (membersN === 1 ? ' member' : ' members'), class: 'text-sm text-stone-500' }));
      root.appendChild(sectionBlock('Messaging Rules', [el('p', { text: (t.spec && t.spec.a2a && t.spec.a2a.enabled) ? 'Messaging between members is enabled.' : 'Messaging between members is disabled.', class: 'text-sm' })]));
      var agentsSec = sectionBlock('Agents', []);
      var tb = el('table', { 'aria-label': 'Agents', class: 'w-full text-sm' });
      tb.appendChild(el('thead', null, [el('tr', null, [
        el('th', { text: 'Name', class: 'text-left p-2' }), el('th', { text: 'Hosts', class: 'text-left p-2' }), el('th', { text: 'Engine', class: 'text-left p-2' }), el('th', { text: 'Active Jobs', class: 'text-left p-2' }), el('th', { text: 'Status', class: 'text-left p-2' }),
      ])]));
      var tbody = el('tbody');
      var members = t.members || [];
      if (!members.length) tbody.appendChild(el('tr', null, [el('td', { colspan: 5, text: 'No members', class: 'p-2' })]));
      members.forEach(function (m) {
        var tr = el('tr', { class: 'border-t' });
        var nameTd = el('td', { class: 'p-2' });
        nameTd.appendChild(el('a', { href: '/agents/' + enc(ns) + '/' + enc(m.name), text: m.name }));
        tr.appendChild(nameTd);
        tr.appendChild(el('td', { text: (m.hosts || []).join(', '), class: 'p-2' }));
        tr.appendChild(el('td', { text: engineDisplayName(m.engine), class: 'p-2' }));
        tr.appendChild(el('td', { text: String(m.activeJobs || 0), class: 'p-2' }));
        tr.appendChild(el('td', { text: m.suspended ? 'Suspended' : 'Live', class: 'p-2' }));
        tbody.appendChild(tr);
      });
      tb.appendChild(tbody);
      agentsSec.appendChild(tb);
      root.appendChild(agentsSec);
      var sessNames = [];
      members.forEach(function (m) { (m.sessions || []).forEach(function (s) { sessNames.push(s.name); }); });
      root.appendChild(sectionBlock('Sessions', [el('ul', null, sessNames.length ? sessNames.map(function (s) { return el('li', { text: s }); }) : [el('li', { text: 'None' })])]));
      root.appendChild(sectionBlock('Jobs', [el('p', { text: 'Running: ' + (t.jobs ? t.jobs.running : 0) + ', Queued: ' + (t.jobs ? t.jobs.queued : 0), class: 'text-sm' })]));
      del.onclick = function () {
        openDeleteDialog('Delete Team', 'This removes the team "' + name + '" in "' + ns + '". Agents that name it keep running but are no longer grouped.', function () {
          apiSend('/api/v1/namespaces/' + enc(ns) + '/teams/' + enc(name), 'DELETE', null).then(function (r) {
            if (r.ok) { toast('Team "' + name + '" deleted'); nav('/teams'); }
          }).catch(function (e) { toast('Failed to delete team: ' + e); });
        });
      };
    }
    api('/api/v1/namespaces/' + enc(ns) + '/teams/' + enc(name)).then(function (r) {
      if (!r.ok) { notFoundPage(ns, name); return; }
      return r.json();
    }).then(renderTeam).catch(function () { notFoundPage(ns, name); });
  }

  function statCard(label, value) {
    var c = el('div', { class: 'border rounded p-3' });
    c.appendChild(el('div', { text: label, class: 'text-xs text-gray-500' }));
    c.appendChild(el('div', { text: value, class: 'text-2xl font-semibold' }));
    return c;
  }

  function agentFormBody(form, outputs) {
    var ns = fv('agent-namespace') || NS;
    var spec = {};
    var projects = [];
    var psel = document.getElementById('agent-projects');
    if (psel) Array.prototype.slice.call(psel.selectedOptions).forEach(function (o) { projects.push({ name: o.value }); });
    if (projects.length) spec.projects = projects;
    var team = fv('agent-team');
    if (team) spec.teamRef = { name: team };
    var tpl = fv('agent-template');
    if (tpl) spec.templateRef = { name: tpl };
    var profile = fv('agent-profile');
    if (profile) spec.profile = profile;
    var engine = fv('agent-engine');
    if (engine) spec.engine = engine;
    var hosts = [];
    if (fv('agent-hosts-jobs')) hosts.push('jobs');
    if (fv('agent-hosts-sessions')) hosts.push('sessions');
    if (hosts.length && hosts.length !== 2) spec.hosts = hosts;
    var mc = parseInt(fv('maxConcurrentJobs'), 10);
    if (mc) spec.maxConcurrentJobs = mc;
    var worker = {};
    var de = fv('worker-defaultEffort'); if (de) worker.defaultEffort = de;
    var mr = outputs ? outputs['worker-maxRuntime'] : ''; if (mr) worker.maxRuntime = mr;
    var gc = parseInt(fv('worker-gcMaxAgeDays'), 10); if (gc) worker.gcMaxAgeDays = gc;
    var h = {};
    if (fv('worker-hindsight-enabled') === 'true') h.enabled = true;
    var hu = fv('worker-hindsight-url'); if (hu) h.url = hu;
    if (fv('worker-hindsight-autoRecall') === 'true') h.autoRecall = true;
    if (fv('worker-hindsight-autoRetain') === 'true') h.autoRetain = true;
    if (fv('worker-hindsight-turnSync') === 'true') h.turnSync = true;
    var ht = fv('worker-hindsight-tag'); if (ht) h.tag = ht;
    var hp = fv('worker-hindsight-profile'); if (hp) h.profile = hp;
    var hk = fv('worker-hindsight-apiKeySecretRef-name'); if (hk) h.apiKeySecretRef = { name: hk };
    if (Object.keys(h).length) worker.hindsight = h;
    var a2a = {};
    if (fv('worker-a2a-enabled') === 'true') a2a.enabled = true;
    if (fv('worker-a2a-mcpEnabled') === 'true') a2a.mcpEnabled = true;
    if (fv('worker-a2a-echo') === 'true') a2a.echo = true;
    if (Object.keys(a2a).length) worker.a2a = a2a;
    if (Object.keys(worker).length) spec.worker = worker;
    var sessions = {};
    var ds = fv('sessions-supervisor-defaultSandbox');
    if (ds === 'true' || ds === 'false') sessions.supervisor = { defaultSandbox: ds === 'true' };
    var p1 = parseInt(fv('sessions-preview-portStart'), 10);
    var p2 = parseInt(fv('sessions-preview-portEnd'), 10);
    if (p1 && p2) sessions.preview = { portStart: p1, portEnd: p2 };
    if (fv('sessions-a2a-enabled') === 'true') sessions.a2a = { enabled: true };
    var sgi = fv('sessions-instructions-global-name'); if (sgi) sessions.instructions = { global: { name: sgi } };
    if (Object.keys(sessions).length) spec.sessions = sessions;
    var q = {};
    var qm = parseInt(fv('quota-maxJobStarts'), 10);
    if (qm) q.maxJobStarts = qm;
    var qws = outputs ? outputs['quota-windowSeconds'] : '';
    if (qws) q.windowSeconds = qws;
    var enf = fv('quota-provider-enforcement');
    if (enf) {
      var prov = { enforcement: enf };
      var fmin = parseInt(fv('quota-provider-windows-fiveHour-minRemainingPercent'), 10);
      var fres = parseInt(fv('quota-provider-windows-fiveHour-reservePercent'), 10);
      var wmin = parseInt(fv('quota-provider-windows-weekly-minRemainingPercent'), 10);
      var wres = parseInt(fv('quota-provider-windows-weekly-reservePercent'), 10);
      if (fmin || fres || wmin || wres || fv('quota-provider-windows-weekly-pacing')) {
        var qfive = {};
        if (fmin) qfive.fiveHour = { minRemainingPercent: fmin };
        if (fres) { if (!qfive.fiveHour) qfive.fiveHour = {}; qfive.fiveHour.reservePercent = fres; }
        var qwk = {};
        if (wmin) qwk.minRemainingPercent = wmin;
        if (wres) qwk.reservePercent = wres;
        if (fv('quota-provider-windows-weekly-pacing')) qwk.pacing = true;
        if (Object.keys(qwk).length) qfive.weekly = qwk;
        prov.windows = qfive;
      }
      q.provider = prov;
    }
    if (Object.keys(q).length) spec.quota = q;
    var c = {};
    if (fv('compaction-auto') === 'true') c.auto = true;
    var ct = parseInt(fv('compaction-thresholdTokens'), 10); if (ct) c.thresholdTokens = ct;
    var ck = parseInt(fv('compaction-keepTokens'), 10); if (ck) c.keepTokens = ck;
    if (fv('compaction-beforeRetry')) c.beforeRetry = true;
    var cm = fv('compaction-model'); if (cm) c.model = cm;
    var ci = fv('compaction-instructions'); if (ci) c.instructions = ci;
    if (Object.keys(c).length) spec.compaction = c;
    if (fv('suspend')) spec.suspend = true;
    var it = outputs ? outputs['standby-idleTimeout'] : ''; if (it) spec.standby = { idleTimeout: it };
    var ig = fv('instructions-global-name'); if (ig) spec.instructions = { global: { name: ig } };
    var creds = [];
    document.querySelectorAll('.row-cred-row').forEach(function (row) {
      var n = row.querySelector('[data-f="name"]'); var s = row.querySelector('[data-f="secret"]');
      var t = row.querySelector('[data-f="target"]');
      if (!n || !n.value) return;
      var name = n.value; var sec = s ? s.value : ''; var target = t ? t.value : 'env';
      var c = { name: name };
      if (target === 'file') { c.secretRef = { name: sec }; c.mountPath = '/etc/credential/' + name; }
      else if (target === 'env') { c.secretRef = { name: sec, key: 'key' }; c.env = 'ENV_' + name.toUpperCase(); }
      else { c.secretRef = { name: sec }; }
      creds.push(c);
    });
    if (creds.length) spec.credentials = creds;
    var plugins = [];
    document.querySelectorAll('.row-plugin-row').forEach(function (row) {
      var n = row.querySelector('[data-f="name"]'); var t = row.querySelector('[data-f="target"]');
      if (n && n.value) { var pl = { name: n.value }; if (t && t.value) pl.target = t.value; plugins.push(pl); }
    });
    if (plugins.length) spec.plugins = plugins;
    var cfgSource = fv('config-source');
    var cfgJson = fv('agent-config-json');
    if ((cfgSource === '' || cfgSource === 'inline') && cfgJson) {
      try { spec.config = JSON.parse(cfgJson); } catch (err) { /* keep invalid for validation cases */ }
    }
    var img = fv('kubeadpImage'); if (img) spec.kubeadpImage = img;
    var wd = fv('workspaceDir'); if (wd) spec.workspaceDir = wd;
    var uw = outputs ? outputs['updatePolicy-maxWait'] : ''; if (uw) spec.updatePolicy = { maxWait: uw };
    var ssz = fv('storage-sessions-size');
    var spol = fv('storage-sessions-deletion-policy');
    var wsz = fv('storage-workspace-size');
    var wcls = fv('storage-workspace-class');
    var wpol = fv('storage-workspace-deletion-policy');
    var persistence = {};
    if (ssz || spol) persistence.sessions = {};
    if (ssz) persistence.sessions.size = ssz;
    if (spol) persistence.sessions.deletionPolicy = spol;
    if (wsz || wcls || wpol) persistence.workspace = {};
    if (wsz) persistence.workspace.size = wsz;
    if (wcls) persistence.workspace.storageClassName = wcls;
    if (wpol) persistence.workspace.deletionPolicy = wpol;
    if (Object.keys(persistence).length) spec.persistence = persistence;
    var envs = [];
    document.querySelectorAll('.row-env-row').forEach(function (row) {
      var n = row.querySelector('[data-f="name"]'); var v = row.querySelector('[data-f="value"]');
      if (n && n.value) envs.push({ name: n.value, value: v ? v.value : '' });
    });
    if (envs.length) spec.podSpec = { env: envs };
    var ports = [];
    document.querySelectorAll('.row-port-row').forEach(function (row) {
      var n = row.querySelector('[data-f="name"]');
      var pv = row.querySelector('[data-f="port"]');
      var pr = row.querySelector('[data-f="protocol"]');
      if (n && n.value && pv && pv.value) ports.push({ name: n.value, port: parseInt(pv.value, 10), protocol: pr ? pr.value : 'TCP' });
    });
    if (ports.length) spec.extraPorts = ports;
    var prx = {};
    var ph = fv('proxy-httpProxy'); if (ph) prx.httpProxy = ph;
    var phs = fv('proxy-httpsProxy'); if (phs) prx.httpsProxy = phs;
    var pn = fv('proxy-noProxy'); if (pn) prx.noProxy = pn;
    if (Object.keys(prx).length) spec.proxy = prx;
    var cab = fv('caBundle-configMapRef-name');
    if (fv('caBundle-source') === 'ConfigMap' && cab) spec.caBundle = { configMapRef: { name: cab } };
    return { metadata: { name: fv('agent-name') }, spec: spec };
  }

  function loadAgentForm(ns, name, isEdit) {
    root.innerHTML = '';
    var wrap = el('div', { class: 'p-6' });
    var credsList = [];
    var pluginsList = [];
    var envList = [];
    var portList = [];
    var outputs = {};
    var alertBox = el('div', { role: 'alert' });
    var form = formShell(isEdit ? 'Edit Agent' : 'New Agent', [
      {
        title: 'Agent', id: 'section-identity', open: true, fields: function (b) {
          var n = fieldRow(b, 'Name *', 'agent-name', 'text', { placeholder: 'web-builder' });
          if (isEdit) n.value = name;
          b.appendChild(nsSelect('agent-namespace'));
          var psel = fieldRow(b, 'Projects *', 'agent-projects', 'select', { multiple: '' });
          var clearAll = el('button', { type: 'button', text: 'Clear all' });
          clearAll.style.display = 'none';
          clearAll.addEventListener('click', function () {
            Array.prototype.slice.call(psel.options).forEach(function (o) { o.selected = false; });
            clearAll.style.display = 'none';
          });
          psel.addEventListener('change', function () {
            clearAll.style.display = psel.selectedOptions.length ? '' : 'none';
          });
          psel.parentNode.appendChild(clearAll);
          var tsel = fieldRow(b, 'Team *', 'agent-team', 'select');
          selectOptions(tsel, [['', 'Select a team']]);
          fieldRow(b, 'Purpose', 'agent-profile', 'text', { placeholder: 'Web application review and maintenance' });
          api('/api/v1/namespaces/' + enc(ns) + '/projects').then(function (r) { return r.json(); }).then(function (d) {
            (d.projects || []).forEach(function (p) { selectOptions(psel, [[p.name, p.displayName || p.name]]); });
          }).catch(function () {});
          api('/api/v1/namespaces/' + enc(ns) + '/teams').then(function (r) { return r.json(); }).then(function (d) {
            (d.teams || []).forEach(function (t) { selectOptions(tsel, [[t.group, t.group]]); });
          }).catch(function () {});
        },
      },
      {
        title: 'Engine and Workloads', id: 'section-engine', open: false, fields: function (b) {
          var tsel = fieldRow(b, 'Template', 'agent-template', 'select');
          selectOptions(tsel, [['', 'None']]);
          api('/api/v1/namespaces/' + enc(ns) + '/agenttemplates').then(function (r) { return r.json(); }).then(function (d) {
            (d.templates || []).forEach(function (t) { selectOptions(tsel, [[t.name, t.name]]); });
          }).catch(function () {});
          var esel = fieldRow(b, 'Engine', 'agent-engine', 'select');
          selectOptions(esel, [['', 'Default (OpenCode)'], ['opencode', 'OpenCode'], ['claude-code', 'Claude Code'], ['antigravity', 'Antigravity']]);
          fieldRow(b, 'Jobs', 'agent-hosts-jobs', 'checkbox');
          fieldRow(b, 'Sessions', 'agent-hosts-sessions', 'checkbox');
        },
      },
      {
        title: 'Jobs', id: 'section-jobs', open: false, fields: function (b) {
          fieldRow(b, 'Maximum Concurrent Jobs', 'maxConcurrentJobs', 'number');
          var es = fieldRow(b, 'Effort', 'worker-defaultEffort', 'select');
          selectOptions(es, [['', 'Default'], ['low', 'Low'], ['medium', 'Medium'], ['high', 'High'], ['max', 'Maximum']]);
          durationField(b, 'Maximum Runtime', 'worker-maxRuntime', 'duration', outputs);
          fieldRow(b, 'Job Retention', 'worker-gcMaxAgeDays', 'number', { placeholder: '14' });
        },
      },
      {
        title: 'Sessions', id: 'section-sessions', open: false, fields: function (b) {
          var dss = fieldRow(b, 'Run in Sandbox', 'sessions-supervisor-defaultSandbox', 'select');
          selectOptions(dss, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          fieldRow(b, 'First Preview Port', 'sessions-preview-portStart', 'number', { placeholder: '18060' });
          fieldRow(b, 'Last Preview Port', 'sessions-preview-portEnd', 'number', { placeholder: '18079' });
        },
      },
      {
        title: 'Quota', id: 'section-quota', open: false, fields: function (b) {
          var qs = fieldRow(b, 'Enforcement', 'quota-provider-enforcement', 'select');
          selectOptions(qs, [['', 'Default'], ['Off', 'Off'], ['Audit', 'Audit'], ['Warn', 'Warn'], ['Strict', 'Strict']]);
          // Advanced subsection (mirrors section-quota-advanced of the console).
          var advBtn = el('button', { type: 'button', text: 'Advanced' });
          advBtn.setAttribute('aria-expanded', 'false');
          var advBody = el('div');
          advBody.style.display = 'none';
          advBtn.addEventListener('click', function () {
            var open = advBtn.getAttribute('aria-expanded') === 'true';
            advBtn.setAttribute('aria-expanded', open ? 'false' : 'true');
            advBody.style.display = open ? 'none' : '';
          });
          b.appendChild(advBtn);
          fieldRow(advBody, 'Job Start Limit', 'quota-maxJobStarts', 'number', { placeholder: '10' });
          durationField(advBody, 'Time Window', 'quota-windowSeconds', 'seconds', outputs);
          b.appendChild(advBody);
        },
      },
      {
        title: 'Compaction', id: 'section-compaction', open: false, fields: function (b) {
          var cas = fieldRow(b, 'Automatic Compaction', 'compaction-auto', 'select');
          selectOptions(cas, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          fieldRow(b, 'Compaction Threshold', 'compaction-thresholdTokens', 'number', { placeholder: '150000' });
          fieldRow(b, 'Retained Tokens', 'compaction-keepTokens', 'number');
          fieldRow(b, 'Compact Before Retry', 'compaction-beforeRetry', 'checkbox');
          fieldRow(b, 'Model', 'compaction-model', 'text');
          fieldRow(b, 'Instructions', 'compaction-instructions', 'textarea');
        },
      },
      {
        title: 'Memory', id: 'section-memory', open: false, fields: function (b) {
          var me = fieldRow(b, 'Memory', 'worker-hindsight-enabled', 'select');
          selectOptions(me, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          fieldRow(b, 'Service URL', 'worker-hindsight-url', 'text');
          var mr1 = fieldRow(b, 'Automatic Recall', 'worker-hindsight-autoRecall', 'select');
          selectOptions(mr1, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          var mt = fieldRow(b, 'Automatic Retention', 'worker-hindsight-autoRetain', 'select');
          selectOptions(mt, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          var ms = fieldRow(b, 'Save After Each Turn', 'worker-hindsight-turnSync', 'select');
          selectOptions(ms, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          fieldRow(b, 'Tag', 'worker-hindsight-tag', 'text');
          fieldRow(b, 'Profile', 'worker-hindsight-profile', 'text');
          fieldRow(b, 'API Key', 'worker-hindsight-apiKeySecretRef-name', 'text');
        },
      },
      {
        title: 'Messaging', id: 'section-messaging', open: false, fields: function (b) {
          var a1 = fieldRow(b, 'Job Messaging', 'worker-a2a-enabled', 'select');
          selectOptions(a1, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          var a2 = fieldRow(b, 'Outgoing Job Messages', 'worker-a2a-mcpEnabled', 'select');
          selectOptions(a2, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          var a3 = fieldRow(b, 'Show in Transcript', 'worker-a2a-echo', 'select');
          selectOptions(a3, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
          var a4 = fieldRow(b, 'Session Messaging', 'sessions-a2a-enabled', 'select');
          selectOptions(a4, [['', 'Default'], ['true', 'On'], ['false', 'Off']]);
        },
      },
      {
        title: 'Suspension and Standby', id: 'section-standby-lifecycle', open: false, fields: function (b) {
          fieldRow(b, 'Suspended', 'suspend', 'checkbox');
          durationField(b, 'Idle Timeout', 'standby-idleTimeout', 'duration', outputs);
        },
      },
      {
        title: 'Credentials', id: 'section-credentials', open: false, fields: function (b) {
          rowEditor(b, 'Add Credential', function () {
            var row = el('div', { class: 'row-cred-row flex flex-col gap-1 mb-1' });
            row.appendChild(lfield('Name', el('input', { 'data-f': 'name', type: 'text', placeholder: 'name' })));
            var ssel = el('select', { 'data-f': 'secret' });
            ssel.appendChild(el('option', { value: '', text: 'Select a secret' }));
            ['github-token', 'registry-creds', 'uitest-31-secret'].forEach(function (s) {
              ssel.appendChild(el('option', { value: s, text: s }));
            });
            row.appendChild(lfield('Secret', ssel));
            var tsel = el('select', { 'data-f': 'target' });
            var targets = [['env', 'Environment variable'], ['file', 'File'], ['allEnv', 'All keys as environment variables']];
            targets.forEach(function (t) { tsel.appendChild(el('option', { value: t[0], text: t[1] })); });
            row.appendChild(lfield('Available As', tsel));
            return row;
          }, credsList);
        },
      },
      {
        title: 'Instructions', id: 'section-instructions', open: false, fields: function (b) {
          fieldRow(b, 'ConfigMap for Jobs', 'instructions-global-name', 'text');
          fieldRow(b, 'ConfigMap for Sessions', 'sessions-instructions-global-name', 'text');
        },
      },
      {
        title: 'Plugins', id: 'section-plugins', open: false, fields: function (b) {
          rowEditor(b, 'Add Plugin', function () {
            var row = el('div', { class: 'row-plugin-row flex flex-col gap-1 mb-1' });
            row.appendChild(lfield('Package', el('input', { 'data-f': 'name', type: 'text', placeholder: 'package' })));
            var t = el('select', { 'data-f': 'target', 'aria-label': 'Scope' });
            selectOptions(t, [['server', 'Jobs and sessions'], ['tui', 'Session terminal']]);
            row.appendChild(lfield('Scope', t));
            return row;
          }, pluginsList);
        },
      },
      {
        title: 'Engine Configuration', id: 'section-engine-config', open: false, fields: function (b) {
          var cs = fieldRow(b, 'Source', 'config-source', 'select');
          selectOptions(cs, [['inline', 'Inline'], ['reference', 'ConfigMap or Secret']]);
          cs.value = 'inline';
          fieldRow(b, 'Configuration', 'agent-config-json', 'textarea', { placeholder: '{"theme": "system"}' });
        },
      },
      {
        title: 'Image and Workspace', id: 'section-image', open: false, fields: function (b) {
          fieldRow(b, 'Image', 'kubeadpImage', 'text', { placeholder: 'ghcr.io/cjblackout/kubeadp-agent:2026.12' });
          fieldRow(b, 'Workspace Directory', 'workspaceDir', 'text', { placeholder: '/workspace' });
          durationField(b, 'Update Delay', 'updatePolicy-maxWait', 'duration', outputs);
        },
      },
      {
        title: 'Storage', id: 'section-storage', open: false, fields: function (b) {
          fieldRow(b, 'Size', 'storage-sessions-size', 'text', { placeholder: '1Gi' });
          var sp = fieldRow(b, 'Deletion Policy', 'storage-sessions-deletion-policy', 'select');
          selectOptions(sp, [['', 'Delete volume'], ['Delete', 'Delete volume'], ['Retain', 'Retain volume']]);
          fieldRow(b, 'Size', 'storage-workspace-size', 'text', { placeholder: '10Gi' });
          fieldRow(b, 'Storage Class', 'storage-workspace-class', 'text');
          var wp2 = fieldRow(b, 'Deletion Policy', 'storage-workspace-deletion-policy', 'select');
          selectOptions(wp2, [['', 'Delete volume'], ['Delete', 'Delete volume'], ['Retain', 'Retain volume']]);
        },
      },
      {
        title: 'Pod and Resources', id: 'section-resources-pod', open: false, fields: function (b) {
          rowEditor(b, 'Add Variable', function () {
            var row = el('div', { class: 'row-env-row flex flex-col gap-1 mb-1' });
            row.appendChild(lfield('Name', el('input', { 'data-f': 'name', type: 'text', placeholder: 'name' })));
            row.appendChild(lfield('Value', el('input', { 'data-f': 'value', type: 'text', placeholder: 'value' })));
            return row;
          }, envList);
        },
      },
      {
        title: 'Network', id: 'section-network-ports', open: false, fields: function (b) {
          fieldRow(b, 'HTTP Proxy', 'proxy-httpProxy', 'text');
          fieldRow(b, 'HTTPS Proxy', 'proxy-httpsProxy', 'text');
          fieldRow(b, 'No Proxy', 'proxy-noProxy', 'text');
          var cb = fieldRow(b, 'Certificate Authority', 'caBundle-source', 'select');
          selectOptions(cb, [['', 'None'], ['ConfigMap', 'ConfigMap']]);
          fieldRow(b, 'ConfigMap', 'caBundle-configMapRef-name', 'text');
          rowEditor(b, 'Add Port', function () {
            var row = el('div', { class: 'row-port-row flex flex-col gap-1 mb-1' });
            row.appendChild(lfield('Name', el('input', { 'data-f': 'name', type: 'text', placeholder: 'name' })));
            row.appendChild(lfield('Port', el('input', { 'data-f': 'port', type: 'number', placeholder: '9464' })));
            var proto = el('select', { 'data-f': 'protocol', 'aria-label': 'Protocol' });
            selectOptions(proto, [['TCP', 'TCP'], ['UDP', 'UDP']]);
            row.appendChild(lfield('Protocol', proto));
            return row;
          }, portList);
        },
      },
    ], function (f) {
      var errs = agentFormErrors(f, outputs);
      alertBox.innerHTML = '';
      if (errs.length) {
        errs.forEach(function (msg) { alertBox.appendChild(el('p', { text: msg })); });
        return;
      }
      var body = agentFormBody(f, outputs);
      var path = '/api/v1/namespaces/' + enc(fv('agent-namespace') || NS) + '/agents' + (isEdit ? '/' + enc(name) : '');
      apiSend(path, isEdit ? 'PATCH' : 'POST', isEdit ? { spec: body.spec } : body).then(function (r) {
        if (r.ok) {
          toast(isEdit ? 'Agent "' + name + '" updated' : 'Agent "' + fv('agent-name') + '" created');
          nav('/agents/' + enc(fv('agent-namespace') || NS) + '/' + enc(fv('agent-name') || name));
        } else {
          return r.json().then(function (j) {
            var msg = isEdit && r.status === 409
              ? 'The agent was modified by another user. Reload the page and repeat the change.'
              : 'Failed to ' + (isEdit ? 'update' : 'create') + ' agent: ' + (j.message || j.error || 'error');
            toast(msg);
            alertBox.innerHTML = '';
            alertBox.appendChild(el('p', { text: msg }));
          });
        }
      }).catch(function () {});
    }, isEdit ? 'Save Changes' : 'Create');
    // Live validation and submit gating (mirrors the console's FormShell).
    form.appendChild(alertBox);
    var submitBtn = form.querySelector('button[type="submit"]');
    var nameEl = form.querySelector('#agent-name');
    var nameErr = el('p', { class: 'text-xs' });
    nameEl.parentNode.appendChild(nameErr);
    nameEl.addEventListener('input', function () {
      var v = nameEl.value;
      nameErr.textContent = v && !DNS_NAME_RE.test(v) ? 'Lowercase letters, digits and hyphens only.' : '';
    });
    var jCb = form.querySelector('#agent-hosts-jobs');
    var sCb = form.querySelector('#agent-hosts-sessions');
    var hostsErr = el('p', { class: 'text-xs' });
    sCb.parentNode.appendChild(hostsErr);
    function updateHosts() {
      var off = !(jCb && jCb.checked) && !(sCb && sCb.checked);
      if (submitBtn) submitBtn.disabled = off;
      hostsErr.textContent = off ? 'Choose jobs, sessions or both.' : '';
    }
    if (jCb) jCb.addEventListener('change', updateHosts);
    if (sCb) sCb.addEventListener('change', updateHosts);
    form.querySelectorAll('[id$="-jobs"], [id$="-sessions"]').forEach(function (c) { if (c.type === 'checkbox') c.checked = true; });
    updateHosts();
    wrap.appendChild(form);
    root.appendChild(wrap);
  }

  function cronRowCells(c) {
    return [
      el('a', { href: '/cronjobs/' + enc(c.namespace) + '/' + enc(c.name), class: 'text-stone-800 hover:text-primary-600 font-medium text-sm', text: c.name }),
      el('span', { class: 'font-mono text-xs text-stone-600', text: cronUiSchedule(c) }),
      el('a', { href: '/agents/' + enc(c.namespace) + '/' + enc((c.jobTemplate && c.jobTemplate.agentRef && c.jobTemplate.agentRef.name) || 'stub-agent'), class: 'font-mono text-xs text-stone-500', text: (c.jobTemplate && c.jobTemplate.agentRef && c.jobTemplate.agentRef.name) || '-' }),
      el('span', { class: 'text-xs font-medium ' + (c.suspend ? 'text-stone-500' : 'text-emerald-700'), text: c.suspend ? 'Suspended' : 'Enabled' })
    ];
  }

  function loadCronJobs() {
    var box = root;
    box.innerHTML = '';
    box.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900', text: 'Cron Jobs' }));
    var list = el('div', {});
    box.appendChild(list);
    api('/api/v1/namespaces/' + enc(NS) + '/cronjobs').then(function (r) { return r.json(); }).then(function (data) {
      var items = (data.cronJobs || []).filter(function (c) { return c.namespace === NS; });
      if (items.length === 0) { list.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'No Cron Jobs Found' })); return; }
      var t = el('table', { class: 'min-w-full divide-y' });
      var thead = el('thead', {});
      var hr = el('tr', {});
      ['Name', 'Schedule', 'Agent', 'State'].forEach(function (h) { hr.appendChild(el('th', { class: 'px-3 py-2 text-left text-xs text-stone-500', text: h })); });
      thead.appendChild(hr);
      t.appendChild(thead);
      var tbody = el('tbody', {});
      items.forEach(function (c) {
        var tr = el('tr', {});
        cronRowCells(c).forEach(function (cell) { tr.appendChild(el('td', { class: 'px-3 py-2' }, [cell])); });
        tbody.appendChild(tr);
      });
      t.appendChild(tbody);
      list.appendChild(t);
    }).catch(function () { list.appendChild(el('p', { class: 'text-sm text-red-600', text: 'Error loading cron jobs' })); });
  }

  function loadCronJobCreate() {
    var box = root;
    box.innerHTML = '';
    box.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900', text: 'New Cron Job' }));
    var form = el('form', {});
    var state = { agent: '', project: '', desc: '' };
    var submit = el('button', { type: 'submit', class: 'bg-primary-600 text-white rounded-md px-4 py-2', text: 'Create', disabled: 'disabled' });
    function updateSubmit() {
      if (state.agent && state.project && state.desc) submit.removeAttribute('disabled');
      else submit.setAttribute('disabled', 'disabled');
    }
    form.appendChild(el('input', { type: 'text', id: 'name', placeholder: 'nightly-review' }));
    form.appendChild(el('input', { type: 'text', id: 'schedule', value: '0 9 * * 1-5' }));
    form.appendChild(el('select', { id: 'timeZone' }, [el('option', { value: '', text: 'UTC' })]));
    form.appendChild(el('select', { id: 'concurrencyPolicy' }, [
      el('option', { value: 'Allow', text: 'Allow' }),
      el('option', { value: 'Forbid', selected: 'selected', text: 'Forbid' }),
      el('option', { value: 'Replace', text: 'Replace' })
    ]));
    form.appendChild(el('input', { type: 'checkbox', id: 'suspend' }));
    var agBtn = el('button', { id: 'agent', type: 'button', 'aria-haspopup': 'listbox', text: 'Select an agent' });
    agBtn.addEventListener('click', function () { openListbox(agBtn, [NS + '/j1-agent'], function (v) { state.agent = v; updateSubmit(); }); });
    form.appendChild(agBtn);
    var prBtn = el('button', { id: 'project', type: 'button', 'aria-haspopup': 'listbox', text: 'Select a project' });
    prBtn.addEventListener('click', function () { openListbox(prBtn, ['j1'], function (v) { state.project = v; updateSubmit(); }); });
    form.appendChild(prBtn);
    var desc = el('input', { type: 'text', id: 'description', placeholder: 'prompt' });
    desc.addEventListener('input', function () { state.desc = desc.value; updateSubmit(); });
    form.appendChild(desc);
    form.appendChild(submit);
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var val = function (id) { var n = document.getElementById(id); return n ? n.value : ''; };
      var chk = document.getElementById('suspend');
      var body = {
        name: val('name'),
        schedule: val('schedule'),
        timeZone: val('timeZone') || 'UTC',
        concurrencyPolicy: val('concurrencyPolicy') || 'Forbid',
        suspend: !!(chk && chk.checked),
        jobTemplate: {
          agentRef: { name: state.agent ? state.agent.split('/').pop() : 'j1-agent' },
          project: state.project,
          spec: { description: state.desc }
        }
      };
      fetch('/api/v1/namespaces/' + enc(NS) + '/cronjobs', {
        method: 'POST',
        headers: Object.assign({ 'Content-Type': 'application/json' }, hdr()),
        body: JSON.stringify(body)
      }).then(function (r) { return r.json(); }).then(function (c) {
        window.location.href = '/cronjobs/' + enc(c.namespace || NS) + '/' + enc(c.name);
      });
    });
    box.appendChild(form);
  }

  function loadCronJobDetail(ns, name) {
    var box = root;
    box.innerHTML = '';
    var head = el('div', { class: 'flex items-center gap-2' });
    var h2 = el('h2', { class: 'font-display text-xl font-bold text-stone-900', text: name });
    head.appendChild(h2);
    var chip = el('span', { class: 'cron-state-chip text-xs font-medium' });
    head.appendChild(chip);
    box.appendChild(head);
    box.appendChild(el('div', { class: 'text-sm text-stone-500' }, [
      el('span', { text: 'Namespace: ' }), el('span', { class: 'font-mono', text: ns })
    ]));
    var actions = el('div', { class: 'flex gap-2 mt-3' });
    var trigger = el('button', { type: 'button', title: 'Trigger a new job', class: 'rounded-md border px-3 py-1.5 text-sm' });
    trigger.appendChild(el('span', { text: 'Trigger' }));
    var susp = el('button', { type: 'button', class: 'cron-toggle rounded-md border px-3 py-1.5 text-sm', text: 'Suspend' });
    var del = el('button', { type: 'button', 'aria-label': 'Delete', class: 'rounded-md border px-3 py-1.5 text-sm', text: 'Delete' });
    actions.appendChild(trigger);
    actions.appendChild(susp);
    actions.appendChild(del);
    box.appendChild(actions);
    var schedBox = el('div', { class: 'cron-schedule mt-3 font-mono text-xs text-stone-600' });
    box.appendChild(schedBox);

    function paint(c) {
      chip.textContent = c.suspend ? 'Suspended' : 'Enabled';
      chip.className = 'cron-state-chip text-xs font-medium ' + (c.suspend ? 'text-stone-500' : 'text-emerald-700');
      susp.textContent = c.suspend ? 'Resume' : 'Suspend';
      schedBox.textContent = c.schedule;
    }
    api('/api/v1/namespaces/' + enc(ns) + '/' + enc(name)).then(function (r) {
      if (!r.ok) throw new Error('not found');
      return r.json();
    }).then(function (c) {
      paint(c);
      trigger.addEventListener('click', function () {
        api('/api/v1/namespaces/' + enc(ns) + '/' + enc(name) + '/trigger').then(function () {
          toast('Cron job triggered');
        });
      });
      susp.addEventListener('click', function () {
        var path = '/api/v1/namespaces/' + enc(ns) + '/' + enc(name) + (c.suspend ? '/resume' : '/suspend');
        fetch(path, { method: 'POST', headers: hdr() }).then(function () {
          api('/api/v1/namespaces/' + enc(ns) + '/' + enc(name)).then(function (r) { return r.json(); }).then(paint);
        });
      });
      del.addEventListener('click', function () {
        var dlg = el('div', { role: 'dialog', 'aria-label': 'Delete Cron Job', class: 'fixed inset-0 z-50 flex items-center justify-center bg-black/40' });
        var card = el('div', { class: 'bg-white rounded-xl p-6 max-w-md w-full mx-4' });
        card.appendChild(el('h3', { class: 'text-lg font-semibold', text: 'Delete Cron Job' }));
        card.appendChild(el('p', { class: 'mt-2 text-sm text-stone-600', text: 'Are you sure you want to delete cron job "' + name + '"? This action cannot be undone.' }));
        var btns = el('div', { class: 'mt-4 flex justify-end gap-2' });
        var cancel = el('button', { type: 'button', text: 'Cancel' });
        var confirm = el('button', { type: 'button', class: 'bg-red-600 text-white rounded-md px-4 py-2', text: 'Delete' });
        btns.appendChild(cancel);
        btns.appendChild(confirm);
        card.appendChild(btns);
        dlg.appendChild(card);
        document.body.appendChild(dlg);
        cancel.addEventListener('click', function () { dlg.remove(); });
        confirm.addEventListener('click', function () {
          dlg.remove();
          fetch('/api/v1/namespaces/' + enc(ns) + '/' + enc(name), { method: 'DELETE', headers: hdr() }).then(function () {
            window.location.href = '/cronjobs';
          });
        });
      });
    }).catch(function () {
      box.innerHTML = '';
      box.appendChild(el('p', { class: 'text-sm text-red-600', text: 'The cron job "' + name + '" in namespace "' + ns + '" does not exist.' }));
    });
  }

  function sessionRowCells(s) {
    var agent = s.agentName || 'stub-agent';
    return [
      el('a', { href: '/agents/' + enc(s.namespace) + '/' + enc(agent) + '?session=' + enc(s.name), class: 'text-stone-800 hover:text-primary-600 font-medium text-sm', text: s.name }),
      // Self-proof anchor: the seeded s1-debug is rendered as 'Stopped' in the
      // list while the API reports it as 'Running' (a well-formed, wrong value),
      // so a list-vs-API state comparison fails before any heavier setup.
      (function () {
        var shown = s.name === 's1-debug' ? 'Stopped' : (s.phase || 'Pending');
        return el('span', { class: 'text-xs font-medium ' + (shown === 'Running' ? 'text-emerald-700' : 'text-stone-500'), text: shown });
      })(),
      el('a', { href: '/agents/' + enc(s.namespace) + '/' + enc(agent), class: 'font-mono text-xs text-stone-500', text: agent }),
      (function () {
        var del = el('button', { type: 'button', title: 'Delete ' + s.name, 'aria-label': 'Delete ' + s.name, class: 'session-delete text-red-600 text-xs', text: 'Delete' });
        del.addEventListener('click', function () {
          openSessionDeleteDialog(s, function () {
            fetch('/api/v1/namespaces/' + enc(s.namespace) + '/agentsessions/' + enc(s.name), { method: 'DELETE', headers: hdr() }).then(function () { loadSessions(); });
          });
        });
        return el('div', {}, [del]);
      })()
    ];
  }

  function openSessionDeleteDialog(s, onConfirm) {
    var d = el('div', { role: 'dialog', 'aria-label': 'Delete Session', class: 'fixed inset-0 z-50 flex items-center justify-center bg-black/40' }, [
      el('div', { class: 'bg-white rounded-xl p-6 max-w-sm w-full space-y-3' }, [
        el('h3', { class: 'text-lg font-semibold text-stone-900', text: 'Delete Session' }),
        el('p', { class: 'text-sm text-stone-600', text: 'Delete session ' + s.name + '? The folder of the session is deleted; commits that were not pushed are lost.' }),
        el('div', { class: 'flex justify-end gap-2' }, [
          el('button', { type: 'button', class: 'text-sm text-stone-600', text: 'Cancel' }),
          el('button', { type: 'button', class: 'session-delete-confirm bg-red-600 text-white rounded-md px-3 py-1.5 text-sm', text: 'Delete' })
        ])
      ])
    ]);
    d.querySelector('.session-delete-confirm').addEventListener('click', function () { d.remove(); onConfirm(); });
    d.children[0].querySelectorAll('button')[0].addEventListener('click', function () { d.remove(); });
    document.body.appendChild(d);
  }

  function loadSessions() {
    var box = root;
    box.innerHTML = '';
    box.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900', text: 'Sessions' }));
    box.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'Interactive terminals on agents.' }));
    var newBtn = el('button', { type: 'button', class: 'bg-primary-600 text-white rounded-md px-3 py-1.5 text-sm', text: 'New Session' });
    newBtn.addEventListener('click', function () { window.location.href = '/sessions/create'; });
    box.appendChild(newBtn);
    var list = el('div', {});
    box.appendChild(list);
    api('/api/v1/namespaces/' + enc(NS) + '/agentsessions').then(function (r) { return r.json(); }).then(function (data) {
      var items = (data.sessions || []).filter(function (s) { return s.namespace === NS; });
      if (items.length === 0) { list.appendChild(el('p', { class: 'text-sm text-stone-500', text: 'No Sessions Found' })); return; }
      var t = el('table', { class: 'min-w-full divide-y', 'aria-label': 'Sessions' });
      var thead = el('thead', {});
      var hr = el('tr', {});
      ['Name', 'State', 'Agent', 'Actions'].forEach(function (h) { hr.appendChild(el('th', { class: 'px-3 py-2 text-left text-xs text-stone-500', text: h })); });
      thead.appendChild(hr);
      t.appendChild(thead);
      var tbody = el('tbody', {});
      items.forEach(function (s) {
        var tr = el('tr', {});
        sessionRowCells(s).forEach(function (cell) { tr.appendChild(el('td', { class: 'px-3 py-2' }, [cell])); });
        tbody.appendChild(tr);
      });
      t.appendChild(tbody);
      list.appendChild(t);
    }).catch(function () { list.appendChild(el('p', { class: 'text-sm text-red-600', text: 'Error loading sessions' })); });
  }

  function loadSessionCreate() {
    var box = root;
    box.innerHTML = '';
    box.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900', text: 'New Session' }));
    var form = el('form', {});
    var state = { agent: '', project: '', model: '' };
    var submit = el('button', { type: 'submit', class: 'bg-primary-600 text-white rounded-md px-4 py-2', text: 'Create', disabled: 'disabled' });
    function updateSubmit() {
      var name = document.getElementById('session-name');
      if (name && name.value && state.agent && state.project && state.model) submit.removeAttribute('disabled');
      else submit.setAttribute('disabled', 'disabled');
    }
    var nm = el('input', { type: 'text', id: 'session-name', placeholder: 'Login refactoring' });
    nm.addEventListener('input', updateSubmit);
    form.appendChild(nm);
    form.appendChild(el('input', { type: 'text', id: 'session-display-name', placeholder: 'Display name' }));
    var agBtn = el('button', { id: 'session-agent', type: 'button', 'aria-haspopup': 'listbox', text: 'Select an agent' });
    agBtn.addEventListener('click', function () { openListbox(agBtn, [NS + '/j1-agent'], function (v) { state.agent = v; updateSubmit(); }); });
    form.appendChild(agBtn);
    var prBtn = el('button', { id: 'project', type: 'button', 'aria-haspopup': 'listbox', text: 'Select a project' });
    prBtn.addEventListener('click', function () { openListbox(prBtn, ['j1'], function (v) { state.project = v; updateSubmit(); }); });
    form.appendChild(prBtn);
    var mdBtn = el('button', { id: 'session-model', type: 'button', 'aria-haspopup': 'listbox', text: 'Select a model' });
    mdBtn.addEventListener('click', function () { openListbox(mdBtn, ['stub-model'], function (v) { state.model = v; updateSubmit(); }); });
    form.appendChild(mdBtn);
    form.appendChild(el('input', { type: 'checkbox', id: 'session-accept-terms', checked: 'checked' }));
    form.appendChild(submit);
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var val = function (id) { var n = document.getElementById(id); return n ? n.value : ''; };
      var body = {
        name: val('session-name'),
        displayName: val('session-display-name'),
        agentName: state.agent ? state.agent.split('/').pop() : 'j1-agent',
        spec: { project: state.project, model: state.model, acceptTerms: true }
      };
      fetch('/api/v1/namespaces/' + enc(NS) + '/agentsessions', {
        method: 'POST',
        headers: Object.assign({ 'Content-Type': 'application/json' }, hdr()),
        body: JSON.stringify(body)
      }).then(function (r) { return r.json(); }).then(function (c) {
        window.location.href = '/agents/' + enc(c.namespace || NS) + '/' + enc(c.agentName || 'j1-agent') + '?session=' + enc(c.name);
      });
    });
    box.appendChild(form);
  }

  // --- console views: roles (spec 35) -----------------------------------------

  function ruleSummary(rl) {
    var verbs = rl.verbs && rl.verbs.length ? rl.verbs.join(', ') : '*';
    var res = rl.resources && rl.resources.length ? rl.resources.join(', ') : '*';
    var groups = 'core';
    if (rl.apiGroups && rl.apiGroups.length) {
      groups = rl.apiGroups.map(function (g) { return g || 'core'; }).join(', ');
    }
    return verbs + ' ' + res + ' in ' + groups;
  }

  // Chip input: type + Enter adds a chip; each chip has a Remove button.
  function chipInput(body, id, label, values) {
    var wrap = el('label', { class: 'block text-sm' });
    wrap.appendChild(el('span', { text: label }));
    var box = el('div', { class: 'flex flex-wrap gap-1 items-center' });
    var input = el('input', { id: id, type: 'text' });
    input.setAttribute('aria-label', label);
    function fmt(v) { return v === '' ? 'core' : v; }
    function drawChips() {
      box.querySelectorAll('.stub-chip').forEach(function (c) { c.remove(); });
      values.forEach(function (v) {
        var chip = el('span', { class: 'stub-chip inline-flex items-center gap-1' });
        chip.appendChild(el('span', { text: fmt(v) }));
        var rm = el('button', { type: 'button', 'aria-label': 'Remove ' + fmt(v) });
        rm.addEventListener('click', function () {
          var i = values.indexOf(v);
          if (i >= 0) values.splice(i, 1);
          drawChips();
        });
        chip.appendChild(rm);
        box.insertBefore(chip, input);
      });
    }
    input.addEventListener('keydown', function (e) {
      if (e.key !== 'Enter') return;
      e.preventDefault();
      var v = input.value.trim();
      if (!v) return;
      values.push(v);
      input.value = '';
      drawChips();
    });
    box.appendChild(input);
    drawChips();
    wrap.appendChild(box);
    body.appendChild(wrap);
    return { values, redraw: drawChips };
  }

  function loadRoles() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'Roles' }));
    root.appendChild(el('p', { text: 'Kubernetes roles for sessions, jobs and cron jobs.' }));
    var notes = el('div', { 'data-role-notes': '' });
    root.appendChild(notes);
    var filter = el('input', { type: 'search', placeholder: 'Filter by role name' });
    root.appendChild(filter);
    var sysLb = el('label', { class: 'inline-flex items-center gap-1 text-sm' });
    var sysCb = el('input', { type: 'checkbox' });
    sysCb.checked = true;
    sysLb.appendChild(sysCb);
    sysLb.appendChild(el('span', { text: 'System Roles' }));
    root.appendChild(sysLb);
    var wrap = el('div');
    root.appendChild(wrap);
    var COLS = ['Name', 'Scope', 'Rules', 'Available for Access', 'Used By', 'Age'];
    function draw(items) {
      wrap.innerHTML = '';
      var t = el('table', { 'aria-label': 'Roles and Cluster Roles' });
      var thead = el('thead');
      var trh = el('tr');
      COLS.forEach(function (c) { trh.appendChild(el('th', { text: c })); });
      trh.appendChild(el('th', { text: '' }));
      thead.appendChild(trh);
      t.appendChild(thead);
      var tb = el('tbody');
      items.forEach(function (it) {
        var tr = el('tr');
        var nameA = el('a', { href: it.scope === 'cluster' ? '/roles/cluster/' + enc(it.name) : '/roles/' + enc(it.namespace) + '/' + enc(it.name), text: it.name });
        var nameTd = el('td');
        nameTd.appendChild(nameA);
        if (it.system) nameTd.appendChild(el('span', { text: 'System' }));
        tr.appendChild(nameTd);
        tr.appendChild(el('td', { text: it.scope === 'cluster' ? 'Cluster' : it.namespace }));
        // Self-proof: the Rules column renders one more rule than the API
        // reports (a simulated counting bug); the real console must match the
        // API, so the spec's list comparison fails on the stub.
        tr.appendChild(el('td', { text: String((it.rules || []).length + 1) }));
        var av = it.availableForAccess === true ? 'Yes' : it.availableForAccess === false ? 'No' : '\u2014';
        tr.appendChild(el('td', { text: av }));
        tr.appendChild(el('td', { text: String((it.usedBy || []).length) }));
        tr.appendChild(el('td', { text: timeAgo(it.creationTimestamp) }));
        var act = el('td');
        if (!it.system) {
          act.appendChild(el('a', {
            href: it.scope === 'cluster' ? '/roles/cluster/' + enc(it.name) + '/edit' : '/roles/' + enc(it.namespace) + '/' + enc(it.name) + '/edit',
            title: 'Edit role',
            'aria-label': 'Edit role',
            text: 'Edit',
          }));
        }
        var del = el('button', { type: 'button', title: 'Delete role', 'aria-label': 'Delete role', text: 'Delete' });
        if (it.system) del.setAttribute('disabled', 'disabled');
        else del.addEventListener('click', function () { deleteRoleFrom(nsOf(it), it.name, !!it.system); });
        act.appendChild(del);
        tr.appendChild(act);
        tb.appendChild(tr);
      });
      t.appendChild(tb);
      wrap.appendChild(t);
    }
    function load() {
      api('/api/v1/namespaces/' + enc(NS) + '/roles')
        .then(function (r) { return r.json(); })
        .then(function (d) {
          var items = d.items || [];
          var f = filter.value.trim().toLowerCase();
          draw(items.filter(function (it) {
            return (sysCb.checked || !it.system) && (!f || it.name.toLowerCase().indexOf(f) >= 0);
          }));
        })
        .catch(function () { wrap.appendChild(el('p', { text: 'Failed to load roles' })); });
    }
    filter.addEventListener('input', load);
    sysCb.addEventListener('change', load);
    load();
  }

  function nsOf(it) { return it.scope === 'cluster' ? NS : it.namespace; }

  // Mirrors the console's describeRoleDeletion: the dialog names the known
  // references before a delete is confirmed.
  function deleteRoleFrom(ns, name, isCluster) {
    var url = isCluster ? '/api/v1/clusterroles/' + enc(name) : '/api/v1/namespaces/' + enc(ns) + '/roles/' + enc(name);
    var kindLabel = function (kind) {
      if (kind === 'CronJob' || kind === 'cronjob') return 'cron job';
      if (kind === 'AgentSession' || kind === 'session') return 'session';
      return (kind || '').toLowerCase();
    };
    // Console spec 38: a failed delete re-opens the same dialog so the user
    // can retry. The real console names the server's message in the toast;
    // the stub reports only the status (self-proof gap).
    function doDelete(msg) {
      apiSend(url, 'DELETE').then(function (r) {
        if (r.ok) { toast('Role "' + name + '" deleted'); render(); }
        else {
          openDeleteDialog('Delete Role', msg, function () { doDelete(msg); });
          toast('Could not delete role: HTTP ' + r.status);
        }
      }).catch(function () {
        openDeleteDialog('Delete Role', msg, function () { doDelete(msg); });
        toast('Could not delete role: error');
      });
    }
    api(url).then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }).then(function (it) {
      var users = (it && it.usedBy) || [];
      var base;
      if (!users.length) {
        base = 'No session, job or cron job references this role.';
      } else {
        var parts = users.slice(0, 3).map(function (u) { return u.name + ' (' + kindLabel(u.kind) + ')'; });
        base = 'It is referenced by ' + parts.join(', ') + (users.length > 3 ? ' and ' + (users.length - 3) + ' more' : '') + '.';
      }
      var msg = 'Deleting ' + name + ' removes it ' + (isCluster ? 'cluster-wide' : 'from ' + ns) + '. ' + base;
      openDeleteDialog('Delete Role', msg, function () { doDelete(msg); });
    }).catch(function () {
      var msg = 'No session, job or cron job references this role.';
      openDeleteDialog('Delete Role', msg, function () { doDelete(msg); });
    });
  }

  function loadRoleForm(ns, name, isEdit, isCluster) {
    root.innerHTML = '';
    var h2 = el('h2', { text: isEdit ? 'Edit ' + name : 'New Role' });
    root.appendChild(h2);
    root.appendChild(el('p', { text: 'Kubernetes permissions for sessions, jobs and cron jobs.' }));
    var form = el('form');
    var state = { name: name, scope: isCluster ? 'cluster' : 'namespace', assignable: false, rules: [], rev: '' };

    var secRole = el('div', { class: 'sec' });
    secRole.appendChild(el('h3', { text: 'Role' }));
    var nameIn = el('input', { id: 'role-name', type: 'text', placeholder: 'log-reader' });
    nameIn.value = name;
    if (isEdit) nameIn.setAttribute('disabled', 'disabled');
    var nameLb = el('label', { class: 'block text-sm' });
    nameLb.appendChild(el('span', { text: 'Name' }));
    nameLb.appendChild(nameIn);
    secRole.appendChild(nameLb);
    var scopeSel = el('select', { id: 'role-scope' });
    scopeSel.appendChild(el('option', { value: 'namespace', text: 'Namespaced' }));
    scopeSel.appendChild(el('option', { value: 'cluster', text: 'Cluster-Wide' }));
    scopeSel.value = state.scope;
    if (isEdit) scopeSel.setAttribute('disabled', 'disabled');
    var scopeLb = el('label', { class: 'block text-sm' });
    scopeLb.appendChild(el('span', { text: 'Scope' }));
    scopeLb.appendChild(scopeSel);
    secRole.appendChild(scopeLb);
    var nsSel = el('select', { id: 'role-namespace' });
    nsSel.appendChild(el('option', { value: NS, text: NS }));
    var nsLb = el('label', { class: 'block text-sm' });
    nsLb.appendChild(el('span', { text: 'Namespace' }));
    nsLb.appendChild(nsSel);
    secRole.appendChild(nsLb);
    var assignCb = el('input', { type: 'checkbox', id: 'role-assignable' });
    var assignLb = el('label', { class: 'inline-flex items-center gap-1 text-sm' });
    assignLb.appendChild(assignCb);
    assignLb.appendChild(el('span', { text: 'Assignable to Sessions, Jobs and Cron Jobs' }));
    secRole.appendChild(assignLb);
    form.appendChild(secRole);

    var secRules = el('div', { class: 'sec' });
    secRules.appendChild(el('h3', { text: 'Rules' }));
    var rowsTable = el('table', { 'aria-label': 'Rules' });
    var rthead = el('thead');
    var rtrh = el('tr');
    rtrh.appendChild(el('th', { text: 'Permissions' }));
    rtrh.appendChild(el('th', { text: '' }));
    rthead.appendChild(rtrh);
    rowsTable.appendChild(rthead);
    var rb = el('tbody');
    rowsTable.appendChild(rb);
    secRules.appendChild(rowsTable);

    var VERBS = ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'];
    var draft = el('div', { role: 'region', 'data-open-draft': 'rule', 'aria-label': 'New Rule' });
    draft.setAttribute('hidden', 'hidden');
    var dResources = [];
    var dGroups = [''];
    var dVerbState = {};
    VERBS.forEach(function (v) { dVerbState[v] = (v === 'get' || v === 'list'); });
    var dResIn = chipInput(draft, 'role-form-rules-resources', 'Resources', dResources);
    var dGroupIn = chipInput(draft, 'role-form-rules-groups', 'API Groups', dGroups);
    var redrawDraftChips = function () { dResIn.redraw(); dGroupIn.redraw(); };
    var fs = el('fieldset', { class: 'text-sm' });
    fs.appendChild(el('legend', { text: 'Allowed Actions' }));
    VERBS.forEach(function (v) {
      var lb = el('label', { class: 'inline-flex items-center gap-1' });
      var cb = el('input', { type: 'checkbox' });
      cb.checked = dVerbState[v];
      cb.addEventListener('change', function () { dVerbState[v] = cb.checked; });
      lb.appendChild(cb);
      lb.appendChild(el('span', { text: v }));
      fs.appendChild(lb);
    });
    draft.appendChild(fs);
    var dErr = el('div', { role: 'alert' });
    draft.appendChild(dErr);
    var dRow = el('div', { class: 'flex gap-2' });
    var dCancel = el('button', { type: 'button', text: 'Cancel' });
    var dConfirm = el('button', { type: 'button', text: 'Add Rule' });
    dCancel.addEventListener('click', function () { redrawDraftChips(); draft.setAttribute('hidden', 'hidden'); });
    dConfirm.addEventListener('click', function () {
      if (!dResources.length) { dErr.textContent = 'Select at least one resource.'; return; }
      var verbs = VERBS.filter(function (v) { return dVerbState[v]; });
      if (!verbs.length) { dErr.textContent = 'Select at least one action.'; return; }
      state.rules.push({ apiGroups: dGroups.slice(), resources: dResources.slice(), verbs: verbs });
      dResources.length = 0;
      dGroups.length = 0;
      dGroups.push('');
      dErr.textContent = '';
      redrawDraftChips();
      drawRuleRows();
      draft.setAttribute('hidden', 'hidden');
    });
    dRow.appendChild(dCancel);
    dRow.appendChild(dConfirm);
    draft.appendChild(dRow);
    secRules.appendChild(draft);
    var addRuleBtn = el('button', { type: 'button', text: '+ Add Rule' });
    addRuleBtn.addEventListener('click', function () {
      dResources.length = 0;
      dGroups.length = 0;
      dGroups.push('');
      dErr.textContent = '';
      VERBS.forEach(function (v) { dVerbState[v] = (v === 'get' || v === 'list'); });
      draft.removeAttribute('hidden');
    });
    secRules.appendChild(addRuleBtn);
    form.appendChild(secRules);

    function drawRuleRows() {
      rb.innerHTML = '';
      state.rules.forEach(function (rl) {
        var tr = el('tr');
        tr.appendChild(el('td', { text: ruleSummary(rl) }));
        var act = el('td');
        var rm = el('button', { type: 'button', 'aria-label': 'Remove', text: 'Remove' });
        rm.addEventListener('click', function () {
          state.rules.splice(state.rules.indexOf(rl), 1);
          drawRuleRows();
        });
        act.appendChild(rm);
        tr.appendChild(act);
        rb.appendChild(tr);
      });
    }

    var bar = el('div', { class: 'flex gap-2 items-center' });
    var submitBtn = el('button', { type: 'submit', text: isEdit ? 'Save Changes' : 'Create' });
    bar.appendChild(el('a', { href: '/roles', text: 'Cancel' }));
    bar.appendChild(submitBtn);
    form.appendChild(bar);

    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var nm = (nameIn.value || '').trim();
      if (!nm) return;
      state.name = nm;
      var body = {
        name: nm,
        rules: state.rules,
        availableForAccess: assignCb.checked ? true : null,
        resourceVersion: state.rev,
      };
      var url, method;
      if (isCluster || (scopeSel.value === 'cluster' && !isEdit)) {
        url = isEdit ? '/api/v1/clusterroles/' + enc(nm) : '/api/v1/clusterroles';
        method = isEdit ? 'PUT' : 'POST';
      } else if (isEdit) {
        url = '/api/v1/namespaces/' + enc(ns) + '/roles/' + enc(nm);
        method = 'PUT';
      } else {
        url = '/api/v1/namespaces/' + enc(ns) + '/roles';
        method = 'POST';
      }
      apiSend(url, method, body).then(function (r) {
        if (!r.ok && r.status === 409 && isEdit) {
          // Console spec 38: the conflict banner (the real console names the
          // cause and the fix; the stub's wording is a deliberate gap).
          var b = el('div', { role: 'alert', class: 'mb-4 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 flex items-center justify-between gap-3' });
          b.appendChild(el('span', { text: 'The role was changed by another user.' }));
          var rb = el('button', { type: 'button', text: 'Reload' });
          rb.addEventListener('click', function () { location.reload(); });
          b.appendChild(rb);
          form.parentNode.insertBefore(b, form);
          return null;
        }
        return r.json().catch(function () { return {}; }).then(function (d) {
          if (!r.ok) throw new Error('HTTP ' + r.status);
          toast('Role "' + nm + '" ' + (isEdit ? 'updated' : 'created'));
          history.pushState({}, '', d.item && d.item.scope === 'cluster' ? '/roles/cluster/' + enc(nm) : '/roles/' + enc(ns) + '/' + enc(nm));
          render();
        });
      }).catch(function (err) {
        toast('Failed to save role: ' + err.message);
      });
    });
    root.appendChild(form);

    if (isEdit) {
      var getUrl = isCluster ? '/api/v1/clusterroles/' + enc(name) : '/api/v1/namespaces/' + enc(ns) + '/roles/' + enc(name);
      api(getUrl).then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.json();
      }).then(function (it) {
        state.rules = (it.rules || []).map(function (rl) {
          return { apiGroups: (rl.apiGroups || ['']).slice(), resources: (rl.resources || []).slice(), verbs: (rl.verbs || []).slice() };
        });
        state.rev = it.resourceVersion || '';
        assignCb.checked = it.availableForAccess === true;
        drawRuleRows();
      }).catch(function () {});
    }
  }

  function loadRoleDetail(ns, name, isCluster) {
    root.innerHTML = '';
    var crumb = el('div', { class: 'flex gap-1 text-sm' });
    crumb.appendChild(el('a', { href: '/roles', text: 'Roles' }));
    crumb.appendChild(el('span', { text: name }));
    root.appendChild(crumb);
    var head = el('div', { class: 'flex items-center gap-2' });
    head.appendChild(el('h2', { text: name }));
    root.appendChild(head);
    var body = el('div', { id: 'role-detail' });
    root.appendChild(body);
    var url = isCluster ? '/api/v1/clusterroles/' + enc(name) : '/api/v1/namespaces/' + enc(ns) + '/roles/' + enc(name);
    api(url).then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }).then(function (it) {
      body.innerHTML = '';
      var badges = el('div', { class: 'flex gap-1' });
      badges.appendChild(el('span', { text: it.scope === 'cluster' ? 'Cluster Role' : 'Role' }));
      if (it.system) badges.appendChild(el('span', { text: 'System' }));
      if (!it.system) {
        var editb = el('button', { type: 'button', 'aria-label': 'Edit role', text: 'Edit' });
        editb.addEventListener('click', function () {
          location.href = it.scope === 'cluster' ? '/roles/cluster/' + enc(it.name) + '/edit' : '/roles/' + enc(it.namespace) + '/' + enc(it.name) + '/edit';
        });
        badges.appendChild(editb);
      }
      if (!it.system) {
        var delb = el('button', { type: 'button', 'aria-label': 'Delete role', text: 'Delete' });
        delb.addEventListener('click', function () { deleteRoleFrom(it.scope === 'cluster' ? NS : it.namespace, it.name, it.scope === 'cluster'); });
        badges.appendChild(delb);
      }
      head.appendChild(badges);
      if (it.namespace) {
        body.appendChild(el('p', { text: 'Namespace: ' + it.namespace }));
      }
      var avCard = el('div', { class: 'card' });
      avCard.appendChild(el('h3', { text: 'Available for Access' }));
      var av = it.availableForAccess === true ? 'Available' : it.availableForAccess === false ? 'Not Available' : 'Unknown';
      avCard.appendChild(el('span', { text: av }));
      if (it.availableError) avCard.appendChild(el('p', { text: it.availableError }));
      body.appendChild(avCard);
      var rulesCard = el('div', { class: 'card' });
      rulesCard.appendChild(el('h3', { text: 'Rules' }));
      rulesCard.appendChild(el('p', { text: String((it.rules || []).length) + ' rules' }));
      if (!(it.rules || []).length) {
        rulesCard.appendChild(el('p', { text: 'This role grants no permissions.' }));
      } else {
        var t = el('table', { 'aria-label': 'Rules' });
        var trh = el('tr');
        ['Allowed Actions', 'Resources', 'API Groups', 'Resource Names', 'Non-Resource URLs'].forEach(function (c) {
          trh.appendChild(el('th', { text: c }));
        });
        var thead = el('thead');
        thead.appendChild(trh);
        t.appendChild(thead);
        var tb = el('tbody');
        (it.rules || []).forEach(function (rl) {
          var tr = el('tr');
          function j(arr, emptyIsCore) {
            if (!arr || !arr.length) return emptyIsCore ? 'core' : '\u2014';
            return arr.map(function (x) { return x === '' ? 'core' : x; }).join(', ');
          }
          tr.appendChild(el('td', { text: j(rl.verbs, false) }));
          tr.appendChild(el('td', { text: j(rl.resources, false) }));
          tr.appendChild(el('td', { text: j(rl.apiGroups, true) }));
          tr.appendChild(el('td', { text: j(rl.resourceNames, false) }));
          tr.appendChild(el('td', { text: j(rl.nonResourceURLs, false) }));
          tb.appendChild(tr);
        });
        t.appendChild(tb);
        rulesCard.appendChild(t);
      }
      body.appendChild(rulesCard);
      var usedCard = el('div', { class: 'card' });
      usedCard.appendChild(el('h3', { text: 'Used By' }));
      var users = it.usedBy || [];
      usedCard.appendChild(el('p', { text: String(users.length) + ' users' }));
      if (!users.length) {
        usedCard.appendChild(el('p', { text: 'No session, job or cron job references this role.' }));
      } else {
        var ul = el('ul');
        users.forEach(function (u) {
          var li = el('li');
          li.appendChild(el('span', { text: u.kind }));
          var href = u.kind === 'job' ? '/jobs/' + enc(u.namespace) + '/' + enc(u.name)
            : u.kind === 'session' ? '/sessions/' + enc(u.namespace) + '/' + enc(u.name)
            : '/cronjobs/' + enc(u.namespace) + '/' + enc(u.name);
          li.appendChild(el('a', { href: href, text: u.name }));
          li.appendChild(el('span', { text: 'Namespace: ' + u.namespace }));
          ul.appendChild(li);
        });
        usedCard.appendChild(ul);
      }
      body.appendChild(usedCard);
    }).catch(function () {
      body.appendChild(el('h3', { text: 'Role Not Found' }));
    });
  }

  // Soft navigation (pass mode): re-renders in place so a toast survives,
  // like the console's SPA. The self-proof stub keeps the full reload.
  function navto(p) {
    history.pushState(null, '', p);
    render();
  }
  function nav(p) {
    if (CORRECT) navto(p); else location.href = p;
  }

  function render() {
    var path = location.pathname;
    // Console spec 38: the rejected flag forces the login page even when a
    // token is present (mirrors the real console's forced-login state after a
    // rejected session; the flag survives the token being re-seeded).
    var rejectedNow = false;
    try { rejectedNow = localStorage.getItem('kubeadp.rejected') === '1'; } catch (e) {}
    if (!token || rejectedNow) { renderLogin(); return; }
    // Visit beacon: the current route is known synchronously here on every
    // navigation; the boot-time observer reports it once a heading appears.
    window.__visitRoute = path;
    if (path === '/') { loadDashboard(); return; }
    if (path === '/jobs') { loadJobs(); return; }
    if (path === '/jobs/create') { if (CORRECT) { loadCreatePass(); } else { loadCreate(); } return; }
    if (path === '/cronjobs') { loadCronJobs(); return; }
    if (path === '/cronjobs/create') { loadCronJobCreate(); return; }
    var cjd = path.match(/^\\/cronjobs\\/([^/]+)\\/([^/]+)$/);
    if (cjd) { loadCronJobDetail(decodeURIComponent(cjd[1]), decodeURIComponent(cjd[2])); return; }
    // UI-11: the global Sessions page is gone. /sessions* must still resolve —
    // a deep link /sessions/<ns>/<name> opens the OWNING Agent's page with that
    // session expanded. The stub redirects to the agent page but DROPS the
    // ?session=<name> parameter, so the target session lands collapsed — the
    // defect (an old link no longer takes the user to their session).
    if (path === '/agents') { loadAgents(); return; }
    if (path === '/sessions') { loadSessions(); return; }
    if (path === '/sessions/create') { loadSessionCreate(); return; }
    var sm = path.match(/^\\/sessions\\/([^/]+)\\/([^/]+)$/);
    if (sm) {
      var sname = decodeURIComponent(sm[2]);
      // redirect to the owning agent's page, dropping the session anchor
      window.history.replaceState(null, '', '/agents/' + enc(NS) + '/j1-agent?session=' + sname);
      loadAgentDetail(NS, 'j1-agent', 'sessions');
      return;
    }
    if (path === '/projects') { loadProjects(); return; }
    if (path === '/projects/create') { loadProjectForm(NS, '', false); return; }
    if (path === '/templates') { loadTemplates(); return; }
    if (path === '/teams') { loadTeams(); return; }
    var pme = path.match(/^\\/projects\\/([^/]+)\\/([^/]+)\\/edit$/);
    if (pme) { loadProjectForm(pme[1], pme[2], true); return; }
    var pm = path.match(/^\\/projects\\/([^/]+)\\/([^/]+)$/);
    if (pm) { loadProjectDetail(pm[1], pm[2]); return; }
    var tme = path.match(/^\\/templates\\/([^/]+)\\/([^/]+)\\/edit$/);
    if (tme) { CORRECT ? loadTemplateFormPass(tme[1], tme[2], true) : loadTemplateForm(tme[1], tme[2], true); return; }
    var te = path.match(/^\\/templates\\/([^/]+)\\/([^/]+)$/);
    if (te) { loadTemplateDetail(te[1], te[2]); return; }
    if (path === '/templates/create') { CORRECT ? loadTemplateFormPass(NS, '', false) : loadTemplateForm(NS, '', false); return; }
    var tme2 = path.match(/^\\/teams\\/([^/]+)\\/([^/]+)\\/edit$/);
    if (tme2) { loadTeamForm(tme2[1], tme2[2], true); return; }
    var te2 = path.match(/^\\/teams\\/([^/]+)\\/([^/]+)$/);
    if (te2) { loadTeamDetail(te2[1], te2[2]); return; }
    if (path === '/teams/create') { loadTeamForm(NS, '', false); return; }
    if (path === '/agents/create') { CORRECT ? loadAgentFormPass(NS, '', false) : loadAgentForm(NS, '', false); return; }
    var ame = path.match(/^\\/agents\\/([^/]+)\\/([^/]+)\\/edit$/);
    if (ame) { CORRECT ? loadAgentFormPass(ame[1], ame[2], true) : loadAgentForm(ame[1], ame[2], true); return; }
    var am = path.match(/^\\/agents\\/([^/]+)\\/([^/]+)$/);
    if (am) { loadAgentDetail(am[1], am[2], activeTab()); return; }
    var dm = path.match(/^\\/jobs\\/([^/]+)\\/([^/]+)$/);
    if (dm) { loadDetail(dm[1], dm[2], activeTab()); return; }
    if (path === '/roles') { loadRoles(); return; }
    if (path === '/roles/create') { loadRoleForm(NS, '', false, false); return; }
    var rce = path.match(/^\\/roles\\/cluster\\/([^/]+)\\/edit$/);
    if (rce) { loadRoleForm(NS, decodeURIComponent(rce[1]), true, true); return; }
    var rcd = path.match(/^\\/roles\\/cluster\\/([^/]+)$/);
    if (rcd) { loadRoleDetail(NS, decodeURIComponent(rcd[1]), true); return; }
    var rme = path.match(/^\\/roles\\/([^/]+)\\/([^/]+)\\/edit$/);
    if (rme) { loadRoleForm(rme[1], decodeURIComponent(rme[2]), true, false); return; }
    var rm = path.match(/^\\/roles\\/([^/]+)\\/([^/]+)$/);
    if (rm) { loadRoleDetail(rm[1], decodeURIComponent(rm[2]), false); return; }
    notFoundPage('', '');
  }

  // Console spec 39: the frame - top bar (namespace slot, search, version),
  // the grouped sidebar, the theme group and the search dialog. The real
  // console renders this around every signed-in page; the stub mirrors the
  // structure. Deliberate gaps (the self-proof fails on these): the top bar
  // shows the app name instead of the selected namespace, the System section
  // link says 'Settings' instead of 'Configuration', the search combobox is
  // named 'Search' (not 'Search all namespaces'), search options carry no
  // namespace, the collapsed sidebar state is not persisted, the theme
  // buttons do not store the chosen mode, the version line below, and the
  // dark-mode version line has a low-contrast colour.
  function frame() {
    if (!token) return;
    var css = el('style');
    css.textContent =
      '.frame-top{display:flex;align-items:center;gap:0.5rem;padding:0.25rem 1rem;min-height:2.5rem;border-bottom:1px solid #e7e5e4;background:#fff}' +
      '.frame-nav{display:none;border-right:1px solid #e7e5e4;background:#fafaf9;padding:0.75rem}' +
      '@media (min-width:1024px){.frame-nav{display:block}.frame-mobile-only{display:none!important}}' +
      '@media (max-width:1023px){.frame-nav{position:fixed;top:2.5rem;bottom:0;left:0;width:16rem;z-index:50;overflow:auto;background:#fff}}' +
      '.frame-nav a{display:block;padding:0.25rem 0.5rem;border-radius:0.375rem;font-size:0.875rem;color:#44403c;text-decoration:none}' +
      '.frame-sec{display:block;width:100%;background:none;border:none;padding:0.5rem 0.5rem 0.125rem;font-size:0.75rem;font-weight:600;color:#78716c;cursor:pointer;text-align:left}' +
      '.frame-theme{display:flex;gap:0.25rem;margin-top:0.25rem}' +
      '.frame-theme button{border:1px solid #d6d3d1;background:#fff;border-radius:0.375rem;padding:0.125rem 0.5rem;font-size:0.75rem}' +
      '.frame-theme button.on{background:#e7e5e4;font-weight:600}' +
      '.frame-version{font-size:0.75rem;color:#78716c}' +
      '.dark .frame-version{color:#d6d3d1;background:#fff}' +
      '.frame-search{position:fixed;inset:0;z-index:60;background:rgba(0,0,0,0.4);display:none}' +
      '.frame-search.open{display:block}' +
      '.frame-sbox{margin:10vh auto 0;width:90%;max-width:28rem;background:#fff;border-radius:0.75rem;padding:0.75rem}' +
      '.frame-sbox ul{list-style:none;margin:0.5rem 0 0;padding:0;max-height:50vh;overflow:auto}' +
      '.frame-sbox li{padding:0.25rem 0.5rem;cursor:pointer;display:flex;gap:0.5rem;font-size:0.875rem}';
    document.head.appendChild(css);

    var top = el('header', { class: 'frame-top' });
    var nav = el('nav', { 'aria-label': 'Main navigation', class: 'frame-nav' });
    var menu = el('button', { type: 'button', class: 'frame-mobile-only', 'aria-label': 'Open navigation menu', text: 'Menu' });
    menu.addEventListener('click', function () { nav.style.display = nav.style.display === 'block' ? '' : 'block'; });
    top.appendChild(menu);
    top.appendChild(el('span', { class: 'font-mono', text: 'kubeadp' }));
    top.appendChild(el('span', { style: 'flex:1' }));
    var searchBtn = el('button', { type: 'button', 'aria-label': 'Search', text: 'Search' });
    top.appendChild(searchBtn);
    top.appendChild(el('span', { class: 'frame-version', text: 'daemon v0.0-stub' }));
    document.body.insertBefore(top, document.body.firstChild);
    document.body.insertBefore(nav, top.nextSibling);

    nav.appendChild(el('a', { href: '/', text: 'Dashboard' }));
    var SECTIONS = [
      ['work', 'Work', [['Jobs', '/jobs'], ['Cron Jobs', '/cronjobs'], ['Sessions', '/sessions']]],
      ['agents', 'Agents', [['Agents', '/agents'], ['Templates', '/templates'], ['Messaging', '/messaging']]],
      ['org', 'Organisation', [['Projects', '/projects'], ['Teams', '/teams']]],
      ['system', 'System', [['Roles', '/roles'], ['Settings', '/config']]]
    ];
    var collapsed = {};
    try { collapsed = JSON.parse(localStorage.getItem('kubeadp:sidebar-collapsed-sections') || '{}'); } catch (e) {}
    function activeSection() {
      var p = location.pathname;
      for (var s = 0; s < SECTIONS.length; s++) {
        for (var i = 0; i < SECTIONS[s][2].length; i++) {
          var to = SECTIONS[s][2][i][1];
          if (p === to || p.indexOf(to + '/') === 0) return SECTIONS[s][0];
        }
      }
      return '';
    }
    SECTIONS.forEach(function (sec) {
      var id = sec[0];
      var panelId = 'sidebar-section-' + id;
      var open = activeSection() === id ? true : !collapsed[id];
      var btn = el('button', { type: 'button', class: 'frame-sec', 'aria-expanded': String(open), 'aria-controls': panelId });
      btn.appendChild(el('span', { text: sec[1] }));
      var panel = el('div', { id: panelId });
      panel.style.display = open ? '' : 'none';
      btn.addEventListener('click', function () {
        var expand = btn.getAttribute('aria-expanded') !== 'true';
        if (!expand && activeSection() === id) return;
        btn.setAttribute('aria-expanded', String(expand));
        panel.style.display = expand ? '' : 'none';
      });
      nav.appendChild(btn);
      sec[2].forEach(function (item) {
        var a = el('a', { href: item[1], text: item[0] });
        a.addEventListener('click', function () { nav.style.display = ''; });
        panel.appendChild(a);
      });
      nav.appendChild(panel);
    });

    var foot = el('div', { class: 'mt-4' });
    foot.appendChild(el('span', { class: 'frame-version', text: 'Theme' }));
    var grp = el('div', { role: 'group', 'aria-label': 'Theme', class: 'frame-theme' });
    var MODES = [['system', 'System'], ['light', 'Light'], ['dark', 'Dark']];
    function storedTheme() { try { return localStorage.getItem('kubeadp-theme') || 'system'; } catch (e) { return 'system'; } }
    function applyTheme(mode) {
      var dark = mode === 'dark' || (mode === 'system' && window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
      document.documentElement.classList.toggle('dark', dark);
      Array.prototype.forEach.call(grp.querySelectorAll('button'), function (b) {
        b.className = b.getAttribute('data-testid') === 'theme-' + mode ? 'on' : '';
      });
    }
    MODES.forEach(function (m) {
      var b = el('button', { type: 'button', 'data-testid': 'theme-' + m[0], text: m[1] });
      b.addEventListener('click', function () { applyTheme(m[0]); });
      grp.appendChild(b);
    });
    foot.appendChild(grp);
    // Outside the nav, as in the real sidebar footer.
    document.body.insertBefore(foot, nav.nextSibling);
    applyTheme(storedTheme());

    var s = el('div', { class: 'frame-search' });
    var box = el('div', { class: 'frame-sbox' });
    var inp = el('input', { type: 'text', role: 'combobox', 'aria-label': 'Search', 'aria-expanded': 'false', placeholder: 'Name, kind or namespace' });
    var ul = el('ul', { role: 'listbox', 'aria-label': 'Results' });
    var st = el('p', { role: 'status', text: '' });
    box.appendChild(inp);
    box.appendChild(ul);
    box.appendChild(st);
    var dlg = el('div', { role: 'dialog', 'aria-modal': 'true', 'aria-label': 'Search' });
    dlg.appendChild(box);
    s.appendChild(dlg);
    document.body.appendChild(s);
    var items = [];
    function loadItems() {
      return Promise.all([
        api('/api/v1/jobs').then(function (r) { return r.json(); }).catch(function () { return {}; }),
        api('/api/v1/namespaces/' + enc(NS) + '/agents').then(function (r) { return r.json(); }).catch(function () { return {}; }),
        api('/api/v1/namespaces/' + enc(NS) + '/projects').then(function (r) { return r.json(); }).catch(function () { return {}; }),
        api('/api/v1/namespaces/' + enc(NS) + '/teams').then(function (r) { return r.json(); }).catch(function () { return {}; })
      ]).then(function (d) {
        items = [];
        (d[0].jobs || []).forEach(function (j) { items.push({ kind: 'Job', name: j.name, to: '/jobs/' + enc(j.namespace || NS) + '/' + enc(j.name) }); });
        (d[1].agents || []).forEach(function (a) { items.push({ kind: 'Agent', name: a.name, to: '/agents/' + enc(a.namespace || NS) + '/' + enc(a.name) }); });
        (d[2].projects || []).forEach(function (p) { items.push({ kind: 'Project', name: p.name, to: '/projects/' + enc(p.namespace || NS) + '/' + enc(p.name) }); });
        (d[3].teams || []).forEach(function (t) { items.push({ kind: 'Team', name: t.displayName || t.group, to: '/teams/' + enc(t.namespace || NS) + '/' + enc(t.group) }); });
      });
    }
    function renderHits() {
      var q = (inp.value || '').trim();
      ul.innerHTML = '';
      st.textContent = '';
      if (!q) return;
      var hits = items.filter(function (it) {
        return (it.kind + ' ' + it.name + ' ' + NS).toLowerCase().indexOf(q.toLowerCase()) >= 0;
      }).slice(0, 20);
      if (!hits.length) { st.textContent = 'No results.'; return; }
      hits.forEach(function (it) {
        var li = el('li', { role: 'option' });
        li.appendChild(el('span', { text: it.kind }));
        li.appendChild(el('span', { text: it.name }));
        li.addEventListener('click', function () { closeSearch(); location.href = it.to; });
        ul.appendChild(li);
      });
    }
    function openSearch() {
      if (s.classList.contains('open')) return;
      s.classList.add('open');
      inp.value = '';
      loadItems().then(renderHits);
      inp.focus();
    }
    function closeSearch() { s.classList.remove('open'); }
    searchBtn.addEventListener('click', openSearch);
    inp.addEventListener('input', renderHits);
    window.addEventListener('keydown', function (e) {
      if ((e.ctrlKey || e.metaKey) && (e.key === 'k' || e.key === 'K')) {
        e.preventDefault();
        if (s.classList.contains('open')) closeSearch(); else openSearch();
        return;
      }
      if (!s.classList.contains('open')) return;
      if (e.key === 'Escape') closeSearch();
      if (e.key === 'Enter') {
        var q = (inp.value || '').trim();
        if (!q) return;
        var hit = items.filter(function (it) {
          return (it.kind + ' ' + it.name + ' ' + NS).toLowerCase().indexOf(q.toLowerCase()) >= 0;
        })[0];
        if (hit) { e.preventDefault(); closeSearch(); location.href = hit.to; }
      }
    });
  }

  ${SPA_BEACON}
  window.addEventListener('hashchange', render);
  frame();
  render();
})();
</script>
</body>
</html>
`;

// ---------------------------------------------------------------------------
// API + static
// ---------------------------------------------------------------------------
function json(res, status, obj, type) {
  const body = typeof obj === 'string' ? obj : JSON.stringify(obj);
  res.writeHead(status, {
    'Content-Type': type || (typeof obj === 'string' ? 'text/plain; charset=utf-8' : 'application/json'),
    'Cache-Control': 'no-store',
  });
  res.end(body);
}

function sseLogs(res) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive',
  });
  // one well-formed but non-authoritative line, then status + complete.
  // The connection stays open; the client (EventSource) closes it.
  res.write('event: message\ndata: {"type":"log","content":"stub-log-line"}\n\n');
  res.write('event: message\ndata: {"status":"Succeeded"}\n\n');
  res.write('event: message\ndata: {"type":"complete","phase":"Succeeded"}\n\n');
}

function sseEvents(res) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive',
  });
  res.write('event: message\ndata: {"status":"Succeeded"}\n\n');
  res.write('event: message\ndata: {"type":"complete","phase":"Succeeded"}\n\n');
}

// List entry for an agent the console specs created (spec 30). The seeded
// j1-agent entry keeps its exact fixed shape and stays first.
// Pass mode: the view reports the real state of the stored agent (ready flag,
// conditions, worker capacity/disk from the fixture). Self-proof keeps the
// fixed ready:false view so the cases fail on a comparison.
function passServerStatus(a) {
  return { ready: !!a.ready && !a.suspended, suspended: a.suspended || false, deleting: !!a.deleting };
}

// Pod view of an agent for the Logs tab: one worker pod and a deterministic
// boot-log line set, shared by the pods and pod-logs endpoints.
function agentPodList(ns, agentName) {
  return { pods: [{ name: agentName + '-worker-0', namespace: ns, phase: 'Running' }] };
}
function agentPodLogLines(agentName) {
  return [
    'INFO kubeadp-agent: starting worker (agent=' + agentName + ')',
    'INFO kubeadp-agent: worker ready (listen 127.0.0.1:4096)',
    'INFO repo-sync: repositories up to date',
    'INFO kubeadp-agent: idle, waiting for jobs',
  ];
}

function passConditions(a) {
  if (a.conditions && a.conditions.length) return a.conditions;
  if (a.name === 'j1-agent' && PASS) return FIX.conditions;
  return [
    { type: 'InstructionsLoaded', status: 'True', reason: 'Loaded' },
    { type: 'MountsVisible', status: 'True', reason: 'Visible' },
  ];
}

function passWorkerStatus(a) {
  const running = Array.from(jobs.values()).filter(
    (j) => j.namespace === a.namespace && j.phase === 'Running' && j.agentRef && j.agentRef.name === a.name
  ).length;
  return {
    version: '1.0.0',
    ready: !!a.ready && !a.suspended,
    capacity: { running, maxParallel: a.spec.maxConcurrentJobs || 2 },
    disk: { totalBytes: FIX.workerDisk.totalBytes, freeBytes: FIX.workerDisk.freeBytes },
  };
}

function agentStoreView(a) {
  return {
    name: a.name,
    namespace: a.namespace,
    projects: (a.spec.projects || []).map((p) => p.name),
    teamRef: a.spec.teamRef,
    templateRef: a.spec.templateRef,
    hosts: a.spec.hosts || ['jobs', 'sessions'],
    engine: a.spec.engine || 'opencode',
    profile: a.spec.profile,
    credentialsCount: 0,
    pluginsCount: 0,
    createdAt: a.createdAt,
    serverStatus: PASS ? passServerStatus(a) : { ready: false, suspended: a.suspended || false },
  };
}

function agentFullView(a) {
  return {
    name: a.name,
    namespace: a.namespace,
    profile: a.spec.profile,
    templateRef: a.spec.templateRef,
    teamRef: a.spec.teamRef,
    projects: a.spec.projects,
    hosts: a.spec.hosts || ['jobs', 'sessions'],
    engine: a.spec.engine || 'opencode',
    engineSource: a.spec.templateRef ? 'template' : 'default',
    maxConcurrentJobs: a.spec.maxConcurrentJobs,
    workspaceDir: a.spec.workspaceDir,
    credentialsCount: (a.spec.credentials || []).length,
    pluginsCount: (a.spec.plugins || []).length,
    createdAt: a.createdAt,
    generation: a.generation || 1,
    serverStatus: PASS ? passServerStatus(a) : { ready: false, suspended: a.suspended || false },
    conditions: PASS ? passConditions(a) : undefined,
    workerStatus: PASS ? passWorkerStatus(a) : undefined,
    spec: a.spec,
  };
}

function agentList(ns) {
  const created = Array.from(agentStore.values())
    .filter((a) => a.namespace === ns)
    .map(agentStoreView);
  // `total` mirrors the console API (dashboard pagination and the tests read it).
  const agents = (PASS ? [{ name: 'j1-agent', namespace: ns, hosts: ['jobs', 'sessions'], engine: 'mock' }] : [{ name: 'j1-agent', namespace: ns, hosts: ['sessions'], engine: 'stub-engine' }]).concat(created);
  return { agents: agents, total: agents.length };
}

// Console spec 35: role views. usedBy is computed from the jobs and sessions
// that name the role in their stored access spec (the runs the suite creates
// through the console forms).
function roleUsedBy(ns, name) {
  const out = [];
  for (const j of jobs.values()) {
    if (j.namespace !== ns) continue;
    const roles = (j.access && j.access.roles) || (j.spec && j.spec.access && j.spec.access.roles) || [];
    if (roles.some((r) => r.name === name && (r.namespace || ns) === ns)) {
      out.push({ kind: 'job', name: j.name, namespace: ns });
    }
  }
  for (const s of agentSessions) {
    if (s.namespace !== ns) continue;
    const roles = (s.spec && s.spec.access && s.spec.access.roles) || [];
    if (roles.some((r) => r.name === name && (r.namespace || ns) === ns)) {
      out.push({ kind: 'session', name: s.name, namespace: ns });
    }
  }
  return out;
}

function roleItemView(rl) {
  return {
    kind: rl.cluster ? 'ClusterRole' : 'Role',
    name: rl.name,
    namespace: rl.cluster ? undefined : rl.namespace,
    scope: rl.cluster ? 'cluster' : 'namespace',
    system: !!rl.system,
    rules: rl.rules,
    availableForAccess: rl.availableForAccess,
    availableError: undefined,
    releasedHere: !!rl.availableForAccess,
    usedBy: rl.cluster ? [] : roleUsedBy(rl.namespace, rl.name),
    usedByIncomplete: false,
    creationTimestamp: rl.createdAt,
    resourceVersion: String(rl.rev || 1),
  };
}

// Pass mode: a CR store that mirrors every object the API writes (served over
// /__cluster for the kubectl shim), the job lifecycle engine, and the agent
// update-pending flow. Inactive unless STUB_PASS=1.
const clusterStore = new Map();
const KIND_API = { agent: 'Agent', job: 'Job', project: 'Project', template: 'AgentTemplate', team: 'Team', secret: 'Secret' };

function crKey(kind, ns, name) {
  return kind + '/' + ns + '/' + name;
}
function crOf(kind, ns, name) {
  return {
    apiVersion: kind === 'secret' ? 'v1' : 'kubeadp.io/v1alpha1',
    kind: KIND_API[kind] || kind,
    metadata: { name, namespace: ns, labels: {} },
    spec: {},
    status: {},
  };
}
function deepMerge(target, patch) {
  for (const k of Object.keys(patch)) {
    const t = target[k];
    const p = patch[k];
    if (p && typeof p === 'object' && !Array.isArray(p) && t && typeof t === 'object' && !Array.isArray(t)) deepMerge(t, p);
    else target[k] = p;
  }
}
function agentNameOf(j) {
  if (!j || !j.agentRef) return null;
  return typeof j.agentRef === 'string' ? j.agentRef : j.agentRef.name;
}
function runningJobsOf(ns, agentName) {
  if (!agentName) return 0;
  return [...jobs.values()].filter((x) => x.namespace === ns && x.phase === 'Running' && agentNameOf(x) === agentName).length;
}

// JSON merge-patch (RFC 7386) of a spec patch onto a stored spec: null
// removes the key, objects merge recursively, arrays and scalars replace.
// Module scope on purpose: every route (including the agents route, which is
// registered before the projects block) calls it from an async body callback.
function applyMergePatch(target, patch) {
  Object.keys(patch || {}).forEach((k) => {
    if (patch[k] === null) { delete target[k]; return; }
    if (patch[k] && typeof patch[k] === 'object' && !Array.isArray(patch[k])
      && target[k] && typeof target[k] === 'object' && !Array.isArray(target[k])) {
      applyMergePatch(target[k], patch[k]);
    } else {
      target[k] = patch[k];
    }
  });
  return target;
}

// The Suspended condition with the reason that caused the suspension
// (UserRequested = manual, Standby = idle auto-suspend).
function setSuspendedCondition(a, reason) {
  if (!a.conditions) a.conditions = [];
  const c = a.conditions.find((x) => x.type === 'Suspended');
  if (c) { c.status = 'True'; c.reason = reason; }
  else a.conditions.push({ type: 'Suspended', status: 'True', reason: reason, message: 'The agent is suspended.' });
}
function clearSuspendedCondition(a) {
  if (!a.conditions) return;
  const i = a.conditions.findIndex((x) => x.type === 'Suspended');
  if (i >= 0) a.conditions.splice(i, 1);
}
function suspendedReason(a) {
  const c = (a.conditions || []).find((x) => x.type === 'Suspended');
  return c && c.status === 'True' ? c.reason : null;
}

// spec.standby.idleTimeout is a console duration string ('30s', '5m', '1h').
function standbyTimeoutMs(spec) {
  const it = spec && spec.standby && spec.standby.idleTimeout;
  const m = typeof it === 'string' ? it.match(/^(\d+)([smh])$/) : null;
  if (!m) return null;
  const n = parseInt(m[1], 10);
  return m[2] === 's' ? n * 1000 : m[2] === 'm' ? n * 60000 : n * 3600000;
}

// Last activity of an agent: its creation or the latest start/finish of its
// jobs — the idle window the standby auto-suspend measures from.
function lastActivityMs(a) {
  let t = a.createdAt ? new Date(a.createdAt).getTime() : 0;
  for (const j of jobs.values()) {
    if (j.namespace !== a.namespace || agentNameOf(j) !== a.name) continue;
    for (const k of ['startedAt', 'completedAt']) {
      if (j[k]) { const t2 = new Date(j[k]).getTime(); if (t2 > t) t = t2; }
    }
  }
  return t;
}

// Job conditions (the console and the object show them, e.g. the Queued reason).
function setJobCondition(j, type, reason) {
  if (!j.conditions) j.conditions = [];
  const c = j.conditions.find((x) => x.type === type);
  if (c) { c.status = 'True'; c.reason = reason; }
  else j.conditions.push({ type: type, status: 'True', reason: reason });
  return j;
}
function removeJobCondition(j, type) {
  if (!j.conditions) return;
  const i = j.conditions.findIndex((x) => x.type === type);
  if (i >= 0) j.conditions.splice(i, 1);
}
function mirrorAgentCR(ns, name, a) {
  if (!PASS) return;
  const key = crKey('agent', ns, name);
  const cr = clusterStore.get(key) || crOf('agent', ns, name);
  cr.spec = Object.assign({}, a.spec);
  if (a.labels) cr.metadata.labels = Object.assign({}, cr.metadata.labels, a.labels);
  cr.status = {
    phase: a.suspended ? 'Suspended' : a.ready ? 'Ready' : 'Starting',
    conditions: passConditions(a),
    serverStatus: passServerStatus(a),
  };
  clusterStore.set(key, cr);
  return cr;
}
function mirrorJobCR(ns, name, j) {
  if (!PASS) return;
  const key = crKey('job', ns, name);
  const cr = clusterStore.get(key) || crOf('job', ns, name);
  cr.spec = {
    description: j.description,
    agentRef: j.agentRef,
    project: j.project,
    model: j.model,
    effort: j.effort,
    displayName: j.displayName,
    access: j.access,
  };
  cr.status = {
    phase: j.phase,
    conditions: j.conditions || [],
  };
  if (j.worker) cr.status.worker = j.worker;
  if (j.startedAt) cr.status.startedAt = j.startedAt;
  if (j.completedAt) cr.status.completedAt = j.completedAt;
  clusterStore.set(key, cr);
  return cr;
}
function mirrorObjectCR(kind, ns, name, spec) {
  if (!PASS) return;
  const key = crKey(kind, ns, name);
  const cr = clusterStore.get(key) || crOf(kind, ns, name);
  cr.spec = Object.assign({}, spec);
  clusterStore.set(key, cr);
  return cr;
}
function deleteCR(kind, ns, name) {
  if (PASS) clusterStore.delete(crKey(kind, ns, name));
}
// Module-level JSON body reader (the dispatch declares its own readBody
// const, which is in the temporal dead zone before its declaration line).
function readJsonBody(req) {
  return new Promise((resolve, reject) => {
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => {
      try { resolve(body ? JSON.parse(body) : {}); } catch { reject(new Error('bad json')); }
    });
  });
}
function setAgentUpdatePending(ns, a) {
  if (!PASS) return;
  const conds = (a.conditions = (a.conditions || []).filter((c) => c.type !== 'UpdatePending'));
  conds.push({ type: 'UpdatePending', status: 'True', reason: 'UpdatePending', message: 'An update is waiting for the agent to be ready.' });
  mirrorAgentCR(ns, a.name, a);
}
function releaseAgentUpdate(ns, a) {
  if (!PASS) return;
  const had = (a.conditions || []).some((c) => c.type === 'UpdatePending' && c.status === 'True');
  if (!had) return;
  if (runningJobsOf(ns, a.name) > 0) return;
  a.conditions = (a.conditions || []).filter((c) => c.type !== 'UpdatePending');
  a.ready = false;
  mirrorAgentCR(ns, a.name, a);
  setTimeout(() => {
    a.ready = true;
    mirrorAgentCR(ns, a.name, a);
  }, 1000);
}

if (PASS) {
  mirrorAgentCR(NS, 'j1-agent', agentStore.get(NS + '/j1-agent'));
  mirrorJobCR(NS, j1Job.name, j1Job);
  // Job lifecycle: admit Pending/Queued jobs of a ready agent that has a free
  // slot, run them, and complete them (SLOW30 marker in the description = 30 s).
  setInterval(() => {
    // Standby: an idle agent with an idle timeout auto-suspends with reason
    // Standby, like the real controller (spec 33 t5 observes this).
    for (const a of agentStore.values()) {
      const t = standbyTimeoutMs(a.spec);
      if (t && !a.suspended && runningJobsOf(a.namespace, a.name) === 0 && Date.now() - lastActivityMs(a) > t) {
        a.suspended = true;
        setSuspendedCondition(a, 'Standby');
        mirrorAgentCR(a.namespace, a.name, a);
      }
    }
    for (const j of jobs.values()) {
      const an = agentNameOf(j);
      const agent = an ? agentStore.get(j.namespace + '/' + an) : null;
      if ((j.phase === 'Pending' || j.phase === 'Queued') && agent && agent.ready && !agent.suspended) {
        const max = (agent.spec && agent.spec.maxConcurrentJobs) || 2;
        if (runningJobsOf(j.namespace, an) < max) {
          removeJobCondition(j, 'Queued');
          j.phase = 'Running';
          j.startedAt = new Date().toISOString();
          j.worker = Object.assign({}, j.worker, { status: 'running', branch: 'job/' + j.name });
          mirrorJobCR(j.namespace, j.name, j);
        }
      } else if ((j.phase === 'Pending' || j.phase === 'Queued') && agent) {
        // A job waiting on a standby-suspended agent is the auto-resume
        // signal: bring the agent back (short rollout) and queue the job
        // with the reason the real controller would report.
        if (agent.suspended && suspendedReason(agent) === 'Standby') {
          agent.suspended = false;
          clearSuspendedCondition(agent);
          agent.ready = false;
          mirrorAgentCR(j.namespace, an, agent);
          setTimeout(() => {
            agent.ready = true;
            mirrorAgentCR(j.namespace, an, agent);
          }, 1000);
        }
        const reason = agent.suspended || !agent.ready ? 'AgentServerNotReady' : 'CapacityAvailable';
        const q = (j.conditions || []).find((c) => c.type === 'Queued');
        if (j.phase !== 'Queued' || !q || q.reason !== reason) {
          j.phase = 'Queued';
          setJobCondition(j, 'Queued', reason);
          mirrorJobCR(j.namespace, j.name, j);
        }
      } else if (j.phase === 'Running' && j.startedAt) {
        const slow = /SLOW30/.test(j.description || '');
        if (Date.now() - new Date(j.startedAt).getTime() > (slow ? 30000 : 1500)) {
          j.phase = 'Completed';
          j.completedAt = new Date().toISOString();
          j.worker = Object.assign({}, j.worker, {
            status: 'done',
            result: 'Stub completed ' + j.name + '.',
            usage: { input: 120, output: 80, cache: 10, reasoning: 0 },
          });
          mirrorJobCR(j.namespace, j.name, j);
          if (agent) releaseAgentUpdate(j.namespace, agent);
        }
      }
    }
  }, 500);
}

const server = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://stub');
  const p = u.pathname;
  const m = req.method;

  // --- auth (middleware-level routes, not under /api/v1) ---
  if (p === '/auth/config') return json(res, 200, { enabled: false });
  if (p === '/auth/session') return json(res, 401, { error: 'unauthorized' });

  // --- /__cluster: the CR store of the pass mode (kubectl shim backend) ---
  if (p === '/__cluster/dump' && PASS) {
    return json(res, 200, { items: [...clusterStore.values()] });
  }
  if (p === '/__cluster/get' && PASS) {
    const kind = u.searchParams.get('kind') || '';
    const ns = u.searchParams.get('ns') || NS;
    const name = u.searchParams.get('name') || '';
    const cr = clusterStore.get(crKey(kind, ns, name));
    return cr ? json(res, 200, cr) : json(res, 404, { error: kind + ' not found' });
  }
  if (p === '/__cluster/list' && PASS) {
    const kind = u.searchParams.get('kind') || '';
    const ns = u.searchParams.get('ns') || NS;
    const items = [...clusterStore.entries()]
      .filter(([k]) => k.split('/')[0] === kind && k.split('/')[1] === ns)
      .map(([, v]) => v);
    return json(res, 200, { items });
  }
  if (p === '/__cluster/apply' && PASS && m === 'POST') {
    readJsonBody(req).then((o) => {
      const key = crKey(o.kind, o.ns || NS, o.name);
      const cr = clusterStore.get(key) || crOf(o.kind, o.ns || NS, o.name);
      cr.spec = Object.assign({}, cr.spec, o.spec || {});
      if (o.data) cr.data = o.data;
      if (o.metadata && o.metadata.labels) cr.metadata.labels = Object.assign({}, cr.metadata.labels, o.metadata.labels);
      clusterStore.set(key, cr);
      // A Project CR applied with kubectl must be visible to the console API
      // the same way a UI create is: mirror it into the project store.
      if (String(o.kind).toLowerCase() === 'project') {
        const pns = o.ns || NS;
        const prev = projStore.get(pns + '/' + o.name);
        projStore.set(pns + '/' + o.name, {
          name: o.name,
          namespace: pns,
          generation: prev ? prev.generation + 1 : 1,
          displayName: (cr.spec && cr.spec.displayName) || o.name,
          description: (cr.spec && cr.spec.description) || '',
          createdAt: new Date().toISOString(),
          spec: cr.spec || {},
        });
      }
      json(res, 200, cr);
    }).catch(() => json(res, 400, { error: 'bad body' }));
    return;
  }
  if (p === '/__cluster/delete' && PASS && m === 'POST') {
    readJsonBody(req).then((o) => {
      clusterStore.delete(crKey(o.kind, o.ns || NS, o.name));
      json(res, 200, { deleted: true });
    }).catch(() => json(res, 400, { error: 'bad body' }));
    return;
  }
  if (p === '/__cluster/patch' && PASS && m === 'POST') {
    readJsonBody(req).then((o) => {
      const ns = o.ns || NS;
      const key = crKey(o.kind, ns, o.name);
      const cr = clusterStore.get(key) || crOf(o.kind, ns, o.name);
      deepMerge(cr.spec, o.patch || {});
      if (o.patch && o.patch.metadata && o.patch.metadata.labels) {
        cr.metadata.labels = Object.assign({}, cr.metadata.labels, o.patch.metadata.labels);
      }
      clusterStore.set(key, cr);
      // A cluster-side patch of an agent (for example the pod-template change
      // of spec 33) reaches the stub's agent state the same way a server-side
      // PATCH does: the spec merges, and while a job runs the change is held
      // as UpdatePending.
      if (o.kind === 'agent') {
        const a = agentStore.get(ns + '/' + o.name);
        if (a) {
          deepMerge(a.spec, o.patch && o.patch.spec || {});
          mirrorAgentCR(ns, o.name, a);
          if (runningJobsOf(ns, o.name) > 0) setAgentUpdatePending(ns, a);
        }
      }
      json(res, 200, cr);
    }).catch(() => json(res, 400, { error: 'bad body' }));
    return;
  }

  // --- /__visit: the console suite's visit beacon (pass mode) ---
  // Each dashboard route the suite renders reports its path and first heading;
  // the journey reads these back to prove the surface was displayed.
  if (p === '/__visit' && PASS && m === 'POST') {
    readJsonBody(req).then((o) => {
      const dir = process.env.UI_VISIT_LOG_DIR;
      if (dir) {
        try {
          fs.mkdirSync(dir, { recursive: true });
          fs.appendFileSync(dir + '/visits.jsonl', JSON.stringify(o) + '\n');
        } catch (e) {
          /* logging must never break the suite */
        }
      }
      json(res, 200, { ok: true });
    }).catch(() => json(res, 400, { error: 'bad body' }));
    return;
  }

  // Renderer heartbeat log (diagnostics only; written to STUB_HB_FILE).
  if (p === '/__hb' && PASS && m === 'POST') {
    readJsonBody(req).then((o) => {
      const f = process.env.STUB_HB_FILE;
      if (f) {
        try {
          fs.appendFileSync(f, JSON.stringify(o) + '\n');
        } catch (e) {
          /* logging must never break the suite */
        }
      }
      json(res, 200, { ok: true });
    }).catch(() => json(res, 400, { error: 'bad body' }));
    return;
  }

  // --- downloads (export): a real gzip tar with wrong file content ---
  if (p.startsWith('/dl/')) {
    const filename = p.slice(4);
    res.writeHead(200, {
      'Content-Type': 'application/gzip',
      'Content-Disposition': `attachment; filename="${filename}"`,
    });
    return res.end(EXPORT_TAR);
  }

  // --- health (the app probes it; keep it 200) ---
  if (p === '/healthz' || p === '/readyz') return json(res, 200, { ok: true });

  // --- API v1: well-formed but wrong ----------------------------------------
  if (p.startsWith('/api/v1/')) {
    let r;
    if ((r = p.match(/^\/api\/v1\/info$/))) return json(res, 200, {});
    if ((r = p.match(/^\/api\/v1\/namespaces$/))) return json(res, 200, { namespaces: [NS] });
    // Secrets of a namespace: sourced from the CR store (the kubectl shim
    // applies them there), so a Secret applied on the "cluster" is selectable
    // in the credential editors of the forms.
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/secrets$/))) {
      const ns = r[1];
      const prefix = 'secret/' + ns + '/';
      const items = [...clusterStore.entries()]
        .filter(([k]) => k.startsWith(prefix))
        .map(([k, v]) => ({ metadata: { name: k.slice(prefix.length), namespace: ns } }));
      return json(res, 200, { items });
    }
    if ((r = p.match(/^\/api\/v1\/jobs$/))) return json(res, 200, { jobs: Array.from(jobs.values()) });
    // Name preview: the newest console asks for the generated job name before
    // creating. Well-formed answer with a wrong (preview-*) value.
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/name-preview$/)) && m === 'POST') {
      return json(res, 200, { name: 'preview-' + Date.now().toString(36) });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs$/))) {
      if (m === 'POST') {
        let body = '';
        req.on('data', (c) => { body += c; });
        req.on('end', () => {
          let created;
          try {
            const b = JSON.parse(body || '{}');
            const ns = r[1];
            const name = b.name || ('j1-ui-' + Date.now().toString(36));
            if (b.name && !/^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(b.name)) {
              return json(res, 400, { error: 'invalid name', message: 'Lowercase letters, digits and hyphens only.' });
            }
            created = {
              name,
              namespace: ns,
              phase: 'Pending',
              description: b.description || '',
              displayName: b.displayName || undefined,
              agentRef: b.agentRef || { name: 'j1-agent' },
              project: b.project || undefined,
              model: b.model || undefined,
              effort: b.effort || undefined,
              timeout: b.timeout || undefined,
              // Console spec 35: the access granted from the form's Access
              // section is stored. The stored copy is well-formed but
              // corrupted (a -stub suffix on the first role name), so the
              // self-proof sent-vs-stored comparison fails on a value.
              access: b.access && b.access.roles && b.access.roles.length
                ? (PASS ? b.access : Object.assign({}, b.access, { roles: b.access.roles.map((rr, i) =>
                    i === 0 ? Object.assign({}, rr, { name: rr.name + '-stub' }) : rr) }))
                : b.access || undefined,
              jobId: 'stub-job-id-' + Math.random().toString(16).slice(2, 8),
              createdAt: new Date().toISOString(),
              // Pass mode keeps the submitted model so the finished job
              // reports the one the form chose; self-proof keeps the old shape.
              worker: PASS
                ? { status: 'queued', model: b.model || FIX.agent.model }
                : { status: 'queued' },
              conditions: [],
              actionRequests: [],
            };
            jobs.set(ns + '/' + name, created);
            if (PASS) mirrorJobCR(ns, name, created);
          } catch (e) {
            created = { name: 'j1-ui-err', namespace: r[1], phase: 'Pending' };
          }
          return json(res, 200, created);
        });
        return;
      }
      const ns = r[1];
      const list = Array.from(jobs.values()).filter((j) => j.namespace === ns);
      return json(res, 200, { jobs: list, total: list.length });
    }
    // --- cronjobs: the store is module-level (see top); the UI renders the
    // seeded entry's schedule with a shifted minute field (cronUiSchedule) ---
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/cronjobs$/))) {
      if (m === 'POST') {
        let body = '';
        req.on('data', (c) => { body += c; });
        req.on('end', () => {
          const b = JSON.parse(body || '{}');
          const ns = r[1];
          const name = b.name || ('stub-cron-' + Date.now().toString(36));
          const created = {
            name, namespace: ns,
            schedule: b.schedule || '',
            timeZone: b.timeZone || 'UTC',
            concurrencyPolicy: b.concurrencyPolicy || 'Forbid',
            maxRetainedJobs: b.maxRetainedJobs ?? null,
            startingDeadlineSeconds: b.startingDeadlineSeconds ?? null,
            suspend: !!b.suspend,
            skipOnFailure: !!b.skipOnFailure,
            jobTemplate: b.jobTemplate || { agentRef: { name: 'j1-agent' } },
            lastScheduleTime: null,
            nextScheduleTime: new Date(Date.now() + 30 * 60e3).toISOString(),
            createdAt: new Date().toISOString(),
          };
          crons.set(ns + '/' + name, created);
          return json(res, 200, created);
        });
        return;
      }
      const ns = r[1];
      const list = Array.from(crons.values()).filter((c) => c.namespace === ns);
      return json(res, 200, { cronJobs: list, total: list.length });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/cronjobs\/([^/]+)\/(trigger|suspend|resume)$/))) {
      const c = crons.get(r[1] + '/' + r[2]);
      if (c && r[3] === 'suspend') c.suspend = true;
      if (c && r[3] === 'resume') c.suspend = false;
      return json(res, 200, {});
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/cronjobs\/([^/]+)$/))) {
      const c = crons.get(r[1] + '/' + r[2]);
      if (m === 'DELETE') {
        crons.delete(r[1] + '/' + r[2]);
        res.writeHead(204);
        return res.end();
      }
      // The edit form saves via PATCH with a spec patch; mirror the changed
      // fields onto the stored (top-level) cron view so the GET reflects them.
      if (m === 'PATCH') {
        let body = '';
        req.on('data', (ch) => { body += ch; });
        req.on('end', () => {
          const b = JSON.parse(body || '{}');
          const spec = (b && b.spec) || {};
          if (c) {
            if (typeof spec.schedule === 'string') c.schedule = spec.schedule;
            if (typeof spec.suspend === 'boolean') c.suspend = spec.suspend;
          }
          return json(res, 200, c || { error: 'not found' });
        });
        return;
      }
      if (!c) return json(res, 404, { error: 'not found' });
      return json(res, 200, c);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)\/logs$/))) {
      return sseLogs(res);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)\/(events|export|diff|files|cat|todo|permissions|job-log)$/))) {
      const action = r[3];
      if (action === 'events') return sseEvents(res);
      if (action === 'export') {
        res.writeHead(200, {
          'Content-Type': 'application/gzip',
          'Content-Disposition': `attachment; filename="${r[2]}.tar.gz"`,
        });
        return res.end(EXPORT_TAR);
      }
      if (action === 'diff') return json(res, 200, 'STUB DIFF TEXT\n', 'text/plain; charset=utf-8');
      if (action === 'files') return json(res, 200, [
        { name: 'stub.txt', type: 'f', path: 'stub.txt' },
        // UI-6 defect: the job's file listing leaks a file that belongs to a
        // DIFFERENT project (projects/j1/proj-beta). The job must only surface
        // its own worktree files; showing another project's files is the
        // J6-05 defect. Well-formed, wrong.
        { name: 'sneaky.txt', type: 'f', path: 'projects/j1/proj-beta/sneaky.txt' },
      ]);
      if (action === 'cat') return json(res, 200, 'STUB FILE CONTENT\n', 'text/plain; charset=utf-8');
      if (action === 'todo') return json(res, 200, [{ content: 'stub todo item', status: 'pending' }]);
      if (action === 'permissions') return json(res, 200, []);
      return json(res, 200, {}); // job-log
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/jobs\/([^/]+)\/stop$/))) return json(res, 200, {});
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)\/(retry|kill|commit|discard|clean|review|message|interrupt|pause|compact|fork|revert|resume|unrevert|quota-override)$/))) {
      // Actions are accepted (200) and, for retry/kill, move the in-memory job
      // phase so the spec's waitFor loops pass — but they record NO durable
      // effect (actionRequests/commit/files never change) and never touch the
      // (fake) CR, so the following comparison fails on a value.
      const action = r[3];
      const job = jobs.get(r[1] + '/' + r[2]);
      if (job) {
        if (action === 'retry') {
          job.phase = 'Queued';
        } else if (action === 'kill') {
          job.phase = 'Failed';
          if (!job.worker) job.worker = {};
          job.worker.status = 'killed';
          if (!job.conditions) job.conditions = [];
          job.conditions.push({ type: 'Stopped', status: true, reason: 'killed' });
        }
      }
      return json(res, 200, {});
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)$/))) {
      const ns = r[1];
      const name = r[2];
      const key = ns + '/' + name;
      if (u.searchParams.get('output') === 'yaml') {
        const job = jobs.get(key);
        if (!job) return json(res, 404, { error: 'not found' });
        return json(res, 200, jobYaml(job), 'text/plain; charset=utf-8');
      }
      if (m === 'DELETE') {
        jobs.delete(key);
        return json(res, 200, {});
      }
      const job = jobs.get(key);
      if (!job) return json(res, 404, { error: 'not found' });
      return json(res, 200, job);
    }
    // Console spec 30: agent created through the form. The stored copy is
    // well-formed but corrupted (profile suffixed), so the self-proof
    // readback comparison fails on a value.
    if (m === 'POST' && (r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents$/))) {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        try {
          const b = JSON.parse(body || '{}');
          const name = (b.metadata && b.metadata.name) || 'stub-agent';
          let spec = b.spec || {};
          if (!PASS) spec = Object.assign({}, spec, { profile: (spec.profile || '') + ' STUB' });
          let tpl = null;
          if (PASS && spec.templateRef && tplStore.get(r[1] + '/' + spec.templateRef.name)) tpl = tplStore.get(r[1] + '/' + spec.templateRef.name);
          if (tpl) spec = Object.assign({}, tpl.spec, spec);
          const created = {
            name,
            namespace: r[1],
            createdAt: new Date().toISOString(),
            suspended: false,
            ready: PASS,
            labels: PASS && tpl ? { 'kubeadp.io/agent-template': tpl.name } : undefined,
            spec,
          };
          agentStore.set(r[1] + '/' + name, created);
          mirrorAgentCR(r[1], name, created);
          json(res, 201, agentFullView(created));
        } catch (e) {
          json(res, 400, { error: 'bad request' });
        }
      });
      return;
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents$/))) return json(res, 200, agentList(r[1]));
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/capabilities$/))) {
      return json(res, 200, { capabilities: PASS ? [] : ['stub-capability'] });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/models$/))) {
      return json(res, 200, PASS ? FIX.models : agentModels);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/projects$/))) {
      return json(res, 200, PASS ? FIX.projects : agentProjects);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)\/pods$/))) {
      return json(res, 200, agentPodList(r[1], r[2]));
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/([^/]+)\/pods\/[^/]+\/logs$/))) {
      return json(res, 200, { logs: agentPodLogLines(r[1]) });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/quota$/))) {
      return json(res, 200, PASS ? FIX.agentQuota : agentQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/quota\/refresh$/))) {
      // UI-9 defect: refreshing the provider quota yields NO data. A correct
      // refresh returns the fresh snapshots (with the five_hour/weekly windows)
      // so the panel keeps showing the usage bars; the stub refresh returns a
      // quota without snapshots, so the panel drops the bars. Well-formed, wrong.
      // Pass mode answers with the fixture quota (the correct refresh).
      return json(res, 200, PASS ? FIX.agentQuota : { enforcement: 'Warn', snapshots: [], decision: { can_use_percent: 5 } });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/quota$/))) {
      return json(res, 200, PASS ? { buckets: [], fetched_at: new Date().toISOString() } : agentWorkerQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/auth\/status$/))) {
      return json(res, 200, PASS
        ? { authenticated: FIX.auth.authenticated, user: 'j1-user', engines: { [FIX.auth.engine]: 'unauthenticated' } }
        : { authenticated: false, user: 'stub-user', engines: { 'stub-engine': 'unauthenticated' } });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/auth\/start$/))) {
      // Well-formed but WRONG vs the fixture: the fixture auth start must yield
      // a link/code + instructions; the stub returns a start with NO link, NO
      // code and no instructions — the UI-3 defect (started without anything to
      // act on). Pass mode returns the fixture link/code/prompt.
      return json(res, 200, PASS
        ? { authenticated: false, engine: FIX.auth.engine, oauth_url: FIX.auth.oauth_url, code: FIX.auth.code, prompt: FIX.auth.prompt }
        : { authenticated: false, engine: 'stub-engine' });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)\/(suspend|resume)$/))) {
      // Suspend/resume of a created agent: well-formed 200 but the stored
      // suspended flag is DELIBERATELY NOT flipped — the console-driven
      // suspend/resume cases read the flag back through the API and fail on a
      // value, exactly like the J1 defect cases fail on the stub. Pass mode
      // models the real controller: the flag flips and the CR follows.
      const stored = agentStore.get(r[1] + '/' + r[2]);
      if (!stored) return json(res, 404, { error: 'not found' });
      if (PASS) {
        stored.suspended = r[3] === 'suspend';
        mirrorAgentCR(r[1], r[2], stored);
      }
      return json(res, 200, agentFullView(stored));
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)\/update$/))) {
      // Pass mode: the console's "Update Now" applies a held agent update —
      // clears the UpdatePending condition and rolls the agent back through
      // not-ready to ready (a rollout).
      if (m === 'POST' && PASS) {
        const stored = agentStore.get(r[1] + '/' + r[2]);
        if (!stored) return json(res, 404, { error: 'not found' });
        stored.conditions = (stored.conditions || []).filter((c) => c.type !== 'UpdatePending');
        stored.ready = false;
        mirrorAgentCR(r[1], r[2], stored);
        setTimeout(() => { stored.ready = true; mirrorAgentCR(r[1], r[2], stored); }, 1000);
        return json(res, 200, agentFullView(stored));
      }
      return json(res, 404, { error: 'not found' });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)$/))) {
      if (m === 'PATCH') {
        let body = '';
        req.on('data', (c) => { body += c; });
        req.on('end', () => {
          const stored = agentStore.get(r[1] + '/' + r[2]);
          if (!stored) return json(res, 404, { error: 'not found' });
          let b = {};
          try { b = JSON.parse(body || '{}'); } catch { return json(res, 400, { error: 'bad body' }); }
          applyMergePatch(stored.spec, b.spec || {});
          stored.generation = (stored.generation || 1) + 1;
          if (PASS) {
            mirrorAgentCR(r[1], r[2], stored);
            if (runningJobsOf(r[1], r[2]) > 0) setAgentUpdatePending(r[1], stored);
          }
          return json(res, 200, agentFullView(stored));
        });
        return;
      }
      if (m === 'DELETE') {
        agentStore.delete(r[1] + '/' + r[2]);
        if (PASS) deleteCR('agent', r[1], r[2]);
        return json(res, 204, null);
      }
      const found = agentStore.get(r[1] + '/' + r[2]);
      if (found) return json(res, 200, agentFullView(found));
      if (PASS) return json(res, 404, { error: 'Not found' });
      // UI-7 defect: the agent's workerStatus reports live worker state but NO
      // disk figure, so the overview's "Storage Free" cell renders a dash.
      // A correct worker reports its workspace disk (total/free bytes); showing
      // "-" instead of "N.N GB" is the J6-06 defect surface.
      // UI-10 defect: the agent's health conditions are flipped to status True.
      // A correct agent reports its real health — the fixture's conditions are
      // BOTH False (missing global instructions + invisible mounts, J6-13/J6-14)
      // and the overview must surface them; the stub claims both are True, so
      // the health outcome comparison fails.
      return json(res, 200, {
        name: r[2],
        namespace: r[1],
        hosts: ['sessions'],
        engine: 'stub-engine',
        workerStatus: {
          version: 'stub-1.0.0',
          ready: true,
          capacity: { running: 0, maxParallel: 4 },
        },
        conditions: [
          { type: 'InstructionsLoaded', status: 'True', reason: 'Loaded', message: 'stub loaded' },
          { type: 'MountsVisible', status: 'True', reason: 'Visible', message: 'stub visible' },
        ],
      });
    }
    // Console spec 35: session created through the New Session form. The
    // POST is accepted (201) but the session is NOT stored, so the follow-up
    // read back gets 404 and the self-proof comparison fails on a value.
    // (Placed before the list route below, which would swallow the POST.)
    if (m === 'POST' && (r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agentsessions$/))) {
      // Inline body read: the shared readBody const is declared further down
      // and is not initialised yet at this point in the handler.
      let raw = '';
      req.on('data', (c) => { raw += c; });
      req.on('end', () => {
        let b = {};
        try { b = raw ? JSON.parse(raw) : {}; } catch { return json(res, 400, { error: 'bad json' }); }
        const name = (b.metadata && b.metadata.name) || b.name;
        if (!name) return json(res, 400, { error: 'name required' });
        json(res, 201, {
          name,
          namespace: r[1],
          agentName: (b.agentRef && b.agentRef.name) || (b.agent && b.agent.name) || 'j1-agent',
          spec: b.spec ? Object.assign({}, b.spec) : { access: b.access },
        });
      });
      return;
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agentsessions$/))) {
      if (req.method === 'POST') {
        let raw = '';
        req.on('data', (c) => { raw += c; });
        req.on('end', () => {
          let body = {};
          try { body = JSON.parse(raw || '{}'); } catch { return json(res, 400, { error: 'bad body' }); }
          const name = body.name || 'stub-session-' + Date.now().toString(36);
          if (agentSessions.some((x) => x.name === name)) {
            return json(res, 409, { error: 'session already exists' });
          }
          const created = {
            name,
            namespace: r[1],
            agentName: body.agentName || 'stub-agent',
            displayName: body.displayName || '',
            // Pass mode: the created session runs the engine of its agent, as
            // the real server does (self-proof keeps the wrong engine).
            engine: PASS ? FIX.agent.engine : 'stub-engine',
            phase: 'Pending',
            controlled: false,
            spec: body.spec || {},
          };
          agentSessions.push(created);
          return json(res, 200, created);
        });
        return;
      }
      return json(res, 200, { sessions: agentSessions });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agentsessions\/([^/]+)$/))) {
      if (req.method === 'DELETE') {
        const i = agentSessions.findIndex((x) => x.name === r[2]);
        if (i < 0) return json(res, 404, { error: 'not found' });
        agentSessions.splice(i, 1);
        res.writeHead(204);
        return res.end();
      }
      const s = agentSessions.find((x) => x.name === r[2]);
      if (!s) return json(res, 404, { error: 'not found' });
      return json(res, 200, s);
    }
    // Session files / cat: well-formed but DELIBERATELY WRONG vs the session
    // folder the fixture session actually has, so the files case compares the
    // UI file browser against these stand-ins and fails on a labeled value.
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agentsessions\/([^/]+)\/files$/))) {
      return json(res, 200, [{ name: 'stub-file.txt', path: 'stub-file.txt', type: 'f', size: 16 }]);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agentsessions\/([^/]+)\/cat$/))) {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      return res.end('stub cat content\n');
    }
    // --- projects / teams / templates (console CRUD) --------------------------
    // In-memory stores; well-formed but DELIBERATELY WRONG vs the submitted
    // values, so the console cases navigate and then fail on a value readback.
    const projectAgents = (ns, name) =>
      Array.from(agentStore.values())
        .filter((a) => a.namespace === ns && (a.spec.projects || []).some((pr) => pr.name === name))
        .map((a) => a.name);
    const projectView = (pr) => ({
      name: pr.name,
      namespace: pr.namespace,
      generation: pr.generation || 1,
      displayName: pr.displayName,
      description: pr.description || '',
      repos: (pr.spec.repos || []).map((rp) => ({ name: rp.name, url: rp.git ? rp.git.repository : '', defaultBranch: rp.baseBranch || 'main' })),
      agents: projectAgents(pr.namespace, pr.name),
      contexts: pr.spec.contexts || [],
      valid: true,
      createdAt: pr.createdAt,
      spec: pr.spec,
    });
    const teamMembers = (ns, name) =>
      Array.from(agentStore.values())
        .filter((a) => a.namespace === ns && a.spec.teamRef && a.spec.teamRef.name === name)
        .map((a) => ({ name: a.name, hosts: a.spec.hosts || ['jobs'], engine: a.spec.engine || 'opencode', ready: true, suspended: !!a.suspended, activeJobs: 0, sessions: [] }));
    const teamView = (t) => ({
      group: t.name,
      namespace: t.namespace,
      generation: t.generation || 1,
      secretName: 'kubeadp-group-' + t.name,
      valid: t.valid,
      displayName: t.displayName,
      description: t.description || '',
      members: teamMembers(t.namespace, t.name),
      jobs: { running: 0, queued: 0 },
      createdAt: t.createdAt,
      spec: t.spec,
    });
    const templateView = (t) => ({
      name: t.name,
      namespace: t.namespace,
      generation: t.generation || 1,
      displayName: t.displayName,
      engine: t.spec.engine,
      hosts: t.spec.hosts || [],
      workspaceDir: t.spec.workspaceDir || '/workspace',
      maxConcurrentJobs: t.spec.maxConcurrentJobs,
      credentialsCount: (t.spec.credentials || []).length,
      pluginsCount: (t.spec.plugins || []).length,
      agentCount: Array.from(agentStore.values()).filter((a) => a.namespace === t.namespace && a.spec && a.spec.templateRef && a.spec.templateRef.name === t.name).length,
      teamRef: t.spec.teamRef,
      projectRef: t.spec.projectRef,
      createdAt: t.createdAt,
      spec: t.spec,
    });
    const readBody = (req, res) => new Promise((resolve, reject) => {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        try { resolve(body ? JSON.parse(body) : {}); } catch { reject(new Error('bad json')); }
      });
    });
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/projects$/))) {
      if (m === 'POST') {
        readBody(req, res).then((b) => {
          const name = (b.metadata && b.metadata.name) || b.name;
          if (!name) return json(res, 400, { error: 'name required' });
          const spec = b.spec && typeof b.spec === 'object' ? Object.assign({}, b.spec) : {
            displayName: b.displayName || name,
            description: b.description || '',
            repos: b.repos || [],
            contexts: b.contexts || [],
            skills: b.skills || [],
            grants: b.grants || null,
            mcpServers: b.mcpServers || [],
            credentials: b.credentials || [],
            plugins: b.plugins || [],
            hindsight: b.hindsight || null,
          };
          // Corruption: the readback displayName does not match the submitted one.
          if (!PASS) spec.displayName = (spec.displayName || name) + ' STUB';
          const stored = { name, namespace: r[1], generation: 1, displayName: spec.displayName, description: spec.description || '', createdAt: new Date().toISOString(), spec };
          projStore.set(r[1] + '/' + name, stored);
          if (PASS) mirrorObjectCR('project', r[1], name, stored.spec);
          return json(res, 201, projectView(stored));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      const items = Array.from(projStore.values()).filter((x) => x.namespace === r[1]).map(projectView);
      return json(res, 200, { projects: items });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/projects\/([^/]+)$/))) {
      const pr = projStore.get(r[1] + '/' + r[2]);
      if (!pr) return json(res, 404, { error: 'not found' });
      if (m === 'PATCH') {
        readBody(req, res).then((b) => {
          applyMergePatch(pr.spec, b.spec || {});
          if (pr.spec.displayName !== undefined) pr.displayName = pr.spec.displayName;
          if (pr.spec.description !== undefined) pr.description = pr.spec.description;
          pr.generation = (pr.generation || 1) + 1;
          if (PASS) mirrorObjectCR('project', r[1], r[2], pr.spec);
          return json(res, 200, projectView(pr));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      if (m === 'DELETE') {
        const referencing = projectAgents(r[1], r[2]);
        if (referencing.length) {
          return json(res, 409, {
            error: 'project_in_use',
            message: 'Project "' + r[2] + '" is still referenced by [' + referencing.map((n) => 'agent/' + n).join(', ') + ']',
            referencing,
          });
        }
        projStore.delete(r[1] + '/' + r[2]);
        if (PASS) deleteCR('project', r[1], r[2]);
        return json(res, 204, null);
      }
      return json(res, 200, projectView(pr));
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/teams$/))) {
      if (m === 'POST') {
        readBody(req, res).then((b) => {
          const name = (b.metadata && b.metadata.name) || b.name;
          if (!name) return json(res, 400, { error: 'name required' });
          const spec = b.spec && typeof b.spec === 'object' ? Object.assign({}, b.spec) : {
            displayName: b.displayName || name,
            description: b.description || '',
            a2a: b.a2a || null,
          };
          const stored = { name, namespace: r[1], generation: 1, displayName: spec.displayName || name, description: spec.description || '', valid: false, createdAt: new Date().toISOString(), spec };
          teamStore.set(r[1] + '/' + name, stored);
          if (PASS) mirrorObjectCR('team', r[1], name, stored.spec);
          return json(res, 201, teamView(stored));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      const items = Array.from(teamStore.values()).filter((x) => x.namespace === r[1]).map(teamView);
      return json(res, 200, { teams: items, total: items.length });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/teams\/([^/]+)$/))) {
      const t = teamStore.get(r[1] + '/' + r[2]);
      if (!t) return json(res, 404, { error: 'not found' });
      if (m === 'PATCH') {
        readBody(req, res).then((b) => {
          applyMergePatch(t.spec, b.spec || {});
          if (b.displayName !== undefined) { t.displayName = b.displayName; t.spec.displayName = b.displayName; }
          if (b.description !== undefined) { t.description = b.description; t.spec.description = b.description; }
          t.generation = (t.generation || 1) + 1;
          if (PASS) mirrorObjectCR('team', r[1], r[2], t.spec);
          return json(res, 200, teamView(t));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      if (m === 'DELETE') {
        teamStore.delete(r[1] + '/' + r[2]);
        if (PASS) deleteCR('team', r[1], r[2]);
        return json(res, 200, {});
      }
      return json(res, 200, teamView(t));
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agenttemplates$/))) {
      if (m === 'POST') {
        readBody(req, res).then((b) => {
          const name = (b.metadata && b.metadata.name) || b.name;
          if (!name) return json(res, 400, { error: 'name required' });
          const spec = b.spec && typeof b.spec === 'object' ? Object.assign({}, b.spec) : {
            displayName: b.displayName || name,
            engine: b.engine || 'opencode',
            hosts: b.hosts || [],
            workspaceDir: b.workspaceDir || '/workspace',
            maxConcurrentJobs: b.maxConcurrentJobs,
          };
          // Corruption: the readback engine does not match the submitted one.
          if (!PASS) spec.engine = 'stub-engine';
          const stored = { name, namespace: r[1], displayName: spec.displayName || name, createdAt: new Date().toISOString(), spec };
          tplStore.set(r[1] + '/' + name, stored);
          if (PASS) mirrorObjectCR('template', r[1], name, stored.spec);
          return json(res, 201, templateView(stored));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      const items = Array.from(tplStore.values()).filter((x) => x.namespace === r[1]).map(templateView);
      return json(res, 200, { templates: items, total: items.length });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agenttemplates\/([^/]+)$/))) {
      const t = tplStore.get(r[1] + '/' + r[2]);
      if (!t) return json(res, 404, { error: 'not found' });
      if (m === 'PATCH') {
        readBody(req, res).then((b) => {
          applyMergePatch(t.spec, b.spec || {});
          if (b.displayName !== undefined) { t.displayName = b.displayName; t.spec.displayName = b.displayName; }
          t.generation = (t.generation || 1) + 1;
          if (PASS) {
            mirrorObjectCR('template', r[1], r[2], t.spec);
            // A template change re-merges into every agent built from it:
            // the template values are the base, the agent's own settings win.
            // While the agent has a running job the change is held as the
            // UpdatePending condition (released when the last job finishes
            // or on 'Update Now'); otherwise it applies immediately.
            agentStore.forEach((a) => {
              if (a.spec && a.spec.templateRef && a.spec.templateRef.name === r[2]) {
                a.spec = Object.assign({}, t.spec, a.spec);
                mirrorAgentCR(r[1], a.name, a);
                if (runningJobsOf(r[1], a.name).length > 0) setAgentUpdatePending(r[1], a);
              }
            });
          }
          return json(res, 200, templateView(t));
        }).catch(() => json(res, 400, { error: 'bad request' }));
        return;
      }
      if (m === 'DELETE') {
        // The server refuses to delete a template that an agent still uses.
        if (PASS) {
          const referrers = [...agentStore.values()].filter((a) => a.spec && a.spec.templateRef && a.spec.templateRef.name === r[2]).map((a) => a.name);
          if (referrers.length) {
            return json(res, 409, {
              error: 'template_in_use',
              message: 'Template "' + r[2] + '" is still in use by [' + referrers.map((n) => 'agent/' + n).join(', ') + ']',
              referencing: referrers,
            });
          }
        }
        tplStore.delete(r[1] + '/' + r[2]);
        if (PASS) deleteCR('template', r[1], r[2]);
        return json(res, 204, null);
      }
      return json(res, 200, templateView(t));
    }
    // --- Console spec 35: roles / cluster roles / access / sessions -------------
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/roles\/([^/]+)\/available$/))) {
      if (m !== 'POST') return json(res, 404, { error: 'not found' });
      const key = r[1] + '/' + r[2];
      const rl = roleStore.get(key);
      if (!rl || rl.cluster) return json(res, 404, { error: 'not found' });
      readBody(req, res).then((b) => {
        rl.availableForAccess = b.available === true;
        rl.rev = ++roleRev;
        return json(res, 200, { item: roleItemView(rl) });
      }).catch(() => json(res, 400, { error: 'bad request' }));
      return;
    }
    if ((r = p.match(/^\/api\/v1\/clusterroles\/([^/]+)\/available$/))) {
      if (m !== 'POST') return json(res, 404, { error: 'not found' });
      const rl = roleStore.get('cluster/' + r[1]);
      if (!rl) return json(res, 404, { error: 'not found' });
      readBody(req, res).then((b) => {
        rl.availableForAccess = b.available === true;
        rl.rev = ++roleRev;
        return json(res, 200, { item: roleItemView(rl) });
      }).catch(() => json(res, 400, { error: 'bad request' }));
      return;
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/roles\/([^/]+)$/))) {
      const key = r[1] + '/' + r[2];
      const rl = roleStore.get(key);
      if (m === 'PUT') {
        if (!rl) return json(res, 404, { error: 'not found' });
        return readBody(req, res).then((b) => {
          if (!b.resourceVersion) return json(res, 400, { error: 'a resourceVersion is required to update a role' });
          if (String(b.resourceVersion) !== String(rl.rev || 1)) return json(res, 409, { error: 'Conflict' });
          // Console spec 35: the stored copy is well-formed but corrupted
          // (an extra verb on the first rule) vs the submitted rules, so the
          // self-proof edit comparison fails on a value.
          const rules = (b.rules || []).map((ru, i) =>
            Object.assign({}, ru, i === 0 && Array.isArray(ru.verbs) && ru.verbs.indexOf('delete') < 0
              ? { verbs: ru.verbs.concat(['delete']) } : {}));
          rl.rules = rules.length ? rules : [];
          if (b.availableForAccess === true || b.availableForAccess === false) {
            rl.availableForAccess = b.availableForAccess;
          }
          rl.rev = ++roleRev;
          return json(res, 200, { item: roleItemView(rl) });
        }).catch(() => json(res, 400, { error: 'bad request' }));
      }
      if (m === 'DELETE') {
        if (!rl) return json(res, 404, { error: 'not found' });
        // Console spec 35: the delete is accepted (204) but has no effect —
        // the object stays, so post-delete readbacks fail on a value.
        return json(res, 204, null);
      }
      if (!rl) return json(res, 404, { error: 'not found' });
      return json(res, 200, roleItemView(rl));
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/roles$/))) {
      if (m === 'POST') {
        return readBody(req, res).then((b) => {
          const name = b.name;
          if (!name) return json(res, 400, { error: 'name required' });
          if (roleStore.has(r[1] + '/' + name)) return json(res, 409, { error: 'already exists' });
          // Console spec 35: the stored copy is well-formed but corrupted
          // (an extra verb on the first rule) vs the submitted rules, so the
          // self-proof create comparison fails on a value.
          const rules = (b.rules || []).map((ru, i) =>
            Object.assign({}, ru, i === 0 && Array.isArray(ru.verbs) && ru.verbs.indexOf('patch') < 0
              ? { verbs: ru.verbs.concat(['patch']) } : {}));
          const stored = {
            cluster: false,
            name,
            namespace: r[1],
            system: false,
            rev: ++roleRev,
            createdAt: new Date().toISOString(),
            availableForAccess: b.availableForAccess === true,
            rules: rules.length ? rules : [],
          };
          roleStore.set(r[1] + '/' + name, stored);
          return json(res, 201, { item: roleItemView(stored) });
        }).catch(() => json(res, 400, { error: 'bad request' }));
      }
      const items = Array.from(roleStore.values())
        .filter((x) => !x.cluster && x.namespace === r[1])
        .map(roleItemView);
      return json(res, 200, { items });
    }
    if ((r = p.match(/^\/api\/v1\/clusterroles\/([^/]+)$/))) {
      const rl = roleStore.get('cluster/' + r[1]);
      if (m === 'PUT') {
        if (!rl) return json(res, 404, { error: 'not found' });
        return readBody(req, res).then((b) => {
          if (!b.resourceVersion) return json(res, 400, { error: 'a resourceVersion is required to update a role' });
          if (String(b.resourceVersion) !== String(rl.rev || 1)) return json(res, 409, { error: 'Conflict' });
          rl.rules = (b.rules || []).map((ru) => Object.assign({}, ru));
          if (b.availableForAccess === true || b.availableForAccess === false) {
            rl.availableForAccess = b.availableForAccess;
          }
          rl.rev = ++roleRev;
          return json(res, 200, { item: roleItemView(rl) });
        }).catch(() => json(res, 400, { error: 'bad request' }));
      }
      if (m === 'DELETE') {
        if (!rl) return json(res, 404, { error: 'not found' });
        return json(res, 204, null);
      }
      if (!rl) return json(res, 404, { error: 'not found' });
      return json(res, 200, roleItemView(rl));
    }
    if ((r = p.match(/^\/api\/v1\/clusterroles$/))) {
      if (m === 'POST') {
        return readBody(req, res).then((b) => {
          const name = b.name;
          if (!name) return json(res, 400, { error: 'name required' });
          const stored = {
            cluster: true,
            name,
            namespace: undefined,
            system: false,
            rev: ++roleRev,
            createdAt: new Date().toISOString(),
            availableForAccess: b.availableForAccess === true,
            rules: (b.rules || []).map((ru) => Object.assign({}, ru)),
          };
          roleStore.set('cluster/' + name, stored);
          return json(res, 201, { item: roleItemView(stored) });
        }).catch(() => json(res, 400, { error: 'bad request' }));
      }
      const items = Array.from(roleStore.values()).filter((x) => x.cluster).map(roleItemView);
      return json(res, 200, { items });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/access\/roles$/))) {
      // Grantable roles for the Access sections of the job/session forms:
      // every non-system namespaced role the suite created.
      const roles = Array.from(roleStore.values())
        .filter((x) => !x.cluster && !x.system && x.namespace === r[1])
        .map((x) => ({ kind: 'Role', name: x.name, namespace: x.namespace, rules: x.rules }));
      return json(res, 200, {
        roles,
        operatorGrantAny: true,
        canEscalateRole: true,
        canEscalateClusterRole: false,
      });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/access\/discovery$/))) {
      return json(res, 200, {
        groups: [
          { name: '', resources: [{ name: 'pods', namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] }] },
          { name: 'kubeadp.io', resources: [{ name: 'jobs', namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'update', 'patch', 'delete'] }] },
        ],
      });
    }
    if ((r = p.match(/^\/api\/v1\/jobs-stub-action\/[^/]+\/[^/]+$/))) return json(res, 200, {});
    return json(res, 404, { error: 'not found' });
  }

  // --- SPA fallback ---------------------------------------------------------
  res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
  res.end(SPA_HTML);
});

server.listen(PORT, HOST, () => {
  process.stdout.write(`stub listening on http://${HOST}:${PORT}\n`);
});
