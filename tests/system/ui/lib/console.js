'use strict';

// ConsoleDriver: the operations a console case performs, raised one level
// above the page objects. The walk (console-walk) and the per-kind form
// driver both call these, so the driver is deliberately resource-agnostic: it
// takes "this page / create form / row / delete" as data, not per-kind methods.
//
// The supervisor runs this in a real browser against the test cluster; this
// pod's browser does not sign in there. Everything here is plain Playwright
// driving the real console DOM (roles/tokens from the environment, the same
// localStorage token mechanism the rest of the suite uses).
//
// Operations (each generic, on desktop and phone, light and dark — the
// device/theme come from the Playwright *project*, so they are properties of
// the page, not separate code paths):
//   signIn(role)                 seed the token of a role and open the console
//   openPage(route)              open any dashboard route
//   openCreateForm(kind)         open /<create> for an object kind
//   fill(field, value)           fill a field by its form type
//   choose(field, option)        pick an option in a select/picker
//   save(label)                  submit the form
//   refusal(field)               read the validation refusal at a field
//   readRow(kind, name)          read one row of a list as a name->text map
//   deleteConfirm(name, dialog)  delete with a confirmation dialog
//
// Forms are addressed exactly the way the present page objects address them
// (console-form.js selectors: by id or by visible label, both native selects
// and button-style pickers). A field of a form is a small object:
//   { type, id?, label?, value/option/checked?, options? }
// type is one of: text, number, textarea, password, select (choose), switch
// or checkbox (check), picker (chooseOption), ref (fillReference), list
// (addListValue). This is what lets one driver fill every form, because the
// create/edit forms of all ten object kinds share the FormShell shell.

const { fail } = require('./assert');
const { UIRunner } = require('./pagebase');
const {
  fillControl,
  checkControl,
  chooseOption,
  fillReference,
  addListValue,
  fieldError,
  submitForm,
  expandAll,
} = require('../pages/console-form');

// A token per role. The orchestrator feeds these as env vars; when a role has
// no dedicated variable the runner's own TOKEN is used (the walk still runs
// and reports the pages/controls each identity can see).
const ROLE_ENV = {
  nobody: 'KUBADP_TOKEN_NOBODY',
  viewer: 'KUBADP_TOKEN_VIEWER',
  operator: 'KUBADP_TOKEN_OPERATOR',
  admin: 'KUBADP_TOKEN_ADMIN',
};

class ConsoleDriver {
  // page: a Playwright Page; opts: { token, defaultTheme, runner }
  constructor(page, opts = {}) {
    this.page = page;
    this.token = opts.token || process.env.TOKEN || '';
    this.runner = opts.runner || new UIRunner(page, this.token, opts.defaultTheme || 'dark');
    this.runner.attach();
  }

  // Sign in as a role: seed the role's token (or the runner token) and open
  // the console root. The app treats a present 'kubeadp.token' as signed-in.
  async signIn(role = 'admin', { theme = this.themeName() } = {}) {
    const envName = ROLE_ENV[role];
    if (envName && process.env[envName]) this.token = process.env[envName];
    this.runner.token = this.token;
    await this.runner.goto('/', { theme });
    this.page._consoleRole = role;
    return role;
  }

  // The theme of the current Playwright project ('light' or 'dark').
  themeName() {
    const p = testProjectName();
    return /-(light|dark)$/.test(p) ? p.split('-')[1] : 'dark';
  }

  async openPage(route, { theme } = {}) {
    await this.runner.goto(route, { theme: theme || this.themeName() });
  }

  // Open the create-form route for an object kind (plural lower-cased).
  async openCreateForm(kind) {
    const plural = KIND_PLURAL[kind] || (kind.toLowerCase() + 's');
    await this.openPage('/' + plural + '/create');
  }

  // Open the edit route of an existing object.
  async openEdit(kind, ns, name) {
    const plural = KIND_PLURAL[kind] || (kind.toLowerCase() + 's');
    const scope = kind === 'Role' && !ns ? 'cluster' : ns;
    const base = plural;
    const path = ns
      ? `/${base}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}/edit`
      : `/${base}/cluster/${encodeURIComponent(name)}/edit`;
    await this.openPage(path);
    return path;
  }

