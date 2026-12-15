'use strict';

const { parseReasonFromText } = require('../lib/conditions');
const { clickTabAndWait } = require('../../../ui/src/lib');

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
    await clickTabAndWait(this.page, btn);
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

  // ---------- models tab ----------
  // The worker Models tab shows a count heading, then either the model cards
  // (each a box with a truncate id span and an optional provider chip) or the
  // "No models configured" empty marker.
  async modelsState() {
    await this.switchTab('Models');
    const p = this.page;
    await this.r.waitFor(async () => {
      const h3 = p.locator('h3', { hasText: /Available Models/ });
      if (!(await h3.count())) return false;
      if (await p.locator('text=/No models configured for this engine/').count()) return true;
      if (await p.locator('div.grid > div').count()) return true;
      return false;
    }, { timeout: 30000, message: 'models pane to render' });
    const h3 = (await p.locator('h3', { hasText: /Available Models/ }).first().innerText().catch(() => '')).trim();
    const m = h3.match(/\((\d+)\)/);
    const count = m ? parseInt(m[1], 10) : 0;
    if (await p.locator('text=/No models configured for this engine/').count()) {
      return { count, models: [], emptyMarker: true };
    }
    const cards = p.locator('div.grid > div');
    const n = await cards.count();
    const models = [];
    for (let i = 0; i < n; i++) {
      const card = cards.nth(i);
      const idEl = card.locator('span.truncate').first();
      const id = (await idEl.count()) ? (await idEl.innerText()).trim() : ((await card.innerText().catch(() => '')).trim());
      const provEl = card.locator('span').nth(1);
      const provider = (await provEl.count()) ? (await provEl.innerText()).trim() : null;
      models.push({ id, provider });
    }
    return { count, models, emptyMarker: false };
  }

  // ---------- sessions tab ----------
  // The Orchestrator Sessions tab renders a SessionDrawer with one row per
  // session. Each collapsed row carries a toggle button (aria-controls
  // session-body-<name>) plus the session metadata; the engine span is only
  // visible at >=sm width, so the reader falls back to the row's full text on
  // narrow viewports.
  async sessionRows() {
    await this.switchTab('Orchestrator Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    await p.locator('h3', { hasText: 'Sessions' }).first().waitFor({ state: 'visible', timeout: 15000 });
    // Session rows load asynchronously (the drawer queries the agentsessions
    // API); wait until rows or the empty state render before counting.
    await this.r.waitFor(async () => {
      if (await drawer.locator('button[aria-controls^="session-body-"]').count()) return true;
      if (await drawer.locator('text=/No sessions for this agent yet/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'session rows to render' });
    const toggles = drawer.locator('button[aria-controls^="session-body-"]');
    const n = await toggles.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const tog = toggles.nth(i);
      const nameAttr = (await tog.getAttribute('aria-controls')) || '';
      const name = nameAttr.replace(/^session-body-/, '');
      const ariaLabel = (await tog.getAttribute('aria-label')) || '';
      const phase = (ariaLabel.replace(/\s+session\s.*$/, '')).trim();
      const rowText = ((await tog.innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
      // The engine chip is a `span.hidden` inside the toggle, hidden below sm
      // width; read it where visible (desktop-reader), else fall back to the
      // toggle's own text so the mobile projects still exercise a comparison.
      let engine = null;
      const chip = tog.locator('span.hidden').first();
      if (await chip.count()) {
        engine = ((await chip.innerText().catch(() => '')) || '').trim() || null;
      } else {
        // narrow viewport: engine is not separately rendered; keep the full text
        // so callers can still compare (the desktop project is the strict gate)
        engine = null;
      }
      out.push({ name, phase, engine, rowText });
    }
    return out;
  }

  // ---------- sessions drawer: collapse behavior (UI-12) ----------
  // The orchestrator Sessions drawer keeps a single open slot: opening one
  // session's terminal collapses the previously-open session (one terminal on
  // screen at a time). Reports the expanded state of the first two session rows
  // before and after opening a second session, so a case can assert that the
  // first collapses (correct) or that both stay open (the defect).
  async sessionCollapse() {
    await this.switchTab('Orchestrator Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    await p.locator('h3', { hasText: 'Sessions' }).first().waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      const c = await drawer.locator('button[aria-controls^="session-body-"]').count();
      return c >= 2;
    }, { timeout: 30000, message: 'at least two session rows to render' });
    const toggles = drawer.locator('button[aria-controls^="session-body-"]');
    const first = toggles.nth(0);
    const second = toggles.nth(1);
    const firstName = ((await first.getAttribute('aria-controls')) || '').replace(/^session-body-/, '');
    const secondName = ((await second.getAttribute('aria-controls')) || '').replace(/^session-body-/, '');
    await first.click();
    await this.r.waitFor(async () => (await first.getAttribute('aria-expanded')) === 'true', {
      timeout: 10000,
      message: 'first session to expand',
    });
    const aAfterFirst = await first.getAttribute('aria-expanded');
    const bAfterFirst = await second.getAttribute('aria-expanded');
    await second.click();
    await this.r.waitFor(async () => (await second.getAttribute('aria-expanded')) === 'true', {
      timeout: 10000,
      message: 'second session to expand',
    });
    const aAfterSecond = await first.getAttribute('aria-expanded');
    const bAfterSecond = await second.getAttribute('aria-expanded');
    return {
      firstName,
      secondName,
      aAfterFirst,
      bAfterFirst,
      aAfterSecond,
      bAfterSecond,
    };
  }

  // ---------- sessions: deep-link redirect (UI-11) ----------
  // Visits an old-style /sessions/<ns>/<name> deep link (navigation *without*
  // the page object's hash appending) and reports where it landed. A correct
  // dashboard redirects to the owning Agent's page and expands the target
  // session; the defect is landing on the agent page with the session still
  // collapsed.
  async sessionsRedirect(link) {
    await this.r.goto(link);
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    // SessionsRedirectPage fetches the session asynchronously before navigating
    // to /agents/<ns>/<agent>?session=<name>, so wait for the drawer to appear.
    try {
      await drawer.waitFor({ state: 'visible', timeout: 15000 });
    } catch {
      return { landedOnAgent: false, path: await p.evaluate(() => location.pathname + location.search) };
    }
    await this.r.waitFor(async () => {
      if (await drawer.locator('button[aria-controls^="session-body-"]').count()) return true;
      if (await drawer.locator('text=/No sessions for this agent yet/').count()) return true;
      return false;
    }, { timeout: 30000, message: 'session rows to render after redirect' });
    const toggles = drawer.locator('button[aria-controls^="session-body-"]');
    const n = await toggles.count();
    const expanded = [];
    for (let i = 0; i < n; i++) {
      const tog = toggles.nth(i);
      const name = ((await tog.getAttribute('aria-controls')) || '').replace(/^session-body-/, '');
      const expandedAttr = (await tog.getAttribute('aria-expanded')) || 'false';
      expanded.push({ name, expanded: expandedAttr === 'true' });
    }
    return {
      landedOnAgent: true,
      path: await p.evaluate(() => location.pathname + location.search),
      expanded,
    };
  }

  // ---------- sessions: terminal error panel (UI-4) ----------
  // Opens the first session row and measures the terminal error panel geometry.
  // Returns { visibleActions, actionBoxes, allInViewport }. The defect is the
  // panel being clipped: an action (or the error text) whose box falls outside
  // the container's visible area.
  async terminalErrorPanel() {
    await this.switchTab('Orchestrator Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      return await drawer.locator('button[aria-controls^="session-body-"]').count();
    }, { timeout: 30000, message: 'session rows to render' });
    const firstTog = drawer.locator('button[aria-controls^="session-body-"]').first();
    await firstTog.click();
    // Wait for the terminal error panel to render in the expanded body.
    const pane = drawer.locator('text=/Session is not running/');
    await pane.first().waitFor({ state: 'visible', timeout: 15000 });
    const outer = pane.first().locator('xpath=ancestor::div[contains(@class,"always-dark")][1]');
    const measure = await outer.evaluate((el) => {
      const box = el.getBoundingClientRect();
      const actions = Array.from(el.querySelectorAll('button'));
      const visible = actions.filter((b) => {
        const r = b.getBoundingClientRect();
        return r.width > 0 && r.height > 0 && r.bottom <= box.bottom + 1 && r.top >= box.top - 1
          && r.right <= box.right + 1 && r.left >= box.left - 1;
      });
      return {
        box: { top: box.top, bottom: box.bottom, left: box.left, right: box.right, height: box.height },
        buttons: actions.length,
        visibleActions: visible.length,
        allInViewport: visible.length === actions.length,
      };
    });
    return measure;
  }

  // ---------- auth tab ----------
  // The Auth tab shows worker auth status plus an "Interactive Flow" that, after
  // "Start OAuth Flow", must expose an actionable link (and/or code) plus
  // instructions. The reader returns the visible pieces; the test compares them
  // against the fixture auth manifest.
  async authState() {
    await this.switchTab('Auth');
    const p = this.page;
    await p.locator('h3', { hasText: 'Worker Authentication & OAuth' }).first().waitFor({ state: 'visible', timeout: 15000 });
    const statusBadge = p.locator('span', { hasText: /^(Authenticated|Unauthenticated)$/ }).first();
    const overallStatus = (await statusBadge.count()) ? (await statusBadge.innerText()).trim() : null;
    const startBtn = p.locator('button', { hasText: 'Start OAuth Flow' }).first();
    await startBtn.waitFor({ state: 'visible', timeout: 10000 }).catch(() => {});
    const hasStart = await startBtn.count();
    let engine = null;
    let url = null;
    let code = null;
    let prompt = null;
    if (hasStart) {
      const authRes = p.waitForResponse((r) => r.request().method() === 'POST' && /\/worker\/auth\/start/.test(r.url()), { timeout: 15000 }).catch(() => null);
      await startBtn.click();
      await authRes;
      await this.r.waitFor(async () => {
        if (await p.locator('a[href^="http"]').count()) return true;
        if (await p.locator('p', { hasText: 'Verification Code:' }).count()) return true;
        if (await p.locator('p', { hasText: 'Engine:' }).count()) return true;
        return false;
      }, { timeout: 10000, message: 'auth start result to render' }).catch(() => {});
      // After a successful start the panel shows the engine/prompt/url/code.
      const pEl = p.locator('p', { hasText: 'Engine:' }).first();
      if (await pEl.count()) engine = ((await pEl.innerText()).replace('Engine:', '').trim()) || null;
      const link = p.locator('a[href^="http"]').first();
      if (await link.count()) url = ((await link.getAttribute('href')) || '').trim();
      const codeP = p.locator('p', { hasText: 'Verification Code:' }).first();
      if (await codeP.count()) code = ((await codeP.innerText()).replace('Verification Code:', '').trim()) || null;
      const promptEl = p.locator('div.whitespace-pre-wrap').first();
      if (await promptEl.count()) prompt = ((await promptEl.innerText()).trim()) || null;
    }
    return { overallStatus, hadStart: !!hasStart, engine, url, code, prompt };
  }

  // ---------- overview: Worker Live State storage free (UI-7) ----------
  // Reads the "Storage Free" dd from the Worker Live State section on the
  // overview tab. A correct worker reports the free space as "N.N GB"; the
  // defect (J6-06 surface) is a dash ("-") standing in for a missing figure.
  async storageFree() {
    await this.switchTab('Overview');
    const p = this.page;
    await p.locator('h3', { hasText: 'Worker Live State' }).first().waitFor({ state: 'visible', timeout: 15000 });
    // The Storage Free cell: its dt carries the label, its adjacent dd the value.
    const dt = p.locator('dt', { hasText: /^Storage Free$/ }).first();
    await dt.waitFor({ state: 'visible', timeout: 15000 });
    return ((await dt.locator('xpath=following-sibling::dd[1]').innerText()).trim()) || null;
  }

  // ---------- overview: worker health conditions (UI-10) ----------
  // The Agent overview "Conditions" section must surface the agent's health:
  // missing global instructions and invisible mounts are conditions that must
  // show with their real (False) outcome plus the reason. The reader returns
  // the rendered label/status/reason per condition card.
  async conditionsState() {
    await this.switchTab('Overview');
    const p = this.page;
    await p.locator('h3', { hasText: 'Worker Live State' }).first().waitFor({ state: 'visible', timeout: 15000 });
    const section = p.locator('[data-testid="conditions-section"]');
    if (!(await section.count())) return [];
    const secToggle = section.locator('button[aria-expanded]').first();
    if ((await secToggle.getAttribute('aria-expanded')) === 'false') {
      await secToggle.click();
    }
    const rows = section.locator('.divide-y > div');
    const n = await rows.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const row = rows.nth(i);
      const rowToggle = row.locator('button[aria-expanded]').first();
      if ((await rowToggle.count()) > 0 && (await rowToggle.getAttribute('aria-expanded')) === 'false') {
        await rowToggle.click();
      }
      const label = ((await row.locator('button').first().innerText().catch(() => '')).replace(/\s+/g, ' ').trim());
      const text = ((await row.innerText()) || '').replace(/\s+/g, ' ').trim();
      const statusMatch = text.match(/\b(True|False)\b/);
      const status = statusMatch ? statusMatch[1] : null;
      const reason = parseReasonFromText(text);
      out.push({ label, status, reason });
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
      const ariaNow = await bar.getAttribute('aria-valuenow');
      if (ariaNow !== null && ariaNow !== '') {
        const parsed = parseInt(ariaNow, 10);
        if (!Number.isNaN(parsed)) {
          used = parsed;
          remaining = Math.max(0, 100 - parsed);
        }
      }
    }
    return { enforcement, windowName, used, remaining, hasSnapshot: !!(await bar.count()) };
  }

  // Defect case (UI-9): refresh the provider quota on the Quota tab and report
  // what the panel shows AFTER the refresh completes. A correct refresh keeps
  // the usage bars; a refresh that yields no data drops them.
  async quotaRefreshState() {
    await this.switchTab('Quota');
    const p = this.page;
    const panel = p.locator('[data-testid="quota-panel"]');
    await panel.waitFor({ state: 'visible', timeout: 20000 });
    const refreshBtn = panel.locator('button', { hasText: 'Refresh' }).first();
    await refreshBtn.waitFor({ state: 'visible', timeout: 15000 });
    await refreshBtn.click();
    // wait for the refresh round-trip: the button flips to Refreshing and then
    // back to Refresh once the fresh quota is rendered.
    await this.r.waitFor(async () => (await panel.locator('button', { hasText: 'Refreshing' }).count()) === 0, {
      timeout: 30000,
      message: 'quota refresh to complete',
    });
    return this.quotaState();
  }
}

module.exports = { AgentDetailPage };
