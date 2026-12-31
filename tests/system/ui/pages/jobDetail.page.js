'use strict';

// Job detail page object. Reads every value the detail page shows using stable
// anchors only (ids, data-testids, nav[aria-label=Tabs], dt+dd adjacent
// siblings, exact text). No positional scraping.

const { fail } = require('../lib/assert');
const { clickTabAndWait } = require('../lib/pagebase');

class JobDetailPage {
  constructor(runner, page, ns, name) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
    this.name = name;
  }

  async open(tab = 'overview') {
    await this.r.goto(`/jobs/${this.ns}/${this.name}#tab=${tab}`);
    await this.page.locator('h2', { hasText: this.name }).first().waitFor({ state: 'visible', timeout: 20000 });
  }

  async reload() {
    await this.page.reload({ waitUntil: 'domcontentloaded' });
    await this.page.locator('h2', { hasText: this.name }).first().waitFor({ state: 'visible', timeout: 20000 });
  }

  expectNotFound() {
    return this.page
      .locator(`text=The job "${this.name}" in namespace "${this.ns}" does not exist.`)
      .first()
      .waitFor({ state: 'visible', timeout: 15000 });
  }

  // ---------- header ----------
  async expectHeader(phase) {
    const p = this.page;
    const h2 = p.locator('h2', { hasText: this.name }).first();
    await h2.waitFor({ state: 'visible', timeout: 15000 });
    // StatusBadge is the <span> immediately following the h2 in the same row
    const badge = p.locator('h2', { hasText: this.name }).locator('xpath=following-sibling::span[1]');
    const badgeText = (await badge.count()) ? (await badge.innerText()).trim() : null;
    if (badgeText !== phase) {
      const rowText = (await h2.locator('xpath=..').innerText().catch(() => '')) || '';
      fail(`detail header: phase badge shows ${JSON.stringify(badgeText)}, expected ${JSON.stringify(phase)}; row="${rowText.slice(0, 200)}"`);
    }
    // namespace is the labelled chip under the name (exact match)
    const nsP = p.locator('[data-testid="fact-namespace"] > span:last-child, p.font-mono').filter({ hasText: this.ns });
    const exact = await nsP
      .filter({ has: p.locator(':scope') })
      .evaluateAll((els) => els.map((e) => e.textContent.trim()))
      .catch(() => []);
    if (!exact.includes(this.ns)) {
      fail(`detail header: namespace ${this.ns} not shown; texts=${JSON.stringify(exact)}`);
    }
  }

  // ---------- tabs ----------
  tabButton(label) {
    return this.page.locator('nav[aria-label="Tabs"] button', { hasText: label }).first();
  }

  async switchTab(label) {
    const btn = this.tabButton(label);
    await btn.waitFor({ state: 'visible', timeout: 15000 });
    await clickTabAndWait(this.page, btn);
  }

  async expectTabAbsent(label) {
    const n = await this.tabButton(label).count();
    if (n) fail(`detail tabs: tab "${label}" is visible but should be absent`);
  }

  // ---------- overview ----------
  // A dt/dd pair rendered as adjacent siblings: dd = the value for label.
  async ddText(label) {
    const dd = this.page.locator(`dt:text-is("${label}") + dd`);
    if (!(await dd.count())) return null;
    return (await dd.first().innerText()).trim();
  }

  async overviewGrid() {
    const out = {};
    for (const label of ['Duration', 'Start Time', 'Completion', 'Timeout', 'Pod']) {
      out[label] = await this.ddText(label);
    }
    return out;
  }

  async descriptionBlock() {
    const pre = this.page.locator('dt:text-is("Description") + dd pre');
    return (await pre.count()) ? (await pre.first().innerText()).trim() : null;
  }

  async expectAgentLink(agentName) {
    const link = this.page.locator('a[href*="/agents/"]').first();
    if (!(await link.count())) fail('overview: Agent section link missing');
    const href = await link.getAttribute('href');
    if (!href.endsWith(`/agents/${this.ns}/${agentName}`)) {
      fail(`overview: Agent link href ${href} does not point to /agents/${this.ns}/${agentName}`);
    }
    const text = (await link.innerText()).trim();
    if (!text.includes(agentName)) fail(`overview: Agent link text ${text} does not show ${agentName}`);
  }

  // ---------- worker panel ----------
  workerRow(label) {
    return this.page
      .locator('[data-testid="job-worker-panel"] div.flex.justify-between', {
        has: this.page.locator(`dt:text-is("${label}")`),
      })
      .locator('dd')
      .first();
  }

  async workerPanel() {
    const panel = this.page.locator('[data-testid="job-worker-panel"]');
    if (!(await panel.count())) return null;
    const rows = {};
    for (const label of ['Job ID', 'Status', 'Engine', 'Model', 'Started', 'Finished', 'Branch', 'Commit', 'Tokens', 'Cost']) {
      rows[label] = (await this.workerRow(label).count()) ? (await this.workerRow(label).innerText()).trim() : null;
    }
    const commitsP = panel.locator('p', { hasText: /^Commits:/ }).first();
    rows['Commits'] = (await commitsP.count()) ? (await commitsP.innerText()).trim() : null;
    const resultPre = panel.locator('pre').first();
    rows['Result'] = (await resultPre.count()) ? (await resultPre.innerText()) : null;
    rows['LostBanner'] = (await panel.locator('[data-testid="worker-job-lost-banner"]').count())
      ? (await panel.locator('[data-testid="worker-job-lost-banner"]').innerText()).trim()
      : null;
    return rows;
  }

  // ---------- actions panel ----------
  async actionsPanel() {
    const panel = this.page.locator('[data-testid="job-actions-panel"]');
    if (!(await panel.count())) return null;
    const rows = await panel.locator('dd > div').allInnerTexts();
    return rows.map((r) => r.replace(/\s+/g, ' ').trim());
  }

  // ---------- conditions ----------
  async conditions() {
    const section = this.page.locator('[data-testid="conditions-section"]');
    if ((await section.count()) === 0) return [];
    const toggle = section.locator('button[aria-expanded]').first();
    if ((await toggle.getAttribute('aria-expanded')) === 'false') {
      await toggle.click();
    }
    const blocks = section.locator('.divide-y > div');
    const n = await blocks.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const row = blocks.nth(i);
      const rowToggle = row.locator('button[aria-expanded]').first();
      if ((await rowToggle.count()) > 0 && (await rowToggle.getAttribute('aria-expanded')) === 'false') {
        await rowToggle.click();
      }
      out.push(((await row.innerText()) || '').replace(/\s+/g, ' ').trim());
    }
    return out;
  }

  // ---------- diff tab ----------
  // The diff pane is the <pre> in the dark container under
  // "Worktree Changes (Diff)"; each line is its own <div>.
  async _waitDiffRendered() {
    await this.r.waitFor(async () => {
      const p = this.page;
      if (await p.locator('div.always-dark pre').count()) return true;
      if (await p.locator('text=/^No changes detected/').count()) return true;
      if (await p.locator('text=/^Error loading diff/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'diff pane to render' });
  }

  async diffPane() {
    await this.switchTab('Diff');
    await this.page.locator('h4', { hasText: 'Worktree Changes (Diff)' }).first().waitFor({ state: 'visible', timeout: 15000 });
    await this._waitDiffRendered();
    const inner = this.page.locator('div.always-dark pre').first();
    const lines = await inner.locator('div').evaluateAll((els) => els.map((e) => e.textContent.replace(/\u00a0/g, ' ')));
    return { lines, text: lines.join('\n') };
  }

  async diffStatOnly() {
    await this.switchTab('Diff');
    await this.page.locator('h4', { hasText: 'Worktree Changes (Diff)' }).first().waitFor({ state: 'visible', timeout: 15000 });
    const label = this.page.locator('label', { hasText: 'Summary only' }).first();
    const checkbox = label.locator('input[type=checkbox]');
    if (!(await checkbox.isChecked())) {
      await label.click({ timeout: 15000 });
    }
    await this.r.waitFor(() => checkbox.isChecked(), { timeout: 10000, message: 'Stat summary only checkbox to be checked' });
    await this._waitDiffRendered();
    const inner = this.page.locator('div.always-dark pre').first();
    const lines = await inner.locator('div').evaluateAll((els) => els.map((e) => e.textContent.replace(/\u00a0/g, ' ')));
    return { lines, text: lines.join('\n') };
  }

  // ---------- files tab ----------
  async fileEntries() {
    await this.switchTab('Files');
    const p = this.page;
    await p.locator('h4', { hasText: 'Files' }).first().waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      if (await p.locator('ul li button[title]').count()) return true;
      if (await p.locator('text=/^No files found/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'files list to render' });
    const items = p.locator('ul li button[title]');
    const n = await items.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const b = items.nth(i);
      out.push({ label: (await b.innerText()).trim(), path: await b.getAttribute('title') });
    }
    return out;
  }

  async openFile(path) {
    const p = this.page;
    // Reset to worktree root if currently inside a subdirectory.
    while (await p.locator('button[aria-label="Up one directory"]').count()) {
      await p.locator('button[aria-label="Up one directory"]').first().click({ timeout: 10000 });
    }
    const parts = path.split('/').filter(Boolean);
    for (let i = 1; i < parts.length; i++) {
      const dirPath = parts.slice(0, i).join('/');
      const dirBtn = p.locator(`ul li button[title="${dirPath}"]`).first();
      if (await dirBtn.count()) {
        await dirBtn.click({ timeout: 10000 });
      }
    }
    const btn = p.locator(`ul li button[title="${path}"]`).first();
    await btn.click({ timeout: 15000 });
    const pre = p.locator('div.always-dark pre').first();
    await this.r.waitFor(async () => {
      if (await pre.count()) return true;
      if (await p.locator('text=/^\\(empty file\\)/').count()) return true;
      return false;
    }, { timeout: 15000, message: `file content pane for ${path}` }).catch(() => {});
    if (!(await pre.count())) {
      if (await p.locator('text=/^\\(empty file\\)/').count()) return '(empty file)';
      fail(`files tab: content pane missing after selecting ${path}`);
    }
    return (await pre.innerText()).replace(/\u00a0/g, ' ');
  }

  // ---------- todo tab ----------
  async todos() {
    await this.switchTab('To-Do List');
    const p = this.page;
    await p.locator('h4', { hasText: 'Agent Job Checklist' }).first().waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      if (await p.locator('ul li').count()) return true;
      if (await p.locator('text=/^No items reported/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'todo list to render' });
    const items = p.locator('ul li');
    const n = await items.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const spans = await items.nth(i).locator('span').allInnerTexts();
      out.push({ status: (spans[0] || '').trim(), content: (spans[1] || '').trim() });
    }
    return out;
  }

  // ---------- logs tab ----------
  // The log container is the always-dark box whose header shows "Logs";
  // lines are flex rows with a number span + a content span; the footer shows
  // "{n} lines".
  async logsState() {
    await this.switchTab('Logs');
    const p = this.page;
    const container = p
      .locator('div.always-dark')
      .filter({ has: p.locator('span:text-is("Logs")') })
      .first();
    await container.waitFor({ state: 'visible', timeout: 15000 });
    // wait until the stream reports lines or the empty placeholder shows
    await this.r.waitFor(async () => {
      if (await container.locator('div.font-mono div').count()) return true;
      if (await container.locator('text=/^(Waiting for logs|Pod not yet created)/').count()) return true;
      const f = await container.locator('span', { hasText: /^\d+ lines$/ }).count();
      return !!f;
    }, { timeout: 30000, message: 'logs tab to report state' }).catch(() => {});

    const status = await container
      .locator('span.font-mono')
      .first()
      .innerText()
      .then((t) => t.trim())
      .catch(() => '');
    const rows = container.locator('div.font-mono div');
    const n = await rows.count();
    const lines = [];
    for (let i = 0; i < n; i++) {
      const spans = await rows.nth(i).locator('span').allInnerTexts();
      if (spans.length >= 2) lines.push(spans[spans.length - 1]);
    }
    const footerEl = container.locator('span', { hasText: /^\d+ lines$/ }).first();
    const footer = (await footerEl.count()) ? (await footerEl.innerText()).trim() : null;
    return { status, lines, footer };
  }

  // ---------- raw drawer ----------
  async yamlText() {
    const p = this.page;
    const dialog = p.getByRole('dialog', { name: 'Raw' }).first();
    if (!(await dialog.isVisible().catch(() => false))) {
      await p.getByRole('button', { name: 'Raw', exact: true }).first().click();
      await dialog.waitFor({ state: 'visible', timeout: 10000 });
    }
    const cm = dialog.locator('.cm-content').first();
    await cm.waitFor({ state: 'visible', timeout: 20000 });
    // CodeMirror renders the value asynchronously
    await this.r.waitFor(async () => {
      const t = (await cm.evaluate((el) => el.innerText).catch(() => '')) || '';
      return t.trim().length > 0;
    }, { timeout: 20000, message: 'CodeMirror YAML value to render' });
    return (await cm.evaluate((el) => el.innerText)).replace(/\u00a0/g, ' ');
  }

  // ---------- action bar ----------
  actionButton(label) {
    return this.page.getByRole('button', { name: label, exact: true }).first();
  }

  async submitPromptModal(action, text) {
    const titles = {
      retry: 'Retry with prompt',
      message: 'Send message to job',
      commit: 'Commit changes',
      discard: 'Delete untracked files',
    };
    const label = { retry: 'Retry', message: 'Message', commit: 'Commit', discard: 'Discard' }[action];
    await this.actionButton(label).click({ timeout: 10000 });
    const modal = this.page.locator('div.fixed.inset-0', { has: this.page.locator(`h3:text-is("${titles[action]}")`) }).first();
    await modal.waitFor({ state: 'visible', timeout: 10000 });
    await modal.locator('textarea').fill(text);
    await modal.locator('button', { hasText: 'Submit' }).click();
    await modal.waitFor({ state: 'hidden', timeout: 10000 }).catch(() => {});
    return titles[action];
  }

  async confirmKill() {
    await this.actionButton('Kill').click({ timeout: 10000 });
    const dialog = this.page.locator('div', { has: this.page.locator('h3:text-is("Kill Job")') }).last();
    await dialog.waitFor({ state: 'visible', timeout: 10000 });
    await dialog.locator('button', { hasText: /^Kill$/ }).click();
  }

  async exportArchive() {
    const btn = this.actionButton('Export the job worktree as an archive');
    await btn.waitFor({ state: 'visible', timeout: 10000 });
    const download = this.page.waitForEvent('download', { timeout: 30000 });
    await btn.click();
    const modalHeading = this.page.locator('h3:text-is("Commit changes to export")');
    if (await modalHeading.isVisible({ timeout: 2000 }).catch(() => false)) {
      const modal = this.page.locator('div', { has: modalHeading }).last();
      await modal.locator('input, textarea').first().fill('export uncommitted changes');
      await modal.locator('button[type="submit"], button:has-text("Submit"), button:has-text("Commit"), button:has-text("Export")').last().click();
    }
    const dl = await download;
    return { suggestedName: dl.suggestedFilename(), download: dl };
  }

  async confirmDelete() {
    const p = this.page;
    await p.getByRole('button', { name: /^Delete$/ }).first().click({ timeout: 10000 });
    const dialog = p.locator('div', { has: p.locator('h3:text-is("Delete Job")') }).last();
    await dialog.waitFor({ state: 'visible', timeout: 10000 });
    const delRes = p.waitForResponse((r) => r.request().method() === 'DELETE' && /\/jobs\//.test(r.url()), { timeout: 30000 });
    await dialog.locator('button', { hasText: /^Delete$/ }).click();
    await delRes;
    await p.waitForURL(/\/jobs(\?|$)/, { timeout: 30000 });
  }

  stopButton() {
    return this.page.getByRole('button', { name: /^Stop$/ }).first();
  }

  rerunLink() {
    return this.page.getByRole('link', { name: /rerun/i }).first();
  }

  // --- Newest-console detail page ------------------------------------------
  //
  // The newest console shows the display name in the h2 (when set), names the
  // checklist tab "To-Do List", and runs job actions from the "Actions" menu
  // into a <dialog> prompt (Send / Retry / Commit / Kill / Delete Files)
  // instead of the older fixed-inset modals.

  setDisplayName(text) {
    this.displayName = text;
  }

  async openV2(tab = 'overview') {
    await this.r.goto(`/jobs/${this.ns}/${this.name}`);
    const h2 = this.displayName
      ? this.page.locator('h2', { hasText: this.displayName }).first()
      : this.page.locator('h2', { hasText: this.name }).first();
    await h2.waitFor({ state: 'visible', timeout: 20000 });
    if (tab && tab !== 'overview') await this.switchTabV2(tab);
  }

  _tabLabel(tab) {
    const map = {
      overview: 'Overview',
      diff: 'Diff',
      files: 'Files',
      todo: 'To-Do List',
      transcript: 'Transcript',
      logs: 'Logs',
      access: 'Access',
    };
    return map[tab] || tab;
  }

  async switchTabV2(tab) {
    const label = this._tabLabel(tab);
    const btn = this.page
      .locator('nav[aria-label=Tabs] button', { hasText: label, exact: true })
      .first();
    await btn.click({ timeout: 10000 });
    await this.page.waitForTimeout(700);
  }

  // The phase badge next to the h2.
  async headerPhaseV2() {
    return this.page.evaluate(() => {
      const known = ['Pending', 'Queued', 'Running', 'Completed', 'Failed', 'Killed', 'Stopped', 'Paused'];
      const h = document.querySelector('main h2');
      const root = h ? h.parentElement : document.querySelector('main');
      if (!root) return null;
      for (const s of root.querySelectorAll('span')) {
        const t = s.innerText.trim();
        if (known.includes(t)) return t;
      }
      return null;
    });
  }

  // The labels of the current Actions menu (opens it first).
  async menuItemsV2() {
    await this.page.locator('main button[aria-label=Actions]').first().click({ timeout: 10000 });
    await this.page.waitForTimeout(400);
    return this.page.evaluate(() => {
      const m = document.querySelector('[role=menu]');
      return m ? Array.from(m.querySelectorAll('button')).map((b) => b.innerText.trim()) : null;
    });
  }

  // Pick an item from the Actions menu; returns the <dialog> prompt text or
  // null for items that act immediately (Review, Export).
  async openActionV2(label) {
    await this.page.locator('main button[aria-label=Actions]').first().click({ timeout: 10000 });
    await this.page.waitForTimeout(300);
    const item = this.page.locator('[role=menu] button', { hasText: label, exact: true }).first();
    await item.click({ timeout: 10000 });
    await this.page.waitForTimeout(600);
    const dlg = this.page.locator('dialog[open]').first();
    if ((await dlg.count()) === 0) return null;
    return dlg.innerText();
  }

  async actionDialogTextV2() {
    const dlg = this.page.locator('dialog[open]').first();
    if ((await dlg.count()) === 0) return null;
    return dlg.innerText();
  }

  // Type into the open dialog's prompt textarea (React-controlled).
  async actionPromptV2(text) {
    const ta = this.page.locator('dialog[open] #job-action-text').first();
    await ta.waitFor({ state: 'visible', timeout: 5000 });
    await this.page.evaluate((v) => {
      const el = document.querySelector('dialog[open] #job-action-text');
      const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
      setter.call(el, v);
      el.dispatchEvent(new Event('input', { bubbles: true }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
    }, text);
  }

  // Submit the open dialog with its labelled button (Send / Retry / Commit /
  // Kill / Delete Files).
  async actionSubmitV2(label) {
    const btn = this.page.locator('dialog[open] button', { hasText: label, exact: true }).first();
    await btn.click({ timeout: 10000 });
    await this.page
      .locator('dialog[open]')
      .first()
      .waitFor({ state: 'hidden', timeout: 10000 })
      .catch(() => {});
  }

  async actionCancelV2() {
    const btn = this.page.locator('dialog[open] button', { hasText: 'Cancel', exact: true }).first();
    await btn.click({ timeout: 5000 });
    await this.page
      .locator('dialog[open]')
      .first()
      .waitFor({ state: 'hidden', timeout: 5000 })
      .catch(() => {});
  }

  // The Stop icon acts immediately (no confirmation). Returns the toast text
  // if one shows, else null.
  async stopJobV2() {
    await this.page.locator('main button[aria-label=Stop]').first().click({ timeout: 10000 });
    return this.r.toastText(/stop/i, { timeout: 6000 }).catch(() => null);
  }

  // The header Delete icon opens the "Delete Job" confirmation dialog.
  async deleteDialogV2() {
    await this.page.locator('main button[aria-label=Delete]').first().click({ timeout: 10000 });
    await this.page.waitForTimeout(500);
    const dlg = this.page.locator('dialog[open]').first();
    if ((await dlg.count()) === 0) fail('no confirmation dialog after clicking Delete');
    return dlg.innerText();
  }

  // Confirm the open "Delete Job" dialog; the app navigates back to /jobs.
  async confirmDeleteV2() {
    const btn = this.page.locator('dialog[open] button', { hasText: 'Delete', exact: true }).first();
    const nav = this.page
      .waitForURL(/\/jobs(\?|$)/, { timeout: 20000 })
      .then(() => true)
      .catch(() => false);
    await btn.click({ timeout: 10000 });
    return nav;
  }

  // Export acts immediately: it downloads {name}.tar.gz. Returns the Download
  // (or null when no download started).
  async exportV2() {
    const dl = this.page.waitForEvent('download', { timeout: 15000 }).catch(() => null);
    await this.openActionV2('Export');
    return dl;
  }

  // The text of the Files tab section (entry names, project and root lines).
  async filesSectionTextV2() {
    await this.switchTabV2('files');
    await this.page.waitForTimeout(600);
    return this.page.evaluate(() => {
      const heads = Array.from(document.querySelectorAll('main h4, main h3'));
      const h = heads.find((x) => x.innerText.trim().startsWith('Files'));
      if (!h) return null;
      let s = h.closest('section') || h.parentElement;
      for (let i = 0; i < 4 && s.parentElement; i += 1) {
        if (s.innerText.includes('Select a file to view') || s.querySelectorAll('button').length > 2) break;
        s = s.parentElement;
      }
      return s.innerText;
    });
  }

  // Open a file by its listed name and return the rendered content.
  async openFileV2(entryName) {
    const btn = this.page.locator('main button', { hasText: entryName, exact: true }).first();
    await btn.click({ timeout: 10000 });
    await this.page.waitForTimeout(800);
    return this.page.evaluate(() => {
      const pres = Array.from(document.querySelectorAll('main pre'));
      if (pres.length === 0) return null;
      return pres[pres.length - 1].innerText;
    });
  }

  // The rendered diff text of the Diff tab (waits for the rendered, empty or
  // error state).
  async diffTextV2() {
    await this.switchTabV2('diff');
    await this.r.waitFor(async () => {
      const t = await this.page.evaluate(() => document.querySelector('main').innerText);
      if (t.includes('No changes in the worktree.') || t.includes('No changes detected') || t.includes('Error loading diff')) {
        return true;
      }
      return (await this.page.locator('main .always-dark pre').count()) > 0;
    }, { timeout: 20000, message: 'diff tab rendered' });
    return this.page.evaluate(() => {
      const pre = document.querySelector('main .always-dark pre');
      return pre ? pre.innerText : '';
    });
  }

  // The text of the Diff tab in "Summary only" mode.
  async diffStatTextV2() {
    const cb = this.page.locator('main label', { hasText: 'Summary only' }).first();
    if ((await cb.count()) > 0) {
      await cb.click({ timeout: 5000 }).catch(() => {});
      await this.page.waitForTimeout(800);
    }
    return this.page.evaluate(() => {
      const pre = document.querySelector('main .always-dark pre');
      return pre ? pre.innerText : document.querySelector('main').innerText.slice(0, 400);
    });
  }

  // The text of the Transcript tab.
  async transcriptTextV2() {
    await this.switchTabV2('transcript');
    await this.page.waitForTimeout(900);
    return this.page.evaluate(() => document.querySelector('main').innerText);
  }

  // The conditions section (data-testid on older consoles, a headed section
  // on the newest). Returns the section text or null.
  async conditionsSectionV2() {
    const byTestId = this.page.locator('[data-testid=conditions-section]').first();
    if ((await byTestId.count()) > 0) {
      const toggle = byTestId.locator('button').first();
      if ((await toggle.count()) > 0) {
        const expanded = await toggle.getAttribute('aria-expanded').catch(() => 'true');
        if (expanded !== 'true') await toggle.click().catch(() => {});
      }
      return byTestId.innerText();
    }
    return this.page.evaluate(() => {
      const heads = Array.from(document.querySelectorAll('main h3, main h4, main dt'));
      const h = heads.find((x) => x.innerText.trim() === 'Conditions');
      if (!h) return null;
      return h.parentElement ? h.parentElement.innerText : null;
    });
  }
}

module.exports = { JobDetailPage };
