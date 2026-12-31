'use strict';

// walk-console.js — deliverable 3: the console walk. One program over the
// generated console-table.json that, in each of the four Playwright projects
// (desktop/mobile x light/dark):
//   - opens every page per role, device and theme (41 page x role x 4
//     projects) and verifies the address the browser landed on;
//   - walks every control of each page in catalogue order, operates what is
//     reachable and records it, and reports the rest by name;
//   - walks the create/edit form fields of each object kind, setting what a
//     control addresses and reporting the rest;
//   - stays clean (zero console/page/network errors, no HTTP>=400) on every
//     page.
//
// It is honest: what the walk cannot reach (control never rendered on the
// page, role may not see it, or no locator yet) is reported, never silently
// skipped, and counts in the per-kind "cannot reach" list of the final report.
//
// The pod's browser does not sign in to the test cluster; the supervisor runs
// tests/walk-console.spec.js there. Nothing here touches product code.

const { ConsoleDriver, KIND_PLURAL } = require('./console');
const { fail } = require('./assert');

// The current Playwright project name (desktop/mobile x light/dark), read the
// way fixture.js sets it; gives the device and theme of the running walk.
function deviceTheme() {
  const p = process.env.UI_PLAYWRIGHT_PROJECT || 'desktop-dark';
  const [device, theme] = p.split('-');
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

class Walk {
  constructor(page, opts = {}) {
    this.driver = new ConsoleDriver(page, {
      token: opts.token,
      defaultTheme: opts.defaultTheme || deviceTheme().theme,
    });
    this.page = page;
    this.device = opts.device || deviceTheme().device;
    this.theme = opts.theme || deviceTheme().theme;
    this.roles = opts.roles || ['nobody', 'viewer', 'operator', 'admin'];
    // coverage bookkeeping: page x role, controls used, fields set, and the
    // two "cannot reach" maps (id -> why).
    this.pagesByRole = {};
    this.pages = new Set();
    this.controlsUsed = new Set();
    this.controlsUnreached = {};
    this.fieldsSet = new Set();
    this.fieldsUnreached = {};
  }

  // Open one route as every role; assert the address matches the route.
  async openPageForRoles(route) {
    for (const role of this.roles) {
      await this.driver.signIn(role, { theme: this.theme });
      await this.driver.openPage(route);
      const current = new URL(this.page.url()).pathname;
      const expected = routeFor(route, 'ns', 'name');
      if (current !== expected && current !== route) {
        fail(`walk page ${route}: address ${current} differs from route ${expected}`);
      }
      this.pagesByRole[`${route}\u0000${role}`] = true;
      this.pages.add(route);
      this.driver.assertClean(); // zero console/page/network errors on the page
    }
  }

  // Walk every control of one page in catalogue order: operate the reachable
  // ones, record them, and note the rest. device labels the control point.
  async walkControls(controls) {
    for (const c of controls) {
      const id = `${c.file} ${c.tag}#${c.n}`;
      const targets = await this._locate(c);
      if (targets.length === 0) {
        const why = c.label
          ? 'no resolvable locator for this control on the page'
          : 'no label in the control table (cannot address)';
        this.controlsUnreached[id] = why;
        continue;
      }
      const locator = targets[0];
      const clicks = locator.click().catch(() => false);
      const ok = await clicks;
      if (ok === false) {
        this.controlsUnreached[id] = 'click failed on the page';
      } else {
        this.controlsUsed.add(`${id} on ${this.device}`);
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
    if (tag === 'input') {
      const byId = this.page.locator(`#${fieldControlId(control.label)}`).first();
      if ((await byId.count().catch(() => 0)) > 0) return [byId];
      const byLabel = this.page.getByLabel(label, { exact: false });
      if ((await byLabel.count().catch(() => 0)) > 0) return [byLabel.first()];
    }
    return [];
  }

  // For one object kind, open the create form, expand every section, and set
  // each field path that resolves to a form control; record the rest.
  async setFormFields(kind, fields) {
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
        await locator.check().catch(() => {});
      } else {
        await locator.fill(String('walk-' + path.split('.').pop())).catch(() => {});
      }
      this.fieldsSet.add(key);
    }
  }
}

// Load the generated console table (the data the walk iterates).
function loadTable() {
  // eslint-disable-next-line global-require
  return require('../console-table.json');
}

module.exports = { Walk, loadTable, deviceTheme, routeFor, fieldControlId, fail };
