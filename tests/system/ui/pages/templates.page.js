'use strict';

// Agent Templates console page object (specs 30-34).

const { fail } = require('../lib/assert');
const {
  fillControl,
  checkControl,
  chooseOption,
  submitForm,
  expandAll,
} = require('./console-form');

class TemplatesPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  async openList() {
    await this.r.goto('/templates');
    await this.page.getByRole('heading', { name: /^Templates$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  async nameLinks() {
    return this.page.evaluate((ns) => {
      const re = new RegExp('^/templates/' + ns + '/[^/]+$');
      return Array.from(document.querySelectorAll('main a')).map((a) => a.getAttribute('href'))
        .filter((h) => h && re.test(h));
    }, this.ns);
  }

  row(name) {
    return this.page.locator('main tbody tr, main ul li', {
      has: this.page.locator(`a[href="/templates/${this.ns}/${name}"]`),
    }).first();
  }

  async waitForRow(name, timeout = 20000) {
    await this.r.waitFor(() => this.row(name).isVisible().catch(() => false), { timeout, message: 'template row ' + name });
  }

  async openCreate() {
    await this.r.goto('/templates/create');
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async openEdit(name) {
    await this.r.goto(`/templates/${this.ns}/${name}/edit`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async fillName(name) {
    await fillControl(this.page, 'name', name, 'Name');
  }

  async chooseNamespace(ns) {
    // A namespace-scoped console (kubeadp_namespace cookie) renders no
    // Namespace field: the form uses the current namespace automatically.
    const loc = this.page.locator('#namespace').first();
    if (!(await loc.count().catch(() => 0))) return;
    await chooseOption(this.page, 'namespace', ns, 'Namespace');
  }

  async chooseEngine(engine) {
    await chooseOption(this.page, 'engine', engine, 'Engine');
  }

  async chooseScope(scope) {
    await chooseOption(this.page, 'template-scope', scope, 'Available To');
  }

  async chooseTeam(group) {
    await chooseOption(this.page, 'template-team', group, 'Team');
  }

  async setHosts(jobs, sessions) {
    await checkControl(this.page, 'template-hosts-jobs', jobs, 'Jobs');
    await checkControl(this.page, 'template-hosts-sessions', sessions, 'Sessions');
  }

  async fill(id, value, label) {
    await fillControl(this.page, id, value, label);
  }

  async choose(id, option, label) {
    await chooseOption(this.page, id, option, label);
  }

  async expandAll() {
    await expandAll(this.page);
  }

  // Open the 'Advanced' subsection of a section (closed by default).
  async openSectionAdvanced(sectionId) {
    const btn = this.page.locator('#' + sectionId + ' button', { hasText: 'Advanced' }).first();
    if (!(await btn.count().catch(() => 0))) return;
    const expanded = (await btn.getAttribute('aria-expanded')) || '';
    if (expanded !== 'true') await btn.click();
  }

  async submit(label) {
    await submitForm(this.page, label);
  }

  async openDetail(name) {
    await this.r.goto(`/templates/${this.ns}/${name}`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async deleteTemplate(name) {
    await this.openDetail(name);
    const del = this.page.getByRole('button', { name: /^Delete$/ }).first();
    if (!(await del.count().catch(() => 0))) fail('no Delete button on template detail');
    await del.click();
    const dlg = this.page.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    await dlg.getByRole('button', { name: /^Delete$/ }).click();
  }
}

module.exports = { TemplatesPage };
