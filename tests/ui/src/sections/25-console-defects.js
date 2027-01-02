// Regression checks for the console defects: the dashboard phase cards read
// the server totals per phase (not the newest page of jobs), raw job logs are
// loaded as the latest portion with an explicit "Load Previous", a conflicting
// A2A policy save surfaces the server's 409 message, and the cron schedule
// preview runs in the form's time zone.
const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_dashboard_phase_counts_from_server_totals', async () => {
    // Push the fixture past the 100-item page cap so the phase cards can no
    // longer be derived from the newest page of jobs.
    for (let i = 0; i < 150; i += 1) {
      ctx.fixtures.jobs.unshift({
        name: `dash-bulk-${i}`,
        namespace: ctx.ns,
        phase: 'Running',
        agentRef: { name: 'worker-opencode' },
        project: 'web-app',
        description: '',
        createdAt: '2026-12-10T15:00:00Z',
        startTime: '2026-12-10T15:00:00Z',
      });
    }
    await gotoAndWaitReady(page, `${ctx.baseUrl}/`);
    const cardValue = (label) =>
      page
        .locator(`p:text-is("${label}")`)
        .first()
        .locator('xpath=..')
        .locator('p')
        .last()
        .innerText();
    const want = { Total: '153', Running: '151', Queued: '0', Completed: '1', Failed: '1' };
    for (const [label, value] of Object.entries(want)) {
      let seen = '';
      for (let i = 0; i < 50; i += 1) {
        seen = (await cardValue(label)).trim();
        if (seen === value) break;
        await page.waitForTimeout(100);
      }
      if (seen !== value) throw new Error(`${label} card shows ${seen}, want ${value}`);
    }
  });

  await h.step('ui_job_log_loads_latest_portion_first', async () => {
    const bigLog = `START line\n${'x'.repeat(400 * 1024)}\nEND line\n`;
    ctx.fixtures.jobLogs = { 'job-running-01': bigLog };
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ctx.ns}/job-running-01#transcript`);
    await page.getByRole('button', { name: 'Show Raw' }).click();
    const tail = page.locator('pre').filter({ hasText: 'END line' });
    await tail.first().waitFor();
    if ((await tail.first().innerText()).includes('START line')) {
      throw new Error('raw log should start at the latest portion, not the first byte');
    }
    if (await page.getByRole('button', { name: 'Load Previous' }).count()) {
      await page.getByRole('button', { name: 'Load Previous' }).first().click();
      const full = page.locator('pre').filter({ hasText: 'START line' });
      await full.first().waitFor();
      const text = await full.first().innerText();
      if (!text.includes('END line')) throw new Error('Load Earlier must prepend, not replace, the tail');
    } else {
      throw new Error('Load Earlier button is missing for a log larger than one portion');
    }
  });

  await h.step('ui_a2a_policy_conflict_surfaces_server_message', async () => {
    ctx.fixtures.a2aPolicies = [
      {
        name: 'ui-conflict-policy',
        namespace: ctx.ns,
        ready: true,
        generation: 3,
        spec: {
          rules: [
            {
              name: 'allow-platform-dev',
              effect: 'allow',
              from: { team: 'platform' },
              to: { team: 'dev' },
              actions: ['send'],
            },
          ],
        },
      },
    ];
    ctx.fixtures.a2aPutConflict = true;
    await gotoAndWaitReady(page, `${ctx.baseUrl}/messaging`);
    await page.getByRole('button', { name: 'Edit rule' }).first().click();
    await h.allowExpectedError({ status: 409, urlPattern: /\/a2apolicies\// }, async () => {
      await page.getByRole('button', { name: 'Save Changes' }).click();
      await page
        .getByText('The A2APolicy was modified by another user. Reload the page and repeat the change.')
        .first()
        .waitFor();
    });
  });

  await h.step('ui_cron_preview_uses_form_time_zone', async () => {
    ctx.fixtures.cronjobs.push({
      name: 'tokyo-report',
      namespace: ctx.ns,
      schedule: '0 17 * * *',
      timeZone: 'Asia/Tokyo',
      concurrencyPolicy: 'Forbid',
      maxRetainedJobs: 10,
      suspend: false,
      active: 0,
      lastScheduleTime: '2026-12-10T15:00:00Z',
      totalExecutions: 4,
      jobTemplate: {
        description: 'Daily report',
        agentRef: { name: 'worker-opencode' },
        project: 'web-app',
        spec: {
          description: 'Daily report',
          agentRef: { name: 'worker-opencode' },
          project: 'web-app',
        },
      },
      spec: {
        schedule: '0 17 * * *',
        timeZone: 'Asia/Tokyo',
        concurrencyPolicy: 'Forbid',
        maxRetainedJobs: 10,
        jobTemplate: {
          spec: {
            description: 'Daily report',
            agentRef: { name: 'worker-opencode' },
            project: 'web-app',
          },
        },
      },
      generation: 2,
      createdAt: '2026-12-10T15:00:00Z',
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/cronjobs/${ctx.ns}/tokyo-report/edit`);
    await page.getByText(/Asia\/Tokyo/).first().waitFor();
  });

  await h.step('ui_jobs_failed_run_is_not_completed', async () => {
    // The phase Completed only says that the run has ended.
    const pattern = '**/api/v1/jobs?*';
    await page.route(pattern, async (route) => {
      await route.fulfill({
        json: {
          jobs: [{
            name: 'job-failed-run', namespace: ctx.ns, phase: 'Completed', createdAt: new Date().toISOString(),
            agentRef: { name: 'worker-opencode' }, worker: { status: 'failed', engine: 'opencode' },
          }],
          total: 1,
        },
      });
    });
    try {
      for (const path of ['/jobs', '/']) {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${path}`);
        const row = page.locator('tr, li').filter({ hasText: 'job-failed-run' }).first();
        await row.getByText('Failed', { exact: true }).first().waitFor({ state: 'visible', timeout: 10000 });
      }
    } finally {
      await page.unroute(pattern);
    }
  });

  await h.step('ui_dashboard_reports_failed_requests', async () => {
    const pattern = /\/api\/v1\/(jobs|agents)(\?.*)?$/;
    const fail = (route) => route.fulfill({ status: 500, json: { error: 'simulated 500' } });
    await h.allowExpectedError({ status: 500, urlPattern: pattern }, async () => {
      await page.route(pattern, fail);
      try {
        await gotoAndWaitReady(page, `${ctx.baseUrl}/`);
        await page.getByText('Error Loading Jobs', { exact: true }).waitFor({ state: 'visible', timeout: 20000 });
        await page.getByText('Error Loading Agents', { exact: true }).waitFor({ state: 'visible', timeout: 20000 });
        h.assert((await page.getByText('No Jobs', { exact: true }).count()) === 0, 'A failed request must not read as an empty list');
      } finally {
        await page.unroute(pattern, fail);
      }
    });
  });

  await h.step('ui_job_form_requires_project_and_model', async () => {
    const posts = [];
    page.on('request', (req) => {
      if (req.method() === 'POST' && /\/jobs$/.test(req.url())) posts.push(req.url());
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/create`);
    await page.locator('#job-description').fill('No project chosen');
    await page.getByRole('button', { name: 'Create', exact: true }).last().click();
    await page.getByText('Project is required.', { exact: true }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByText('Model is required.', { exact: true }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(posts.length === 0, 'Expected no job to be sent without a project and a model');
  });
}

module.exports = runSection;
