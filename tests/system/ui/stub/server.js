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
const zlib = require('zlib');

const PORT = Number(process.env.STUB_PORT || 4173);
const HOST = process.env.STUB_HOST || '127.0.0.1';
const NS = 'kubeadp-ui-test';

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
  podName: 'stub-pod-0000',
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

// Agent worker state served to the agent-detail page and the /worker/* API.
// Well-formed but DELIBERATELY WRONG vs the fixture manifest (projects, quota),
// so the J3/J4 cases navigate and then fail on a result comparison.
const agentProjects = [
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
</style>
</head>
<body>
<div id="root"></div>
<script>
(function () {
  var root = document.getElementById('root');
  // namespace injected server-side (the same NS the /api/v1 routes serve)
  var NS = ${JSON.stringify(NS)};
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
  function toast(msg) {
    var t = el('div', { class: 'fixed bottom-4 right-4' });
    t.appendChild(el('span', { text: msg }));
    document.body.appendChild(t);
    setTimeout(function () { t.remove(); }, 4000);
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
      'Review', 'Compact', 'Fork', 'Pause', 'Resume', 'Unrevert', 'Clean', 'Export tar.gz'];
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
    if (label === 'Export tar.gz') {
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

  function openDeleteDialog(ns, name) {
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
        .then(function () { location.reload(); })
        .catch(function () { location.reload(); });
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
      ['Status', w.status || ''],
      ['Engine', w.engine || ''],
      ['Model', w.model || ''],
      ['Started', w.startedAt || ''],
      ['Finished', w.finishedAt || ''],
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
    if (job.podName) rows.push(['Pod', job.namespace + '/' + job.podName]);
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
    lab.appendChild(el('span', { text: 'Stat summary only' }));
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
    p.appendChild(el('h4', { text: 'Worktree Files' }));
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
    table.appendChild(el('thead', null, [el('tr', null, [
      el('th', { text: 'Name' }), el('th', { text: 'Status' }),
      el('th', { text: 'Worker' }), el('th', { text: 'Namespace' })
    ])]));
    var tbody = el('tbody');
    table.appendChild(tbody);
    root.appendChild(table);
    var empty = el('p', { text: 'No jobs found' });
    root.appendChild(empty);
    api('/api/v1/jobs').then(function (r) { return r.json(); }).then(function (data) {
      var list = data.jobs || [];
      if (!list.length) return;
      empty.remove();
      list.forEach(function (j) {
        var tr = el('tr');
        var tdName = el('td');
        tdName.appendChild(el('a', { href: '/jobs/' + enc(j.namespace) + '/' + enc(j.name), text: j.name }));
        tr.appendChild(tdName);
        tr.appendChild(el('td', { text: j.phase || 'Pending' }));
        var tdWorker = el('td');
        tdWorker.appendChild(el('span', { text: (j.worker && j.worker.status) || '' }));
        tdWorker.appendChild(el('span', { class: 'font-mono', text: (j.worker && j.worker.engine) || '' }));
        tr.appendChild(tdWorker);
        tr.appendChild(el('td', { text: j.namespace }));
        tbody.appendChild(tr);
      });
    }).catch(function () {});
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
    root.appendChild(el('h2', { text: 'Create Job' }));
    var form = el('form');
    var state = { ns: '', agent: '', desc: '' };
    var submitBtn = el('button', { type: 'submit', text: 'Create Job', disabled: 'disabled' });
    function updateSubmit() {
      if (state.ns && state.agent && state.desc) submitBtn.removeAttribute('disabled');
      else submitBtn.setAttribute('disabled', 'disabled');
    }
    var nsBtn = el('button', { id: 'namespace', type: 'button', 'aria-haspopup': 'listbox' });
    nsBtn.textContent = 'Select...';
    nsBtn.addEventListener('click', function () { openListbox(nsBtn, [NS], function (v) { state.ns = v; updateSubmit(); }); });
    form.appendChild(nsBtn);
    form.appendChild(el('input', { id: 'name', placeholder: 'Auto-generated if empty' }));
    form.appendChild(el('button', { type: 'button', text: 'Agent' }));
    form.appendChild(el('button', { type: 'button', text: 'Agent Template' }));
    var agBtn = el('button', { id: 'agent', type: 'button', 'aria-haspopup': 'listbox' });
    agBtn.textContent = 'Select an agent...';
    agBtn.addEventListener('click', function () { openListbox(agBtn, [NS + '/j1-agent'], function (v) { state.agent = v; updateSubmit(); }); });
    form.appendChild(agBtn);
    form.appendChild(el('input', { id: 'attach-job-id' }));
    var desc = el('textarea', { id: 'description' });
    desc.addEventListener('input', function () { state.desc = desc.value; updateSubmit(); });
    form.appendChild(desc);
    form.appendChild(el('input', { id: 'timeout' }));
    form.appendChild(submitBtn);
    form.appendChild(el('a', { href: '/jobs', text: 'Cancel' }));
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var name = (form.querySelector('#name').value || '').trim();
      if (!name) name = 'j1-ui-' + Date.now().toString(36);
      var body = { name: name, description: state.desc, agentRef: { name: 'j1-agent' } };
      fetch('/api/v1/namespaces/' + enc(state.ns) + '/jobs', {
        method: 'POST',
        headers: Object.assign({ 'Content-Type': 'application/json' }, hdr()),
        body: JSON.stringify(body)
      }).then(function (r) {
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.json();
      }).then(function () {
        toast('Job "' + name + '" created successfully');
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

  function renderDetail(job, ns, name, tab) {
    root.innerHTML = '';
    var head = el('div', { class: 'flex items-center gap-2' });
    head.appendChild(el('h2', { class: 'font-display', text: job.name }));
    head.appendChild(el('span', { text: job.phase || 'Pending' }));
    var del = el('button', { type: 'button', text: 'Delete' });
    del.addEventListener('click', function () { openDeleteDialog(ns, name); });
    head.appendChild(del);
    root.appendChild(head);
    root.appendChild(el('p', { class: 'font-mono', text: job.namespace }));
    var nav = el('nav', { 'aria-label': 'Tabs' });
    ['Overview', 'Diff', 'Files', 'Todo', 'Logs', 'YAML'].forEach(function (t) {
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
    root.appendChild(el('a', { href: '/jobs', text: 'Back to Jobs' }));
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

  // ---- agent detail: projects / quota -------------------------------------
  var AGENT_PROJECTS = ${JSON.stringify(agentProjects)};
  var AGENT_QUOTA = ${JSON.stringify(agentQuota)};

  function projectsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-4' });
    p.appendChild(el('h3', { class: 'text-xs font-display uppercase tracking-wider', text: 'Projects' }));
    var wrap = el('div');
    p.appendChild(wrap);
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/projects')
      .then(function (r) { return r.json(); })
      .then(function (projs) {
        wrap.innerHTML = '';
        if (!projs || !projs.length) {
          wrap.appendChild(el('p', { class: 'text-xs text-stone-400 font-mono', text: 'No tracked projects found on worker.' }));
          return;
        }
        var space = el('div', { class: 'space-y-2' });
        projs.forEach(function (proj) {
          var card = el('div', { class: 'bg-stone-50 border border-stone-200 rounded-lg p-3 flex items-center justify-between gap-3' });
          var left = el('div');
          left.appendChild(el('h4', { class: 'text-xs font-semibold text-stone-800 font-mono', text: proj.name }));
          if (proj.source) {
            var sp = el('p', { class: 'text-[11px] text-stone-500 mt-0.5' });
            sp.appendChild(el('span', { class: 'text-stone-400', text: 'source: ' }));
            sp.appendChild(el('span', { class: 'font-mono', text: proj.source }));
            left.appendChild(sp);
          }
          if (proj.path) {
            var pp = el('p', { class: 'text-[11px] text-stone-400 font-mono mt-0.5 break-all' });
            pp.appendChild(el('span', { class: 'text-stone-300', text: 'path: ' }));
            pp.appendChild(document.createTextNode(proj.path));
            left.appendChild(pp);
          }
          if (proj.branch) {
            left.appendChild(el('p', { class: 'text-[11px] text-stone-400 font-mono mt-0.5', text: proj.branch + (proj.head ? ' @ ' + String(proj.head).slice(0, 8) : '') }));
          }
          card.appendChild(left);
          if (proj.jobs_count !== undefined) {
            card.appendChild(el('span', { class: 'text-xs text-stone-500 font-mono bg-stone-100 px-2 py-1 rounded', text: proj.jobs_count + (proj.jobs_count === 1 ? ' job' : ' jobs') }));
          }
          space.appendChild(card);
        });
        wrap.appendChild(space);
      }).catch(function () {});
    return p;
  }

  function quotaPane(ns, name) {
    var p = el('div');
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/quota')
      .then(function (r) { return r.json(); })
      .then(function (q) {
        p.innerHTML = '';
        if (!q) { p.appendChild(el('p', { class: 'font-mono', text: 'No quota data reported.' })); return; }
        var panel = el('div', { class: 'px-6 py-5 space-y-4', 'data-testid': 'quota-panel' });
        var head = el('div', { class: 'flex items-center gap-2 flex-wrap' });
        head.appendChild(el('h3', { class: 'text-xs font-display uppercase tracking-wider', text: 'Provider Quota' }));
        head.appendChild(el('span', { class: 'px-2 py-0.5 rounded-full text-[11px] font-medium border', text: q.enforcement || 'Warn' }));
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
      }).catch(function () {});
    return p;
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
      head.appendChild(el('span', { text: agent.role || '' }));
      root.appendChild(head);
      root.appendChild(el('p', { class: 'font-mono', text: agent.namespace }));
      var nav = el('nav', { 'aria-label': 'Tabs' });
      ['Overview', 'Projects', 'Quota'].forEach(function (t) {
        var b = el('button', { type: 'button', class: 'tab' });
        b.textContent = t;
        b.addEventListener('click', function () { location.hash = 'tab=' + t.toLowerCase(); });
        nav.appendChild(b);
      });
      root.appendChild(nav);
      var wrap = el('div', { id: 'pane' });
      root.appendChild(wrap);
      var active = ['overview', 'projects', 'quota'].indexOf(tab) >= 0 ? tab : 'overview';
      var pane;
      if (active === 'projects') pane = projectsPane(ns, name);
      else if (active === 'quota') pane = quotaPane(ns, name);
      else pane = el('div', { class: 'px-6 py-5' });
      wrap.appendChild(pane);
    }).catch(function () {
      root.innerHTML = '';
      root.appendChild(el('h3', { text: 'Agent Not Found' }));
      root.appendChild(el('p', { text: 'The agent "' + name + '" in namespace "' + ns + '" does not exist.' }));
    });
  }

  function render() {
    var path = location.pathname;
    if (!token) { renderLogin(); return; }
    if (path === '/') { loadDashboard(); return; }
    if (path === '/jobs') { loadJobs(); return; }
    if (path === '/jobs/create') { loadCreate(); return; }
    var am = path.match(/^\\/agents\\/([^/]+)\\/([^/]+)$/);
    if (am) { loadAgentDetail(am[1], am[2], activeTab()); return; }
    var dm = path.match(/^\\/jobs\\/([^/]+)\\/([^/]+)$/);
    if (dm) { loadDetail(dm[1], dm[2], activeTab()); return; }
    notFoundPage('', '');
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

function agentList(ns) {
  return { agents: [{ name: 'j1-agent', namespace: ns, role: 'worker', engine: 'stub-engine' }] };
}

const server = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://stub');
  const p = u.pathname;
  const m = req.method;

  // --- auth (middleware-level routes, not under /api/v1) ---
  if (p === '/auth/config') return json(res, 200, { enabled: false });
  if (p === '/auth/session') return json(res, 401, { error: 'unauthorized' });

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
    if ((r = p.match(/^\/api\/v1\/jobs$/))) return json(res, 200, { jobs: Array.from(jobs.values()) });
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
            created = {
              name,
              namespace: ns,
              phase: 'Pending',
              description: b.description || '',
              agentRef: b.agentRef || { name: 'j1-agent' },
              jobId: 'stub-job-id-' + Math.random().toString(16).slice(2, 8),
              createdAt: new Date().toISOString(),
              worker: { status: 'queued' },
              conditions: [],
              actionRequests: [],
            };
            jobs.set(ns + '/' + name, created);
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
      if (action === 'files') return json(res, 200, [{ name: 'stub.txt', type: 'f', path: 'stub.txt' }]);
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
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents$/))) return json(res, 200, agentList(r[1]));
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/capabilities$/))) {
      return json(res, 200, { capabilities: ['stub-capability'] });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/projects$/))) {
      return json(res, 200, agentProjects);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/quota$/))) {
      return json(res, 200, agentQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/quota$/))) {
      return json(res, 200, agentWorkerQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)$/))) {
      return json(res, 200, { name: r[2], namespace: r[1], role: 'worker', engine: 'stub-engine' });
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
