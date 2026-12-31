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

  // Model picker (ModelPicker.tsx): a Select #job-model listing the agent's
  // worker models plus a trailing 'Other'. The mock model id is not guaranteed
  // to be listed (it depends on the worker's model list), so when the option is
  // absent we fall back to 'Other' and type the model id into the free-text
  // input (aria-label 'Model name').
  async pickModel(modelId) {
    const p = this.page;
    const btn = p.locator('#job-model');
    await btn.waitFor({ state: 'visible', timeout: 15000 });
    // The model list loads from the worker; wait for the button to leave the
    // 'Loading models' / 'Select an agent first' placeholder state.
    await p.waitForFunction(
      (id) => {
        const b = document.querySelector('#job-model');
        if (!b) return false;
        const t = (b.textContent || '').trim();
        return t.length > 0 && !/^(Loading models|Select an agent first|Select a model)$/.test(t);
      },
      modelId,
      { timeout: 20000, polling: 250 },
    ).catch(() => {});
    await btn.click();
    const listed = p
      .locator('[role=listbox] [role=option]', { hasText: modelId })
      .first();
    if (await listed.isVisible().catch(() => false)) {
      await listed.click();
    } else {
      const other = p
        .locator('[role=listbox] [role=option]')
        .filter({ hasText: /Other/ })
        .first();
      await other.waitFor({ state: 'visible', timeout: 10000 });
      await other.click();
      const free = p.locator("input[aria-label='Model name']");
      await free.waitFor({ state: 'visible', timeout: 10000 });
      await free.fill(modelId);
      // commit the free-text value (Enter) so the form state updates
      await free.press('Enter');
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
    const btn = this.page.getByRole('button', { name: /^Create$/ }).first();
    return btn.isEnabled({ timeout: 2000 }).catch(() => false);
  }

  // Fill a valid form and submit; resolves with the URL the app navigated to.
  async create({ name, description, agentLabel, namespaceLabel }) {
    const p = this.page;
    await this.fill({ name, description, agentLabel, namespaceLabel });
    const btn = p.getByRole('button', { name: /^Create$/ }).first();
    if (!(await this.submitEnabled())) {
      fail('Create submit is disabled after filling description + agent');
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

  // --- Newest-console creation --------------------------------------------
  //
  // The newest form has no name field (the server generates the name) and
  // sends a flat POST body; the created job's name is taken from the
  // navigation URL the app performs after a successful create.

  // Set a value on a React-controlled input/textarea (a plain fill() does not
  // fire React's onChange; the stub's plain-DOM form also listens to the
  // dispatched events, so the same call works for both).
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
  // Returns the option text that was picked, or null when the listbox has no
  // options at all.
  async _pickOptionContaining(selectId, needle) {
    const btn = this.page.locator(`#${selectId}`);
    await btn.click({ timeout: 5000 });
    await this.page.waitForTimeout(400);
    const texts = await this.page.evaluate(() => {
      const listbox = document.querySelector('[role=listbox]');
      if (!listbox) return null;
      return Array.from(listbox.querySelectorAll('[role=option]')).map((o) => o.textContent.trim());
    });
    if (!texts || texts.length === 0) return null;
    const pick = texts.find((o) => o === needle) || texts.find((o) => o.includes(needle)) || texts[0];
    await this.page.evaluate((label) => {
      const listbox = document.querySelector('[role=listbox]');
      const opt = Array.from(listbox.querySelectorAll('[role=option]')).find((o) => o.textContent.trim() === label);
      if (opt) opt.click();
    }, pick);
    await this.page.waitForTimeout(300);
    return pick;
  }

  // Create a job with every kind of setting and return what the form
  // actually sent, so the spec can compare it with the object the create
  // produced. Fields that do not exist on the form under test are skipped
  // (the stub SPA is an older form than the newest console).
  async createFull({ ns, description, displayName, agentName, projectLabel, modelLabel, effortLabel = 'High', timeoutValue = '1' }) {
    const p = this.page;
    await this.open();

    // Prompt (id=description on both forms)
    await p.locator('#description').waitFor({ state: 'visible', timeout: 10000 });
    await this._setReactValue('#description', description);

    const setIf = async (sel, value) => {
      if (await p.locator(sel).count()) await this._setReactValue(sel, value);
    };
    await setIf('#displayName', displayName || '');

    // Namespace select exists only on the stub form
    if (await p.locator('#namespace').count()) {
      const nsOpt = await this._pickOptionContaining('namespace', ns);
      if (!nsOpt) fail('create form: the namespace select has no options');
    }

    // Agent (required on both forms)
    const agentOption = await this._pickOptionContaining('agent', agentName);
    if (!agentOption) fail(`create form: agent ${agentName} is not offered`);

    // Project (newest console; options are the agent's projects by display name)
    let projectOption = null;
    if (await p.locator('#project').count()) {
      projectOption = await this._pickOptionContaining('project', projectLabel || '');
      if (!projectOption) fail('create form: the project select has no options');
    }

    // Branch: keep the displayed default and record it
    let branchLabel = null;
    if (await p.locator('#job-gitRef').count()) {
      branchLabel = (await p.locator('#job-gitRef').innerText()).trim();
    }

    // Model
    let modelOption = null;
    if (await p.locator('#job-model').count()) {
      modelOption = await this._pickOptionContaining('job-model', modelLabel || '');
      if (!modelOption) fail('create form: the model select has no options');
    }

    // Effort
    let effort = null;
    if (await p.locator('#job-effort').count()) {
      effort = await this._pickOptionContaining('job-effort', effortLabel);
    }

    // Timeout: newest console = number + unit select, stub = plain input
    if (await p.locator('#job-timeout').count()) {
      await this._setReactValue('#job-timeout', timeoutValue);
    } else if (await p.locator('#timeout').count()) {
      await this._setReactValue('#timeout', `${timeoutValue}h`);
    }

    // Independent view of what the form sends: intercept the create POST
    const captured = { postBody: null, response: null };
    const routePattern = `**/api/v1/namespaces/${ns}/jobs`;
    await p.route(routePattern, async (route) => {
      if (route.request().method() === 'POST') {
        try {
          captured.postBody = route.request().postDataJSON();
        } catch {
          captured.postBody = null;
        }
        const resp = await route.fetch();
        const text = await resp.text();
        try {
          captured.response = JSON.parse(text);
        } catch {
          captured.response = null;
        }
        await route.fulfill({ response: resp, body: text });
      } else {
        await route.continue();
      }
    });

    const btn = p.getByRole('button', { name: /^Create$/ }).first();
    const enabled = await this.r.waitFor(
      async () => (await btn.isEnabled().catch(() => false)),
      { timeout: 8000, message: 'Create button enabled after filling the form' },
    ).catch(() => false);
    if (!enabled) {
      fail('submit is disabled after filling prompt, agent and settings');
    }
    const nav = p
      .waitForURL(/\/jobs\/[^/]+\/[^/]+$/, { timeout: 20000 })
      .then(() => true)
      .catch(() => false);
    await btn.click();
    const navigated = await nav;
    const url = p.url();
    const segs = new URL(url, 'http://localhost').pathname.split('/').filter(Boolean);
    const name = segs.length >= 2 ? segs[segs.length - 1] : null;
    await p.unroute(routePattern).catch(() => {});
    return {
      url,
      name,
      navigated,
      postBody: captured.postBody,
      response: captured.response,
      agentOption,
      projectOption,
      modelOption,
      effortLabel: effort,
      branchLabel,
      displayName,
    };
  }
}

module.exports = { JobCreatePage };
