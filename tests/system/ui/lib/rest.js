'use strict';

// Independent REST client. It talks to the kubeadp HTTP API with raw fetch —
// NOT the dashboard's own api client, NOT the browser. This is the
// "independent source of truth" half of every comparison: the page object reads
// what the UI rendered, rest.js reads what the API says, and the test asserts
// the two (and the kubectl CR, via lib/k8s.js) agree.
//
// Every method throws on a non-2xx status. A test that needs to assert a 404
// (e.g. after delete) uses expectStatus and inspects the code explicitly.

const { env } = require('./env');

const BASE = (url) => `${env.serverUrl}/api/v1${url}`;

function headers() {
  const h = { 'X-Requested-With': 'kubeadp' };
  if (env.token) h['Authorization'] = `Bearer ${env.token}`;
  return h;
}

async function request(method, path, { body, raw = false, timeoutMs = 30000 } = {}) {
  const url = path.startsWith('http') ? path : BASE(path);
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  let res;
  try {
    res = await fetch(url, {
      method,
      headers: body ? { ...headers(), 'Content-Type': 'application/json' } : headers(),
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: ctrl.signal,
      redirect: 'manual',
    });
  } finally {
    clearTimeout(timer);
  }
  if (raw) return res;
  const status = res.status;
  let payload = null;
  const text = await res.text();
  if (text) {
    try { payload = JSON.parse(text); } catch { payload = text; }
  }
  if (status < 200 || status >= 300) {
    const msg = typeof payload === 'string' ? payload.slice(0, 300) : JSON.stringify(payload).slice(0, 300);
    throw new Error(`REST ${method} ${url} -> ${status}: ${msg}`);
  }
  return payload;
}

// Build a ?query string from an object of params, skipping empty values.
function qs(q) {
  if (!q) return '';
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) {
    if (v !== undefined && v !== null && v !== '') p.set(k, String(v));
  }
  const s = p.toString();
  return s ? `?${s}` : '';
}

// A request that does not throw on non-2xx: returns {status, body} so a test
// can assert the status code explicitly (invalid label selector -> 400, an
// invalid job name -> 4xx).
async function rawStatus(method, path, body) {
  const res = await request(method, path, { body, raw: true });
  let text = '';
  try { text = await res.text(); } catch { text = ''; }
  return { status: res.status, body: text };
}

// Generic kind CRUD (supervisor round-14 point 2). Every kind has a list and a
// single-read route (internal/server/authz.go); the walk drives filter, sort,
// object, delete and action rules through these instead of one function per
// kind. `role` can name a cluster-scoped Role (kind 'role', name 'cluster').
// `config` is cluster-scoped with no name (GET /api/v1/config).
const KIND_PLURAL = {
  agent: 'agents',
  agenttemplate: 'agenttemplates',
  a2apolicy: 'a2apolicies',
  agentsession: 'agentsessions',
  config: 'config',
  cronjob: 'cronjobs',
  job: 'jobs',
  project: 'projects',
  role: 'roles',
  team: 'teams',
};

function kindListPath(kind, ns) {
  if (kind === 'config') return `/config`;
  return `/namespaces/${ns}/${KIND_PLURAL[kind]}`;
}
function kindItemPath(kind, ns, name) {
  if (kind === 'config') return `/config`;
  return `/namespaces/${ns}/${KIND_PLURAL[kind]}/${name}`;
}

