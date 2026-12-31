'use strict';

// Sessions page object: the global Sessions list, the create form, and the
// delete confirmation. Reads only what is shown; the comparison against the
// REST list happens in the spec. The agent-page session drawer is read by
// agentDetail.page.js instead.

const { fail } = require('../lib/assert');

class SessionsPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  // ---- list ----

  async openList() {
    await this.r.goto('/sessions');
    await this.page.locator('h2', { hasText: 'Sessions' }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // All displayed sessions: [{name, state, agent, rowText}]. The row's name
  // link targets /agents/{ns}/{agent}?session=<name>, so the name is read from
  // the query parameter. Returns [] when the empty state is shown.
  async listRows() {
    const p = this.page;
    await this.r.waitFor(async () => {
      if (!(await p.locator('h2', { hasText: 'Sessions' }).first().isVisible().catch(() => false))) return false;
      if ((await p.locator('tbody tr').count()) > 0) return true;
      return p.getByText('No Sessions Found').first().isVisible().catch(() => false);
    }, { timeout: 20000, message: 'the sessions list to render' });
    const count = await p.locator('tbody tr').count();
    if (count === 0) return [];
    const out = [];
    for (const tr of await p.locator('tbody tr').all()) {
      const href = await tr.locator('a[href*="?session="]').first().getAttribute('href').catch(() => null);
      if (!href) continue;
      const q = new URL('http://x' + href).searchParams.get('session');
      const name = q ? decodeURIComponent(q) : null;
      const nm = href.match(/\/agents\/([^/]+)\//);
      const ns = nm ? decodeURIComponent(nm[1]) : null;
      // The state cell is the one cell whose whole text is a phase word; the
      // column layout differs between consoles (a Namespace column in the
      // global list), so do not rely on a position.
      const cells = await tr.locator('td').allInnerTexts().catch(() => []);
      const state = cells.map((t) => t.trim()).find((t) => /^(Running|Stopped|Pending|Failed)$/.test(t)) || null;
      // The Agent column link comes after the row's name link.
      const agent = (await tr.locator('a[href^="/agents/"]').last().innerText().catch(() => '')) || null;
      const rowText = ((await tr.innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
      out.push({ name, state, agent, ns, rowText });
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

  // Create a session through the form and land on the owning agent's page.
  async createSession({ name, displayName, agent, project, model }) {
    const p = this.page;
    await this.r.goto('/sessions/create');
    await p.locator('#session-name').waitFor({ state: 'visible', timeout: 15000 });
    await this._setReactValue('#session-name', name);
    if (await p.locator('#session-display-name').count()) {
      await this._setReactValue('#session-display-name', displayName);
    }

    const agentOption = await this._pickOptionContaining('session-agent', agent);
    if (!agentOption) fail(`session create form: agent ${agent} is not offered`);
    const projectOption = await this._pickOptionContaining('project', project);
    if (!projectOption) fail(`session create form: project ${project} is not offered`);
    const modelOption = await this._pickOptionContaining('session-model', model);
    if (!modelOption) fail(`session create form: model ${model} is not offered`);

    await p.getByRole('button', { name: 'Create', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(
      () => this.page.url().includes(`/agents/${this.ns}/${agent}`) && this.page.url().includes('session=' + encodeURIComponent(name)),
      { timeout: 30000, message: 'the agent page after creating the session' },
    );
  }

  // ---- delete ----

  // Open the delete confirmation of one row from the list and confirm it;
  // stays on the list.
  async deleteSession(name) {
    const p = this.page;
    await p.locator(`button[title="Delete ${name}"], button[aria-label="Delete ${name}"]`).first().click({ timeout: 10000 });
    await p.getByText('folder of the session is deleted').first().waitFor({ state: 'visible', timeout: 10000 });
    await p.locator('dialog, [role=dialog]').getByRole('button', { name: 'Delete', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(async () => {
      const gone = await p.locator(`button[title="Delete ${name}"], button[aria-label="Delete ${name}"]`).count();
      return gone === 0;
    }, { timeout: 30000, message: 'the session row to disappear after the delete' });
  }

  // ---- create (newest console: display name only, no explicit name) ----

  // Ensure a checkbox is checked (id selector). No-op when it is already on.
  async ensureChecked(selector) {
    const p = this.page;
    const checked = await p.locator(selector).isChecked().catch(() => false);
    if (!checked) {
      await p.locator(selector).click({ timeout: 5000 });
    }
  }

  // Create a session from its display name (the newest console's create form
  // has NO name field — the server derives the object name from the display
  // name and agent). Returns { name, project, model } — the derived name read
  // from the post-create URL and the options the form actually picked.
  async createByDisplay({ displayName, agent, project, model }) {
    const p = this.page;
    await this.r.goto('/sessions/create');
    await p.locator('#session-display-name').waitFor({ state: 'visible', timeout: 15000 });
    await this._setReactValue('#session-display-name', displayName);

    const agentOption = await this._pickOptionContaining('session-agent', agent);
    if (!agentOption) fail(`session create form: agent ${agent} is not offered`);
    const projectOption = await this._pickOptionContaining('project', project);
    if (!projectOption) fail(`session create form: project ${project} is not offered`);
    const modelOption = await this._pickOptionContaining('session-model', model);
    if (!modelOption) fail(`session create form: model ${model} is not offered`);
    await this.ensureChecked('#session-accept-terms');

    await p.getByRole('button', { name: 'Create', exact: true }).first().click({ timeout: 10000 });
    await this.r.waitFor(
      () => this.page.url().includes(`/agents/${this.ns}/${agent}`) && this.page.url().includes('session='),
      { timeout: 30000, message: 'the agent page after creating the session' },
    );
    const q = new URL('http://x' + this.page.url()).searchParams.get('session');
    return { name: q ? decodeURIComponent(q) : null, project: projectOption, model: modelOption };
  }

  // Set a Select on the open dialog, handling both the custom listbox and a
  // native <select>.
  async _setSelect(id, optionText) {
    const p = this.page;
    const tag = await p.locator('#' + id).evaluate((el) => el.tagName).catch(() => '');
    if (tag === 'SELECT') {
      await p.locator('#' + id).selectOption({ label: optionText }).catch(async () => {
        await p.locator('#' + id).selectOption(optionText).catch(() => {});
      });
    } else {
      await p.locator('#' + id).click({ timeout: 5000 });
      await p.waitForTimeout(300);
      await p.locator('[role=listbox]').getByRole('option', { name: optionText, exact: true }).first().click({ timeout: 5000 });
    }
    await p.waitForTimeout(300);
  }

  // ---- cockpit (the agent-page session drawer) ----

  // Open the cockpit of a session (the agent page with the session expanded).
  async openCockpit(agent, name) {
    const p = this.page;
    await this.r.goto(`/agents/${this.ns}/${agent}?session=${encodeURIComponent(name)}`);
    await p.locator('#session-body-' + name).waitFor({ state: 'visible', timeout: 20000 });
  }

  // The row's phase chip text (Running/Stopped/Pending/Failed).
  async sessionChip(name) {
    const p = this.page;
    const chip = p.locator(`[aria-controls="session-body-${name}"]`).locator('span').first();
    return ((await chip.innerText().catch(() => '')) || '').trim();
  }

  // The open body's tab labels, in order.
  async bodyTabs(name) {
    const p = this.page;
    return p.locator('#session-body-' + name + ' button').allInnerTexts()
      .then((t) => t.map((x) => x.trim()).filter(Boolean));
  }

  // Click a tab of the open session body by visible name.
  async clickTab(name, tab) {
    const p = this.page;
    await p.locator('#session-body-' + name).getByRole('button', { name: tab, exact: true }).first().click({ timeout: 5000 });
    await p.waitForTimeout(500);
  }

  // ---- terminal ----

  // Is the terminal showing the "Read-only" badge (this client is not the writer)?
  async terminalReadOnly(name) {
    const p = this.page;
    return p.locator('#session-body-' + name).getByText('Read-only', { exact: true }).first().isVisible().catch(() => false);
  }

  // The write-access control (take over / acquire when not the writer; the exact
  // title varies with who currently holds it, so match it loosely).
  async transferWriteAccess(name) {
    const p = this.page;
    await p.locator('#session-body-' + name)
      .locator('button[title*="write access" i], button[aria-label*="write access" i], button:has-text("Write Access")')
      .first().click({ timeout: 5000 });
    await p.waitForTimeout(600);
  }

  // Release write access (this client is the writer).
  async releaseWriteAccess(name) {
    const p = this.page;
    await p.locator('#session-body-' + name)
      .locator('button[title="Release write access"], button:has-text("Release write access")')
      .first().click({ timeout: 5000 });
    await p.waitForTimeout(500);
  }

  // ---- lifecycle (Stop / Start / Restart, with their confirm dialogs) ----

  async stopSession(name) {
    const p = this.page;
    await p.locator(`button[aria-label="Stop session ${name}"], button[title="Stop session ${name}"]`).first().click({ timeout: 5000 });
    await p.locator('dialog, [role=dialog]').last().getByRole('button', { name: 'Stop', exact: true }).first().click({ timeout: 5000 });
  }

  async startSession(name) {
    const p = this.page;
    await p.locator(`button[aria-label="Start session ${name}"], button[title="Start session ${name}"]`).first().click({ timeout: 5000 });
  }

  async restartSession(name) {
    const p = this.page;
    await p.locator(`button[aria-label="Restart session ${name}"], button[title="Restart session ${name}"]`).first().click({ timeout: 5000 });
    await p.locator('dialog, [role=dialog]').last().getByRole('button', { name: 'Restart', exact: true }).first().click({ timeout: 5000 });
  }

  // ---- share link ----

  async openShareDialog(name) {
    const p = this.page;
    await p.locator(`button[aria-label="Share Link ${name}"], button[title="Share Link ${name}"]`).first().click({ timeout: 5000 });
    await p.locator('dialog').last().waitFor({ state: 'visible', timeout: 8000 });
  }

  shareDialog() {
    return this.page.locator('dialog').last();
  }

  async shareDialogText() {
    return ((await this.shareDialog().innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
  }

  async clickCreateLink() {
    await this.shareDialog().getByRole('button', { name: 'Create Link', exact: true }).first().click({ timeout: 5000 });
  }

  async clickSaveSettings() {
    await this.shareDialog().getByRole('button', { name: 'Save Settings', exact: true }).first().click({ timeout: 5000 });
  }

  async clickDeleteLink() {
    await this.shareDialog().getByRole('button', { name: 'Delete Link', exact: true }).first().click({ timeout: 5000 });
    await this.shareDialog().getByRole('button', { name: 'Delete Link', exact: true }).last().click({ timeout: 5000 });
  }

  // The share URL field's value (empty when the link is not enabled).
  async shareUrlValue() {
    return (await this.page.locator('#session-share-url input, #session-share-url').first().inputValue().catch(() => '')) || '';
  }

  // Set the share mode (View / View and Input) on the open dialog. Choosing
  // "View and Input" from a read-only link opens an "Allow Input" confirm that
  // the caller must then accept.
  async setShareMode(mode) {
    await this._setSelect('session-share-mode', mode);
  }

  // Accept the "Allow Input" confirm that appears when switching a read-only
  // share link to writable. No-op when the confirm is not present.
  async confirmAllowInput() {
    const p = this.page;
    const btn = p.locator('dialog, [role=dialog]').last().getByRole('button', { name: 'Allow Input', exact: true });
    if ((await btn.count()) > 0) {
      await btn.first().click({ timeout: 5000 });
      await p.waitForTimeout(300);
    }
  }

  // Set the share expiry on the open dialog.
  async setShareExpiry(expiry) {
    await this._setSelect('session-share-expiry', expiry);
  }

  // ---- edit (the only form-editable field is the display name) ----

  async openEdit(name) {
    const p = this.page;
    await this.r.goto(`/sessions/${this.ns}/${name}/edit`);
    await p.locator('#session-display-name').waitFor({ state: 'visible', timeout: 15000 });
  }

  async editDisplayName(name, newDisplay) {
    const p = this.page;
    await this.openEdit(name);
    await this._setReactValue('#session-display-name', newDisplay);
    await p.getByRole('button', { name: /Save/ }).first().click({ timeout: 10000 });
    // Lands back on the cockpit (agent page) after saving.
    await this.r.waitFor(
      () => !this.page.url().includes('/edit'),
      { timeout: 30000, message: 'the edit form to save and leave the edit route' },
    );
  }

  // ---- config / log / files reads (compared against the CR / server) ----

  // The Configuration Fingerprint shown in the Config tab (configHash or 'Pending restart').
  async configFingerprint(name) {
    const p = this.page;
    const fp = p.locator('#session-body-' + name).getByText('Configuration Fingerprint').first();
    if ((await fp.count()) === 0) return null;
    return ((await fp.locator('..').innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
  }

  // The Log tab's text (the ring log, manual refresh).
  async logTabText(name) {
    const p = this.page;
    return ((await p.locator('#session-body-' + name).innerText().catch(() => '')) || '').trim();
  }

  // Delete the session from the cockpit (the agent-page drawer) through its own
  // confirm dialog, then wait for the row to disappear.
  async deleteFromCockpit(name) {
    const p = this.page;
    await p.locator(`button[aria-label="Delete session ${name}"], button[title="Delete session ${name}"]`).first().click({ timeout: 5000 });
    const dlg = p.locator('dialog, [role=dialog]').last();
    await dlg.waitFor({ state: 'visible', timeout: 8000 });
    await dlg.getByRole('button', { name: 'Delete', exact: true }).first().click({ timeout: 5000 });
    await this.r.waitFor(
      async () => (await p.locator(`button[aria-label="Delete session ${name}"], button[title="Delete session ${name}"]`).count()) === 0,
      { timeout: 30000, message: 'the session to disappear after the cockpit delete' },
    );
  }

  // Type into the session terminal (reaches the PTY only when this client holds
  // write access); xterm captures keystrokes through a helper textarea.
  async typeInTerminal(name, text) {
    const p = this.page;
    const ta = p.locator('#session-body-' + name + ' textarea').first();
    if ((await ta.count()) > 0) {
      await ta.click({ timeout: 5000 }).catch(() => {});
    } else {
      await p.locator('#session-body-' + name).click({ position: { x: 24, y: 120 }, timeout: 5000 }).catch(() => {});
    }
    await p.keyboard.type(text);
  }

  // Is a specific button currently shown in the open session body?
  async bodyHasButton(name, label) {
    const p = this.page;
    return (await p.locator('#session-body-' + name).getByRole('button', { name: label, exact: true }).count()) > 0;
  }
}

module.exports = SessionsPage;
