'use strict';

// Agent detail page object. Reads the agent-detail tabs (Projects, Quota) using
// stable anchors only (h2 name, nav[aria-label=Tabs], h3/h4, font-mono spans,
// data-testid=quota-panel, progressbar aria-labels). No positional scraping.

class AgentDetailPage {
  constructor(runner, page, ns, name) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
    this.name = name;
  }

  async open(tab = 'overview') {
    await this.r.goto(`/agents/${this.ns}/${this.name}#tab=${tab}`);
    await this.page.locator('h2', { hasText: this.name }).first().waitFor({ state: 'visible', timeout: 20000 });
  }

  tabButton(label) {
    return this.page.locator('nav[aria-label="Tabs"] button', { hasText: label }).first();
  }

  async switchTab(label) {
    const btn = this.tabButton(label);
    await btn.waitFor({ state: 'visible', timeout: 15000 });
    await btn.click();
    await new Promise((r) => setTimeout(r, 150));
  }

  // ---------- projects tab ----------
  // Each project card is a bordered box whose left block holds an h4 (name) and
  // optional source/path/branch lines; the job count is the card's trailing span.
  async projectEntries() {
    await this.switchTab('Projects');
    const p = this.page;
    await p.locator('h3', { hasText: 'Projects' }).first().waitFor({ state: 'visible', timeout: 15000 });
    // Wait for the worker's project list to render (cards or the empty marker).
    await this.r.waitFor(async () => {
      if (await p.locator('h4.font-mono').count()) return true;
      if (await p.locator('text=/^No tracked projects found/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'projects pane to render' });
    if (await p.locator('text=/^No tracked projects found/').count()) return [];
    const boxes = p.locator('h4.font-mono');
    const n = await boxes.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const nameEl = boxes.nth(i);
      const card = nameEl.locator('xpath=ancestor::div[contains(@class,"bg-stone-50")][1]');
      const cardText = ((await card.innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
      const name = (await nameEl.innerText()).trim();
      const srcSpan = card.locator('p span.font-mono').first();
      const source = (await srcSpan.count()) ? (await srcSpan.innerText()).trim() : null;
      const pathP = card.locator('p', { has: p.locator('span:text-is("path: ")') }).first();
      const path = (await pathP.count())
        ? ((await pathP.innerText()).trim().replace(/^path:\s*/, ''))
        : null;
      const branchP = card.locator('p', { hasText: /@/ }).first();
      const branchLine = (await branchP.count()) ? (await branchP.innerText()).trim() : null;
      const countSpan = card.locator('span', { hasText: /\bjob(s)?\b/ }).first();
      const countText = (await countSpan.count()) ? (await countSpan.innerText()).trim() : null;
      out.push({
        name,
        source,
        path,
        branchLine,
        jobsCount: countText ? parseInt(countText, 10) || null : null,
        cardText,
      });
    }
    return out;
  }

  // ---------- quota tab ----------
  // [data-testid=quota-panel] header carries the enforcement badge (a span); the
  // first five_hour/weekly window is a progressbar whose label encodes usage.
  async quotaState() {
    await this.switchTab('Quota');
    const p = this.page;
    const panel = p.locator('[data-testid="quota-panel"]');
    await panel.waitFor({ state: 'visible', timeout: 20000 });
    await this.r.waitFor(async () => {
      if (await panel.locator('[role="progressbar"]').count()) return true;
      if (await panel.locator('text=/^No provider quota snapshot reported/').count()) return true;
      if (await panel.locator('text=/^No quota data reported/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'quota panel to render' });
    const badge = panel.locator('span', { hasText: /^(Off|Audit|Warn|Strict)$/ }).first();
    const enforcement = (await badge.count()) ? (await badge.innerText()).trim() : null;
    const bar = panel.locator('[role="progressbar"]').first();
    let windowName = null;
    let used = null;
    let remaining = null;
    if (await bar.count()) {
      windowName = ((await bar.getAttribute('aria-label')) || '').split(' ')[0];
      const usedEl = bar.locator('xpath=preceding-sibling::span[contains(text(), "% used")][1]');
      if (await usedEl.count()) used = parseInt(((await usedEl.innerText()).trim() || '').replace('% used', ''), 10) || null;
      const remEl = bar.locator('xpath=preceding-sibling::span[contains(text(), "% left")][1]');
      if (await remEl.count()) remaining = parseInt(((await remEl.innerText()).trim() || '').replace('% left', ''), 10) || null;
    }
    return { enforcement, windowName, used, remaining, hasSnapshot: !!(await bar.count()) };
  }
}

module.exports = { AgentDetailPage };