const rest = {
  // -- generic kind CRUD (one rule over all kinds) ---------------------------
  // List with optional query (name, sortBy, sortOrder, labelSelector, ...).
  list: (kind, ns, query) => request('GET', `${kindListPath(kind, ns)}${qs(query)}`),
  // Read a single object; 404 must be asserted by the caller via expectStatus.
  read: (kind, ns, name) => request('GET', kindItemPath(kind, ns, name)),
  create: (kind, ns, body) => request('POST', kindListPath(kind, ns), { body }),
  update: (kind, ns, name, body) =>
    request('PUT', kindItemPath(kind, ns, name), { body }),
  patch: (kind, ns, name, body) =>
    request('PATCH', kindItemPath(kind, ns, name), { body }),
  remove: (kind, ns, name) => request('DELETE', kindItemPath(kind, ns, name)),
  // Raw delete for asserting a 404 after delete (object gone -> read gives 404).
  removeRaw: (kind, ns, name) =>
    request('DELETE', kindItemPath(kind, ns, name), { raw: true }),
  // Fire any request and return {status, body} without throwing (used to prove
  // a viewer-token mutation is answered 403 and left the object unchanged).
  status: (method, path, body) => rawStatus(method, path, body),

  // -- read surfaces ---------------------------------------------------------
  info: () => request('GET', '/info'),
  namespaces: () => request('GET', '/namespaces'),
  listJobs: () => request('GET', '/jobs'),
  // Jobs list (all-namespaces view) with query parameters: name, labelSelector,
  // state, limit, offset, sortBy, sortOrder (the server contract of
  // ParseFilterOptions; agent and cronjob are client-side filters of the list).
  listJobsQ: (q) => request('GET', `/jobs${qs(q)}`),
  nsJobs: (ns) => request('GET', `/namespaces/${ns}/jobs`),
  job: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}`),
  jobYaml: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}?output=yaml`),
  deleteJob: (ns, name) => request('DELETE', `/namespaces/${ns}/jobs/${name}`),
  stopJob: (ns, name) => request('POST', `/namespaces/${ns}/jobs/${name}/stop`),
  createJob: (ns, body) => request('POST', `/namespaces/${ns}/jobs`, { body }),
  // Raw create: the spec asserts the rejection of an invalid job name.
  createJobRaw: (ns, body) => rawStatus('POST', `/namespaces/${ns}/jobs`, body),
  // Raw list: the spec asserts the 400 for an invalid label selector.
  listJobsRaw: (q) => rawStatus('GET', `/jobs${qs(q)}`),
  // cronjobs (J43: scheduled work) — list, single, trigger and delete
  cronJobs: (ns) => request('GET', `/namespaces/${ns}/cronjobs`),
  cronJob: (ns, name) => request('GET', `/namespaces/${ns}/cronjobs/${name}`),
  triggerCronJob: (ns, name) => request('POST', `/namespaces/${ns}/cronjobs/${name}/trigger`),
  deleteCronJob: (ns, name) => request('DELETE', `/namespaces/${ns}/cronjobs/${name}`),
  agents: (ns) => request('GET', `/namespaces/${ns}/agents`),
  agent: (ns, name) => request('GET', `/namespaces/${ns}/agents/${name}`),
  agentWorkerCapabilities: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/worker/capabilities`),
  // agent worker models (defect UI-1: empty model list on a fresh engine)
  agentWorkerModels: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/worker/models`),
  // agent worker projects / quota (J3/J4)
  getAgentWorkerProjects: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/worker/projects`),
  getAgentQuota: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/quota`),
  refreshAgentQuota: (ns, name) =>
    request('POST', `/namespaces/${ns}/agents/${name}/quota/refresh`),
  getAgentWorkerQuota: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/worker/quota`),
  // agent sessions (defect UI-2: a session must run the engine of its agent).
  // The dashboard SessionDrawer lists them per orchestrator agent; each
  // session's engine must equal the agent's engine.
  agentSessions: (ns) => request('GET', `/namespaces/${ns}/agentsessions`),
  agentSession: (ns, name) => request('GET', `/namespaces/${ns}/agentsessions/${name}`),
  createAgentSession: (ns, body) => request('POST', `/namespaces/${ns}/agentsessions`, { body }),
  deleteAgentSession: (ns, name) => request('DELETE', `/namespaces/${ns}/agentsessions/${name}`),
  // Derive the object name the server will use for a session created with this
  // display name on this agent (the create form has no name field).
  namePreview: (ns, { displayName, agentName }) =>
    request('POST', `/namespaces/${ns}/agentsessions/name-preview`, {
      body: { displayName, agentName },
    }),
  // Lifecycle: the supervisor start / stop / restart of a session.
  startAgentSession: (ns, name) =>
    request('POST', `/namespaces/${ns}/agentsessions/${name}/start`, { body: {} }),
  stopAgentSession: (ns, name) =>
    request('POST', `/namespaces/${ns}/agentsessions/${name}/stop`, { body: {} }),
  restartAgentSession: (ns, name) =>
    request('POST', `/namespaces/${ns}/agentsessions/${name}/restart`, { body: {} }),
  // The bounded ring log (PTY output), byte-based tail.
  sessionLog: (ns, name, { tail } = {}) =>
    request('GET', `/namespaces/${ns}/agentsessions/${name}/log${tail ? `?tail=${tail}` : ''}`),
  // Share link: read, configure, revoke.
  getSessionShare: (ns, name) =>
    request('GET', `/namespaces/${ns}/agentsessions/${name}/share`),
  updateSessionShare: (ns, name, body) =>
    request('POST', `/namespaces/${ns}/agentsessions/${name}/share`, { body: body || {} }),
  deleteSessionShare: (ns, name) =>
    request('DELETE', `/namespaces/${ns}/agentsessions/${name}/share`),
  // Send input to a running session (the terminal message path).
  messageAgentSession: (ns, name, text) =>
    request('POST', `/namespaces/${ns}/agentsessions/${name}/message`, { body: { text } }),
  // worker auth status / start (defect UI-3: a login flow started must show a
  // link/code the user can act on, for every engine).
  agentWorkerAuthStatus: (ns, name) =>
    request('GET', `/namespaces/${ns}/agents/${name}/worker/auth/status`),
  startAgentWorkerAuth: (ns, name, req) =>
    request('POST', `/namespaces/${ns}/agents/${name}/worker/auth/start`, { body: req || {} }),
  cancelAgentWorkerAuth: (ns, name) =>
    request('POST', `/namespaces/${ns}/agents/${name}/worker/auth/cancel`, { body: {} }),

  // -- job detail read surfaces ---------------------------------------------
  jobDiff: (ns, name, { stat = false } = {}) =>
    request('GET', `/namespaces/${ns}/jobs/${name}/diff${stat ? '?stat=true' : ''}`),
  jobFiles: (ns, name, { path = '' } = {}) =>
    request('GET', `/namespaces/${ns}/jobs/${name}/files${path ? `?path=${encodeURIComponent(path)}` : ''}`),
  jobCat: (ns, name, path) =>
    request('GET', `/namespaces/${ns}/jobs/${name}/cat?path=${encodeURIComponent(path)}`),
  sessionFiles: (ns, name, { path = '' } = {}) =>
    request('GET', `/namespaces/${ns}/agentsessions/${name}/files${path ? `?path=${encodeURIComponent(path)}` : ''}`),
  sessionCat: (ns, name, path) =>
    request('GET', `/namespaces/${ns}/agentsessions/${name}/cat?path=${encodeURIComponent(path)}`),
  jobTodo: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}/todo`),
  jobEvents: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}/events`),
  jobLog: (ns, name, offset = 0) =>
    request('GET', `/namespaces/${ns}/jobs/${name}/job-log?offset=${offset}`),

  // Share links are public (outside /api/v1 and outside auth). This returns
  // the raw status + body so a test can assert on a rejected token.
  async shareInfo(token) {
    const res = await request('GET', `${env.serverUrl}/s/${token}/info`, { raw: true });
    const body = await res.text();
    return { status: res.status, body };
  },

  // -- job actions (POST, JSON body) -----------------------------------------
  act: (ns, name, action, body) =>
    request('POST', `/namespaces/${ns}/jobs/${name}/${action}`, { body: body || {} }),

  // export returns raw bytes (tar.gz)
  async exportJob(ns, name) {
    const res = await request('GET', `/namespaces/${ns}/jobs/${name}/export`, { raw: true });
    const buf = Buffer.from(await res.arrayBuffer());
    if (res.status < 200 || res.status >= 300) {
      throw new Error(`REST GET export ${ns}/${name} -> ${res.status}`);
    }
    return { status: res.status, bytes: buf, contentType: res.headers.get('content-type') || '' };
  },

  // Raw SSE read of the /logs stream: returns {lines, events, status} after the
  // stream closes or `maxMs` elapses. Used to compare the Logs tab against the
  // stream itself (independent of the browser's EventSource).
  async logsStream(ns, name, { maxMs = 8000 } = {}) {
    const url = BASE(`/namespaces/${ns}/jobs/${name}/logs`);
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), maxMs);
    const events = [];
    let text = '';
    try {
      const res = await fetch(url, { headers: headers(), signal: ctrl.signal });
      if (res.status < 200 || res.status >= 300) {
        const t = await res.text().catch(() => '');
        throw new Error(`REST GET logs ${ns}/${name} -> ${res.status}: ${t.slice(0, 200)}`);
      }
      const reader = res.body.getReader();
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        text += Buffer.from(value).toString('utf8');
        let idx;
        while ((idx = text.indexOf('\n\n')) >= 0) {
          const chunk = text.slice(0, idx);
          text = text.slice(idx + 2);
          const ev = { event: 'message', data: '' };
          for (const line of chunk.split('\n')) {
            if (line.startsWith('event:')) ev.event = line.slice(6).trim();
            else if (line.startsWith('data:')) ev.data += line.slice(5).trim();
          }
          if (ev.data) {
            try { ev.json = JSON.parse(ev.data); } catch { ev.json = null; }
            events.push(ev);
          }
        }
      }
    } catch (e) {
      if (e.name !== 'AbortError') throw e;
    } finally {
      clearTimeout(timer);
    }
    const lines = events
      .filter((e) => e.json && e.json.type === 'log' && typeof e.json.content === 'string')
      .map((e) => e.json.content);
    return { events, lines, text };
  },
};

module.exports = { rest };
