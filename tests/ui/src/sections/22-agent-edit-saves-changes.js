// The agent form sends only what the user changed, and creates from a manifest.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_agent_edit_sends_only_changes', async () => {
    let body;
    await page.route(`**/api/v1/namespaces/${ns}/agents/worker-opencode`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      body = route.request().postDataJSON();
      return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"Conflict"}' });
    });
    await h.allowExpectedError({ status: 409, urlPattern: /agents/ }, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode/edit`);
      await expandAllSections(page);
      await page.locator('#maxConcurrentJobs').fill('7');
      await page.getByRole('button', { name: 'Save Changes' }).click();
      await page.getByText(/The agent was modified by another user/).first().waitFor();
    });
    await page.unroute(`**/api/v1/namespaces/${ns}/agents/worker-opencode`);
    h.assert(
      JSON.stringify(body?.spec) === '{"maxConcurrentJobs":7}',
      `Expected only the changed field, got ${JSON.stringify(body)}`,
    );
  });
}

module.exports = runSection;
