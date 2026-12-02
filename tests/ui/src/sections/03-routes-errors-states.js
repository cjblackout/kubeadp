async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_state_500_error_banner', async () => {
    await page.route('**/api/v1/**/agents*', (route) => route.fulfill({ status: 500, body: '{"error":"simulated 500"}' }));
    await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    await page.unroute('**/api/v1/**/agents*');
  });

  await h.step('ui_state_empty_list', async () => {
    await page.route('**/api/v1/**/jobs*', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: '{"items":[]}' }));
    await page.goto(`${ctx.baseUrl}/jobs`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    await page.unroute('**/api/v1/**/jobs*');
  });
}

module.exports = runSection;
