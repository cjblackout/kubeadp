const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_jobs_lost_explanation', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs`);
    h.assert(h.networkFailures.filter((f) => f.startsWith('404 ')).length === 0, 'No 404 errors on jobs page');
  });
}

module.exports = runSection;
