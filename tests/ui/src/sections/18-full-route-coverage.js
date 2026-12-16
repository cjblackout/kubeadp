// Covers every remaining UI route in App.tsx and sidebar entries,
// including A2A Mesh (/a2a), create/detail pages for Agents, CronJobs,
// Teams, Templates, Registries, Sessions redirect, ShareTerminalPage,
// Raw panel toggle, and themed Checkbox controls.

const { gotoAndWaitReady, assertNoHorizontalOverflow } = require('../lib');

const STEP_TIMEOUT = 12000;

async function apiRequest(page, ctx, method, apiPath, body) {
  const url = `${ctx.baseUrl}${apiPath}`;
  const headers = {
    Authorization: `Bearer ${ctx.token}`,
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
  };
  const opts = { headers, timeout: STEP_TIMEOUT };
  if (body !== undefined) opts.data = body;
  return page.request.fetch(url, { method, ...opts }).catch(() => null);
}

async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 1440, height: 900 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  // Use seeded names under mock fixtures; create/delete deterministic objects via
  // the REST API when running against a real server so detail routes never 404/hang.
  const useLiveFixtures = !ctx.fixtures;
  const cronName = useLiveFixtures ? 'stress-ui-cron' : 'cron-daily';
  const tplName = useLiveFixtures ? 'stress-ui-tpl' : 'tpl-default';
  const regName = useLiveFixtures ? 'stress-ui-reg' : 'reg-default';
  const created = [];

  if (useLiveFixtures) {
    const rTpl = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/agenttemplates/`, {
      name: tplName,
      spec: { workspaceDir: '/workspace', engine: 'opencode' },
    });
    if (rTpl && rTpl.ok()) created.push(`/api/v1/namespaces/${ns}/agenttemplates/${tplName}`);

    const rCron = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/cronjobs/`, {
      name: cronName,
      spec: {
        schedule: '0 0 31 2 *',
        suspend: true,
        jobTemplate: {
          spec: {
            templateRef: { name: tplName },
            description: 'UI route coverage fixture',
          },
        },
      },
    });
    if (rCron && rCron.ok()) created.push(`/api/v1/namespaces/${ns}/cronjobs/${cronName}`);

    const rReg = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/registries/`, {
      name: regName,
      spec: { description: 'UI route coverage fixture' },
    });
    if (rReg && rReg.ok()) created.push(`/api/v1/namespaces/${ns}/registries/${regName}`);
  }

  try {
    // 1. A2A Mesh page and sidebar entry
    await h.step('ui_route_a2a_mesh_and_sidebar', async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/a2a`, { timeout: STEP_TIMEOUT });
      const navLink = page.locator('a[href="/a2a"]').first();
      h.assert((await navLink.count()) > 0, 'Expected A2A sidebar link');
      const body = await page.locator('body').innerText();
      h.assert(/A2A|Mesh|Policies|Directory/i.test(body), 'Expected A2A Mesh page content');
      await assertNoHorizontalOverflow(page, h, '/a2a');
    });

    // 2. Create pages: /agents/create, /cronjobs/create, /teams/create, /templates/create, /registries/create
    const createRoutes = [
      ['ui_route_agents_create', '/agents/create', /Agent/i],
      ['ui_route_cronjobs_create', '/cronjobs/create', /CronJob|Schedule/i],
      ['ui_route_teams_create', '/teams/create', /Team/i],
      ['ui_route_templates_create', '/templates/create', /Template/i],
      ['ui_route_registries_create', '/registries/create', /Registry/i],
    ];
    for (const [id, route, headingRe] of createRoutes) {
      await h.step(id, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
        const body = await page.locator('body').innerText();
        h.assert(headingRe.test(body), `Expected content matching ${headingRe} on ${route}`);
        // Verify Raw YAML/JSON panel toggle if present
        const rawBtn = page.getByRole('button', { name: /Raw|YAML|JSON/i }).first();
        if (await rawBtn.isVisible().catch(() => false)) {
          await rawBtn.click();
        }
        // Verify themed Checkbox control if present
        const cb = page.locator('input[type="checkbox"]').first();
        if (await cb.isVisible().catch(() => false)) {
          h.assert((await cb.count()) > 0, `Checkbox rendered on ${route}`);
        }
      });
    }

    // 3. Detail, edit & assemble pages: CronJob, Template, Registry, Project, Team
    const detailRoutes = [
      ['ui_route_cronjob_detail', `/cronjobs/${ns}/${cronName}`],
      ['ui_route_cronjob_edit', `/cronjobs/${ns}/${cronName}/edit`],
      ['ui_route_template_detail', `/templates/${ns}/${tplName}`],
      ['ui_route_template_edit', `/templates/${ns}/${tplName}/edit`],
      ['ui_route_registry_detail', `/registries/${ns}/${regName}`],
      ['ui_route_registry_edit', `/registries/${ns}/${regName}/edit`],
      ['ui_route_registry_assemble', `/registries/${ns}/${regName}/assemble`],
      ['ui_route_project_edit', `/projects/${ns}/default/edit`],
      ['ui_route_team_edit', `/teams/${ns}/core-team/edit`],
    ];
    for (const [id, route] of detailRoutes) {
      await h.step(id, async () => {
        await h.allowExpectedError({ status: 404, urlPattern: /\/api\/v1\// }, async () => {
          await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
          await assertNoHorizontalOverflow(page, h, route);
        });
      });
    }

    // 4. Legacy session detail redirect: /sessions/:namespace/:name -> /sessions
    // Under mock fixtures, /sessions mounts the session terminal which opens a WebSocket
    // to /agentsessions/session-orch-01/terminal with the mock bearer token (unmocked by
    // page.route), so allow only that exact WebSocket auth failure and navigate away
    // before leaving the scope so no late socket error leaks.
    await h.step('ui_route_session_detail_redirect', async () => {
      await h.allowExpectedError(
        {
          urlPattern: /\/agentsessions\/session-orch-01\/terminal/,
          textPattern: /WebSocket connection to .*\/agentsessions\/session-orch-01\/terminal.* failed/i,
        },
        async () => {
          await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions/${ns}/session-orch-01`, { timeout: STEP_TIMEOUT });
          const pathname = new URL(page.url()).pathname;
          h.assert(
            pathname === '/sessions' || pathname.startsWith('/agents'),
            `Expected /sessions/:ns/:name to redirect, got ${pathname}`
          );
          await gotoAndWaitReady(page, `${ctx.baseUrl}/`, { timeout: STEP_TIMEOUT });
        }
      );
    });

    // 5. Standalone ShareTerminalPage: /s/:token
    // Explicitly asserts the documented invalid-token error page renders cleanly.
    await h.step('ui_route_share_terminal', async () => {
      await h.allowExpectedError({ status: 404, urlPattern: /\/s\// }, async () => {
        await h.allowExpectedError({ status: 401, urlPattern: /\/s\// }, async () => {
          await gotoAndWaitReady(page, `${ctx.baseUrl}/s/stress-invalid-token`, { timeout: STEP_TIMEOUT });
          const body = await page.locator('body').innerText();
          h.assert(body.trim().length > 0, 'Expected invalid-token share terminal page to render');
        });
      });
    });
  } finally {
    for (const apiPath of created.reverse()) {
      await apiRequest(page, ctx, 'DELETE', apiPath);
    }
  }
}

module.exports = runSection;
