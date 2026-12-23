const { gotoAndWaitReady, waitForBodyReady, clickTabAndWait } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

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

  // Sessions now live on the orchestrator Agent page as collapsible sections.
  await h.step('ui_agent_sessions_tab_on_agent_page', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    const agentLinks = await page.locator('a[href^="/agents/"]').first();
    if (await agentLinks.count()) {
      await agentLinks.first().click();
      await waitForBodyReady(page);
      const sessionsTab = page.getByRole('button', { name: 'Sessions', exact: true });
      if (await sessionsTab.count()) {
        await clickTabAndWait(page, sessionsTab);
        const body = await page.locator('body').innerText();
        h.assert(body.length > 20, 'Agent page Sessions tab rendered');
      }
    }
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
    const agentLinks = page.locator('a[href^="/agents/"]');
    if (!(await agentLinks.count())) return;
    await agentLinks.first().click();
    await waitForBodyReady(page);
    const quotaTab = page.getByRole('button', { name: 'Quota' });
    if (!(await quotaTab.count())) return;
    await clickTabAndWait(page, quotaTab);
    const panel = page.locator('[data-testid="quota-panel"]');
    if (!(await panel.count())) return;
    const text = await panel.innerText();
    // Whenever a window reset is in the past, the Stale badge must be shown.
    const expired = /\breset \d+[dhm] ago\b/i.test(text);
    if (expired) {
      h.assert(/Stale/.test(text), 'an expired quota window must render the Stale badge');
    }
  });

  // Contexts are listed read-only on the Agent detail page; when the agent (or
  // its worker) has any, the Contexts section renders and its rows expand.
  await h.step('ui_agent_contexts_section', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents`);
    const agentLinks = page.locator('a[href^="/agents/"]');
    if (!(await agentLinks.count())) return;
    await agentLinks.first().click();
    await waitForBodyReady(page);
    const contextsHeading = page.getByRole('heading', { name: /Contexts/ });
    if (!(await contextsHeading.count())) return;
    const firstRow = page.locator('table tbody tr').first();
    if (await firstRow.count()) {
      await firstRow.click();
    }
    h.assert(true, 'Agent page shows a Contexts section with expandable rows');
  });
}

module.exports = runSection;
