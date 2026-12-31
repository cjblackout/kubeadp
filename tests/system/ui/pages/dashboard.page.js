'use strict';

// Dashboard page object. Reads the five top stat cards (Total / Running /
// Queued / Completed / Failed) using stable anchors only: each card is a box
// whose first <p> is the exact label and whose next sibling <p> (class text-2xl)
// is the value. No positional scraping.

class DashboardPage {
  constructor(runner, page) {
    this.r = runner;
    this.page = page;
  }

  async open() {
    await this.r.goto('/');
    await this.page.locator('h1', { hasText: 'Dashboard' }).first().waitFor({ state: 'visible', timeout: 20000 });
  }

  // Returns {Total, Running, Queued, Completed, Failed} -> integer value of each
  // stat card, keyed by the exact label shown. The value <p> renders a '-'
  // placeholder until the dashboard's job query resolves, so we wait for ALL
  // five cards to show a real number before reading any (a partial read of a
  // card still loading would otherwise be returned as null).
  async statCards() {
    const p = this.page;
    const labels = ['Total', 'Running', 'Queued', 'Completed', 'Failed'];
    const labelPs = {};
    for (const label of labels) {
      const lp = p.locator('p', { hasText: new RegExp(`^${label}$`) }).first();
      await lp.waitFor({ state: 'visible', timeout: 15000 });
      labelPs[label] = lp;
    }
    const read = (label) =>
      labelPs[label]
        .locator('xpath=following-sibling::p[1]')
        .innerText()
        .then((t) => {
          const s = (t || '').trim();
          return /^\d+$/.test(s) ? Number(s) : null;
        })
        .catch(() => null);
    const values = await this.r.waitFor(async () => {
      const vals = {};
      let allNumeric = true;
      for (const label of labels) {
        const v = await read(label);
        vals[label] = v;
        if (v === null) allNumeric = false;
      }
      return allNumeric ? vals : null;
    }, { timeout: 30000, message: 'dashboard stat cards to show numeric values' });
    return values;
  }
}

module.exports = { DashboardPage };
