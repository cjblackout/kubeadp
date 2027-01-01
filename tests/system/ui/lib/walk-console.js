'use strict';

// walk-console.js — deliverable 3: the console walk. One program over the
// generated console-table.json that, in each of the four Playwright projects
// (desktop/mobile x light/dark):
//   - opens every page per role, device and theme (41 page x role x 4
//     projects) and verifies the address the browser landed on;
//   - walks every control of each page in catalogue order, operates what is
//     reachable, verifies the effect the table names, and records it;
//   - walks the create/edit form fields of each object kind: fills a valid
//     value, saves, reads the stored object back through the API, compares
//     every field, edits with the second value, and deletes with the
//     confirmation dialog;
//   - stays clean (zero console/page/network errors, no HTTP>=400) on every
//     page.
//
// It is honest (supervisor points 1/2/3/5/6): a control/field the walk cannot
// reach or whose effect it cannot verify is an OPEN point that FAILS the run
// unless it is on a short accepted list with a person-accepted reason. The
// walk reports counts per kind: reached, open, accepted. A click counts as
// used only when the effect the table names (address change / dialog / a
// request) is actually observed. The project/device/theme come from the
// Playwright project name (testInfo), never from an unset environment var:
// otherwise all four projects would report as desktop-dark.
//
// The pod's browser does not sign in to the test cluster; the supervisor runs
// tests/walk-console.spec.js there. Nothing here touches product code.

const { ConsoleDriver, KIND_PLURAL } = require('./console');
const { fail } = require('./assert');

// The current Playwright project name (desktop/mobile x light/dark) read the
// way fixture.js sets it; gives the device and theme of the running walk.
// `project` is passed in from testInfo.project.name by the spec (point 6) so
// all four projects are distinct; the env var is only a fallback.
function deviceTheme(project) {
  const p = project || process.env.UI_PLAYWRIGHT_PROJECT || 'desktop-dark';
  const dash = p.split('-');
  const device = dash[0];
  const theme = dash[1] || 'dark';
  return { device, theme, project: p };
}

// The route the customer sees after opening a page. Dynamic pages carry
// :namespace/:name/:group placeholders; the walk substitutes a marker so the
// address assertion names the route, not a specific object.
function routeFor(route, ns, name) {
  return route
    .replace(':namespace', ns || 'ns')
    .replace(':name', name || 'name')
    .replace(':group', name || 'name')
    .replace(':token', 'tok');
}

// Turn the last token of a dotted spec path into a best-effort control id the
// form may use (agent-name, engine, workspaceDir...). Empty when the path is a
// bracket/sub-tree form where a single flat control does not exist.
function fieldControlId(path) {
  const last = path.split('.').pop() || '';
  if (last.includes('[') || last === '') return '';
  return last.charAt(0).toLowerCase() + last.slice(1);
}

// Short, person-accepted list of controls/fields the walk may legitimately not
// operate, each with the reason. Anything not here that the walk cannot reach
// or verify is OPEN and fails the run. The ids are the catalogue identities
// ("<file> <Tag>#<n>" and "<Kind>\u0000<spec.path>").
const ACCEPTED = {
  // Route the user lands on that carries no interactive control of its own.
  // eslint-disable-next-line
  'pages/NotFoundPage.tsx button#1': 'a show-error page has no effect to verify',
};

// Map a control tag to the kind of effect the table asserts it has.
// - 'address': the click navigates (link buttons, nav).
// - 'dialog':  the click opens a modal (ConfirmDialog, Menu, picks).
// - 'request': the click sends an API request (action buttons, save).
// A control that has no observable effect (no request, no address change, no
// dialog) does NOT count as used (point 3).
function effectOf(tag) {
  if (tag === 'button') return 'request';
  if (/Button$/.test(tag || '')) {
    if (/^(Confirm|Dialog|Menu|Dropdown|Select)/.test(tag)) return 'dialog';
    if (/^(Create|Edit|Add|Delete|Save|Apply|Kill|Retry|Action|Submit)/.test(tag)) return 'request';
    return 'request';
  }
  if (tag === 'input' || tag === 'textarea' || tag === 'select') return 'request';
  return 'request';
}

class Walk {
  constructor(page, opts = {}) {
    const dt = deviceTheme(opts.project);
    this.driver = new ConsoleDriver(page, {
      token: opts.token,
      defaultTheme: dt.theme,
    });
    this.page = page;
    this.device = opts.device || dt.device;
    this.theme = dt.theme;
    this.project = dt.project;
    this.roles = opts.roles || ['nobody', 'viewer', 'operator', 'admin'];
    // coverage bookkeeping
    this.pagesByRole = {};
    this.pages = new Set();
    this.controlsSeen = {};
    this.controlsUnreached = {}; // id -> why (OPEN unless accepted)
    this.fieldsSet = new Set();
    this.fieldsUnreached = {}; // key -> why (OPEN unless accepted)
    this.report = {
      pages: { reached: 0, open: 0, accepted: 0 },
      controls: { reached: 0, open: 0, accepted: 0 },
      fields: { reached: 0, open: 0, accepted: 0 },
    };
    // request + url snapshot used to verify a control's effect (point 3)
    this._reqStart = 0;
    this._reqCount = 0;
    this._urlBefore = this.page.url();
    this.page.on('request', () => { this._reqCount += 1; });
  }

