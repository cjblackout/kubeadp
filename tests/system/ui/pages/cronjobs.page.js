'use strict';

// Cron Jobs page object: the list, the create form, and the detail page with
// its actions (Run Now / Suspend / Resume / delete dialog). Reads only what is
// shown; the comparison against the REST list happens in the spec.

const { fail } = require('../lib/assert');

class CronjobsPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  // ---- list ----

  async openList() {
    await this.r.goto('/cronjobs');
    await this.page.locator('h2', { hasText: 'Cron Jobs' }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // All displayed cron jobs: [{name, schedule, agent, state, rowText}].
  // Returns [] when the empty state is shown.
  async listRows() {
    const p = this.page;
    await this.r.waitFor(async () => {
      if (!(await p.locator('h2', { hasText: 'Cron Jobs' }).first().isVisible().catch(() => false))) return false;
      if ((await p.locator('tbody tr').count()) > 0) return true;
      return p.getByText('No Cron Jobs Found').first().isVisible().catch(() => false);
    }, { timeout: 20000, message: 'the cron jobs list to render' });
    const count = await p.locator('tbody tr').count();
    if (count === 0) return [];
    const out = [];
    for (const tr of await p.locator('tbody tr').all()) {
      const href = await tr.locator('a[href^="/cronjobs/"]').first().getAttribute('href').catch(() => null);
      if (!href) continue;
      const name = decodeURIComponent(href.split('/').filter(Boolean).pop());
      const schedule = (await tr.locator('span.font-mono').first().innerText().catch(() => '')) || null;
      const agent = (await tr.locator('a[href^="/agents/"]').first().innerText().catch(() => '')) || null;
      const rowText = ((await tr.innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
      const state = /Suspended/.test(rowText) ? 'Suspended' : /Enabled/.test(rowText) ? 'Enabled' : null;
      out.push({ name, schedule, agent, state, rowText });
    }
    return out;
  }

  // ---- create ----

  // Set a value on a controlled input (a plain fill() does not fire the
  // framework's onChange; the stub's plain-DOM form also listens to the
  // dispatched events, so the same call works for both consoles).
  async _setReactValue(selector, value) {
    return this.page.evaluate(([sel, v]) => {
      const el = document.querySelector(sel);
      if (!el) return false;
      const proto = el.tagName === 'TEXTAREA' ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
      setter.call(el, v);
      el.dispatchEvent(new Event('input', { bubbles: true }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      return true;
    }, [selector, value]);
  }

  // Open the custom listbox of selectId and click the first option whose text
  // matches needle (exact first, then substring, then the first option).
  async _pickOptionContaining(selectId, needle) {
    const p = this.page;
    await p.locator('#' + selectId).click({ timeout: 5000 });
    await p.waitForTimeout(400);
    const texts = await p.evaluate(() => {
      const listbox = document.querySelector('[role=listbox]');
      if (!listbox) return null;
      return Array.from(listbox.querySelectorAll('[role=option]')).map((o) => o.textContent.trim());
    });
    if (!texts || texts.length === 0) return null;
    const pick = texts.find((o) => o === needle) || texts.find((o) => o.includes(needle)) || texts[0];
    await p.evaluate((label) => {
      const listbox = document.querySelector('[role=listbox]');
      const opt = Array.from(listbox.querySelectorAll('[role=option]')).find((o) => o.textContent.trim() === label);
      if (opt) opt.click();
    }, pick);
    await p.waitForTimeout(300);
    return pick;
  }

  // Fill the create form's base fields (agent, project, model-if-present, name,
  // prompt) without submitting. The newest console makes a model required, so it
  // is picked (first offered) whenever the form shows a model field; the stub's
  // create form has no model field, so the same call works for both consoles.
  // Shared by createCron and by the refused-value cases, where only the field
  // under test should be the problem.
  async fillCreateBase({ name, agent, project, prompt }) {
    const p = this.page;
    const agentOption = await this._pickOptionContaining('agent', agent);
    if (!agentOption) fail(`create form: agent ${agent} is not offered`);
    if (await p.locator('#project').count()) {
      const projectOption = await this._pickOptionContaining('project', project);
      if (!projectOption) fail(`create form: project ${project} is not offered`);
    }
    if (await p.locator('#job-model').count()) {
      const modelOption = await this._pickOptionContaining('job-model', '');
      if (!modelOption) fail('create form: no model is offered for the selected agent');
    }
    await this._setReactValue('#name', name);
    await this._setReactValue('#description', prompt);
  }

  // Create a cron job through the form and land on its detail page.
  async createCron({ name, schedule, agent, project, prompt }) {
    const p = this.page;
    await this.r.goto('/cronjobs/create');
    await p.locator('#name').waitFor({ state: 'visible', timeout: 15000 });
    await this._setReactValue('#schedule', schedule);
    await this.fillCreateBase({ name, agent, project, prompt });

    await p.getByRole('button', { name: 'Create', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(
      () => this.page.url().includes(`/cronjobs/${this.ns}/${name}`),
      { timeout: 30000, message: 'the detail page after creating the cron job' },
    );
  }

  // ---- detail ----

  async openDetail(name) {
    await this.r.goto(`/cronjobs/${this.ns}/${name}`);
    await this.page.locator('h2', { hasText: name }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // 'Enabled' or 'Suspended' from the state chip next to the name.
  async detailState() {
    const chip = this.page.locator('h2').first().locator('xpath=following::span[1]');
    const t = ((await chip.innerText().catch(() => '')) || '').trim();
    return /Suspended/.test(t) ? 'Suspended' : /Enabled/.test(t) ? 'Enabled' : null;
  }

  // The schedule shown on the detail page (newest console: the Cron Expression
  // fact of the overview tab; stub: the schedule line).
  async detailSchedule() {
    const p = this.page;
    const dd = p.locator('dt', { hasText: 'Cron Expression' }).first().locator('xpath=following-sibling::dd[1]');
    if (await dd.isVisible().catch(() => false)) {
      return ((await dd.innerText().catch(() => '')) || '').trim();
    }
    const line = p.locator('.cron-schedule').first();
    if (await line.isVisible().catch(() => false)) {
      return ((await line.innerText().catch(() => '')) || '').trim();
    }
    return null;
  }

  triggerButton() {
    return this.page.locator('button[title="Trigger a new job"]').first();
  }

  suspendResumeButton() {
    return this.page.getByRole('button', { name: /^(Suspend|Resume)$/ }).first();
  }

  // Open the delete confirmation and confirm it; lands back on the list.
  async deleteCron() {
    const p = this.page;
    await p.getByRole('button', { name: 'Delete', exact: true }).first().click({ timeout: 10000 });
    await p.getByText('This action cannot be undone.').first().waitFor({ state: 'visible', timeout: 10000 });
    await p.locator('dialog, [role=dialog]').getByRole('button', { name: 'Delete', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(() => /\/cronjobs\/?$/.test(this.page.url()), { timeout: 30000, message: 'the cron list after the delete' });
  }

  // Open the create form (without submitting).
  async openCreate() {
    const p = this.page;
    await this.r.goto('/cronjobs/create');
    await p.locator('#name').waitFor({ state: 'visible', timeout: 15000 });
  }

  // The create form's submit button.
  clickCreate() {
    return this.page.getByRole('button', { name: 'Create', exact: true }).first();
  }

  // Click a schedule preset by its visible label.
  async pickPreset(label) {
    const p = this.page;
    await p
      .getByRole('group', { name: 'Schedule Presets' })
      .getByRole('button', { name: label, exact: true })
      .first()
      .click({ timeout: 5000 });
    await p.waitForTimeout(250);
  }

  // The current value of the schedule input.
  async scheduleValue() {
    return (await this.page.locator('#schedule').inputValue().catch(() => '')) || '';
  }

  // The description / error <p> directly under the schedule input.
  async scheduleHint() {
    const el = this.page.locator('#schedule').locator('xpath=following::p[1]');
    if (!(await el.count().catch(() => 0))) return '';
    const t = (await el.first().innerText().catch(() => '')) || '';
    return t.replace(/\s+/g, ' ').trim();
  }

  // The form's "Required: ..." banner text ('' when not shown).
  async requiredBanner() {
    const el = this.page.locator('[data-testid="form-open-fields"]');
    if (!(await el.count().catch(() => 0))) return '';
    const t = (await el.first().innerText().catch(() => '')) || '';
    return t.replace(/\s+/g, ' ').trim();
  }

  // Open the edit form for a cron job and wait for its fields.
  async openEdit(name) {
    const p = this.page;
    await this.r.goto(`/cronjobs/${this.ns}/${name}/edit`);
    await p.locator('#schedule').waitFor({ state: 'visible', timeout: 15000 });
  }

  // The name input is immutable on the edit form.
  async nameFieldDisabled() {
    return (await this.page.locator('#name').isDisabled().catch(() => false)) === true;
  }

  // Save the edit form; the app lands back on the detail page.
  async saveChanges() {
    const p = this.page;
    await p.getByRole('button', { name: 'Save Changes', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(
      () => !this.page.url().includes('/edit'),
      { timeout: 30000, message: 'the cron detail page after saving the edit' },
    );
  }

  // Set the schedule input value (a controlled field, so the React setter is used).
  async setScheduleInput(value) {
    if (!(await this._setReactValue('#schedule', value))) fail('cron form: #schedule input not found');
  }

  // Set the prompt input value.
  async setPrompt(value) {
    if (!(await this._setReactValue('#description', value))) fail('cron form: #description input not found');
  }

  // Switch to the Execution History tab and wait for its content.
  async openHistoryTab() {
    const p = this.page;
    const candidates = [
      () => p.getByRole('tab', { name: 'Execution History' }),
      () => p.getByRole('button', { name: 'Execution History' }),
      () => p.getByRole('link', { name: 'Execution History' }),
      () => p.getByText('Execution History', { exact: true }),
    ];
    let clicked = false;
    for (const sel of candidates) {
      const loc = sel();
      const n = await loc.count().catch(() => 0);
      if (n > 0 && (await loc.first().isVisible().catch(() => false))) {
        await loc.first().click({ timeout: 5000 });
        clicked = true;
        break;
      }
    }
    if (!clicked) fail('the Execution History tab is not shown on the cron detail page');
    await this.r.waitFor(
      async () => (await p.locator('a[href^="/jobs/"]').count()) > 0 || (await p.getByText('No executions').count()) > 0,
      { timeout: 15000, message: 'the Execution History tab content' },
    );
  }

  // The job names linked from the Execution History tab (a quick read; the spec polls).
  async historyJobNames() {
    const hrefs = await this.page
      .locator('a[href^="/jobs/"]')
      .evaluateAll((as) => as.map((a) => a.getAttribute('href') || ''));
    const names = [];
    for (const h of hrefs) {
      const seg = h.split('/').filter(Boolean).pop();
      if (seg && names.indexOf(seg) === -1) names.push(seg);
    }
    return names;
  }

  // Open one of the history executions (its job detail page).
  async openHistoryExecution(jobName) {
    const p = this.page;
    await p.locator(`a[href="/jobs/${this.ns}/${jobName}"]`).first().click({ timeout: 10000 });
    await this.r.waitFor(
      () => this.page.url().includes(`/jobs/${this.ns}/${jobName}`),
      { timeout: 30000, message: 'the execution job opened from the history' },
    );
  }

  // Open (but do not confirm) the delete confirmation for a cron job.
  async openDeleteDialog(name) {
    const p = this.page;
    await p.getByRole('button', { name: 'Delete', exact: true }).first().click({ timeout: 10000 });
    await p
      .getByText(`Are you sure you want to delete cron job "${name}"?`)
      .first()
      .waitFor({ state: 'visible', timeout: 10000 });
  }

  // The full text of the open delete dialog.
  async deleteDialogText() {
    const dlg = this.page.locator('[role=alertdialog], [role=dialog]').last();
    const t = (await dlg.innerText().catch(() => '')) || '';
    return t.replace(/\s+/g, ' ').trim();
  }

  // Confirm the open delete dialog; lands back on the list.
  async confirmDeleteDialog() {
    const p = this.page;
    await p
      .locator('[role=alertdialog], [role=dialog]')
      .last()
      .getByRole('button', { name: 'Delete', exact: true })
      .first()
      .click({ timeout: 10000 });
    await this.r.waitFor(
      () => /\/cronjobs\/?$/.test(this.page.url()),
      { timeout: 30000, message: 'the cron list after confirming the delete' },
    );
  }
}

module.exports = CronjobsPage;
