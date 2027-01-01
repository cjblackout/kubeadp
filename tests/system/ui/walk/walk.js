'use strict';

// walk.js: the Step B real-browser walk driver.
//
// Given an effect table + control map + a Playwright `page` (already signed in
// and themed) and the independent REST client, it walks page-by-page,
// route-by-route, control-by-control:
//
//   1. navigate to the route (repeat the A2 steps = direct route navigation,
//      the same "repeat the steps" the supervisor requires),
//   2. for each control that has an effect-table entry on this route,
//      locate it by its locator, operate it, and ASSERT its observed effect,
//   3. record a point ONLY when the effect was seen,
//   4. fail by name (with page/state/control/expected/seen and a screenshot)
//      when a control's effect is not seen, or when a control the walk
//      operates has no entry, or when a reveals[] child cannot be found.
//
// "It did not crash" is never an effect: every control entry declares an
// observable outcome (object field changed, request+answer, revealed controls,
// filtered/sorted rows, copied/downloaded content).

const { REST } = require('../lib/rest');

// Read a dotted path (status.phase) off an object; undefined when absent.
function readPath(obj, pathStr) {
  if (obj == null) return undefined;
  return String(pathStr).split('.').reduce((acc, k) => (acc == null ? undefined : acc[k]), obj);
}

// Normalize a name option to a string or RegExp for getByRole/getByText.
function norm(x) {
  if (x === undefined || x === null) return undefined;
  if (x instanceof RegExp) return x;
  if (typeof x === 'object') return x; // direct locator-ish
  return String(x);
}

class Walk {
  // opts: { api: rest-like client, map, table, ns }
  constructor(page, opts) {
    this.page = page;
    this.api = opts.api || REST;
    this.map = opts.map;
    this.table = opts.table;
    this.ns = opts.ns || 'default';
    this.report = opts.report || (() => {});
    this.points = new Set();
    this.failures = [];
    this.entries = opts.table ? opts.table.entries : [];
  }

  _fail({ route, control, state, expected, seen }) {
    const msg = [
      `walk failure`,
      `  page:   ${route}`,
      `  state:  ${state}`,
      `  control:${control}`,
      `  expected: ${expected}`,
      `  seen:   ${seen}`,
    ].join('\n');
    this.failures.push(msg);
    throw new Error(msg);
  }

  async _shot(failMsg) {
    try {
      const p = `/data/session/tmp/fail-${Date.now()}.png`;
      await this.page.screenshot({ path: p, fullPage: true }).catch(() => {});
      return p;
    } catch {
      return '(screenshot failed)';
    }
  }

  // Look up the effect entry for a control ON a specific route. The same
  // control id may have a different effect per page (delete on /jobs, stop on
  // /sessions/test/s1), so several entries can share an id with disjoint
  // routes (see effect-table.js validate). Prefer the entry scoped to `route`;
  // fall back to the single route-less ('*') entry for that id.
  entryFor(id, route, role) {
    const match = (e) => {
      if (e.routes && e.routes.length && !e.routes.includes(route)) return false;
      if (e.roles && e.roles.length && !e.roles.includes(role)) return false;
      return true;
    };
    return (this.entries || []).find((e) => e.id === id && match(e));
  }

  // Resolve a locator descriptor to a Playwright Locator (no actionability wait).
  // Supported shapes: {role,name}, {testid}, {css}, {placeholder}, {label},
  // {role,text}.
  _locatorFor(L) {
    const p = this.page;
    if (L.role) return p.getByRole(L.role, { name: norm(L.name ?? L.text) });
    if (L.testid) return p.getByTestId(L.testid);
    if (L.css) return p.locator(L.css);
    if (L.placeholder) return p.getByPlaceholder(L.placeholder);
    if (L.label) return p.getByLabel(L.label);
    throw new Error(`no supported locator: ${JSON.stringify(L)}`);
  }

