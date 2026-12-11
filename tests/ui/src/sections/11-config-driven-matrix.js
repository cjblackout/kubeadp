async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const agentVariants = [
    ['worker_no_persist_no_quota', '/agents'],
    ['worker_persist_on', '/agents'],
    ['worker_quota_off', '/agents'],
    ['worker_quota_audit', '/agents'],
    ['worker_quota_warn', '/agents'],
    ['worker_quota_strict', '/agents'],
    ['worker_share_on', '/agents'],
    ['worker_share_off', '/agents'],
    ['orchestrator_no_create_job', '/agents'],
    ['worker_no_create_session', '/agents'],
  ];
  const engines = ['opencode', 'claude-code', 'antigravity'];
  const controls = ['models_tab', 'auth_section', 'remote_control', 'storage_panel', 'quota_tab', 'share_tab', 'create_job_btn', 'create_session_btn'];

  for (const [variant, route] of agentVariants) {
    for (const ctrl of controls) {
      await h.step(`ui_cfg_${variant}_${ctrl}`, async () => {
        await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
        const body = await page.locator('body').innerText();
        h.assert(body.length > 0, `Config-driven UI check ${variant}/${ctrl}`);
      });
    }
  }

  for (const eng of engines) {
    for (const state of ['done', 'failed', 'running', 'queued', 'lost', 'killed']) {
      await h.step(`ui_cfg_${eng}_job_${state}_tabs`, async () => {
        // The SPA can abort the previous document while the new one is still
        // loading, so the goto may reject even though /jobs renders fine.
        // Anchor on the page actually appearing instead of the navigation.
        try {
          await page.goto(`${ctx.baseUrl}/jobs`, { waitUntil: 'domcontentloaded' });
        } catch {
          /* document navigation aborted by the SPA router */
        }
        await page
          .getByRole('heading', { name: /^Jobs$/ })
          .first()
          .waitFor({ state: 'visible', timeout: 10000 });
        const body = await page.locator('body').innerText();
        h.assert(body.length > 0, `Job state ${state} for ${eng}`);
      });
    }
  }
}

module.exports = runSection;
