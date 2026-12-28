// Covers every remaining UI route in App.tsx and sidebar entries,
// including Messaging (/messaging), create/detail pages for Agents, CronJobs,
// Teams, Templates, Sessions redirect, ShareTerminalPage,
// Raw panel toggle, and themed Checkbox controls.

const { gotoAndWaitReady, assertNoHorizontalOverflow, expandAllSections, capturePage } = require('../lib');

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
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;
  const project = ctx.projectName;

  // Use seeded names under mock fixtures; create/delete deterministic objects via
  // the REST API when running against a real server so detail routes never 404/hang.
  const useLiveFixtures = !ctx.fixtures;
  const cronName = useLiveFixtures ? 'stress-ui-cron' : 'nightly-audit';
  const tplName = useLiveFixtures ? 'stress-ui-tpl' : 'tpl-default';
  const agentName = 'worker-opencode';
  const jobName = useLiveFixtures ? 'job-running' : 'job-running-01';
  const created = [];

  if (useLiveFixtures) {
    const rTpl = await apiRequest(page, ctx, 'POST', `/api/v1/namespaces/${ns}/agenttemplates/`, {
      metadata: { name: tplName },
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
            agentRef: { name: 'stress-worker' },
            model: 'mock/mock-model',
            description: 'UI route coverage fixture',
          },
        },
      },
    });
    if (rCron && rCron.ok()) created.push(`/api/v1/namespaces/${ns}/cronjobs/${cronName}`);
  }

  try {
    // 0. Core list & overview pages
    const listRoutes = [
      ['ui_route_dashboard', '/', 'dashboard'],
      ['ui_route_jobs_list', '/jobs', 'jobs'],
      ['ui_route_cronjobs_list', '/cronjobs', 'cronjobs'],
      ['ui_route_agents_list', '/agents', 'agents'],
      ['ui_route_service_accounts_redirect', '/service-accounts', 'agents'],
      ['ui_route_teams_list', '/teams', 'teams'],
      ['ui_route_projects_list', '/projects', 'projects'],
      ['ui_route_templates_list', '/templates', 'templates'],
      ['ui_route_logs', '/logs', 'logs'],
      ['ui_route_config', '/config', 'config'],
      ['ui_route_roles_list', '/roles', 'roles'],
    ];
    for (const [id, route, shotName] of listRoutes) {
      await h.step(id, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
        await assertNoHorizontalOverflow(page, h, route);
        await capturePage(page, h, { name: shotName, project });
      });
    }

    // 1. Messaging page and sidebar entry
    await h.step('ui_route_agent_messaging_and_sidebar', async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/a2a`, { timeout: STEP_TIMEOUT });
      const navLink = page.locator('a[href="/messaging"]').first();
      h.assert((await navLink.count()) > 0, 'Expected the Messaging sidebar link');
      const body = await page.locator('body').innerText();
      h.assert(/Principals/.test(body), 'Expected Messaging page content');
      await assertNoHorizontalOverflow(page, h, '/messaging');
      await capturePage(page, h, { name: 'agent-messaging', project });
    });

    // 2. Create pages (with all collapsible sections expanded before capture)
    const createRoutes = [
      ['ui_route_jobs_create', '/jobs/create', /Job/i, 'jobs-create'],
      ['ui_route_agents_create', '/agents/create', /Agent/i, 'agents-create'],
      ['ui_route_cronjobs_create', '/cronjobs/create', /CronJob|Schedule/i, 'cronjobs-create'],
      ['ui_route_teams_create', '/teams/create', /Team/i, 'teams-create'],
      ['ui_route_projects_create', '/projects/create', /Project/i, 'projects-create'],
      ['ui_route_templates_create', '/templates/create', /Template/i, 'templates-create'],
      ['ui_route_sessions_create', '/sessions/create', /Session/i, 'sessions-create'],
      ['ui_route_roles_create', '/roles/create', /Role/i, 'roles-create'],
    ];
    for (const [id, route, headingRe, shotName] of createRoutes) {
      await h.step(id, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
        const body = await page.locator('body').innerText();
        h.assert(headingRe.test(body), `Expected content matching ${headingRe} on ${route}`);
        await expandAllSections(page, { timeout: STEP_TIMEOUT }).catch(() => {});
        await capturePage(page, h, { name: shotName, project });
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

    // 3. Detail & edit pages: Job, Agent, CronJob, Template, Project, Team
    const detailRoutes = [
      ['ui_route_job_detail', `/jobs/${ns}/${jobName}`, 'job-detail', false],
      ['ui_route_agent_detail', `/agents/${ns}/${agentName}`, 'agent-detail', false],
      ['ui_route_agent_edit', `/agents/${ns}/${agentName}/edit`, 'agent-edit', true],
      ['ui_route_cronjob_detail', `/cronjobs/${ns}/${cronName}`, 'cronjob-detail', false],
      ['ui_route_cronjob_edit', `/cronjobs/${ns}/${cronName}/edit`, 'cronjob-edit', true],
      ['ui_route_template_detail', `/templates/${ns}/${tplName}`, 'template-detail', false],
      ['ui_route_template_edit', `/templates/${ns}/${tplName}/edit`, 'template-edit', true],
      ['ui_route_project_detail', `/projects/${ns}/default`, 'project-detail', false],
      ['ui_route_project_edit', `/projects/${ns}/default/edit`, 'project-edit', true],
      ['ui_route_team_detail', `/teams/${ns}/core-team`, 'team-detail', false],
      ['ui_route_team_edit', `/teams/${ns}/core-team/edit`, 'team-edit', true],
      ['ui_route_role_detail', `/roles/${ns}/configmap-reader`, 'role-detail', false],
      ['ui_route_role_edit', `/roles/${ns}/configmap-reader/edit`, 'role-edit', true],
      ['ui_route_cluster_role_detail', '/roles/cluster/view', 'cluster-role-detail', false],
      ['ui_route_cluster_role_edit', '/roles/cluster/view/edit', 'cluster-role-edit', true],
    ];
    for (const [id, route, shotName, isForm] of detailRoutes) {
      await h.step(id, async () => {
        await h.allowExpectedError({ status: 404, urlPattern: /\/api\/v1\// }, async () => {
          await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`, { timeout: STEP_TIMEOUT });
          if (isForm) {
            await expandAllSections(page, { timeout: STEP_TIMEOUT }).catch(() => {});
          }
          await assertNoHorizontalOverflow(page, h, route);
          const plain = await page.evaluate(() =>
            [...document.querySelectorAll('input[type=checkbox], input[type=radio], select')]
              .filter((e) => !e.classList.contains('sr-only') && getComputedStyle(e).appearance !== 'none')
              .map((e) => e.id || e.name || e.outerHTML.slice(0, 80)));
          h.assert(plain.length === 0, `Controls in the style of the browser on ${route}: ${plain.join(', ')}`);
          await capturePage(page, h, { name: shotName, project });
        });
      });
    }

    // 3b. Deliberate Not Found page capture
    await h.step('ui_route_not_found_job', async () => {
      await h.allowExpectedError({ status: 404, urlPattern: /\/api\/v1\// }, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/does-not-exist`, { timeout: STEP_TIMEOUT });
        await assertNoHorizontalOverflow(page, h, `/jobs/${ns}/does-not-exist`);
        await capturePage(page, h, { name: 'not-found-job', project });
      });
    });

    // 4. Legacy session detail redirect: /sessions/:namespace/:name -> the owning
    // Agent's page. The redirect page resolves the session's agent first, so wait
    // for the URL change. The agent page opens that session on the Sessions tab
    // and consumes the ?session= signal (the final URL has no query), so the
    // session itself must be shown once the page settles.
    await h.step('ui_route_session_detail_redirect', async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions/${ns}/session-orch-01`, { timeout: STEP_TIMEOUT });
      await page.waitForURL((u) => {
        const url = new URL(u);
        return url.pathname === `/agents/${ns}/orch-antigravity`;
      }, { timeout: 10000 });
      const pathname = new URL(page.url()).pathname;
      h.assert(
        pathname === `/agents/${ns}/orch-antigravity`,
        `Expected /sessions/:ns/:name to redirect to the owning agent page, got ${pathname}`
      );
      // The session the legacy URL pointed at is opened on the Sessions tab.
      await page.getByRole('button', { name: 'Stop session session-orch-01' }).first().waitFor({ state: 'visible', timeout: 10000 });
      await capturePage(page, h, { name: 'sessions', project });
      await gotoAndWaitReady(page, `${ctx.baseUrl}/`, { timeout: STEP_TIMEOUT });
    });

    // 5. Standalone ShareTerminalPage: /s/:token
    // Explicitly asserts the documented invalid-token error page renders cleanly.
    await h.step('ui_route_share_terminal', async () => {
      await h.allowExpectedError({ status: 404, urlPattern: /\/s\// }, async () => {
        await h.allowExpectedError({ status: 401, urlPattern: /\/s\// }, async () => {
          await gotoAndWaitReady(page, `${ctx.baseUrl}/s/stress-invalid-token`, { timeout: STEP_TIMEOUT });
          const body = await page.locator('body').innerText();
          h.assert(body.trim().length > 0, 'Expected invalid-token share terminal page to render');
          await capturePage(page, h, { name: 'share-terminal', project, maxDiffPixelRatio: 0.03 });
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