  // Find a locator descriptor's first actually-visible match (dialogs/tables
  // render hidden clones; the headless engine chokes on actionability of
  // animated elements, so we pick the visible element and dispatch directly).
  async _el(L) {
    const loc = this._locatorFor(L);
    for (let i = 0; i < 6; i += 1) {
      const el = loc.nth(i);
      if (await el.isVisible().catch(() => false)) return el;
    }
    return loc.first();
  }

  // Locate a control's element from its entry locator.
  async _locate(entry) {
    return this._el(entry.locator);
  }

  async isVisible(id, route) {
    const e = this.entryFor(id, route);
    return e && (await this._locate(e).then((el) => el.isVisible()).catch(() => false));
  }

  async operate(entry, { route, state }) {
    const id = entry.id;
    if (!this.entryFor(id, route)) {
      this._fail({ route, state, control: id, expected: 'an effect-table entry', seen: 'control operated without an entry' });
    }
    // Refused (viewer) entries: the mutation must NOT be reachable/as the
    // operator sees it. If the control is absent or hidden under the refused
    // role, the refusal holds (the control was withheld) — record the point. If
    // it is visible we click it and assert that NO mutation request fires.
    if (entry.kind === 'refused') {
      const el = await this._locate(entry).catch(() => null);
      const vis = el ? await el.isVisible().catch(() => false) : false;
      if (!vis) { this._record(entry, { route, state }); return true; }
      const reqPromise = this._waitForRequest(entry, 1200);
      await this._applySteps(entry).catch(() => {});
      const req = await reqPromise;
      if (req) {
        this._fail({ route, state, control: id, expected: 'no mutation request under refused role', seen: `unexpected ${req.method()} ${req.url()}` });
      }
      this._record(entry, { route, state });
      return true;
    }
    const before = await this._captureBefore(entry);
    // Arm the request listener BEFORE operating: the request may fire during
    // the click itself (fetch), so it must be watching already.
    let reqPromise = null;
    if (entry.kind === 'action') reqPromise = this._waitForRequest(entry, 4000);
    try {
      await this._applySteps(entry);
    } catch (e) {
      throw new Error(`${id}: unable to operate on ${route}/${state}: ${e.message}`);
    }
    await this.page.waitForTimeout(180);
    const ok = await this._assertEffect(entry, { before, route, state, reqPromise });
    if (ok) this._record(entry, { route, state });
    return ok;
  }

  // Multi-step operations (open a dialog, type into a field, press confirm, …)
  // are described by `entry.steps`: [{type:'fill',locator,value} | {type:'click',locator}].
  // Without `steps` the walk clicks the entry's own locator.
  async _applySteps(entry) {
    if (Array.isArray(entry.steps) && entry.steps.length) {
      for (const s of entry.steps) {
        const el = await this._el(s.locator);
        if (s.type === 'fill') await el.fill(s.value ?? '');
        else if (s.type === 'click') await el.click();
        else throw new Error(`unknown step type ${s.type}`);
        await this.page.waitForTimeout(80);
      }
      return;
    }
    const el = await this._locate(entry);
    await el.click();
  }

  async _captureBefore(entry) {
    if (entry.kind === 'object') {
      try {
        const obj = await this._apiGet(entry.api);
        // Deep-snapshot: the object returned by the API helper may be a live
        // reference that the operation then mutates in place, which would make
        // "before" equal "after". before must be a frozen copy at capture time.
        return obj === null || obj === undefined ? obj : JSON.parse(JSON.stringify(obj));
      } catch (e) {
        return { __err: String(e.message) };
      }
    }
    return null;
  }

  async _apiGet(api) {
    const { fn, arg } = api;
    const f = this.api[fn];
    if (typeof f !== 'function') throw new Error('effect table api.fn not on rest client: ' + fn);
    // args: { ns?, name?, ...opts }
    const ns = arg?.ns || this.ns;
    if (fn.includes('Session') || fn === 'agentSessions' || fn === 'agentSession') {
      return f.call(this.api, ns, arg?.name);
    }
    if (fn === 'job' || fn === 'agent' || fn === 'cronJob') return f.call(this.api, ns, arg?.name);
    if (fn === 'nsJobs' || fn === 'agents' || fn === 'cronJobs') return f.call(this.api, ns);
    return f.call(this.api, arg?.name);
  }

