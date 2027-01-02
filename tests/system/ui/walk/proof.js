'use strict';

// proof.js — offline proof of the Step B walk TABLE + DRIVER.
//
// Live-browser interaction inside this pod is not reliable (headless Chromium
// "Target crashed" on interaction under the pod memory limit), so per KA-181 §5
// we prove "the table and the driver against recorded pages": the recorded DOM
// of the console (elements/attributes captured from a real probe) is replayed
// through a fake `page` + fake REST that behave like the real console + API, and
// the SAME Walk driver (walk/walk.js) and the SAME effect table
// (walk/effect-table.json) the real run uses are exercised over it.
//
// What it proves:
//   1. HAPPY PATH — with a correctly behaving console+API, operating each
//      control records its coverage point (control:<id>, page, state) and no
//      failure is raised.
//   2. THE THREE PLANTED FAULTS ARE FOUND BY NAME — planting
//        a) a button that sends no request,
//        b) a save that does not store a field,
//        c) a filter that does not filter,
//      makes the SAME driver+table FAIL and name page/state/control/expected/seen.
//
// Run:  node walk/proof.js   (from tests/system/ui)

const { Walk } = require('./walk');
const { loadTable } = require('./effect-table');
const { loadControlMap } = require('./control-map');

const table = loadTable(__dirname + '/effect-table.json');
const map = loadControlMap();

// (A3b) This run's objects, like the real walk's: one run-prefixed job that the
// detail/filter assertions act on. The effect table carries {ns}/{name}/{prefix}
// placeholders; the Walk's _fill() substitutes them from OBJECTS + PREFIX.
const PREFIX = process.env.WALK_PREFIX || 'proof';
const OBJECTS = { job: { ns: 'default', name: `${PREFIX}-job` } };
const WALK_OPTS = { map, table, ns: 'default', objects: OBJECTS, prefix: PREFIX };

/* ------------------------------------------------------------------ *
 * A tiny recorded-DOM emulation: a fake Playwright `page`.            *
 * The recorded data (jobs, toast, rows) lives in a single `store`     *
 * that every control mutates, so rows always mirror what the API      *
 * would return — the same invariant the real walk asserts.            *
 * ------------------------------------------------------------------ */
function spec() {
  return {
    jobs: [
      { name: `${PREFIX}-migrate`, displayName: undefined, namespace: 'staging' },
      { name: `${PREFIX}-job`, displayName: 'Auth hotfix', namespace: 'default', phase: 'Running' },
      // A surviving NON-prefixed row: the run-prefix filter must exclude it, so a
      // filter that fails to filter is detectable even after the delete row is gone.
      { name: 'legacy-staging', displayName: undefined, namespace: 'platform' },
    ],
    filterName: null,
    toastText: null,
  };
}

function spec_alt() {
  // A variant where the object field is ALREADY the wanted 'to' value before
  // operating (see object-before-already fault below).
  return {
    jobs: [
      { name: `${PREFIX}-migrate`, displayName: undefined, namespace: 'staging' },
      { name: `${PREFIX}-job`, displayName: 'Auth hotfix v2', namespace: 'default', phase: 'Running' },
      { name: 'legacy-staging', displayName: undefined, namespace: 'platform' },
    ],
    filterName: null,
    toastText: null,
  };
}

function rowsFor(s) {
  let jobs = s.jobs.slice();
  if (s.filterName) jobs = jobs.filter((j) => j.name.includes(s.filterName) || (j.displayName || '').includes(s.filterName));
  return jobs.map((j) => j.displayName || j.name);
}

// The recorded console elements (real attributes captured by the probe).
const ELEMENTS = [
  { tag: 'button', title: `Delete ${PREFIX}-job`, aria: `Delete ${PREFIX}-job`, role: 'button', text: '', id: 'delete' },
  { tag: 'button', text: 'Delete', id: 'confirm-delete', role: 'button' },
  { tag: 'button', text: 'Cancel', id: 'cancel', role: 'button' },
  { tag: 'button', aria: 'Edit Display Name', title: 'Edit Display Name', role: 'button', text: '', id: 'edit' },
  { tag: 'input', placeholder: 'Display name', id: 'name-input' },
  { tag: 'button', text: 'Save', id: 'save', role: 'button' },
  { tag: 'input', placeholder: 'Filter jobs by name', id: 'filter-name' },
  { tag: 'button', text: 'Apply', id: 'apply', role: 'button' },
];

