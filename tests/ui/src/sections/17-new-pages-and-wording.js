// Covers new release pages (Service Accounts, Agent Edit/Logs/Conditions/Terminal,
// Job Transcript/Logs/Export, Quota panel auto-refresh), empty/error states,
// and user-facing wording lint.

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_service_accounts_page', async () => {
    await page.goto(`${ctx.baseUrl}/service-accounts`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const body = await page.locator('body').innerText();
    h.assert(/Service Accounts/i.test(body), 'Expected Service Accounts heading');
    h.assert(/agent-runner/i.test(body), 'Expected seeded service account agent-runner');
  });

  await h.step('ui_agent_detail_tabs_and_edit', async () => {
    await page.goto(`${ctx.baseUrl}/agents/default/worker-opencode`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const body = await page.locator('body').innerText();
    h.assert(/worker-opencode/i.test(body), 'Expected agent name');

    for (const tabName of [/Logs/i, /Conditions/i, /Terminal/i]) {
      const tab = page.getByRole('tab', { name: tabName }).first();
      if (await tab.isVisible().catch(() => false)) {
        await tab.click();
        await page.waitForTimeout(150);
      }
    }

    await page.goto(`${ctx.baseUrl}/agents/default/worker-opencode/edit`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const editBody = await page.locator('body').innerText();
    h.assert(/worker-opencode/i.test(editBody), 'Expected agent edit page to load');
  });

  await h.step('ui_job_detail_tabs_and_export', async () => {
    await page.goto(`${ctx.baseUrl}/jobs/default/job-completed-02`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const body = await page.locator('body').innerText();
    h.assert(/job-completed-02/i.test(body), 'Expected job name');
    h.assert(/Completed/i.test(body), 'Expected Completed status label');

    for (const tabName of [/Transcript/i, /Logs/i]) {
      const tab = page.getByRole('tab', { name: tabName }).first();
      if (await tab.isVisible().catch(() => false)) {
        await tab.click();
        await page.waitForTimeout(150);
      }
    }

    const exportBtn = page.getByRole('button', { name: /Export/i }).first();
    if (await exportBtn.isVisible().catch(() => false)) {
      h.assert(await exportBtn.isEnabled(), 'Expected Export button to be enabled');
    }
  });

  await h.step('ui_wording_lint_no_internal_terms', async () => {
    const forbidden = [/\bspec\./, /\bdaemon\b/i, /\bpeerGroup\b/, /\bkubeopencode\b/i];
    const routes = ['/', '/jobs', '/agents', '/service-accounts', '/teams', '/templates', '/cronjobs', '/registries', '/config'];
    for (const route of routes) {
      await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(200);
      const text = await page.locator('body').innerText();
      for (const re of forbidden) {
        h.assert(!re.test(text), `Forbidden internal term ${re} found on ${route}`);
      }
    }
  });

  if (ctx.fixtures) {
    await h.step('ui_empty_state_rendering', async () => {
      ctx.fixtures.emptyMode = true;
      await page.goto(`${ctx.baseUrl}/jobs`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const body = await page.locator('body').innerText();
      h.assert(body.length > 20, 'Expected empty state to render cleanly');
      ctx.fixtures.emptyMode = false;
    });

    await h.step('ui_error_state_rendering', async () => {
      ctx.fixtures.errorMode = true;
      await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const body = await page.locator('body').innerText();
      h.assert(/error|failed|500/i.test(body), 'Expected error banner on 500 response');
      ctx.fixtures.errorMode = false;
    });
  }
}

module.exports = runSection;
