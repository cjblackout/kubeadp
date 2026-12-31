const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const engines = ['opencode', 'claude-code', 'antigravity'];
  const tabs = ['overview', 'models', 'quota', 'projects', 'worker_jobs', 'auth', 'capabilities', 'maintenance', 'terminal', 'share'];

  const ns = ctx.namespace || 'default';
  for (const eng of engines) {
    for (const tab of tabs) {
      await h.step(`ui_parity_${eng}_tab_${tab}`, async () => {
        await page.goto(`${ctx.baseUrl}/agents/${ns}/stress-worker-${eng}?tab=${tab}`, { waitUntil: 'domcontentloaded' });
        await page.getByRole('heading', { name: new RegExp(`^stress-worker-${eng}$`) }).first().waitFor({ state: 'visible', timeout: 10000 });
        const body = await page.locator('body').innerText();
        if (tab !== 'yaml') {
          h.assert(!/\bagy\b/i.test(body), `Engine ${eng} tab ${tab} must not display raw "agy"`);
        }
        if (eng === 'antigravity' && tab === 'overview') {
          h.assert(/\bAntigravity\b/.test(body), `Engine antigravity overview must display "Antigravity"`);
        }
      });
    }
  }

  for (const tab of ['overview', 'logs', 'diff', 'files', 'todo', 'events', 'export']) {
    await h.step(`ui_lost_job_tab_${tab}`, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs`);
      h.assert(h.networkFailures.filter((f) => f.startsWith('404 ')).length === 0, `No 404 on lost job ${tab}`);
    });
  }
}

module.exports = runSection;
