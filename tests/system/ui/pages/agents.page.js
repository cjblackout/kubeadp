'use strict';

// Agents console page object (specs 30-34).
//
// Reads what the console rendered and drives the agent create / list / detail /
// edit / suspend / resume / delete flows. Comparisons against the independent
// REST source happen in the spec, not here.

const { fail } = require('../lib/assert');
const {
  fillControl,
  checkControl,
  chooseOption,
  submitForm,
  expandAll,
} = require('./console-form');

const TABS = [
  'Overview',
  'Models',
  'Projects',
  'Quota',
  'Sessions',
  'Orchestrator Sessions',
  'Auth',
  'Jobs',
  'Terminal',
  'Logs',
  'Maintenance',
];

class AgentsPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  async openList() {
    await this.r.goto('/agents');
    await this.page.getByRole('heading', { name: /^Agents$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // Detail links in DOM order (excludes /create, /edit and header links).
  async nameLinks() {
    return this.page.evaluate((ns) => {
      const re = new RegExp('^/agents/' + ns + '/[^/]+$');
      return Array.from(document.querySelectorAll('main a')).map((a) => a.getAttribute('href'))
        .filter((h) => h && re.test(h));
    }, this.ns);
  }

  row(name) {
    return this.page.locator('main tbody tr, main ul li', {
      has: this.page.locator(`a[href="/agents/${this.ns}/${name}"]`),
    }).first();
  }

  async hasRow(name) {
    return this.row(name).isVisible({ timeout: 3000 }).catch(() => false);
  }

  async waitForRow(name, timeout = 20000) {
    await this.r.waitFor(() => this.row(name).isVisible().catch(() => false), { timeout, message: 'agent row ' + name });
  }

  async filterByName(name) {
    const input = this.page.getByPlaceholder('Filter agents by name').first();
    if (await input.count().catch(() => 0)) {
      await input.fill(name);
      const apply = this.page.getByRole('button', { name: /^Apply$/ }).first();
      if (await apply.isVisible().catch(() => false)) await apply.click();
      return;
    }
    // No filter input: rely on the name being unique enough for the row lookup.
  }

  async clearFilter() {
    const input = this.page.getByPlaceholder('Filter agents by name').first();
    if (await input.count().catch(() => 0)) await input.fill('');
    const clear = this.page.getByRole('button', { name: /^Clear$/ }).first();
    if (await clear.isVisible().catch(() => false)) await clear.click();
  }

  sortButton(col) {
    return this.page.locator('th button', { hasText: col }).first();
  }

  nextButton() {
    return this.page.getByRole('button', { name: /^Next$/ }).first();
  }

  prevButton() {
    return this.page.getByRole('button', { name: /^Previous$/ }).first();
  }

  async openDetail(name) {
    await this.r.goto(`/agents/${this.ns}/${name}`);
    await this.page.getByRole('heading', { name }).first().waitFor({ state: 'visible', timeout: 20000 });
  }

  // Tabs currently rendered (the console shows the subset that applies to the
  // agent's role; the stub shows its own six).
  async visibleTabs() {
    const found = [];
    for (const t of TABS) {
      const loc = this.page.getByRole('button', { name: new RegExp('^' + t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$') }).first();
      if (await loc.isVisible().catch(() => false)) found.push(t);
    }
    return found;
  }

  async openTab(label) {
    const loc = this.page.getByRole('button', { name: new RegExp('^' + label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$') }).first();
    if (!(await loc.count().catch(() => 0))) fail('tab not found: ' + label);
    await loc.click();
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  suspendButton() {
    return this.page.getByRole('button', { name: /^(Suspend|Resume)$/ }).first();
  }

  async clickSuspend() {
    const b = this.suspendButton();
    if (!(await b.count().catch(() => 0))) fail('no Suspend/Resume button');
    await b.click();
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async deleteAgent(name) {
    const del = this.page.getByRole('button', { name: /^Delete$/ }).first();
    if (!(await del.count().catch(() => 0))) fail('no Delete button');
    await del.click();
    const dlg = this.page.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    await dlg.getByRole('button', { name: /^Delete$/ }).click();
    await this.r.waitFor(() => this.page.url().includes('/agents') && !this.page.url().includes(name), {
      timeout: 20000,
      message: 'navigate away after agent delete',
    }).catch(() => {});
  }

  async openCreate() {
    await this.r.goto('/agents/create');
    await this.page.getByRole('heading', { name: /New Agent/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  async openEdit(name) {
    await this.r.goto(`/agents/${this.ns}/${name}/edit`);
    await this.page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  }

  async fillName(name) {
    await fillControl(this.page, 'agent-name', name, 'Name');
  }

  async fillPurpose(purpose) {
    await fillControl(this.page, 'agent-profile', purpose, 'Purpose');
  }

  async chooseNamespace(ns) {
    // A namespace-scoped console (kubeadp_namespace cookie) renders no
    // Namespace field: the form uses the current namespace automatically.
    const loc = this.page.locator('#agent-namespace').first();
    if (!(await loc.count().catch(() => 0))) return;
    await chooseOption(this.page, 'agent-namespace', ns, 'Namespace');
  }

  async chooseProject(name) {
    await chooseOption(this.page, 'agent-projects', name, 'Projects');
  }

  async chooseTeam(name) {
    await chooseOption(this.page, 'agent-team', name, 'Team');
  }

  async chooseTemplate(name) {
    await chooseOption(this.page, 'agent-template', name, 'Template');
  }

  async chooseEngine(engine) {
    await chooseOption(this.page, 'agent-engine', engine, 'Engine');
  }

  async setHosts(jobs, sessions) {
    await checkControl(this.page, 'agent-hosts-jobs', jobs, 'Jobs');
    await checkControl(this.page, 'agent-hosts-sessions', sessions, 'Sessions');
  }

  async fill(id, value, label) {
    await fillControl(this.page, id, value, label);
  }

  async check(id, checked, label) {
    await checkControl(this.page, id, checked, label);
  }

  async choose(id, option, label) {
    await chooseOption(this.page, id, option, label);
  }

  async expandAll() {
    await expandAll(this.page);
  }

  async submit(label) {
    await submitForm(this.page, label);
  }

  // Remove every project selection ('Clear all' when the console shows it,
  // otherwise open the picker and clear from there; native-select fallback).
  async clearProjects() {
    const btn = this.page.getByRole('button', { name: /^Clear all$/ }).first();
    if (await btn.isVisible().catch(() => false)) {
      await btn.click();
      return;
    }
    const picker = this.page.locator('#agent-projects').first();
    if (await picker.count().catch(() => 0)) {
      await picker.click();
      const inside = this.page
        .locator('[data-portal="true"] button', { hasText: 'Clear all' })
        .first();
      if (await inside.isVisible().catch(() => false)) {
        await inside.click();
        return;
      }
      await this.page.keyboard.press('Escape');
    }
    await this.page.evaluate(() => {
      const s = document.getElementById('agent-projects');
      if (s) Array.from(s.options).forEach((o) => { o.selected = false; });
    });
  }

  // True when the team picker has no selection yet (placeholder shown).
  async teamUnselected() {
    const sel = this.page.locator('#agent-team').first();
    if (!(await sel.count().catch(() => 0))) return false;
    const tag = (await sel.evaluate((e) => e.tagName).catch(() => '')) || '';
    if (tag === 'SELECT') return (await sel.inputValue().catch(() => '')) === '';
    const text = (await sel.innerText().catch(() => '')) || '';
    return /select a? team/i.test(text);
  }

  // Open the 'Advanced' subsection of a form section (quota, jobs, ...).
  async openSectionAdvanced(sectionId) {
    const btn = this.page.locator('#' + sectionId + ' button', { hasText: 'Advanced' }).first();
    if (!(await btn.count().catch(() => 0))) return;
    const expanded = (await btn.getAttribute('aria-expanded').catch(() => null)) || '';
    if (expanded !== 'true') await btn.click();
  }

  async submitDisabled() {
    const btn = this.page.locator('form button[type="submit"]').last();
    return (await btn.isDisabled().catch(() => false)) || false;
  }
}

module.exports = { AgentsPage };
