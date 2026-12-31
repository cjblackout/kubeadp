'use strict';

// Jobs list page object. Reads every value the list shows: Name links, per-row
// phase badge, worker status chip, engine chip, namespace (all-ns view) and the
// empty state. Comparison against the REST list happens in the spec.

const { fail, includes } = require('../lib/assert');

class JobsPage {
  constructor(runner, page) {
    this.r = runner;
    this.page = page;
  }

  async open() {
    await this.r.goto('/jobs');
    await this.expectHeading();
  }

  async expectHeading() {
    await this.page.locator('h2', { hasText: 'Jobs' }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // The row containing the link to the job. ResourceTable renders a table row
  // on desktop and a <li> on the mobile viewport (max-width 639px), so the
  // locator matches both.
  row(ns, name) {
    return this.page
      .locator('main tbody tr, main ul li', { has: this.page.locator(`a[href="/jobs/${ns}/${name}"]`) })
      .first();
  }

  hasRow(ns, name) {
    return this.row(ns, name).isVisible({ timeout: 3000 }).catch(() => false);
  }

  async waitForRow(ns, name, timeout = 20000) {
    await this.r.waitFor(() => this.row(ns, name).isVisible(), { timeout, message: `row ${ns}/${name}` });
  }

  // All displayed jobs: [{ns, name}] from the row links.
  async listedJobs() {
    return this.page
      .locator('main a[href^="/jobs/"]')
      .evaluateAll((els) =>
        els
          .map((e) => {
            const m = (e.getAttribute('href') || '').match(/^\/jobs\/([^/]+)\/([^/?]+)/);
            return m ? { ns: m[1], name: m[2] } : null;
          })
          .filter(Boolean),
      );
  }

  // Wait until at least `min` rows are rendered.
  async waitForRows(min = 1, timeout = 20000) {
    await this.r.waitFor(async () => (await this.listedJobs()).length >= min, {
      timeout,
      message: `jobs list to render ${min} row(s)`,
    });
  }

  // Wait until the rendered row set stops changing (the list has settled after a
  // filter / sort / page change). Row identity (ns/name) is stable, so this
  // converges once the re-fetch has rendered.
  async waitForListSettle(timeout = 15000) {
    const t0 = Date.now();
    let prev = null;
    for (;;) {
      const cur = (await this.listedJobs()).map((r) => `${r.ns}/${r.name}`).join(',');
      if (cur === prev) return;
      prev = cur;
      if (Date.now() - t0 > timeout) return;
      await this.page.waitForTimeout(400);
    }
  }

  // Per-row cell texts (whitespace-trimmed). Used to read the status/worker/engine chips.
  // Desktop renders <td> cells; the mobile <li> renders inline spans, so fall
  // back to the row's span texts when there are no <td> elements.
  async rowCells(ns, name) {
    const row = this.row(ns, name);
    await row.waitFor({ state: 'visible', timeout: 10000 });
    let cells = await row.locator('td').allInnerTexts();
    if (!cells.length) {
      cells = await row.locator('span').allInnerTexts();
    }
    return cells.map((c) => c.replace(/\s+/g, ' ').trim()).filter(Boolean);
  }

  // The Name cell shows the job name as the link text.
  async expectNameInRow(ns, name) {
    const cells = await this.rowCells(ns, name);
    if (!cells.some((c) => c === name || c.startsWith(name + ' '))) {
      fail(`jobs list: row for ${ns}/${name} does not show the name in the Name cell; cells=${JSON.stringify(cells)}`);
    }
  }

  // The Status cell contains the exact phase text (StatusBadge renders {phase}).
  async expectPhaseInRow(ns, name, phase) {
    const cells = await this.rowCells(ns, name);
    const statusCell = cells.find((c) => c === phase || c.startsWith(phase + ' ') || c.includes(phase));
    if (!statusCell || !statusCell.includes(phase)) {
      fail(`jobs list: row for ${ns}/${name} does not show phase "${phase}"; cells=${JSON.stringify(cells)}`);
    }
  }

  // The Status cell also carries the worker.status chip (e.g. "done").
  async expectWorkerChipInRow(ns, name, workerStatus) {
    const cells = await this.rowCells(ns, name);
    const hit = cells.find((c) => c.toLowerCase().includes(workerStatus.toLowerCase()));
    if (!hit) {
      fail(`jobs list: row for ${ns}/${name} does not show worker status "${workerStatus}"; cells=${JSON.stringify(cells)}`);
    }
  }

  // The Worker / Diff cell carries the engine chip (font-mono).
  async expectEngineInRow(ns, name, engine) {
    const row = this.row(ns, name);
    const found = await row.locator('span.font-mono', { hasText: engine }).count();
    if (!found) {
      const cells = await this.rowCells(ns, name);
      fail(`jobs list: row for ${ns}/${name} does not show engine chip "${engine}"; cells=${JSON.stringify(cells)}`);
    }
  }

  // In the all-namespaces view the list has a Namespace column; the row for ns
  // must show that namespace.
  async expectNamespaceColumn(ns) {
    const headerCount = await this.page.locator('thead th', { hasText: 'Namespace' }).count();
    if (!headerCount) fail('jobs list: Namespace column missing in all-namespaces view');
    const cells = await this.rowCells(ns, ns === 'kubeadp-ui-test' ? this._anyJobInNs(ns) : ns);
    // The namespace appears as its own cell in an all-ns row.
    if (!cells.includes(ns)) {
      fail(`jobs list: all-ns row does not show namespace cell "${ns}"; cells=${JSON.stringify(cells)}`);
    }
  }

  // Helper: any listed job name in the namespace (for reading a row's cells).
  async _anyJobInNs(ns) {
    const jobs = await this.listedJobs();
    const hit = jobs.find((j) => j.ns === ns);
    if (!hit) fail(`jobs list: no job found in namespace ${ns}`);
    return hit.name;
  }

  async expectEmptyState() {
    await this.page.locator('text=/^No jobs found/i').first().waitFor({ state: 'visible', timeout: 10000 });
  }

  async expectNewJobLink() {
    const link = this.page.getByRole('link', { name: /new job/i }).first();
    await link.waitFor({ state: 'visible', timeout: 10000 });
    const href = await link.getAttribute('href');
    if (!/\/jobs\/create/.test(href || '')) fail(`New Job link href is not /jobs/create: ${href}`);
  }

  // --- Newest-console list checks -----------------------------------------
  //
  // The list renders as a table on desktop and as compact cards on phone, so
  // the row-level methods below anchor on the job link (present in both) and
  // read the row/card container that holds it.

  // The link to the job detail page; works for table rows and phone cards.
  nameLink(ns, name) {
    return this.page.locator(`a[href="/jobs/${ns}/${name}"]`);
  }

  async waitForLink(ns, name, timeout = 30000) {
    await this.r.waitFor(async () => (await this.nameLink(ns, name).count()) > 0, {
      timeout,
      message: `job ${ns}/${name} link in the list`,
    });
  }

  // The text of the container that holds the job link (the <tr> on desktop,
  // the card on phone). null when the job is not listed.
  async rowContainerText(ns, name) {
    return this.page.evaluate((href) => {
      const a = Array.from(document.querySelectorAll('main a')).find(
        (x) => x.getAttribute('href') === href,
      );
      if (!a) return null;
      const tr = a.closest('tr');
      if (tr) return tr.innerText;
      let c = a;
      for (let i = 0; i < 4 && c.parentElement; i += 1) {
        c = c.parentElement;
        if (c.innerText && c.innerText.split('\n').length > 2) break;
      }
      return c.innerText;
    }, `/jobs/${ns}/${name}`);
  }

  // The phase of the job is shown in its row (a table cell on desktop, inside
  // the card on phone).
  async expectPhaseVisible(ns, name, phase) {
    const text = await this.rowContainerText(ns, name);
    if (text === null) fail(`no row for ${ns}/${name} in the list`);
    includes(text, phase, `list row for ${ns}/${name} shows phase ${phase}`);
  }

  // The job is no longer listed (after delete).
  async expectLinkGone(ns, name, timeout = 15000) {
    await this.r.waitFor(async () => (await this.nameLink(ns, name).count()) === 0, {
      timeout,
      message: `job ${ns}/${name} removed from the list`,
    });
  }

  // --- Newest-console list operations (spec 41) -----------------------------
  //
  // The list is a table on desktop and cards on phone. These methods anchor on
  // the job link / row container so they work on both. Selection clicks the
  // row's <label> (the checkbox input is sr-only and pointer-intercepted).

  // The rendered state of a job: the State/Status column in the table, the
  // state word in the card. null when the job is not listed.
  async stateInRow(ns, name) {
    const link = this.page.locator(`a[href="/jobs/${ns}/${name}"]`).first();
    if ((await link.count()) === 0) return null;
    const tr = link.locator('xpath=ancestor::tr[1]');
    if ((await tr.count()) > 0) {
      const ths = (await this.page.locator('thead th').allInnerTexts()).map((t) =>
        t.replace(/\s+/g, ' ').trim(),
      );
      const idx = ths.findIndex((t) => /State|Status/.test(t));
      if (idx >= 0) {
        const tds = await tr.locator('td').allInnerTexts();
        if (tds[idx] !== undefined) return tds[idx].replace(/\s+/g, ' ').trim();
      }
    }
    const text = (await this.rowContainerText(ns, name)) || '';
    const STATES = [
      'Quota Exhausted', 'Self-Terminated', 'Compacting', 'Incomplete',
      'Pending', 'Queued', 'Running', 'Completed', 'Failed', 'Killed', 'Lost', 'Paused',
    ];
    for (const s of STATES) if (text.includes(s)) return s;
    return text.replace(/\s+/g, ' ').trim();
  }

  // Select (or deselect) a job by clicking its row label.
  async toggleSelect(ns, name) {
    const label = this.page
      .locator(`label:has(input[type=checkbox][aria-label="Select job ${name}"])`)
      .first();
    await label.click({ timeout: 5000 });
  }

  isSelected(ns, name) {
    return this.page
      .locator(`label:has(input[type=checkbox][aria-label="Select job ${name}"]) input`)
      .first()
      .isChecked();
  }

  // The table header select-all (desktop).
  async toggleSelectAll() {
    await this.page
      .locator('label:has(input[type=checkbox][aria-label="Select all jobs"])')
      .first()
      .click({ timeout: 5000 });
  }

  // The batch bar text, e.g. "2 jobs selected". null when nothing is selected.
  async batchBarText() {
    const t = this.page.locator('text=/\\d+ job(s)? selected/');
    if ((await t.count()) === 0) return null;
    return ((await t.first().innerText()) || '').replace(/\s+/g, ' ').trim();
  }

  stopSelected() {
    return this.page.getByRole('button', { name: 'Stop Selected' }).first();
  }
  deleteSelected() {
    return this.page.getByRole('button', { name: 'Delete Selected' }).first();
  }
  clearSelection() {
    return this.page.getByRole('button', { name: 'Clear' }).first();
  }

  // -- filter bar -------------------------------------------------------------
  nameFilter() {
    return this.page.locator('input[placeholder="Filter jobs by name"]');
  }
  labelFilter() {
    return this.page.locator('input[placeholder="Label selector (e.g. app=myapp)"]');
  }
  async setNameFilter(text) {
    await this.nameFilter().fill(text);
    await this.waitForListSettle();
  }
  async setLabelFilter(text) {
    await this.labelFilter().fill(text);
    await this.waitForListSettle();
  }
  // The inline error shown for an invalid label selector ('' when absent).
  async labelErrorText() {
    return ((await this.page.locator('#label-selector-error').innerText().catch(() => '')) || '')
      .replace(/\s+/g, ' ').trim();
  }
  // Open a multi-select filter by its visible label (e.g. /State/).
  async openFilter(labelRe) {
    await this.page.locator('button', { hasText: labelRe }).first().click({ timeout: 5000 });
  }
  // Pick an option of the open filter dropdown.
  async chooseFilterOption(text) {
    await this.page.locator('button, [role=option]', { hasText: text }).first().click({ timeout: 5000 });
    await this.waitForListSettle();
  }

  // -- sort (desktop table) ---------------------------------------------------
  async sortColumn(column) {
    const th = this.page.locator('thead th', { hasText: column }).first();
    await th.locator('button').first().click({ timeout: 5000 });
    await this.waitForListSettle();
    return ((await th.getAttribute('aria-sort')) || 'none');
  }
  async nameSort() {
    return ((await this.page.locator('thead th', { hasText: 'Name' }).first().getAttribute('aria-sort').catch(() => null)) || 'none');
  }

  // -- pagination footer (desktop table) --------------------------------------
  pageSizeSelect() {
    return this.page.locator('select[aria-label="Page size"]');
  }
  async setPageSize(n) {
    await this.pageSizeSelect().selectOption(String(n));
    await this.waitForListSettle();
  }
  async pageRangeText() {
    const t = this.page.locator('text=/\\d+-\\d+ of \\d+/');
    if ((await t.count()) === 0) return null;
    return ((await t.first().innerText()) || '').replace(/\s+/g, ' ').trim();
  }
  nextPage() {
    return this.page.getByRole('button', { name: 'Next' }).first();
  }
  prevPage() {
    return this.page.getByRole('button', { name: 'Previous' }).first();
  }
  async isNextDisabled() {
    return (await this.nextPage().isDisabled().catch(() => false));
  }
  async isPrevDisabled() {
    return (await this.prevPage().isDisabled().catch(() => false));
  }

  // -- dialogs -----------------------------------------------------------------
  dialog() {
    return this.page.locator('[role=alertdialog], [role=dialog]').last();
  }
  async waitForDialog(timeout = 8000) {
    await this.dialog().waitFor({ state: 'visible', timeout });
  }
  async dialogText() {
    return ((await this.dialog().innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
  }
  confirmDialog(label) {
    return this.dialog().getByRole('button', { name: label }).first();
  }
  // The per-row delete action button (title "Delete <name>").
  rowDeleteButton(name) {
    return this.page.locator(`button[title="Delete ${name}"]`).first();
  }
}

module.exports = { JobsPage };
