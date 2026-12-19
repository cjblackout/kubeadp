'use strict';

// Job create form page object. Operates the real form (custom Select for
// namespace + agent, description, name, timeout, source toggle) and returns the
// navigation result. The create itself is verified against the API/CR in the spec.

const { fail } = require('../lib/assert');
const { expandAllSections } = require('../lib/pagebase');

class JobCreatePage {
  constructor(runner, page) {
    this.r = runner;
    this.page = page;
  }

  async open(query = '') {
    await this.r.goto('/jobs/create' + query);
    await this.page.locator('h2', { hasText: 'New Job' }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // Custom Select (components/Select.tsx): a button[aria-haspopup=listbox] that
  // opens a div[role=listbox] of button[role=option] whose label text is the
  // option label (e.g. "ns/name").
  async pickOption(selectId, label) {
    const p = this.page;
    const btn = p.locator(`#${selectId}`);
    await btn.waitFor({ state: 'visible', timeout: 10000 });
    await btn.click();
    const option = p.locator('[role=listbox] [role=option]', { hasText: label }).first();
    await option.waitFor({ state: 'visible', timeout: 10000 });
    await option.click();
    // verify the control now displays the selected label
    const shown = (await btn.innerText()).trim();
    if (!shown.includes(label)) {
      fail(`Select #${selectId} does not show selected label "${label}"; shows "${shown}"`);
    }
  }

  async setSourceAgent() {
    await this.page.getByRole('button', { name: /^Agent$/ }).first().click();
  }

  async setSourceTemplate() {
    await this.page.getByRole('button', { name: /Agent Template/ }).first().click();
  }

  async fill({ name = '', description, agentLabel, namespaceLabel, timeout = '' }) {
    const p = this.page;
    if (namespaceLabel) await this.pickOption('namespace', namespaceLabel);
    if (name) {
      const nameInput = p.locator('#name');
      await nameInput.waitFor({ state: 'visible', timeout: 10000 });
      await nameInput.fill(name);
    }
    if (agentLabel) await this.pickOption('agent', agentLabel);
    if (description) {
      const d = p.locator('#description');
      await d.waitFor({ state: 'visible', timeout: 10000 });
      await d.fill(description);
    }
    if (timeout) {
      await expandAllSections(p);
      await p.locator('#timeout').waitFor({ state: 'visible', timeout: 10000 });
      await p.locator('#timeout').fill(timeout);
    }
  }

  submitEnabled() {
    const btn = this.page.getByRole('button', { name: /^Create Job$/ }).first();
    return btn.isEnabled({ timeout: 2000 }).catch(() => false);
  }

  // Fill a valid form and submit; resolves with the URL the app navigated to.
  async create({ name, description, agentLabel, namespaceLabel }) {
    const p = this.page;
    await this.fill({ name, description, agentLabel, namespaceLabel });
    const btn = p.getByRole('button', { name: /^Create Job$/ }).first();
    if (!(await this.submitEnabled())) {
      fail('Create Job submit is disabled after filling description + agent');
    }
    // success path navigates to /jobs/{ns}/{name}
    const navPromise = p
      .waitForURL(/\/jobs\/[^/]+\/[^/]+$/, { timeout: 20000 })
      .then(() => true)
      .catch(() => false);
    await btn.click();
    const navigated = await navPromise;
    const url = p.url();
    return { url, navigated };
  }
}

module.exports = { JobCreatePage };
