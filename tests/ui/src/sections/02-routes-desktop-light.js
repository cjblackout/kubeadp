async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 1440, height: 900 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const routes = [
    ['ui_route_dashboard', '/'],
    ['ui_route_jobs', '/jobs'],
    ['ui_route_cronjobs', '/cronjobs'],
    ['ui_route_agents', '/agents'],
    ['ui_route_teams', '/teams'],
    ['ui_route_templates', '/templates'],
    ['ui_route_registries', '/registries'],
    ['ui_route_projects', '/projects'],
    ['ui_route_config', '/config'],
  ];

  for (const [id, route] of routes) {
    await h.step(id, async () => {
      await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 2);
      h.assert(!overflow, `Horizontal overflow on ${route}`);
      const h1 = await page.locator('h1, h2').first().innerText().catch(() => '');
      h.assert(h1.trim().length > 0, `Heading present on ${route}`);
    });
  }

  // The global Sessions page renders at /sessions with its own sidebar entry.
  await h.step('ui_route_sessions', async () => {
    await page.goto(`${ctx.baseUrl}/sessions`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Sessions$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(new URL(page.url()).pathname === '/sessions', `Expected URL to stay at /sessions, got ${page.url()}`);
    const navLink = page.locator('a[href="/sessions"]').first();
    h.assert((await navLink.count()) > 0, 'Expected Sessions sidebar link');
  });
}

module.exports = runSection;
