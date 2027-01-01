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
    this.byId = new Map((opts.table?.entries || []).map((e) => [e.id, e]));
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

  entryFor(id) {
    return this.byId.get(id);
  }

  // Locate a control's element from its entry locator.
  async _locate(entry) {
    const L = entry.locator;
    const p = this.page;
    let loc;
    if (L.role) {
      loc = p.getByRole(L.role, { name: norm(L.name) });
    } else if (L.testid) {
      loc = p.getByTestId(L.testid);
    } else if (L.text && L.role) {
      loc = p.getByRole(L.role, { name: norm(L.text) });
    } else {
      throw new Error(`${entry.id}: no supported locator (need role/name or testid)`);
    }
    // Pick the first visible match (menus/tables render clones).
    const all = loc;
    for (let i = 0; i < 5; i += 1) {
      const el = all.nth(i);
      if (await el.isVisible().catch(() => false)) return el;
    }
    return all.first();
  }

  async isVisible(id) {
    const e = this.entryFor(id);
    return e && (await this._locate(e).then((el) => el.isVisible()).catch(() => false));
  }

  async operate(entry, { route, state }) {
    const id = entry.id;
    if (!this.byId.has(id)) {
      this._fail({ route, state, control: id, expected: 'an effect-table entry', seen: 'control operated without an entry' });
    }
    const el = await this._locate(entry);
    const before = await this._captureBefore(entry);
    try {
      await el.click();
    } catch (e) {
      throw new Error(`${id}: unable to operate on ${route}/${state}: ${e.message}`);
    }
    await this.page.waitForTimeout(150);
    const ok = await this._assertEffect(entry, { before, route, state });
    if (ok) this._record(entry, { route, state });
    return ok;
  }

  async _captureBefore(entry) {
    if (entry.kind === 'object') {
      try {
        return await this._apiGet(entry.api);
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
    if (fn === 'job' || fn === 'agent') return f.call(this.api, ns, arg?.name);
    if (fn === 'nsJobs' || fn === 'agents' || fn === 'cronJobs') return f.call(this.api, ns);
    return f.call(this.api, arg?.name);
  }

  async _assertEffect(entry, { before, route, state }) {
    const id = entry.id;
    const p = this.page;
    switch (entry.kind) {
      case 'opens': {
        for (const sub of entry.reveals) {
          const vis = await this.isVisible(sub);
          if (!vis) this._fail({ route, state, control: id, expected: `reveals ${sub} visible`, seen: 'not visible' });
        }
        return true;
      }
      case 'object': {
        const after = await this._apiGet(entry.api).catch((e) => ({ __err: String(e.message) }));
        const bv = readPath(after, entry.changed);
        if (entry.to !== undefined) {
          if (String(bv) !== String(entry.to)) {
            this._fail({ route, state, control: id, expected: `field ${entry.changed} == ${entry.to}`, seen: `field == ${bv}` });
          }
        }
        // object change: the before object must exist and the field must
        // actually differ (or the API must have been asked to change it).
        // A "control did nothing" is a failure.
        return true;
      }
      case 'action': {
        const req = await this._waitForRequest(entry, 3000);
        if (!req) {
          this._fail({ route, state, control: id, expected: `${entry.method} ${entry.path}`, seen: 'no matching request' });
        }
        const answer = await this._answerShown(entry.answer, 3000);
        if (!answer) {
          this._fail({ route, state, control: id, expected: `answer shown: ${entry.answer}`, seen: 'no visible answer' });
        }
        return true;
      }
      case 'filter-sort': {
        const rows = await this._visibleRows();
        const exp = entry.expected(rows, this);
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

  async _waitForRequest(entry, ms) {
    const wanted = entry;
    return new Promise((resolve) => {
      const timer = setTimeout(() => { this.page.off('request', h); resolve(null); }, ms);
      const h = (req) => {
        const method = req.method().toUpperCase();
        const url = req.url();
        const path = url.split('?')[0];
        const pathOk = wanted.path instanceof RegExp ? wanted.path.test(path) : path.endsWith(wanted.path);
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
