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
}

module.exports = runSection;
