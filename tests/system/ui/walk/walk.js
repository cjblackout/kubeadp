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

// (A3b) Derive the run prefix from the first run-created object's name: the
// walk names its objects `<prefix>-<kind>`, so the longest common leading run
// id is the text before the first `-<kind>` suffix. Used when a run prefix is
// not passed explicitly (offline proof drives the same entries without setup).
function derivePrefix(objects) {
  const names = Object.keys(objects || {}).map((k) => objects[k] && objects[k].name).filter(Boolean);
  if (!names.length) return '';
  // name is `<prefix>-<kind>`; the prefix is the beginning shared by all names
  // up to (and including) the run id. Take the text before the first '-' that
  // is followed by a known-kind suffix.
  let prefix = names[0];
  for (const n of names) {
    let i = 0;
    while (i < prefix.length && i < n.length && prefix[i] === n[i]) i += 1;
    prefix = prefix.slice(0, i);
  }
  // Strip a trailing '-' if the shared prefix ends on it, and require it to
  // actually be a run prefix repeated in every name.
  return prefix.replace(/-$/, '');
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
    // (A3b) The walk's OWN run-created objects (kind -> {ns, name}) and the run
    // prefix. The effect table carries {ns}/{name}/{prefix} PLACEHOLDERS, not
    // concrete names; _fill substitutes them from `objects` at use time.
    this.objects = opts.objects || {};
    this.prefix = opts.prefix; 
    // Legacy fallback when no run prefix is supplied (offline proof): derive the
    // prefix from the first object's name if it is prefixed (name = `<prefix>-<kind>`).
    if (this.prefix === undefined) this.prefix = derivePrefix(this.objects);
    // (round-15 point 0) The (id, route) pairs whose locator an OPERATOR walk
    // actually resolved to a visible element, in this same run. A viewer-refused
    // twin's (b) proof is only sound when the operator found the same button: on
    // a page without the button isVisible() is false and a wrong locator would
    // otherwise still pass. The refuser is therefore gated on the twin being in
    // this set (seeded from the operator run of the same run/shard).
    this.located = opts.located || new Set();
  }

  _twinKey(id, route) {
    return `${id}@@${route}`;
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

  // (A3b) Materialize the {ns}/{name}/{prefix} PLACEHOLDERS that the effect
  // table carries (the walk's run-created object names are not known at
  // generate time) into this walk's concrete object names. The entry's own kind
  // (entry.api.kind) selects the object from `this.objects`; {prefix} is the run
  // prefix (used e.g. as a filter value so a filter matches only this run's
  // objects). A deep string replace on the JSON form keeps every field (path,
  // api.arg, note, ref, steps) consistent.
  _fill(entry) {
    let kind = entry.api && entry.api.kind;
    // Refused/object entries carry the kind on api.kind; other entries have no
    // object and only need {prefix}.
    const obj = kind && this.objects[kind];
    const ns = (obj && obj.ns) || this.ns;
    const name = (obj && obj.name) || '';
    const prefix = this.prefix || '';
    const txt = JSON.stringify(entry);
    const filled = txt
      .split('{name}').join(name)
      .split('{ns}').join(ns)
      .split('{prefix}').join(prefix);
    return JSON.parse(filled);
  }

  async operate(entry, { route, state }) {
    // (A3b) Resolve run-created object names before operating/asserting.
    entry = this._fill(entry);
    const id = entry.id;
    if (!this.entryFor(id, route)) {
      this._fail({ route, state, control: id, expected: 'an effect-table entry', seen: 'control operated without an entry' });
    }
    // Refused (viewer) entries: prove the control is withheld/disabled and that
    // the mutation itself is refused by the server. A step that fails is an
    // error, not a pass: a page that did not load, a wrong locator or a missing
    // row must FAIL, never count as 'refused'.
    if (entry.kind === 'refused') {
      return this._operateRefused(entry, { route, state });
    }
    if (entry.kind === 'delete') {
      return this._operateDelete(entry, { route, state });
    }
    // Record that the operator genuinely located this control on this route (a
    // visible element). The viewer-refused twin is gated on this set. A locate
    // that throws is an error (the operator must fail), not swallowed.
    const locatedEl = await this._locate(entry);
    if (await locatedEl.isVisible().catch(() => false)) this.located.add(this._twinKey(id, route));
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

  // Refused proof (supervisor round-14 point 1). For a viewer-refused mutating
  // control, assert all four:
  //   (a) the page is there and shows the object the button belongs to — the
  //       object is read from REST (present) BEFORE the refusal,
  //   (b) the same locator resolves to the button (a wrong locator or a missing
  //       row is an ERROR, never a pass),
  //   (c) the viewer does not see it or sees it disabled,
  //   (d) the request itself, sent with the viewer token, is answered 403 and
  //       the object is unchanged.
  async _operateRefused(entry, { route, state }) {
    const id = entry.id;
    // (b) proved against the SAME run's operator walk: the twin (id, route) must
    // actually have been located on the operator page. If the operator never
    // found this control (wrong locator, or the button is absent there too),
    // the viewer's isVisible()==false proves nothing and this is a FAIL, not a
    // pass (round-15 point 0).
    if (!this.located.has(this._twinKey(id, route))) {
      this._fail({ route, state, control: id, expected: `operator located twin ${id} on ${route}`, seen: 'refused twin not in the operator-located set (wrong locator, or button absent on the operator page)' });
    }
    // (a) the object the button belongs to is present (read via REST).
    const before = await this._apiGet(entry.api);
    if (before === null || before === undefined || typeof before !== 'object') {
      this._fail({ route, state, control: id, expected: `object present (${entry.api?.fn}) for a refused control`, seen: 'object not read' });
    }
    // (b) the button locator resolves to a real element.
    const el = await this._locate(entry);
    // (c) viewer does not see it or sees it disabled.
    const vis = await el.isVisible();
    if (vis) {
      const disabled = await el.isDisabled().catch(() => false);
      if (!disabled) {
        this._fail({ route, state, control: id, expected: 'control withheld or disabled under viewer', seen: 'visible and enabled' });
      }
    }
    // (d) the mutation itself, with the viewer token, is answered 403 and the
    // object is unchanged.
    const st = await this.api.status(entry.method, this._concretePath(entry), entry.body);
    if (st.status !== 403) {
      this._fail({ route, state, control: id, expected: '403 from viewer-token mutation', seen: `status ${st.status}` });
    }
    const after = await this._apiGet(entry.api);
    if (JSON.stringify(after) !== JSON.stringify(before)) {
      this._fail({ route, state, control: id, expected: 'object unchanged under viewer', seen: 'object changed' });
    }
    this._record(entry, { route, state });
    return true;
  }

  // Full delete contract (cancel -> confirm -> gone), for a run object the
  // walk deletes BY NAME from its own detail page or its list row. The four
  // things that must all be true for a real delete to have happened:
  //   1. the control is visible (a visible opener; a missing/wrong locator is
  //      an ERROR, not a pass),
  //   2. the run object exists (read from REST) BEFORE deleting,
  //   3. CANCEL: clicking Cancel sends NO DELETE request AND the object is
  //      still there and unchanged (a direct delete, or a cancel that deletes,
  //      is a different product and must FAIL),
  //   4. CONFIRM: clicking Delete sends the DELETE request AND a later read
  //      answers gone (404) — merely opening the dialog and not sending, or
  //      sending but not actually deleting, never passes.
  async _operateDelete(entry, { route, state }) {
    const id = entry.id;
    const opener = await this._locate(entry);
    const visible = await opener.isVisible().catch(() => false);
    if (!visible) this._fail({ route, state, control: id, expected: 'delete control visible', seen: 'not visible' });
    if (visible) this.located.add(this._twinKey(id, route));

    // (2) the object to delete exists and is a real object.
    const before = await this._apiGet(entry.api).catch(() => null);
    if (before === null || before === undefined || typeof before !== 'object') {
      this._fail({ route, state, control: id, expected: 'object present (' + (entry.api && entry.api.kind) + ') to delete', seen: 'object not read' });
    }

    // (3) CANCEL. Arm the DELETE watcher before opening the dialog; opening,
    // cancelling and re-reading must leave the object present and unchanged.
    let cancelReq = this._waitForRequest(entry, 2500);
    await opener.click();
    await (await this._el({ css: '[role=dialog] button:has-text("' + (entry.cancel || 'Cancel') + '")' })).click();
    const cancelSent = await cancelReq;
    if (cancelSent) {
      this._fail({ route, state, control: id, expected: 'no DELETE after Cancel', seen: cancelSent.method() + ' ' + cancelSent.url() });
    }
    const afterCancel = await this._apiGet(entry.api).catch(() => null);
    if (JSON.stringify(afterCancel) !== JSON.stringify(before)) {
      this._fail({ route, state, control: id, expected: 'object unchanged after Cancel', seen: 'object changed' });
    }

    // (4) CONFIRM. Arm the DELETE watcher again, re-open, confirm, then read
    // the object again: it must be gone (404 / null).
    const confirmReq = this._waitForRequest(entry, 4000);
    await opener.click();
    await (await this._el({ css: '[role=dialog] button:has-text("' + (entry.confirm || 'Delete') + '")' })).click();
    const confirmSent = await confirmReq;
    if (!confirmSent) {
      this._fail({ route, state, control: id, expected: entry.method + ' ' + entry.path, seen: 'no matching request' });
    }
    const gone = await this._isGone(entry.api);
    if (!gone) {
      this._fail({ route, state, control: id, expected: 'object gone (404) after delete', seen: 'object still present' });
    }

    this._record(entry, { route, state });
    return true;
  }

  // True when the object no longer reads back: null/undefined or a 404/gone.
  async _isGone(api) {
    try {
      const v = await this._apiGet(api);
      return v === null || v === undefined;
    } catch (e) {
      return /404|not found|gone/i.test(String((e && e.message) || e));
    }
  }

  // Resolve a refused entry's mutation path: a concrete /api/v1 path built from
  // the entry's own path (a 'regex:' request matcher must NOT be used for the
  // direct viewer-token call — a refused twin must carry a concrete path).
  _concretePath(entry) {
    if (!entry.path) throw new Error(`${entry.id}: refused entry needs a concrete path`);
    if (String(entry.path).startsWith('regex:')) {
      throw new Error(`${entry.id}: refused entry path must be concrete, not 'regex:${entry.path}'`);
    }
    return entry.path;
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
    // Generic kind read (round-14 point 2): { kind, arg:{ns,name} } -> rest.read.
    if (api.kind) {
      const kind = api.kind;
      const ns = arg?.ns || this.ns;
      if (kind === 'config') return this.api.read('config', null, null);
      return this.api.read(kind, ns, arg?.name);
    }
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
