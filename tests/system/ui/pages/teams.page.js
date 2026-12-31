'use strict';

// Teams console page object (specs 30-34).

const { fail } = require('../lib/assert');
const {
  fillControl,
  checkControl,
  chooseOption,
  submitForm,
} = require('./console-form');

class TeamsPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  async openList() {
    await this.r.goto('/teams');
    await this.page.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  async nameLinks() {
    return this.page.evaluate((ns) => {
      const re = new RegExp('^/teams/' + ns + '/[^/]+$');
      return Array.from(document.querySelectorAll('main a')).map((a) => a.getAttribute('href'))
        .filter((h) => h && re.test(h));
    }, this.ns);
  }

  // The list is a <table> on desktop but a <ul> on the phone (ResourceTable),
  // so match either row container by the detail link it holds.
  row(name) {
    const link = this.page.locator(`a[href="/teams/${this.ns}/${name}"]`);
    return this.page.locator('main tbody tr, main ul li', { has: link }).first();
  }

  async waitForRow(name, timeout = 20000) {
    await this.r.waitFor(() => this.row(name).isVisible().catch(() => false), { timeout, message: 'team row ' + name });
  }

  async openCreate() {
    await this.r.goto('/teams/create');
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async fillName(name) {
    await fillControl(this.page, 'name', name, 'Name');
  }

  async fillDisplayName(name) {
    await fillControl(this.page, 'team-displayName', name, 'Display Name');
  }

  async fillDescription(desc) {
    await fillControl(this.page, 'team-description', desc, 'Description');
  }

  async chooseNamespace(ns) {
    // A namespace-scoped console (kubeadp_namespace cookie) renders no
    // Namespace field: the form uses the current namespace automatically.
    const loc = this.page.locator('#namespace').first();
    if (!(await loc.count().catch(() => 0))) return;
    await chooseOption(this.page, 'namespace', ns, 'Namespace');
  }

  async setA2a(enabled) {
    await checkControl(this.page, 'team-a2a-enabled', enabled, 'Messaging Between Members');
  }

  async submit(label) {
    await submitForm(this.page, label);
  }

  async openDetail(name) {
    await this.r.goto(`/teams/${this.ns}/${name}`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async openEdit(name) {
    await this.r.goto(`/teams/${this.ns}/${name}/edit`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  // Member rows of the detail page Agents table (aria-label 'Agents').
  // Desktop renders a <table>, the phone a <ul> (ResourceTable).
  memberRows() {
    return this.page.locator('table[aria-label="Agents"] tbody tr, ul[aria-label="Agents"] li');
  }

  async memberLinks() {
    return this.page.evaluate((ns) => {
      const re = new RegExp('^/agents/' + ns + '/[^/]+$');
      const t = document.querySelector('table[aria-label="Agents"], ul[aria-label="Agents"]');
      if (!t) return [];
      return Array.from(t.querySelectorAll('a')).map((a) => a.getAttribute('href'))
        .filter((h) => h && re.test(h));
    }, this.ns);
  }

  // The full text of the row (tr or li) that links to the given member, or
  // '' when the member has no row. Mobile rows render their meta columns as
  // 'Label: value' spans, so the text works for both viewports.
  async memberRowText(name) {
    return this.page.evaluate(({ ns, name }) => {
      const t = document.querySelector('table[aria-label="Agents"], ul[aria-label="Agents"]');
      if (!t) return '';
      const a = Array.from(t.querySelectorAll('a')).find((el) => el.getAttribute('href') === '/agents/' + ns + '/' + name);
      if (!a) return '';
      const row = a.closest('tr, li');
      return (row || a).innerText;
    }, { ns: this.ns, name });
  }

  // Session names listed in the detail page Sessions section.
  async sessionNames() {
    const sec = this.page.getByRole('heading', { name: /^Sessions$/ }).first();
    if (!(await sec.count().catch(() => 0))) return [];
    const wrap = sec.locator('xpath=following-sibling::*[1]').first();
    if (!(await wrap.count().catch(() => 0))) return [];
    return wrap.locator('li, span, a').allInnerTexts().catch(() => []);
  }

  async deleteTeam(name) {
    await this.openDetail(name);
    const del = this.page.getByRole('button', { name: /^Delete$/ }).first();
    if (!(await del.count().catch(() => 0))) fail('no Delete button on team detail');
    await del.click();
    const dlg = this.page.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    await dlg.getByRole('button', { name: /^Delete$/ }).click();
  }
}

module.exports = { TeamsPage };