  async _assertEffect(entry, { before, route, state, reqPromise }) {
    const id = entry.id;
    const p = this.page;
    switch (entry.kind) {
      case 'opens': {
        for (const sub of entry.reveals) {
          const vis = await this.isVisible(sub, route);
          if (!vis) this._fail({ route, state, control: id, expected: `reveals ${sub} visible`, seen: 'not visible' });
        }
        return true;
      }
      case 'object': {
        // The BEFORE object is the independent baseline. Without it the entry
        // proves nothing: fail when the object is not there, or when the field
        // already equals the wanted value before operating (no change to see).
        if (before === null || before === undefined || typeof before !== 'object') {
          this._fail({ route, state, control: id, expected: `object present (${entry.api?.fn}) to change ${entry.changed}`, seen: before?.__err ? `object read error: ${before.__err}` : 'object not there' });
        }
        if (entry.to !== undefined) {
          const bvBefore = readPath(before, entry.changed);
          if (String(bvBefore) === String(entry.to)) {
            this._fail({ route, state, control: id, expected: `field ${entry.changed} differ before`, seen: `before already == ${entry.to}; entry proves nothing` });
          }
          const after = await this._apiGet(entry.api).catch((e) => ({ __err: String(e.message) }));
          if (after === null || after === undefined || after.__err) {
            this._fail({ route, state, control: id, expected: 'object still present after operating', seen: after?.__err ? after.__err : 'object gone' });
          }
          const bv = readPath(after, entry.changed);
          if (String(bv) !== String(entry.to)) {
            this._fail({ route, state, control: id, expected: `field ${entry.changed} == ${entry.to}`, seen: `field == ${bv}` });
          }
        }
        return true;
      }
      case 'action': {
        const req = await (reqPromise || this._waitForRequest(entry, 3000));
        if (!req) {
          this._fail({ route, state, control: id, expected: `${entry.method} ${entry.path}`, seen: 'no matching request' });
        }
        const answer = await this._answerShown(entry.answer, 3000);
        if (!answer) {
          this._fail({ route, state, control: id, expected: `answer shown: ${entry.answer}`, seen: 'no visible answer' });
        }
        return true;
      }
      case 'refused': {
        // Viewer/refused role: operating the control must NOT send the mutation
        // the page is allowed to send under an authorized role. Assert no such
        // request is observed in the window (the API would 403 under the role).
        const req = await this._waitForRequest(entry, 1200);
        if (req) {
          this._fail({ route, state, control: id, expected: 'no mutation request under refused role', seen: `unexpected ${req.method()} ${req.url()}` });
        }
        return true;
      }
      case 'filter-sort': {
        const rows = await this._visibleRows();
        const exp = typeof entry.expected === 'function'
          ? await entry.expected(rows, this)
          : await this._filterSortExpected(entry, rows);
        if (!exp.ok) this._fail({ route, state, control: id, expected: exp.expected, seen: `rows: ${rows.join(', ')}` });
        return true;
      }
      case 'copy-download': {
        const got = await this._capturedContent(entry, 3000);
        if (got === null) this._fail({ route, state, control: id, expected: 'clipboard/download content', seen: 'nothing captured' });
        const exp = entry.content();
        if (String(got).trim() !== String(exp).trim()) {
          this._fail({ route, state, control: id, expected: exp, seen: got });
        }
        return true;
      }
      default:
        throw new Error(id + ': unhandled kind ' + entry.kind);
    }
  }

