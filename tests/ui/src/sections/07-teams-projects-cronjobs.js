async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_teams_projects_cronjobs_render', async () => {
    for (const r of ['/teams', '/projects', '/cronjobs']) {
      await page.goto(`${ctx.baseUrl}${r}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(250);
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, `Page ${r} rendered`);
    }
  });
}

module.exports = runSection;
