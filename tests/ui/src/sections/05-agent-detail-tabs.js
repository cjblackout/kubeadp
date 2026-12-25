const { gotoAndWaitReady, waitForBodyReady, waitForText, clickTabAndWait } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  // Detail links on the list page. The header "Create" link and the per-row
  // "Edit" link share the /agents/ href prefix, so they are excluded.
  const agentRowLinks = (page) =>
    page.locator('a[href^="/agents/"]:not([href$="/create"]):not([href$="/edit"])');

  await h.step('ui_agents_storage_free', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
  });

  await h.step('ui_agents_image_name', async () => {
    const body = await page.locator('body').innerText();
    h.assert(!/kubeopencode/i.test(body), 'Agent image must never show kubeopencode');
  });

  await h.step('ui_quota_tab_no_fresh_on_open', async () => {
    const freshCalls = [];
    page.on('request', (req) => {
      if (req.url().includes('/quota') && req.url().includes('fresh=true')) {
        freshCalls.push(req.url());
      }
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    h.assert(freshCalls.length === 0, `Quota tab sent fresh=true on open: ${freshCalls.join(', ')}`);
  });

  // The first agent row is the orchestrator; its detail page has a Sessions
  // tab (role-based tabs: orchestrators get Sessions, workers get Jobs).
  await h.step('ui_agent_sessions_tab_on_agent_page', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    const agentLinks = agentRowLinks(page);
    await agentLinks.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await agentLinks.count()) > 0, 'Expected at least one agent detail link on the list page');
    await agentLinks.first().click();
    await waitForBodyReady(page);
    const sessionsTab = page.getByRole('button', { name: 'Sessions', exact: true });
    await sessionsTab.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await sessionsTab.count()) > 0, 'Orchestrator agent detail page must have a Sessions tab');
    await clickTabAndWait(page, sessionsTab);
    const body = await page.locator('body').innerText();
    h.assert(body.length > 20, 'Agent page Sessions tab rendered');

    // The fixture session reports a live remote control: the state chip,
    // the name the engine reports, and the link (https, new tab) in the row.
    const rcChip = page.locator('span.bg-emerald-100', { hasText: /^On$/ });
    await rcChip.first().waitFor({ state: 'visible', timeout: 10000 });
    await waitForText(page, /rc-name/, { timeout: 10000 });
    const rcLink = page.getByRole('link', { name: /Open remote control/i });
    await rcLink.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(
      (await rcLink.first().getAttribute('href')) === 'https://remote-control.example/sessions/session-orch-01/rc',
      'remote control link must point at the reported https address',
    );
    h.assert(
      (await rcLink.first().getAttribute('target')) === '_blank',
      'remote control link must open a new tab',
    );
  });

  // The global Sessions URL now renders the Sessions page directly.
  await h.step('ui_sessions_page_direct', async () => {
    await page.goto(`${ctx.baseUrl}/sessions`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Sessions$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(new URL(page.url()).pathname === '/sessions', `Expected URL to stay at /sessions, got ${page.url()}`);
  });

  // A quota snapshot whose window has already been reset must be shown as
  // Stale, never as a current limit.
  await h.step('ui_quota_stale_snapshot_marked', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    const agentLinks = agentRowLinks(page);
    await agentLinks.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await agentLinks.count()) > 0, 'Expected at least one agent detail link on the list page');
    await agentLinks.first().click();
    await waitForBodyReady(page);
    const quotaTab = page.getByRole('button', { name: 'Quota', exact: true });
    await quotaTab.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await quotaTab.count()) > 0, 'Agent detail page must have a Quota tab');
    await clickTabAndWait(page, quotaTab);
    const panel = page.locator('[data-testid="quota-panel"]');
    await panel.first().waitFor({ state: 'visible', timeout: 10000 });
    // The fixture reports a snapshot whose windows have already been reset,
    // so the past countdown and the Stale badge must both be present.
    await waitForText(page, /\breset \d+[dhm] ago\b/, { timeout: 10000 });
    const text = await panel.innerText();
    h.assert(/\breset \d+[dhm] ago\b/i.test(text), `Expected an expired window countdown in the quota panel, got: ${text.slice(0, 300)}`);
    h.assert(/Stale/.test(text), 'an expired quota window must render the Stale badge');
  });

  // Contexts are listed read-only on the Agent detail page; a worker agent
  // with Git repositories shows them in the Contexts section and the rows
  // expand.
  await h.step('ui_agent_contexts_section', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode`);
    const contextsHeading = page.getByRole('heading', { name: /Contexts/ });
    await contextsHeading.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await contextsHeading.count()) > 0, 'Agent detail page must render a Contexts section');
    const expandBtn = page.getByRole('button', { name: 'Expand row' }).first();
    await expandBtn.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await expandBtn.count()) > 0, 'Contexts section must list an expandable row');
    await expandBtn.click();
    // After expanding, the toggle reports aria-expanded=true and its label
    // switches to "Collapse row".
    const collapseBtn = page.getByRole('button', { name: 'Collapse row' }).first();
    await collapseBtn.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await collapseBtn.getAttribute('aria-expanded')) === 'true', 'Context row must expand');
  });
}

module.exports = runSection;
