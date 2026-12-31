'use strict';

const { parseReasonFromText } = require('../lib/conditions');
const { clickTabAndWait } = require('../lib/pagebase');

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
  // The Projects tab renders [data-testid=agent-projects-panel] with a table
  // (desktop) or a list (mobile): one row per project with a name link
  // (/projects/<ns>/<name>) and a mono "Contexts" cell holding the project's
  // repository names, or the "No projects." empty marker. The worker's project
  // details (source, path, branch, job count) are not rendered on the
  // dashboard anymore; those values are compared against the worker REST
  // endpoint by the case itself.
  async projectEntries() {
    await this.switchTab('Projects');
    const p = this.page;
    const panel = p.locator('[data-testid="agent-projects-panel"]');
    await panel.waitFor({ state: 'visible', timeout: 15000 });
    // Wait for the project list to render (rows or the empty marker).
    await this.r.waitFor(async () => {
      if (await panel.locator('a[href^="/projects/"]').count()) return true;
      if (await panel.locator('p', { hasText: /^No projects\.$/ }).count()) return true;
      return false;
    }, { timeout: 30000, message: 'projects pane to render' });
    if (await panel.locator('p', { hasText: /^No projects\.$/ }).count()) return [];
    // tbody rows (desktop table) or list items (mobile); thead carries no links.
    const rows = panel.locator('tbody tr, li');
    const n = await rows.count();
    const out = [];
    for (let i = 0; i < n; i++) {
      const row = rows.nth(i);
      const link = row.locator('a[href^="/projects/"]').first();
      const href = (await link.getAttribute('href')) || '';
      const name = decodeURIComponent(href.split('/').filter(Boolean).pop() || '');
      // The Contexts cell is the only mono span in the row (the name link
      // renders plain text), so it is uniquely addressable by class.
      const ctxCell = row.locator('span.font-mono').first();
      const contexts = (await ctxCell.count())
        ? (((await ctxCell.innerText()).trim()) || null)
        : null;
      const rowText = ((await row.innerText().catch(() => '')) || '').replace(/\s+/g, ' ').trim();
      out.push({ name, contexts, rowText });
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
      if (await p.locator('text=/No models reported by this engine/').count()) return true;
      if (await p.locator('div.grid > div').count()) return true;
      return false;
    }, { timeout: 30000, message: 'models pane to render' });
    const h3 = (await p.locator('h3', { hasText: /Available Models/ }).first().innerText().catch(() => '')).trim();
    const m = h3.match(/\((\d+)\)/);
    const count = m ? parseInt(m[1], 10) : 0;
    if (await p.locator('text=/No models reported by this engine/').count()) {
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
  // The Sessions tab renders [data-testid=session-drawer] with one row per
  // session: a toggle button (aria-controls session-body-<name>, aria-label
  // "<Phase> session <name>") plus the session metadata. The engine is no
  // longer shown on the row; it is rendered in the session's Config tab
  // (sessionEngine reads it).
  async sessionRows() {
    await this.switchTab('Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    // Session rows load asynchronously (the drawer queries the agentsessions
    // API); wait until rows or the empty state render before counting.
    await this.r.waitFor(async () => {
      if (await drawer.locator('button[aria-controls^="session-body-"]').count()) return true;
      if (await drawer.locator('text=/No sessions on this agent/').count()) return true;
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
      out.push({ name, phase, engine: null, rowText });
    }
    return out;
  }

  // The engine of one session, read from the session's Config tab inside the
  // expanded drawer row. Returns the rendered display name, or null when the
  // session's Config tab carries no Engine row.
  async sessionEngine(name) {
    await this.switchTab('Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      return await drawer.locator('button[aria-controls="session-body-' + name + '"]').count();
    }, { timeout: 30000, message: 'session row ' + name + ' to render' });
    const tog = drawer.locator('button[aria-controls="session-body-' + name + '"]').first();
    if ((await tog.getAttribute('aria-expanded')) !== 'true') {
      await tog.click();
      await this.r.waitFor(async () => (await tog.getAttribute('aria-expanded')) === 'true', {
        timeout: 10000,
        message: 'session ' + name + ' to expand',
      });
    }
    const body = drawer.locator('#session-body-' + name);
    await body.locator('button', { hasText: /^Config$/ }).first().click();
    const dt = body.locator('dt', { hasText: /^Engine$/ }).first();
    await this.r.waitFor(async () => (await dt.count()) > 0, {
      timeout: 10000,
      message: 'Engine row in the Config tab of session ' + name,
    });
    return ((await dt.locator('xpath=following-sibling::dd[1]').innerText().catch(() => '')).trim()) || null;
  }

  // Open the session's Files tab inside the expanded drawer row (the shared
  // file browser, kind=agentsessions) and return the rendered body text.
  async sessionFilesText(name) {
    await this.switchTab('Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
    await this.r.waitFor(async () => {
      return await drawer.locator('button[aria-controls="session-body-' + name + '"]').count();
    }, { timeout: 30000, message: 'session row ' + name + ' to render' });
    const tog = drawer.locator('button[aria-controls="session-body-' + name + '"]').first();
    if ((await tog.getAttribute('aria-expanded')) !== 'true') {
      await tog.click();
      await this.r.waitFor(async () => (await tog.getAttribute('aria-expanded')) === 'true', {
        timeout: 10000,
        message: 'session ' + name + ' to expand',
      });
    }
    const body = drawer.locator('#session-body-' + name);
    await body.locator('button', { hasText: /^Files$/ }).first().click();
    // The file browser fetches its listing; a short settle (the job Files tab
    // uses the same convention) before the case reads the rendered text.
    await this.page.waitForTimeout(1200);
    return (await body.innerText()) || null;
  }

  // Open one file of the session's Files tab (the tab must already be open,
  // as by sessionFilesText) and return its rendered content, or null when the
  // browser did not render a content pane.
  async sessionOpenFile(name, entryName) {
    const body = this.page.locator('#session-body-' + name);
    const btn = body.locator('button', { hasText: entryName, exact: true }).first();
    await btn.click({ timeout: 10000 });
    await this.page.waitForTimeout(800);
    const pres = body.locator('pre');
    const n = await pres.count();
    if (n === 0) return null;
    return ((await pres.nth(n - 1).innerText().catch(() => '')) || '') || null;
  }

  // ---------- sessions drawer: collapse behavior (UI-12) ----------
  // The orchestrator Sessions drawer keeps a single open slot: opening one
  // session's terminal collapses the previously-open session (one terminal on
  // screen at a time). Reports the expanded state of the first two session rows
  // before and after opening a second session, so a case can assert that the
  // first collapses (correct) or that both stay open (the defect).
  async sessionCollapse() {
    await this.switchTab('Sessions');
    const p = this.page;
    const drawer = p.locator('[data-testid="session-drawer"]');
    await drawer.waitFor({ state: 'visible', timeout: 15000 });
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
      if (await drawer.locator('text=/No sessions on this agent/').count()) return true;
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
    await this.switchTab('Sessions');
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
    await p.locator('h3', { hasText: 'Authentication & OAuth' }).first().waitFor({ state: 'visible', timeout: 15000 });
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

  // ---------- overview: Runtime storage free (UI-7) ----------
  // Reads the "Storage Free" dd from the Runtime section on the overview tab.
  // A correct worker reports the free space in binary units ("N.N GiB", "N.N
  // MiB", "N B", ...); the defect (J6-06 surface) is a dash ("-") standing in
  // for a missing figure.
  async storageFree() {
    await this.switchTab('Overview');
    const p = this.page;
    await p.locator('h3', { hasText: 'Runtime' }).first().waitFor({ state: 'visible', timeout: 15000 });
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
    await p.locator('h3', { hasText: 'Runtime' }).first().waitFor({ state: 'visible', timeout: 15000 });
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
      if (await panel.locator('text=/^No active quota limits or groups reported/').count()) return true;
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