// The three "planted faults" the walk must find: which recorded control is
// broken and what it no longer does (mirrors the product defects we ship as the
// deliberately-broken console in a real round).
const FAULTS = {
  noRequest: ({ el, s }) => { if (el.id === 'confirm-delete') return true; return false; },
  notStored: ({ el, s }) => { if (el.id === 'save') return true; return false; },
  filterNoop: ({ el, s }) => { if (el.id === 'apply') return true; return false; },
};

function removeJob(s) {
  s.jobs = s.jobs.filter((j) => !(j.name === `${PREFIX}-job` && j.namespace === 'default'));
  s.toastText = `Job "${PREFIX}-job" deleted`;
}

// Normal (correct) behavior of each recorded control.
// The delete dialog: opening it never deletes, Cancel never sends a DELETE,
// Delete removes the run job by name and sends the DELETE. Each of the three
// delete faults overrides exactly one of those so the walk must fail.
function behave(s, el, faultKey) {
  if (el.id === 'delete') {
    if (faultKey === 'deleteWithoutAsking') { removeJob(s); return { method: 'DELETE', url: `/api/v1/namespaces/default/jobs/${PREFIX}-job` }; }
    return null; // just opens the dialog, sends nothing
  }
  if (el.id === 'cancel') {
    if (faultKey === 'cancelDeletes') { removeJob(s); return { method: 'DELETE', url: `/api/v1/namespaces/default/jobs/${PREFIX}-job` }; }
    return null; // cancel sends nothing, leaves the object
  }
  if (el.id === 'confirm-delete') {
    if (faultKey === 'confirmDeletesNothing') return null; // confirm should delete but does nothing
    removeJob(s);
    return { method: 'DELETE', url: `/api/v1/namespaces/default/jobs/${PREFIX}-job` };
  }
  if (el.id === 'name-input') { s.nameInput = el.value; return null; }
  if (el.id === 'save') {
    const j = s.jobs.find((x) => x.name === `${PREFIX}-job`);
    if (j) j.displayName = s.nameInput;             // field IS stored
    return null;
  }
  if (el.id === 'filter-name') { s.filterDraft = el.value; return null; }
  if (el.id === 'apply') { s.filterName = s.filterDraft || ''; return null; }
  return null;
}

class FakeLocator {
  constructor(doc, resolve) { this.doc = doc; this.resolve = resolve; }
  first() { return this; }
  nth() { return this; }
  async isVisible() { const el = await this.resolve(); return !!(el && el.visible); }
  async click() { const el = await this.resolve(); if (el) this.doc.activate(el); }
  async fill(v) { const el = await this.resolve(); if (!el) return; el.value = v; this.doc.activate(el); }
  async allInnerTexts() { return this.doc.rows(); }
}

class FakePage {
  // faultKey: one of the FAULTS keys, specFn: spec() factory (default) or
  // spec_alt() to seed the object field == 'to' before operating.
  constructor(faultKey, specFn, viewer) {
    this.s = (specFn || spec)();
    this.listeners = { request: [] };
    this.elements = ELEMENTS.map((e) => ({ ...e, visible: true, value: '' }));
    this.faultKey = faultKey || null;
    // Viewer mode (round-15): the mutating controls are withheld (not visible),
    // and mutations are answered 403 (see makeApi.status).
    this.viewer = !!viewer;
    if (this.viewer) {
      for (const el of this.elements) {
        if (el.id === 'edit' || el.id === 'delete') el.visible = false;
      }
    }
  }
  rows() { return rowsFor(this.s); }
  activate(el) {
    const broken = FAULTS[this.faultKey];
    if (broken && broken({ el, s: this.s })) return; // planted fault: control does nothing
    const req = behave(this.s, el, this.faultKey);
    if (req) this.emitRequest(req);
  }
  emitRequest(req) { this.listeners.request.forEach((h) => h({ method: () => req.method, url: () => req.url, postDataJSON: () => null })); }
  on(evt, h) { if (evt === 'request') this.listeners.request.push(h); }
  off(evt, h) { if (evt === 'request') this.listeners.request = this.listeners.request.filter((x) => x !== h); }