  // Expand all collapsible form sections (so every field is on the page).
  async expandAll() {
    await expandAll(this.page);
  }

  // Fill one field. field: { type, id?, label?, value/option/checked, options? }.
  async fill(field) {
    const p = this.page;
    const label = field.label;
    switch (field.type) {
      case 'text':
      case 'number':
      case 'password':
      case 'textarea':
        await fillControl(p, field.id, String(field.value), label);
        return;
      case 'switch':
      case 'checkbox':
        await checkControl(p, field.id, Boolean(field.checked), label);
        return;
      case 'select':
      case 'picker':
        await chooseOption(p, field.id, field.option, label);
        return;
      case 'ref':
        await fillReference(p, label, field.value);
        return;
      case 'list':
        await addListValue(p, field.id, field.value, label);
        return;
      default:
        fail(`console.fill: unknown field type ${field.type} for ${label}`);
    }
  }

  // Fill several fields in order.
  async fillAll(fields) {
    for (const f of fields) await this.fill(f);
  }

  // Choose an option in a select/picker field.
  async choose(field, option) {
    await this.fill({ ...field, type: 'picker', option });
  }

  // Save the form (create or edit) and return.
  async save(label = 'Create') {
    await submitForm(this.page, label);
  }

  // Read the validation refusal rendered at a field ('' when there is none).
  async refusal(field) {
    return fieldError(this.page, field.label);
  }

  // Read one row of a list as a map of column-name -> cell text, by the row
  // that contains a link to /<kind>/<ns>/<name> (or by the cell that equals
  // name). Columns come from the rendered thead; numeric cells are kept as
  // text (the assertion helper normalises numbers).
  async readRow(kind, name, ns) {
    const p = this.page;
    const base = KIND_PLURAL[kind] || (kind.toLowerCase() + 's');
    let row = null;
    if (ns) {
      const link = `/${base}/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`;
      row = p.locator('main tbody tr, main ul li', { has: p.locator(`a[href="${link}"]`) }).first();
    }
    if (!row || !(await row.count().catch(() => 0))) {
      row = p.locator('main tbody tr, main ul li', { hasText: name }).first();
    }
    if (!(await row.count().catch(() => 0))) fail(`console.readRow: no row for ${kind} ${name}`);
    const mat = await row.locator('th, td').allInnerTexts().catch(() => []);
    return { name, cells: mat.map((t) => (t || '').trim()) };
  }

  // Delete an object: click Delete, type/confirm in the dialog, and wait for
  // the navigation away from the detail page. dialog: text to confirm with
  // (defaults to 'Delete').
  async deleteConfirm(name, { dialog = 'Delete' } = {}) {
    const p = this.page;
    const del = p.getByRole('button', { name: /^Delete$/ }).first();
    if (!(await del.count().catch(() => 0))) fail(`console.deleteConfirm: no Delete button for ${name}`);
    await del.click();
    const dlg = p.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    await dlg.getByRole('button', { name: new RegExp('^' + dialog + '$') }).click();
    await this.runner
      .waitFor(() => !p.url().includes(encodeURIComponent(name)), {
        timeout: 20000,
        message: 'navigate away after deleting ' + name,
      })
      .catch(() => {});
  }

  // The pathnames the page visited (for coverage records).
  visitedPaths() {
    return this.runner.visitedPaths();
  }

  // Zero-console-error / zero-failed-request check (fails the test if broken).
  assertClean() {
    this.runner.assertClean();
  }
}

// Plural route segment per object kind; where the route is not simply
// '<lowercase kind>s' it is listed here. KubeadpConfig has no create page.
const KIND_PLURAL = {
  Agent: 'agents',
  AgentTemplate: 'templates',
  Job: 'jobs',
  CronJob: 'cronjobs',
  AgentSession: 'sessions',
  Project: 'projects',
  Team: 'teams',
  A2APolicy: 'a2a',
  Role: 'roles',
  KubeadpConfig: 'config',
};

// The current Playwright project name, read from the runner environment the
// way fixtures.js sets it.
function testProjectName() {
  return process.env.UI_PLAYWRIGHT_PROJECT || 'desktop-dark';
}

module.exports = { ConsoleDriver, KIND_PLURAL };
