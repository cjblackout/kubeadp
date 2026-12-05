'use strict';

// Jobs list page object. Reads every value the list shows: Name links, per-row
// phase badge, worker status chip, engine chip, namespace (all-ns view) and the
// empty state. Comparison against the REST list happens in the spec.

const { fail } = require('../lib/assert');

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

  // A single <tr> containing the link to the job.
  row(ns, name) {
    return this.page
      .locator('tbody tr', { has: this.page.locator(`a[href="/jobs/${ns}/${name}"]`) })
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
      .locator('tbody a[href^="/jobs/"]')
      .evaluateAll((els) =>
        els
          .map((e) => {
            const m = (e.getAttribute('href') || '').match(/^\/jobs\/([^/]+)\/([^/?]+)/);
            return m ? { ns: m[1], name: m[2] } : null;
          })
          .filter(Boolean),
      );
  }

  // Per-row cell texts (whitespace-trimmed). Used to read the status/worker/engine chips.
  async rowCells(ns, name) {
    const row = this.row(ns, name);
    await row.waitFor({ state: 'visible', timeout: 10000 });
    const cells = await row.locator('td').allInnerTexts();
    return cells.map((c) => c.replace(/\s+/g, ' ').trim());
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
    const found = await row.locator('td span.font-mono', { hasText: engine }).count();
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
}

module.exports = { JobsPage };
