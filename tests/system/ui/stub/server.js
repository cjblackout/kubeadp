'use strict';

// Fault-injection target for `--self-proof`.
//
// Serves, in one process:
//  1. a minimal SPA that reproduces the dashboard's DOM anchors (ids,
//     data-testids, tab nav, dt/dd pairs, modals, toasts container) with
//     EMPTY / ZERO values — no job name, no phase, no worker panel data, no
//     diff/files/todo/log lines; and
//  2. the /api/v1 surface answering empty lists, 200 {}, empty text and 404s.
//
// The J1 suite's cases compare every displayed value against the fixture
// manifest, the REST API and the kubectl CR. Against this server all three
// sources are empty/absent, so every case must FAIL. --self-proof fails the
// run if any case passes.

const http = require('http');

const PORT = Number(process.env.STUB_PORT || 4173);
const HOST = process.env.STUB_HOST || '127.0.0.1';

// ---------------------------------------------------------------------------
// SPA: same anchors as the real dashboard, zero data.
// ---------------------------------------------------------------------------
const SPA_HTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>kubeadp stub</title>
<style>
  body { font-family: ui-sans-serif, system-ui, sans-serif; margin: 0; }
  .always-dark { background: #0c0a09; color: #e7e5e4; }
  .cm-content { min-height: 120px; outline: none; }
  .font-mono { font-family: ui-monospace, monospace; }
  button { cursor: pointer; }
</style>
</head>
<body>
<div id="root"></div>
<script>
(function () {
  var root = document.getElementById('root');
  var token = '';
  try { token = localStorage.getItem('kubeadp.token') || ''; } catch (e) {}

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

  function renderLogin() {
    root.innerHTML = '';
    root.appendChild(el('h2', null, [el('span', { text: 'Sign in' })]));
    var form = el('form');
    form.appendChild(el('input', { id: 'bearer-token', type: 'password', placeholder: 'Bearer token' }));
    var btn = el('button', { type: 'submit', text: 'Sign in' });
    form.appendChild(btn);
    form.addEventListener('submit', function (e) { e.preventDefault(); });
    root.appendChild(form);
  }

  // ---- detail page pieces ---------------------------------------------------
  function actionBar(jobName) {
    var bar = el('div', { class: 'p-3 bg-stone-50' });
    var labels = ['Retry', 'Message', 'Interrupt', 'Kill', 'Commit', 'Discard',
      'Review', 'Compact', 'Fork', 'Pause', 'Resume', 'Unrevert', 'Clean', 'Export tar.gz'];
    labels.forEach(function (label) {
      var b = el('button', { type: 'button' });
      b.textContent = label;
      b.addEventListener('click', function () { onAction(label, jobName); });
      bar.appendChild(b);
    });
    return bar;
  }

  var MODAL_TITLES = {
    Retry: 'Retry with prompt',
    Message: 'Send message to job',
    Commit: 'Commit changes',
    Discard: 'Delete untracked files'
  };

  function onAction(label, jobName) {
    if (label === 'Export tar.gz') {
      // fire a real browser download so the download event exists;
      // the body is not a tar archive, so content checks must fail
      var a = el('a', { href: '/dl/' + jobName + '.tar.gz', download: jobName + '.tar.gz' });
      document.body.appendChild(a);
      a.click();
      a.remove();
      return;
    }
    if (label === 'Kill') {
      var dlg = el('div', { class: 'fixed inset-0' });
      dlg.appendChild(el('h3', { text: 'Kill Job' }));
      var k = el('button', { type: 'button', text: 'Kill' });
      k.addEventListener('click', function () { dlg.remove(); postAction('kill', jobName); });
      dlg.appendChild(k);
      root.appendChild(dlg);
      return;
    }
    if (MODAL_TITLES[label]) {
      var m = el('div', { class: 'fixed inset-0' });
      m.appendChild(el('h3', { text: MODAL_TITLES[label] }));
      m.appendChild(el('textarea'));
      var s = el('button', { type: 'button', text: 'Submit' });
      s.addEventListener('click', function () {
        m.remove();
        postAction(label.toLowerCase(), jobName);
      });
      m.appendChild(s);
      root.appendChild(m);
    }
  }

  function postAction(name, jobName) {
    // The stub records nothing: actions have no durable effect.
    fetch('/api/v1/jobs-stub-action/' + encodeURIComponent(name) + '/' + encodeURIComponent(jobName), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}'
    }).catch(function () {});
  }

  function workerPanel() {
    var panel = el('div', { 'data-testid': 'job-worker-panel' });
    panel.appendChild(el('div', { 'data-testid': 'worker-job-lost-banner', role: 'status', text: 'Worker job lost' }));
    panel.appendChild(el('dt', { text: 'Worker Job' }));
    var dd = el('dd');
    var rows = ['Job ID', 'Status', 'Engine', 'Model', 'Started', 'Finished', 'Branch', 'Commit', 'Tokens', 'Cost'];
    rows.forEach(function (label) {
      var row = el('div', { class: 'flex justify-between' });
      row.appendChild(el('dt', { text: label }));
      row.appendChild(el('dd', { class: 'text-right', text: '0' }));
      dd.appendChild(row);
    });
    panel.appendChild(dd);
    return panel;
  }

  function overviewPane() {
    var p = el('div');
    p.appendChild(actionBar('stub'));
    var grid = el('div', { class: 'grid grid-cols-2' });
    [['Duration', '-'], ['Start Time', '-'], ['Completion', '-'], ['Timeout', '0'], ['Pod', 'stub/0']].forEach(function (kv) {
      var cell = el('div');
      cell.appendChild(el('dt', { text: kv[0] }));
      cell.appendChild(el('dd', { class: 'text-sm text-stone-800', text: kv[1] }));
      grid.appendChild(cell);
    });
    p.appendChild(grid);
    var desc = el('div');
    desc.appendChild(el('dt', { text: 'Description' }));
    desc.appendChild(el('dd', null, [el('pre', { text: '0' })]));
    p.appendChild(desc);
    p.appendChild(workerPanel());
    var ag = el('div');
    ag.appendChild(el('h3', { text: 'Agent' }));
    ag.appendChild(el('a', { href: '/agents/stub/0', text: '0' }));
    p.appendChild(ag);
    var cond = el('div');
    cond.appendChild(el('dt', { text: 'Conditions' }));
    var cdd = el('dd');
    var c0 = el('div', { class: 'bg-stone-50' });
    c0.appendChild(el('span', { class: 'font-medium', text: 'Stubbed' }));
    c0.appendChild(el('span', { text: 'False' }));
    cdd.appendChild(c0);
    cond.appendChild(cdd);
    p.appendChild(cond);
    return p;
  }

  function diffPane() {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Worktree Changes (Diff)' }));
    var lab = el('label');
    lab.appendChild(el('input', { type: 'checkbox' }));
    lab.appendChild(el('span', { text: 'Stat summary only' }));
    p.appendChild(lab);
    var dark = el('div', { class: 'always-dark' });
    dark.appendChild(el('pre', null, [el('div', { text: ' ' })]));
    p.appendChild(dark);
    return p;
  }

  function filesPane() {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Worktree Files' }));
    p.appendChild(el('p', { text: 'No files found' }));
    return p;
  }

  function todoPane() {
    var p = el('div');
    p.appendChild(el('h4', { text: 'Agent Job Checklist' }));
    p.appendChild(el('p', { text: 'No items reported.' }));
    return p;
  }

  function logsPane() {
    var p = el('div');
    var dark = el('div', { class: 'always-dark' });
    var head = el('div');
    head.appendChild(el('span', { text: 'Logs' }));
    head.appendChild(el('span', { class: 'font-mono', text: 'Connected' }));
    dark.appendChild(head);
    var body = el('div', { class: 'font-mono' });
    body.appendChild(el('div', null, [el('span', { text: 'Waiting for logs...' })]));
    dark.appendChild(body);
    p.appendChild(dark);
    return p;
  }

  function yamlPane() {
    var p = el('div');
    var cm = el('div', { class: 'cm-content', contenteditable: 'true' });
    cm.textContent = '';
    p.appendChild(cm);
    return p;
  }

  // ---- pages ----------------------------------------------------------------
  function jobsPage() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'Jobs' }));
    root.appendChild(el('a', { href: '/jobs/create', text: 'New Job' }));
    var table = el('table');
    var thead = el('thead', null, [el('tr', null, [el('th', { text: 'Name' }), el('th', { text: 'Status' })])]);
    table.appendChild(thead);
    table.appendChild(el('tbody'));
    root.appendChild(table);
    root.appendChild(el('p', { text: 'No jobs found' }));
  }

  function createPage() {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'Create Job' }));
    var form = el('form');
    var nsBtn = el('button', { id: 'namespace', type: 'button', 'aria-haspopup': 'listbox' });
    nsBtn.textContent = 'Select...';
    form.appendChild(nsBtn);
    form.appendChild(el('input', { id: 'name', placeholder: 'Auto-generated if empty' }));
    form.appendChild(el('button', { type: 'button', text: 'Agent' }));
    var agBtn = el('button', { id: 'agent', type: 'button', 'aria-haspopup': 'listbox' });
    agBtn.textContent = 'Select an agent...';
    form.appendChild(agBtn);
    form.appendChild(el('input', { id: 'attach-job-id' }));
    form.appendChild(el('textarea', { id: 'description' }));
    form.appendChild(el('input', { id: 'timeout' }));
    // disabled: the stub has no agents to submit against
    form.appendChild(el('button', { type: 'submit', text: 'Create Job', disabled: 'disabled' }));
    form.appendChild(el('a', { href: '/jobs', text: 'Cancel' }));
    form.addEventListener('submit', function (e) { e.preventDefault(); });
    root.appendChild(form);
  }

  function detailPage(ns, name, tab) {
    root.innerHTML = '';
    var head = el('div', { class: 'flex items-center' });
    var h2 = el('h2', { class: 'font-display', text: '0' });
    head.appendChild(h2);
    head.appendChild(el('span', { text: 'Pending' }));
    var del = el('button', { type: 'button', text: 'Delete' });
    del.addEventListener('click', function () {
      var dlg = el('div', { class: 'fixed inset-0' });
      dlg.appendChild(el('h3', { text: 'Delete Job' }));
      dlg.appendChild(el('p', { text: 'Delete this job?' }));
      dlg.appendChild(el('button', { type: 'button', text: 'Cancel' }));
      var confirm = el('button', { type: 'button', text: 'Delete' });
      confirm.addEventListener('click', function () {
        dlg.remove();
        fetch('/api/v1/namespaces/' + encodeURIComponent(ns) + '/jobs/' + encodeURIComponent(name), { method: 'DELETE' }).catch(function () {});
      });
      dlg.appendChild(confirm);
      root.appendChild(dlg);
    });
    head.appendChild(del);
    root.appendChild(head);
    root.appendChild(el('p', { class: 'font-mono', text: '0' }));

    var nav = el('nav', { 'aria-label': 'Tabs' });
    ['Overview', 'Diff', 'Files', 'Todo', 'Logs', 'YAML'].forEach(function (t) {
      var b = el('button', { type: 'button', class: 'tab' });
      b.textContent = t;
      b.addEventListener('click', function () { location.hash = 'tab=' + t.toLowerCase(); });
      nav.appendChild(b);
    });
    root.appendChild(nav);

    var panes = {
      overview: overviewPane(),
      diff: diffPane(),
      files: filesPane(),
      todo: todoPane(),
      logs: logsPane(),
      yaml: yamlPane()
    };
    var active = panes[tab] ? tab : 'overview';
    root.appendChild(panes[active]);
  }

  function notFoundPage(ns, name) {
    root.innerHTML = '';
    root.appendChild(el('h2', { text: 'Not found' }));
    root.appendChild(el('p', { text: 'The job "0" in namespace "0" does not exist.' }));
  }

  function render() {
    var path = location.pathname;
    var hash = location.hash || '';
    var tab = 'overview';
    var m = hash.match(/tab=([a-z]+)/);
    if (m) tab = m[1];
    if (!token) { renderLogin(); return; }
    if (path === '/' || path === '/jobs') { jobsPage(); return; }
    if (path === '/jobs/create') { createPage(); return; }
    var dm = path.match(/^\\/jobs\\/([^/]+)\\/([^/]+)$/);
    if (dm) { detailPage(dm[1], dm[2], tab); return; }
    notFoundPage(path, '');
  }

  window.addEventListener('hashchange', render);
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

