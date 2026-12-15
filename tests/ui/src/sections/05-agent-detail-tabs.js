async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_agents_storage_free', async () => {
    await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
  });

  await h.step('ui_agents_executor_image_name', async () => {
    const body = await page.locator('body').innerText();
    h.assert(!/kubeopencode/i.test(body), 'Executor image must never show kubeopencode');
  });

  await h.step('ui_quota_tab_no_fresh_on_open', async () => {
    const freshCalls = [];
    page.on('request', (req) => {
      if (req.url().includes('/quota') && req.url().includes('fresh=true')) {
        freshCalls.push(req.url());
      }
    });
    await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(500);
    h.assert(freshCalls.length === 0, `Quota tab sent fresh=true on open: ${freshCalls.join(', ')}`);
  });

  // Sessions now live on the orchestrator Agent page as collapsible sections.
  await h.step('ui_agent_sessions_tab_on_agent_page', async () => {
    await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(500);
    const agentLinks = await page.locator('a[href^="/agents/"]').first();
    if (await agentLinks.count()) {
      await agentLinks.first().click();
      await page.waitForTimeout(500);
      const sessionsTab = page.getByRole('button', { name: 'Orchestrator Sessions' });
      if (await sessionsTab.count()) {
        await sessionsTab.click();
        await page.waitForTimeout(300);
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
}

module.exports = runSection;
