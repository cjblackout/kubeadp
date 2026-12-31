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

const rest = {
  // -- read surfaces ---------------------------------------------------------
  info: () => request('GET', '/info'),
  namespaces: () => request('GET', '/namespaces'),
  listJobs: () => request('GET', '/jobs'),
  nsJobs: (ns) => request('GET', `/namespaces/${ns}/jobs`),
  job: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}`),
  jobYaml: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}?output=yaml`),
  deleteJob: (ns, name) => request('DELETE', `/namespaces/${ns}/jobs/${name}`),
  stopJob: (ns, name) => request('POST', `/namespaces/${ns}/jobs/${name}/stop`),
  createJob: (ns, body) => request('POST', `/namespaces/${ns}/jobs`, { body }),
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
  jobTodo: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}/todo`),
  jobEvents: (ns, name) => request('GET', `/namespaces/${ns}/jobs/${name}/events`),
  jobLog: (ns, name, offset = 0) =>
    request('GET', `/namespaces/${ns}/jobs/${name}/job-log?offset=${offset}`),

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
