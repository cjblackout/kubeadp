'use strict';

// Projects console page object (specs 30-34).
//
// Drives the project list / create / edit / detail / delete flows and the
// ItemEditorTable draft editors (contexts incl. working repositories,
// credentials, MCP servers, skills, plugins), the hindsight fields and the
// sandbox-grant list editors. Comparisons against the independent REST source
// happen in the spec.

const { fail } = require('../lib/assert');
const {
  fillControl,
  chooseOption,
  addRow,
  submitForm,
  expandAll,
  addListValue,
} = require('./console-form');

// Hindsight onOff fields are TriSelects (Default/On/Off) on the real console,
// not checkboxes; the stub mirrors them as native selects. The label match is
// exact because 'Memory' and 'Memory Bank' would both match a substring.
async function chooseTri(page, label, value) {
  const el = page.getByLabel(label, { exact: true }).first();
  if (!(await el.count().catch(() => 0))) {
    fail('chooseTri: no control labeled "' + label + '"');
  }
  const tag = (await el.evaluate((e) => e.tagName).catch(() => '')) || '';
  if (tag === 'SELECT') {
    await el.selectOption({ label: value });
    return;
  }
  await el.click();
  const opt = page
    .locator('[data-portal="true"] button, [role="listbox"] [role="option"], [role="listbox"] button')
    .filter({ hasText: value })
    .first();
  if (!(await opt.count().catch(() => 0))) {
    fail('chooseTri: option "' + value + '" not found for "' + label + '"');
  }
  await opt.click();
}

class ProjectsPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  async openList() {
    await this.r.goto('/projects');
    await this.page.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  async nameLinks() {
    return this.page.evaluate((ns) => {
      const re = new RegExp('^/projects/' + ns + '/[^/]+$');
      return Array.from(document.querySelectorAll('main a')).map((a) => a.getAttribute('href'))
        .filter((h) => h && re.test(h));
    }, this.ns);
  }

  // The list is a <table> on desktop but a <ul> on the phone (ResourceTable),
  // so match either row container by the detail link it holds.
  row(name) {
    const link = this.page.locator(`a[href="/projects/${this.ns}/${name}"]`);
    return this.page.locator('main tbody tr, main ul li', { has: link }).first();
  }

  async waitForRow(name, timeout = 20000) {
    await this.r.waitFor(() => this.row(name).isVisible().catch(() => false), { timeout, message: 'project row ' + name });
  }