  _match(pred) { return async () => this.elements.find(pred) || null; }
  getByRole(role, opts) {
    const name = opts && opts.name != null ? String(opts.name) : null;
    return new FakeLocator(this, this._match((e) =>
      e.role === role && (!name || (e.title || '').includes(name) || (e.aria || '').includes(name) || (e.text || '').includes(name))));
  }
  getByPlaceholder(ph) { return new FakeLocator(this, this._match((e) => e.placeholder === ph)); }
  getByLabel(label) { return new FakeLocator(this, this._match((e) => e.label === label)); }
  getByTestId(t) { return new FakeLocator(this, this._match((e) => e.testid === t)); }
  getByText(text) {
    const t = String(text);
    return new FakeLocator(this, async () =>
      (this.s.toastText && this.s.toastText.includes(t) ? { visible: true } : null)
      || this._match((e) => (e.text || '').includes(t)));
  }
  locator(sel) {
    // Resolve the small css patterns used by the effect table:
    //   tag[attr^="..."]  attribute starts-with
    //   tag[attr*="..."]  attribute contains
    //   tag:has-text("...")
    return new FakeLocator(this, async () => {
      const attrM = sel.match(/\[([a-z-]+)(\^=|\*=|=(?!=))"([^"]+)"\]/);
      const attrName = attrM && attrM[1];
      const attrOp = attrM && attrM[2];
      const attrVal = attrM && attrM[3];
      const starM = sel.match(/:has-text\("([^"]+)"\)/);
      const tagM = (sel.match(/^\[role=dialog\]\s*([a-z]+)/) || [])[1] || (sel.match(/^([a-z]+)\[/) || [])[1] || null;
      return this.elements.find((e) => {
        if (attrName) {
          // The recorded element keys are shortened ('aria' for the real
          // 'aria-label'); map the attr the CSS selector names onto the key.
          const KEY = { 'aria-label': 'aria' }[attrName] || attrName;
          const a = String(e[KEY] || '');
          if (attrOp === '^=' && !a.startsWith(attrVal)) return false;
          if (attrOp === '*=' && !a.includes(attrVal)) return false;
          if (attrOp === '=' && a !== attrVal) return false;
        }
        if (starM && !(e.text || '').includes(starM[1])) return false;
        if (tagM && e.tag !== tagM) return false;
        return true;
      }) || null;
    });
  }
  async waitForTimeout() { return Promise.resolve(); }
  async evaluate() { return null; }
  context() { return { grantPermissions: async () => {} }; }
  async screenshot() { return null; }
}

function makeApi(page) {
  return {
    // Independent source of truth — mirrors the mock GET single job.
    read: async (kind, ns, name) => {
      if (kind === 'job') return page.s.jobs.find((j) => j.namespace === ns && j.name === name) || null;
      return null;
    },
    // Viewer token: every mutating call is answered 403 (round-15 refused (d)).
    status: async (method, path, body) => (page.viewer ? { status: 403, body: {} } : { status: 200, body: {} }),
    job: async (ns, name) => page.s.jobs.find((j) => j.namespace === ns && j.name === name) || null,
    // Independent source of truth — mirrors the mock /jobs?name= query.
    listJobsQ: async (q) => {
      const name = (q && q.name) || '';
      const filtered = page.s.jobs.filter((j) => j.name.includes(name) || (j.displayName || '').includes(name));
      return { jobs: filtered, total: filtered.length, pagination: {} };
    },
  };
}

async function run(faultKey, specFn, viewer) {
  const page = new FakePage(faultKey, specFn, viewer);
  const walk = new Walk(page, { api: makeApi(page), ...WALK_OPTS, report: () => {} });
  const out = [];
  const SIM = ['/jobs', '/jobs/:ns/:name'];
  // Run delete-last within the simulated routes so the /jobs/:ns/:name object
  // rename runs before the /jobs list delete removes the run job (mirrors the
  // real walk's destructive-last ordering).
  const cand = table.entries
    .filter((entry) => {
      const route = entry.routes && entry.routes[0];
      if (!SIM.includes(route)) return false; // not simulated by this fake page
      if (entry.roles && entry.roles.length) return false; // refused twins are driven explicitly
      if (entry.kind === 'opens' || entry.kind === 'copy-download') return false; // no dialog/clipboard model here
      return true;
    })
    .sort((a, b) => ((a.kind === 'delete') ? 1 : 0) - ((b.kind === 'delete') ? 1 : 0));
  for (const entry of cand) {
    const route = entry.routes && entry.routes[0];
    try {
      const ok = await walk.operate(entry, { route, state: 'proof' });
      out.push({ id: entry.id, ok, points: [...walk.points].filter((p) => p.startsWith('control:')), failures: walk.failures });
    } catch (e) {
      const err = String((e && e.message) || e);
      out.push({ id: entry.id, ok: false, error: err, failures: walk.failures });
    }
  }
  return { out, located: walk.located };
}

async function main() {
  let pass = 0, fail = 0;
  const check = (cond, label, detail = '') => { if (cond) { pass++; console.log('  PASS ' + label); } else { fail++; console.log('  FAIL ' + label + (detail ? ' :: ' + detail : '')); } };

  console.log('== 1. happy path: each control records a point, no failure ==');
  const { out: happy } = await run(null);
  for (const r of happy) check(!!(r.points && r.points.length) && !r.error && r.ok !== false, `${r.id} records point`, JSON.stringify(r.error || r.points));

  console.log('== 2. three planted faults are found by name ==');
  const expected = {
    noRequest: { id: /ActionIconButtons/, re: /no matching request/ },
    notStored: { id: /EditIconButton/, re: /displayName/ },
    filterNoop: { id: /ResourceFilter/, re: /rows equal listJobsQ/ },
  };
  for (const key of ['noRequest', 'notStored', 'filterNoop']) {
    const res = (await run(key)).out;
    const r = res.find((x) => expected[key].id.test(x.id));
    const label = { noRequest: 'delete-button-without-request', notStored: 'field-not-stored', filterNoop: 'filter-does-nothing' }[key];
    check(!!r && !r.ok, `fault: ${label} fails by name`, (r && (r.error || 'no failure')) || '');
    check(!!r && expected[key].re.test(r.error || ''), `fault: ${label} reports expected/seen`, r && r.error);
  }

  console.log('== 3. every failure names page/state/control/expected/seen ==');
  for (const key of ['noRequest', 'notStored', 'filterNoop']) {
    const res = (await run(key)).out;
    const r = res.find((x) => !x.ok);
    const msg = r && (r.error || '');
    check(!!msg && /page:/.test(msg) && /state:/.test(msg) && /control:/.test(msg) && /expected:/.test(msg) && /seen:/.test(msg), `fault ${key} names all five fields`, msg || '');
  }

  console.log('== 4. one planted fault per RULE (component) ==');
  // action rule -> button sends no request
  {
    const res = (await run('noRequest')).out;
    const r = res.find((x) => x.id.includes('ActionIconButtons'));
    check(!!r && !r.ok && /no matching request/.test(r.error || ''), 'rule action: no-request fault fails by name', r && r.error);
  }
  // object rule -> save does not store the field
  {
    const res = (await run('notStored')).out;
    const r = res.find((x) => x.id.includes('EditIconButton'));
    check(!!r && !r.ok && /expected: field displayName/.test(r.error || ''), 'rule object: field-not-stored fault fails by name', r && r.error);
  }
  // object rule (correction 2) -> field ALREADY equals the wanted value before
  {
    const res = (await run(null, spec_alt)).out;
    const r = res.find((x) => x.id.includes('EditIconButton'));
    check(!!r && !r.ok && /before already ==/.test(r.error || ''), 'rule object: before-already-equal fault fails by name', r && r.error);
  }
  // filter-sort rule -> Apply does not filter
  {
    const res = (await run('filterNoop')).out;
    const r = res.find((x) => x.id.includes('ResourceFilter'));
    check(!!r && !r.ok && /rows equal listJobsQ/.test(r.error || ''), 'rule filter-sort: filter-noop fault fails by name', r && r.error);
  }

  console.log('== 5. refused (viewer) is gated on the operator having located the twin ==');
  // The EditIconButton rename has a viewer-refused twin on the job detail
  // pattern (the pattern key this run's objects fill).
  const REF = { id: 'src/components/EditIconButton.tsx button#1', route: '/jobs/:ns/:name' };
  const { located: opLocated } = await run(null);
  const refusedEntry = table.entries.find((e) => e.id === REF.id && e.kind === 'refused' && (e.routes || []).includes(REF.route));
  // (i) operator never located the twin (e.g. wrong locator): the refused proof
  // must FAIL — isVisible()==false on the viewer page proves nothing by itself.
  {
    const page = new FakePage(null, spec, true);
    const walk = new Walk(page, { api: makeApi(page), ...WALK_OPTS, report: () => {}, located: new Set() });
    try {
      await walk.operate(refusedEntry, { route: REF.route, state: 'proof-viewer' });
      check(false, 'refused with twin NOT operator-located fails');
    } catch (e) {
      check(/operator located twin/.test(String((e && e.message) || e)), 'refused fails when the wrong locator was never operator-located', String((e && e.message) || e));
    }
  }
  // (ii) operator located the twin AND the viewer control is withheld AND the
  // viewer-token mutation is 403 AND the object is unchanged: the refusal passes.
  {
    const page = new FakePage(null, spec, true);
    const walk = new Walk(page, { api: makeApi(page), ...WALK_OPTS, report: () => {}, located: opLocated });
    const ok = await walk.operate(refusedEntry, { route: REF.route, state: 'proof-viewer' });
    check(ok === true && walk.failures.length === 0, 'refused passes only with operator-located twin + withheld control + 403 + unchanged object', walk.failures.join('; '));
  }
  // (iii) the same run's operator walk genuinely located the twin.
  check(opLocated.has(`${REF.id}@@${REF.route}`), 'operator walk of this run located the refused twin', `located=${JSON.stringify([...opLocated])}`);

  console.log('== 6. delete rule: cancel sends no DELETE, confirm deletes and reads gone ==');
  // happy-path delete on /jobs records its point.
  {
    const res = (await run(null)).out;
    const r = res.find((x) => x.id.includes('ActionIconButtons') && x.points && x.points.length);
    check(!!r, 'delete on /jobs records a point on the happy path', r && (r.error || 'no point'));
  }
  // each of the three broken delete consoles makes the SAME walk+table fail.
  const deleteFaults = [
    { key: 'deleteWithoutAsking', re: /no DELETE after Cancel/, label: 'deletes-without-asking' },
    { key: 'cancelDeletes', re: /no DELETE after Cancel/, label: 'cancel-deletes' },
    { key: 'confirmDeletesNothing', re: /no matching request/, label: 'confirm-deletes-nothing' },
  ];
  for (const f of deleteFaults) {
    const res = (await run(f.key)).out;
    const r = res.find((x) => x.id.includes('ActionIconButtons'));
    check(!!r && !r.ok, `fault: delete ${f.label} fails by name`, (r && (r.error || 'no failure')) || '');
    check(!!r && f.re.test(r.error || ''), `fault: delete ${f.label} reports expected/seen`, r && r.error);
  }

  console.log(`\nRESULT: ${pass} passed, ${fail} failed`);
  process.exit(fail ? 1 : 0);
}

main().catch((e) => { console.error('PROOF CRASH', e); process.exit(1); });