function sse(res, closeMs) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    'Connection': 'keep-alive',
  });
  res.write('event: message\ndata: {"type":"status","phase":"Succeeded","podPhase":"Succeeded"}\n\n');
  // no log events at all: the authoritative log lines are absent by design
  setTimeout(() => {
    res.write('event: message\ndata: {"type":"complete","phase":"Succeeded"}\n\n');
    res.end();
  }, closeMs || 300);
}

const server = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://stub');
  const p = u.pathname;
  const m = req.method;

  // --- auth (middleware-level routes, not under /api/v1) ---
  if (p === '/auth/config') return json(res, 200, { enabled: false });
  if (p === '/auth/session') return json(res, 401, { error: 'unauthorized' });

  // --- downloads (export) ---
  if (p.startsWith('/dl/')) {
    res.writeHead(200, {
      'Content-Type': 'application/octet-stream',
      'Content-Disposition': `attachment; filename="${p.slice(4)}"`,
    });
    // not a tar archive: content assertions against the fixture must fail
    return res.end(Buffer.from('STUB-EMPTY'));
  }

  // --- health (the app probes it; keep it 200) ---
  if (p === '/healthz' || p === '/readyz') return json(res, 200, { ok: true });

  // --- API v1: everything empty / zero / 404 ------------------------------
  if (p.startsWith('/api/v1/')) {
    let r;
    if ((r = p.match(/^\/api\/v1\/info$/))) return json(res, 200, {});
    if ((r = p.match(/^\/api\/v1\/namespaces$/))) return json(res, 200, { namespaces: [] });
    if ((r = p.match(/^\/api\/v1\/jobs$/))) return json(res, 200, { jobs: [] });
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/jobs$/))) {
      if (m === 'POST') return json(res, 200, {});
      return json(res, 200, { jobs: [] });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)\/logs$/))) {
      return sse(res);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)\/(events|export|diff|files|cat|todo|permissions|job-log)$/))) {
      const action = r[3];
      if (action === 'events') return sse(res);
      if (action === 'export') {
        res.writeHead(200, { 'Content-Type': 'application/octet-stream' });
        return res.end(Buffer.from('STUB-EMPTY'));
      }
      if (action === 'diff') return json(res, 200, '', 'text/plain; charset=utf-8');
      if (action === 'files') return json(res, 200, []);
      if (action === 'cat') return json(res, 200, '', 'text/plain; charset=utf-8');
      if (action === 'todo') return json(res, 200, []);
      if (action === 'permissions') return json(res, 200, []);
      return json(res, 200, {}); // job-log
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/jobs\/([^/]+)\/stop$/))) return json(res, 200, {});
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/jobs\/([^/]+)\/(retry|kill|commit|discard|clean|review|message|interrupt|pause|compact|fork|revert|resume|unrevert|quota-override)$/))) {
      // actions are accepted but have no durable effect (the CR never changes)
      return json(res, 200, {});
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/jobs\/([^/]+)$/))) {
      if (u.searchParams.get('output') === 'yaml') {
        // deliberately incomplete: names the job, nothing else
        return json(res, 200, `name: ${r[2]}\n`, 'text/plain; charset=utf-8');
      }
      if (m === 'DELETE') return json(res, 200, {});
      // the job does not exist: no fixture, no values, nothing to display
      return json(res, 404, { error: 'not found' });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents$/))) return json(res, 200, { agents: [] });
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/capabilities$/))) {
      return json(res, 200, { capabilities: [] });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+$/))) {
      return json(res, 404, { error: 'not found' });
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