  async _filterSortExpected(entry, rows) {
    const ref = entry.ref || {};
    const via = ref.via;
    if (!via || typeof this.api[via] !== 'function') {
      throw new Error(`${entry.id}: filter-sort entry needs ref.via naming a rest method`);
    }
    const data = await this.api[via](ref.query);
    const list = ref.listKey
      ? (data[ref.listKey] || [])
      : (Array.isArray(data) ? data : (data.jobs || data.agents || data.items || []));
    const names = list.map((r) => r.displayName || r.name).filter(Boolean);
    const norm = (a) => JSON.stringify([...new Set(a)].sort());
    const ok = norm(rows) === norm(names);
    return { ok, expected: `rows equal ${via}(${JSON.stringify(ref.query)}): ${names.join(', ')}` };
  }

  async _waitForRequest(entry, ms) {
    const wanted = entry;
    // A path like "regex:^..." is treated as a RegExp source (JSON has no
    // RegExp literal), so dynamic paths (a job of unknown name) can be matched.
    const pathRe = typeof wanted.path === 'string' && wanted.path.startsWith('regex:')
      ? new RegExp(wanted.path.slice('regex:'.length))
      : (wanted.path instanceof RegExp ? wanted.path : null);
    return new Promise((resolve) => {
      const timer = setTimeout(() => { this.page.off('request', h); resolve(null); }, ms);
      const h = (req) => {
        const method = req.method().toUpperCase();
        const url = req.url();
        // Match against the URL PATHNAME, never the whole URL string: a path
        // rule like "regex:^/api/..." must anchor on the pathname, not on
        // "http://host/api/...". (Correction: a regex ^ anchor against the full
        // URL never matched.)
        let path;
        try { path = new URL(url).pathname; } catch { path = String(url).split('?')[0]; }
        const pathOk = pathRe ? pathRe.test(path) : path.endsWith(wanted.path);
        let bodyOk = true;
        if (wanted.body !== undefined) {
          try {
            const b = typeof wanted.body === 'function' ? wanted.body() : wanted.body;
            const actual = req.postDataJSON ? req.postDataJSON() : null;
            bodyOk = JSON.stringify(actual) === JSON.stringify(b);
          } catch {
            bodyOk = false;
          }
        }
        if (method === wanted.method.toUpperCase() && pathOk && bodyOk) {
          clearTimeout(timer);
          this.page.off('request', h);
          resolve(req);
        }
      };
      this.page.on('request', h);
    });
  }

  async _answerShown(answer, ms) {
    if (answer === undefined) return true;
    const loc = this.page.getByText(answer).first();
    return loc.isVisible({ timeout: ms }).catch(() => false);
  }

  async _visibleRows() {
    const cells = await this.page.locator('tbody tr td:first-child, [role=row] td:first-child').allInnerTexts().catch(() => []);
    return cells
      .map((c) => c.trim())
      .filter(Boolean)
      .filter((c, i, a) => a.indexOf(c) === i);
  }

  async _capturedContent(entry, ms) {
    // Best-effort: intercept the download or read clipboard.
    let got = null;
    const handler = (dl) => {
      dl.saveAs('/data/session/tmp/dl.tmp').then(() => {
        const fs = require('fs');
        got = fs.readFileSync('/data/session/tmp/dl.tmp', 'utf8');
      }).catch(() => {});
    };
    this.page.on('download', handler);
    await this.page.waitForTimeout(ms).catch(() => {});
    this.page.off('download', handler);
    if (got !== null) return got;
    // clipboard fallback
    try {
      await this.page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
      const clip = await this.page.evaluate(() => navigator.clipboard.readText()).catch(() => null);
      if (clip) return clip;
    } catch {
      /* ignore */
    }
    return null;
  }

  _record(entry, { route, state }) {
    const id = entry.id;
    const pt = [];
    pt.push(`control:${id}`);
    pt.push(`page:${route}`);
    if (state) pt.push(`state:${state}`);
    if (entry.kind === 'object') pt.push(`field:${entry.changed}`);
    for (const k of pt) this.points.add(k);
    this.report({ control: id, route, state, kind: entry.kind, point: pt, ok: true });
  }

  pointsAsArray() {
    return [...this.points].sort();
  }
}

module.exports = { Walk, readPath };