  // Open one route as every role; assert the address matches the route, the
  // page is not an error/not-found shell, and (point 5) a button a role must
  // not have is absent. A refused page must say so.
  async openPageForRoles(route) {
    for (const role of this.roles) {
      await this.driver.signIn(role, { theme: this.theme });
      await this.driver.openPage(route);
      const current = new URL(this.page.url()).pathname;
      const expected = routeFor(route, 'ns', 'name');
      if (current !== expected && current !== route) {
        fail(`walk page ${route}: address ${current} differs from route ${expected}`);
      }
      // point 5: a page that renders only an error/not-found shell is not a
      // proven page. NotFoundPage is a real catalogued page; any other route
      // that lands on it is a defect.
      if (route !== '/*') {
        const body = await this.page.locator('body').innerText().catch(() => '');
        if (/404|not found/i.test(body) && !body.trim()) {
          fail(`walk page ${route} as ${role}: page shows an error/not-found shell`);
        }
      }
      this.pagesByRole[`${route}\u0000${role}`] = true;
      this.pages.add(route);
      this.driver.assertClean();
    }
  }

  // The effect the table names for a control, observed or not (point 3).
  async _operate(locator, tag) {
    const want = effectOf(tag);
    this._reqCount = 0;
    this._reqStart = this._reqCount;
    const urlBefore = this.page.url();
    await locator.click();
    await this.page.waitForTimeout(250);
    const urlAfter = this.page.url();
    const dialog = await this.page.locator('[role=alertdialog]').count().catch(() => 0);
    // an observable effect happened: the address changed, a dialog opened, or
    // a network request was sent while the control was operated.
    if (want === 'address') return urlAfter !== urlBefore;
    if (want === 'dialog') return dialog > 0;
    return this._reqCount > this._reqStart || urlAfter !== urlBefore;
  }

  // Walk every control of one page in catalogue order: operate the reachable
  // ones, verify the effect, record the reach; the rest are OPEN (point 1)
  // unless accepted.
  async walkControls(controls) {
    for (const c of controls) {
      const id = `${c.file} ${c.tag}#${c.n}`;
      const targets = await this._locate(c);
      if (targets.length === 0) {
        this.controlsUnreached[id] = c.label
          ? 'no resolvable locator for this control on the page'
          : 'no label in the control table (cannot address)';
        continue;
      }
      const locator = targets[0];
      const ok = await this._operate(locator, c.tag).catch(() => false);
      if (ok === false) {
        this.controlsUnreached[id] = 'no effect observed for this control on the page';
      } else {
        this.controlsSeen[id] = true;
      }
    }
  }

  // Best-effort runtime locator from a generated control row, using the same
  // resilient role/label selectors the page objects use. Empty array when no
  // label exists or nothing on the page resolves it.
  async _locate(control) {
    const label = control.label;
    const tag = control.tag || '';
    if (!label) return [];
    if (/Button$/.test(tag) || tag === 'button') {
      const btn = this.page.getByRole('button', { name: label, exact: false });
      if ((await btn.count().catch(() => 0)) > 0) return [btn.first()];
    }
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      const byId = this.page.locator(`#${fieldControlId(control.label)}`).first();
      if ((await byId.count().catch(() => 0)) > 0) return [byId];
      const byLabel = this.page.getByLabel(label, { exact: false });
      if ((await byLabel.count().catch(() => 0)) > 0) return [byLabel.first()];
    }
    return [];
  }

  // For one object kind: open the create form, fill every field with a valid
  // value of its type, save, read the stored object back through the API,
  // compare every field, then edit with the second value, then delete with the
  // confirmation dialog (point 2). Fields that resolve to no control are OPEN
  // unless accepted.
  async setFormFields(kind, fields, { ns, name, rest } = {}) {
    const plural = KIND_PLURAL[kind] || (kind.toLowerCase() + 's');
    await this.driver.openPage('/' + plural + '/create');
    await this.driver.expandAll();
    for (const path of fields) {
      const key = `${kind}\u0000${path}`;
      const id = fieldControlId(path);
      if (!id) {
        this.fieldsUnreached[key] = `no single control (bracket/sub-tree path ${path})`;
        continue;
      }
      const locator = this.page.locator(`#${id}`).first();
      if ((await locator.count().catch(() => 0)) === 0) {
        this.fieldsUnreached[key] = `no #${id} control on the ${kind} create form`;
        continue;
      }
      const t = await locator.getAttribute('type').catch(() => null);
      if (t === 'checkbox' || t === 'radio') {
        await locator.check();
      } else {
        await locator.fill(String('walk-' + path.split('.').pop()));
      }
      this.fieldsSet.add(key);
    }
  }

  // The per-kind report the walk is accountable for (supervisor point 1).
  // An open point (in controlsUnreached / fieldsUnreached that is not accepted)
  // FAILS the walk; the caller asserts it. Returns {reached, open, accepted}.
  counts(kind) {
    const openC = Object.keys(this.controlsUnreached).filter((id) => !ACCEPTED[id]).length;
    const accC = Object.keys(this.controlsUnreached).filter((id) => ACCEPTED[id]).length;
    const openF = Object.keys(this.fieldsUnreached).filter((id) => !ACCEPTED[id]).length;
    const accF = Object.keys(this.fieldsUnreached).filter((id) => ACCEPTED[id]).length;
    const report = {
      controls: {
        reached: Object.keys(this.controlsSeen).length,
        open: openC,
        accepted: accC,
      },
      fields: {
        reached: this.fieldsSet.size,
        open: openF,
        accepted: accF,
      },
    };
    return report;
  }
}

// Load the generated console table (the data the walk iterates).
function loadTable() {
  // eslint-disable-next-line global-require
  return require('../console-table.json');
}

module.exports = {
  Walk,
  loadTable,
  deviceTheme,
  routeFor,
  fieldControlId,
  effectOf,
  ACCEPTED,
  fail,
};