  async openCreate() {
    await this.r.goto('/projects/create');
    await this.page.getByRole('heading', { name: /New Project/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  async openDetail(displayName) {
    // The detail heading is the display name (falls back to the raw name).
    await this.r.goto('/projects/' + this.ns + '/' + (await this.displayNameOf(displayName)));
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  // The list row name is the raw name; keep a map so detail lookups work when
  // the display name differs. The spec passes the raw name.
  async displayNameOf(rawName) {
    return rawName;
  }

  async openDetailByName(rawName) {
    await this.r.goto(`/projects/${this.ns}/${rawName}`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async fillName(name) {
    await fillControl(this.page, 'name', name, 'Name');
  }

  async fillDisplayName(name) {
    await fillControl(this.page, 'project-displayName', name, 'Display Name');
  }

  async fillDescription(desc) {
    await fillControl(this.page, 'project-description', desc, 'Description');
  }

  async chooseNamespace(ns) {
    // A namespace-scoped console renders no Namespace field.
    const loc = this.page.locator('#namespace').first();
    if (!(await loc.count().catch(() => 0))) return;
    await chooseOption(this.page, 'namespace', ns, 'Namespace');
  }

  async expandAll() {
    await expandAll(this.page);
  }

  // Add a context (or working repository when type is 'Git Repository').
  // fields: { name, type, repository, baseBranch, text, configMap, ref, path, url, skillRepository }
  // The ConfigMap name is a reference picker (or a stub plain input), so it is
  // filled via fillReference. Repository/URL/Text/Path are plain inputs.
  async addContext(fields) {
    await addRow(this.page, '+ Add Context', 'Add Context', [
      // The working-repository name is derived from the URL on the real
      // console; it is only filled when the spec provides one.
      ...(fields.name !== undefined ? [{ label: 'Name', value: fields.name }] : []),
      { label: 'Type', choose: fields.type },
      ...(fields.repository !== undefined ? [{ label: 'Repository', value: fields.repository }] : []),
      ...(fields.skillRepository !== undefined ? [{ label: 'Repository', value: fields.skillRepository }] : []),
      ...(fields.baseBranch !== undefined ? [{ label: 'Base Branch', value: fields.baseBranch }] : []),
      ...(fields.text !== undefined ? [{ label: 'Text', value: fields.text }] : []),
      ...(fields.configMap !== undefined ? [{ label: 'ConfigMap', ref: fields.configMap }] : []),
      ...(fields.ref !== undefined ? [{ label: 'Ref', value: fields.ref }] : []),
      ...(fields.path !== undefined ? [{ label: 'Path', value: fields.path }] : []),
      ...(fields.url !== undefined ? [{ label: 'URL', value: fields.url }] : []),
    ]);
  }

  // Secret is a reference picker (stub: plain input). 'Available As' defaults
  // to 'Environment variable' on the real console, which requires Key+Variable;
  // choosing 'All keys as environment variables' yields the clean {name,
  // secretRef:{name}} shape, so that is the default here.
  async addCredential(name, secret, availableAs) {
    await addRow(this.page, '+ Add Credential', 'Add Credential', [
      { label: 'Name', value: name },
      { label: 'Secret', ref: secret },
      { label: 'Available As', choose: availableAs || 'All keys as environment variables' },
    ]);
  }

  async addMcpServer(name, pkg) {
    await addRow(this.page, '+ Add MCP Server', 'Add MCP Server', [
      { label: 'Name', value: name },
      { label: 'Package', value: pkg },
    ]);
  }

  async addSkill(name, repo) {
    await addRow(this.page, '+ Add Skill', 'Add Skill', [
      { label: 'Name', value: name },
      { label: 'Repository', value: repo },
    ]);
  }

  // Scope is a select on both consoles ('Jobs and sessions' / 'Session terminal').
  async addPlugin(name, scope) {
    await addRow(this.page, '+ Add Plugin', 'Add Plugin', [
      { label: 'Package', value: name },
      { label: 'Scope', choose: scope },
    ]);
  }

  // h: { enabled: 'On'|'Off', bank, tag, autoRecall: 'On'|'Off', autoRetain, turnSync }
  async fillHindsight(h) {
    if (h.enabled !== undefined) await chooseTri(this.page, 'Memory', h.enabled);
    if (h.bank !== undefined) await fillControl(this.page, 'hindsight-bank', h.bank, 'Memory Bank');
    if (h.tag !== undefined) await fillControl(this.page, 'hindsight-tag', h.tag, 'Tag');
    if (h.autoRecall !== undefined) await chooseTri(this.page, 'Automatic Recall', h.autoRecall);
    if (h.autoRetain !== undefined) await chooseTri(this.page, 'Automatic Retention', h.autoRetain);
    if (h.turnSync !== undefined) await chooseTri(this.page, 'Save After Each Turn', h.turnSync);
  }

  async fillSandbox(s) {
    for (const v of s.roPaths || []) await addListValue(this.page, 'project-grants-ro', v, 'Read-Only Paths');
    for (const v of s.rwPaths || []) await addListValue(this.page, 'project-grants-rw', v, 'Read-Write Paths');
    for (const v of s.env || []) await addListValue(this.page, 'project-grants-env', v, 'Inherited Environment Variables');
  }

  async submit(label) {
    await submitForm(this.page, label);
  }

  // Detail page: open by raw name, then Delete via the confirm dialog.
  async deleteProject(rawName) {
    await this.openDetailByName(rawName);
    const del = this.page.getByRole('button', { name: /^Delete$/ }).first();
    if (!(await del.count().catch(() => 0))) fail('no Delete button on project detail');
    await del.click();
    const dlg = this.page.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    await dlg.getByRole('button', { name: /^Delete$/ }).click();
  }

  // Edit: open the edit form, apply the given field changes, save.
  async openEdit(rawName) {
    await this.r.goto(`/projects/${this.ns}/${rawName}/edit`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  sectionText(title) {
    return this.page.getByRole('heading', { name: title }).first();
  }
}

module.exports = { ProjectsPage };
