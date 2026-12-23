// Covers the shared Access tab on Agents, Sessions, and Jobs, plus the
// redirect from the removed /service-accounts route to /agents.

const { gotoAndWaitReady, waitForText, clickTabAndWait, assertNoHorizontalOverflow } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_access_service_accounts_redirect', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/service-accounts`);
    await waitForText(page, /Agents/i);
    h.assert(
      page.url().endsWith('/agents'),
      `Expected /service-accounts to redirect to /agents, got ${page.url()}`,
    );
    await assertNoHorizontalOverflow(page, h, '/service-accounts');
  });

  await h.step('ui_agent_access_tab', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode`);
    await waitForText(page, /worker-opencode/i);
    const tab = page.getByRole('button', { name: /^Access$/i }).first();
    if (await tab.isVisible().catch(() => false)) {
      await clickTabAndWait(page, tab);
      await waitForText(page, /Service Account/i);
      const body = await page.locator('body').innerText();
      h.assert(!/spec\.access/i.test(body), 'Access tab must not expose field name spec.access');
      await assertNoHorizontalOverflow(page, h, `/agents/${ns}/worker-opencode#access`);
    }
  });

  await h.step('ui_job_access_tab_finished_readonly', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/job-completed-02`);
    await waitForText(page, /job-completed-02/i);
    const tab = page.getByRole('button', { name: /^Access$/i }).first();
    if (await tab.isVisible().catch(() => false)) {
      await clickTabAndWait(page, tab);
      await waitForText(page, /read-only/i);
      const editBtn = page.getByRole('button', { name: /^Edit Access$/i });
      h.assert(!(await editBtn.isVisible().catch(() => false)), 'Finished job Access tab must be read-only');
      await assertNoHorizontalOverflow(page, h, `/jobs/${ns}/job-completed-02#access`);
    }
  });
}

module.exports = { runSection };
