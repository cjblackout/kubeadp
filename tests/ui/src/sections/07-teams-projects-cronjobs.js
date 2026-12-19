const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_teams_projects_cronjobs_render', async () => {
    for (const r of ['/teams', '/projects', '/cronjobs']) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${r}`);
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, `Page ${r} rendered`);
    }
  });
}

module.exports = runSection;
