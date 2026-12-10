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
  podName: 'stub-pod-todo',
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
    form.appendChild(el('button', { id: 'attach-job-id', type: 'button', 'aria-haspopup': 'listbox', text: 'Select an agent first...' }));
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

  // ---- agents list ---------------------------------------------------------
  // The global "sessions" route has been removed: /sessions* now resolves to an
  // Agent's page (UI-11). /agents is where the redirects land.
  function loadAgents() {
    root.innerHTML = '';
    root.appendChild(el('p', { text: 'Loading...' }));
    api('/api/v1/namespaces/' + enc(NS) + '/agents').then(function (r) { return r.json(); }).then(function (data) {
      root.innerHTML = '';
      root.appendChild(el('h2', { class: 'font-display text-2xl font-bold text-stone-900 tracking-tight', text: 'Agents' }));
      var list = el('div', { class: 'space-y-2 mt-4' });
      (data.agents || []).forEach(function (a) {
        list.appendChild(el('a', { class: 'block font-mono text-blue-600 underline', href: '/agents/' + enc(a.namespace || NS) + '/' + enc(a.name), text: a.name }));
      });
      root.appendChild(list);
    }).catch(function () {
      root.innerHTML = '';
      root.appendChild(el('h2', { class: 'font-display text-2xl font-bold', text: 'Agents' }));
    });
  }

  // ---- agent detail: projects / quota -------------------------------------
  var AGENT_PROJECTS = ${JSON.stringify(agentProjects)};
  var AGENT_QUOTA = ${JSON.stringify(agentQuota)};
  var AGENT_MODELS = ${JSON.stringify(agentModels)};
  var AGENT_SESSIONS = ${JSON.stringify(agentSessions)};

  function modelsPane(ns, name) {
    var p = el('div', { class: 'px-6 py-5 space-y-4' });
    api('/api/v1/namespaces/' + enc(ns) + '/agents/' + enc(name) + '/worker/models')
      .then(function (r) { return r.json(); })
      .then(function (models) {
        var list = Array.isArray(models) ? models : ((models && models.models) || []);
        p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider', text: 'Available Models (' + list.length + ')' }));
        if (!list.length) {
          p.appendChild(el('p', { class: 'text-xs text-stone-400 font-mono', text: 'No models configured for this engine' }));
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
    block.appendChild(el('p', { class: 'text-xs text-stone-500 mt-1', text: 'Start the session to attach a terminal. The ring log keeps working meanwhile.' }));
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
          wrap.appendChild(el('div', { class: 'border border-dashed border-stone-300 rounded-lg p-4 text-center' }));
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
          [['terminal'], ['log'], ['message'], ['config']].forEach(function (v) {
            var tb = el('button', { type: 'button', class: 'px-3 py-2 text-xs font-medium', text: v[0] });
            tabs.appendChild(tb);
          });
          body.appendChild(tabs);
          // terminal view: the SessionTerminal error panel (UI-4 surface)
          body.appendChild(sessionTerminalErrorPane(s));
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
    p.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider', text: 'Worker Authentication & OAuth' }));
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
              urlBox.appendChild(el('p', { class: 'font-semibold mb-1', text: 'Open this URL in your browser to authorize:' }));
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

  function agentOverviewPane(agent) {
    var p = el('div', { class: 'px-6 py-5 space-y-6' });
    if (!agent.workerStatus) return p;
    var ws = agent.workerStatus;
    var live = el('div');
    live.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-4', text: 'Worker Live State' }));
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
      ? ((disk.freeBytes || 0) / 1024 / 1024 / 1024).toFixed(1) + ' GB'
      : '-';
    grid.appendChild(c4[0]);
    live.appendChild(grid);
    p.appendChild(live);
    // Agent health conditions (UI-10 defect surface). The real Agent page shows
    // its health conditions on the overview (J6-13/J6-14): missing global
    // instructions and invisible mounts must surface as conditions. The stub
    // serves DELIBERATELY WRONG conditions — both marked True — so the section
    // renders (well-formed) but the health outcome is flipped.
    var conds = agent.conditions || [];
    if (conds.length) {
      var cblock = el('div');
      cblock.appendChild(el('h3', { class: 'text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3', text: 'Conditions' }));
      var clist = el('div', { class: 'space-y-2' });
      conds.forEach(function (c) {
        var card = el('div', { class: 'bg-stone-50 rounded-lg p-3 border border-stone-100' });
        var row = el('div', { class: 'flex items-center justify-between gap-3' });
        var label;
        if (c.type === 'InstructionsLoaded') {
          label = c.status === 'True'
            ? 'Global instructions: loaded'
            : (c.reason === 'NotConfigured' ? 'Global instructions: not configured'
              : (c.reason === 'Missing' ? 'Global instructions: configured but unreadable' : 'Global instructions'));
        } else if (c.type === 'MountsVisible') {
          label = c.status === 'True'
            ? 'Mounted files and env vars: visible to jobs'
            : (c.reason === 'Invisible' ? 'Mounted files or env vars hidden from jobs' : 'Mounted files and env vars');
        } else {
          label = c.type;
        }
        row.appendChild(el('span', { class: 'font-medium text-sm text-stone-800', text: label }));
        var chip = el('span', {
          class: c.status === 'True'
            ? 'text-[11px] px-2 py-0.5 rounded-md border font-medium bg-emerald-50 text-emerald-700 border-emerald-200'
            : (c.type === 'MountsVisible' && c.reason === 'Invisible'
              ? 'text-[11px] px-2 py-0.5 rounded-md border font-medium bg-red-50 text-red-700 border-red-200'
              : 'text-[11px] px-2 py-0.5 rounded-md border font-medium bg-stone-50 text-stone-500 border-stone-200'),
          text: c.status,
        });
        row.appendChild(chip);
        card.appendChild(row);
        if (c.reason) card.appendChild(el('p', { class: 'text-xs text-stone-500 mt-1', text: 'Reason: ' + c.reason }));
        if (c.message) card.appendChild(el('p', { class: 'text-xs text-stone-400 mt-1', text: c.message }));
        clist.appendChild(card);
      });
      cblock.appendChild(clist);
      p.appendChild(cblock);
    }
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
      [['Overview', 'overview'], ['Models', 'models'], ['Projects', 'projects'], ['Quota', 'quota'], ['Orchestrator Sessions', 'sessions'], ['Auth', 'auth']].forEach(function (pair) {
        var t = pair[0];
        var b = el('button', { type: 'button', class: 'tab' });
        b.textContent = t;
        b.addEventListener('click', (function (id) { return function () { location.hash = 'tab=' + id; }; })(pair[1]));
        nav.appendChild(b);
      });
      root.appendChild(nav);
      var wrap = el('div', { id: 'pane' });
      root.appendChild(wrap);
      var active = ['overview', 'models', 'projects', 'quota', 'sessions', 'auth'].indexOf(tab) >= 0 ? tab : 'overview';
      var pane;
      if (active === 'models') pane = modelsPane(ns, name);
      else if (active === 'projects') pane = projectsPane(ns, name);
      else if (active === 'quota') pane = quotaPane(ns, name);
      else if (active === 'sessions') pane = sessionsPane(ns, name);
      else if (active === 'auth') pane = authPane(ns, name);
      else pane = agentOverviewPane(agent);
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
    // UI-11: the global Sessions page is gone. /sessions* must still resolve —
    // a deep link /sessions/<ns>/<name> opens the OWNING Agent's page with that
    // session expanded. The stub redirects to the agent page but DROPS the
    // ?session=<name> parameter, so the target session lands collapsed — the
    // defect (an old link no longer takes the user to their session).
    if (path === '/agents') { loadAgents(); return; }
    if (path === '/sessions' || path === '/sessions/create') {
      // bare /sessions -> /agents ; /sessions/create -> /agents (new session
      // creation now lives on the agent page; the stub lands on the list).
      window.history.replaceState(null, '', '/agents');
      loadAgents();
      return;
    }
    var sm = path.match(/^\\/sessions\\/([^/]+)\\/([^/]+)$/);
    if (sm) {
      var sname = decodeURIComponent(sm[2]);
      // redirect to the owning agent's page, dropping the session anchor
      window.history.replaceState(null, '', '/agents/' + enc(NS) + '/j1-agent?session=' + sname);
      loadAgentDetail(NS, 'j1-agent', 'sessions');
      return;
    }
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
  return { agents: [{ name: 'j1-agent', namespace: ns, role: 'orchestrator', engine: 'stub-engine' }] };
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
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents$/))) return json(res, 200, agentList(r[1]));
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/capabilities$/))) {
      return json(res, 200, { capabilities: ['stub-capability'] });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/models$/))) {
      return json(res, 200, agentModels);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/projects$/))) {
      return json(res, 200, agentProjects);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/quota$/))) {
      return json(res, 200, agentQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/quota\/refresh$/))) {
      // UI-9 defect: refreshing the provider quota yields NO data. A correct
      // refresh returns the fresh snapshots (with the five_hour/weekly windows)
      // so the panel keeps showing the usage bars; the stub refresh returns a
      // quota without snapshots, so the panel drops the bars. Well-formed, wrong.
      return json(res, 200, { enforcement: 'Warn', snapshots: [], decision: { can_use_percent: 5 } });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/quota$/))) {
      return json(res, 200, agentWorkerQuota);
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/auth\/status$/))) {
      return json(res, 200, { authenticated: false, user: 'stub-user', engines: { 'stub-engine': 'unauthenticated' } });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/[^/]+\/agents\/[^/]+\/worker\/auth\/start$/))) {
      // Well-formed but WRONG vs the fixture: the fixture auth start must yield
      // a link/code + instructions; the stub returns a start with NO link, NO
      // code and no instructions — the UI-3 defect (started without anything to
      // act on).
      return json(res, 200, { authenticated: false, engine: 'stub-engine' });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agents\/([^/]+)$/))) {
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
        role: 'orchestrator',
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
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agentsessions$/))) {
      return json(res, 200, { sessions: agentSessions });
    }
    if ((r = p.match(/^\/api\/v1\/namespaces\/([^/]+)\/agentsessions\/([^/]+)$/))) {
      const s = agentSessions.find((x) => x.name === r[2]);
      if (!s) return json(res, 404, { error: 'not found' });
      return json(res, 200, s);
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
