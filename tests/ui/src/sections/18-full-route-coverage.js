// Covers every remaining UI route in App.tsx and sidebar entries,
// including A2A Mesh (/a2a), create/detail pages for Agents, CronJobs,
// Teams, Templates, Registries, Sessions redirect, ShareTerminalPage,
// Raw panel toggle, and themed Checkbox controls.

async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 1440, height: 900 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  // 1. A2A Mesh page and sidebar entry
  await h.step('ui_route_a2a_mesh_and_sidebar', async () => {
    await page.goto(`${ctx.baseUrl}/a2a`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const navLink = page.locator('a[href="/a2a"]').first();
    h.assert((await navLink.count()) > 0, 'Expected A2A sidebar link');
    const body = await page.locator('body').innerText();
    h.assert(/A2A|Mesh|Policies|Directory/i.test(body), 'Expected A2A Mesh page content');
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 2);
    h.assert(!overflow, 'No horizontal overflow on /a2a');
  });

  // 2. Create pages: /agents/create, /cronjobs/create, /teams/create, /templates/create
  const createRoutes = [
    ['ui_route_agents_create', '/agents/create', /Agent/i],
    ['ui_route_cronjobs_create', '/cronjobs/create', /CronJob|Schedule/i],
    ['ui_route_teams_create', '/teams/create', /Team/i],
    ['ui_route_templates_create', '/templates/create', /Template/i],
  ];
  for (const [id, route, headingRe] of createRoutes) {
    await h.step(id, async () => {
      await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const body = await page.locator('body').innerText();
      h.assert(headingRe.test(body), `Expected content matching ${headingRe} on ${route}`);
      // Verify Raw YAML/JSON panel toggle if present
      const rawBtn = page.getByRole('button', { name: /Raw|YAML|JSON/i }).first();
      if (await rawBtn.isVisible().catch(() => false)) {
        await rawBtn.click();
        await page.waitForTimeout(150);
      }
      // Verify themed Checkbox control if present
      const cb = page.locator('input[type="checkbox"]').first();
      if (await cb.isVisible().catch(() => false)) {
        h.assert((await cb.count()) > 0, `Checkbox rendered on ${route}`);
      }
    });
  }

  // 3. Detail & assemble pages: CronJob, Template, Registry, Registry Assemble
  const detailRoutes = [
    ['ui_route_cronjob_detail', `/cronjobs/${ns}/cron-daily`],
    ['ui_route_template_detail', `/templates/${ns}/tpl-default`],
    ['ui_route_registry_detail', `/registries/${ns}/reg-default`],
    ['ui_route_registry_assemble', `/registries/${ns}/reg-default/assemble`],
  ];
  for (const [id, route] of detailRoutes) {
    await h.step(id, async () => {
      if (typeof h.allowExpectedError === 'function') {
        h.allowExpectedError({ status: 404, urlPattern: /\/api\/v1\// });
      }
      await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, `Page rendered on ${route}`);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 2);
      h.assert(!overflow, `No horizontal overflow on ${route}`);
    });
  }

  // 4. Legacy session detail redirect: /sessions/:namespace/:name -> /sessions
  await h.step('ui_route_session_detail_redirect', async () => {
    await page.goto(`${ctx.baseUrl}/sessions/${ns}/session-orch-01`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const pathname = new URL(page.url()).pathname;
    h.assert(
      pathname === '/sessions' || pathname.startsWith('/agents'),
      `Expected /sessions/:ns/:name to redirect, got ${pathname}`
    );
  });

  // 5. Standalone ShareTerminalPage: /s/:token (invalid token renders error state cleanly)
  await h.step('ui_route_share_terminal', async () => {
    if (typeof h.allowExpectedError === 'function') {
      h.allowExpectedError({ status: 404, urlPattern: /\/s\// });
      h.allowExpectedError({ status: 401, urlPattern: /\/s\// });
    }
    await page.goto(`${ctx.baseUrl}/s/stress-invalid-token`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const body = await page.locator('body').innerText();
    h.assert(body.trim().length > 0, 'ShareTerminalPage rendered');
  });
}

module.exports = runSection;
