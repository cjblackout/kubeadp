// Covers new release pages (Service Accounts, Agent Edit/Logs/Conditions/Terminal,
// Job Transcript/Logs/Export, the session create form, the hindsight bank field,
// feature gating of the job create action, and the Teams/Projects pages),
// empty/error states, and user-facing wording lint.

const { gotoAndWaitReady, waitForText, clickTabAndWait, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_service_accounts_redirects_to_agents', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/service-accounts`);
    await waitForText(page, /Agents/i);
    h.assert(page.url().endsWith('/agents'), `Expected /service-accounts to redirect to /agents, got ${page.url()}`);
  });

  await h.step('ui_agent_detail_tabs_and_edit', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode`);
    await waitForText(page, /worker-opencode/i);
    const body = await page.locator('body').innerText();
    h.assert(/worker-opencode/i.test(body), 'Expected agent name');

    for (const tabName of [/Logs/i, /Conditions/i, /Terminal/i]) {
      const tab = page.getByRole('tab', { name: tabName }).first();
      if (await tab.isVisible().catch(() => false)) {
        await clickTabAndWait(page, tab);
      }
    }

    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode/edit`);
    await waitForText(page, /worker-opencode/i);
    const editBody = await page.locator('body').innerText();
    h.assert(/worker-opencode/i.test(editBody), 'Expected agent edit page to load');
  });

  await h.step('ui_job_detail_tabs_and_export', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/job-completed-02`);
    await waitForText(page, /job-completed-02/i);
    const body = await page.locator('body').innerText();
    h.assert(/job-completed-02/i.test(body), 'Expected job name');
    h.assert(/Completed/i.test(body), 'Expected Completed status label');

    for (const tabName of [/Transcript/i, /Logs/i]) {
      const tab = page.getByRole('tab', { name: tabName }).first();
      if (await tab.isVisible().catch(() => false)) {
        await clickTabAndWait(page, tab);
      }
    }

    const exportBtn = page.getByRole('button', { name: /Export/i }).first();
    if (await exportBtn.isVisible().catch(() => false)) {
      h.assert(await exportBtn.isEnabled(), 'Expected Export button to be enabled');
    }
  });

  await h.step('ui_session_create_form_orchestrator', async () => {
    await page.goto(`${ctx.baseUrl}/agents/${ns}/orch-antigravity`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^orch-antigravity$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const drawer = page.locator('[data-testid="session-drawer"]');
    // Open the Sessions tab: the drawer lists existing sessions before the
    // create form is opened (the form and the list are mutually exclusive).
    await page.getByRole('button', { name: 'Sessions', exact: true }).first().click();
    await drawer.first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Stop session session-orch-01' }).first().waitFor({ state: 'visible', timeout: 10000 });
    // Open the create form from the header action.
    await page.getByRole('button', { name: 'New session' }).first().click();
    await expandAllSections(page);
    h.assert((await drawer.getByRole('heading', { name: /^New Session$/i }).count()) > 0, 'Expected the new-session form heading');
    const engineInput = page.locator('#session-engine');
    await engineInput.waitFor({ state: 'visible', timeout: 10000 });
    await page.waitForFunction(
      () => {
        const el = document.querySelector('#session-engine');
        return !!el && /Antigravity/i.test(el.value || '');
      },
      undefined,
      { timeout: 10000 }
    );
    const engineVal = await engineInput.inputValue();
    h.assert(/Antigravity/i.test(engineVal), `Expected the engine label for the orchestrator, got: ${engineVal}`);
    const body = await page.locator('body').innerText();
    const nameInput = page.locator('#session-name');
    h.assert((await nameInput.count()) > 0, 'Expected a session name field');
    h.assert((await page.locator('input#session-sandbox').count()) > 0, 'Expected the sandbox toggle');
    h.assert(/Run in Sandbox/i.test(body), 'Expected the sandbox checkbox label');
    h.assert((await page.getByTestId('session-drawer').getByRole('button', { name: 'Create' }).count()) > 0, 'Expected a Create button');
    h.assert((await page.getByRole('button', { name: 'Cancel' }).count()) > 0, 'Expected a Cancel button');

    // The display name is required; without it nothing is created.
    await nameInput.fill('ui-demo-session');
    await page.getByTestId('session-drawer').getByRole('button', { name: 'Create' }).click();
    await page.getByText('Display name is required.').first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByText('Model is required.').first().waitFor({ state: 'visible', timeout: 10000 });
    await page.locator('#session-display-name').fill('UI Demo');
    await page.locator('#session-model').click();
    await page.getByRole('option', { name: /Claude Opus/ }).click();
    await page.getByTestId('session-drawer').getByRole('button', { name: 'Create' }).click();
    await page.getByText(/ui-demo-session/).first().waitFor({ state: 'visible', timeout: 10000 });
    const after = await page.locator('body').innerText();
    h.assert(/ui-demo-session/.test(after) && /created/.test(after), 'Expected a success confirmation for the new session');
  });

  await h.step('ui_agent_actions_follow_hosts', async () => {
    const open = async (agent) => {
      await page.goto(`${ctx.baseUrl}/agents/${ns}/${agent}`, { waitUntil: 'domcontentloaded' });
      await page.getByRole('heading', { name: agent, exact: true }).first().waitFor({ state: 'visible', timeout: 10000 });
    };
    // One thing to create: its own button. Several: a Create menu.
    const newSession = page.getByRole('button', { name: 'New Session' });
    const createJob = page.getByRole('link', { name: 'New Job' });
    const createMenu = page.getByRole('button', { name: 'Create', exact: true });

    await open('worker-claude');
    h.assert((await createJob.count()) > 0, 'Expected a New Job action on an agent that hosts jobs');
    h.assert((await newSession.count()) === 0, 'Expected no session action on an agent that hosts only jobs');
    h.assert((await page.locator('[data-testid="session-drawer"]').count()) === 0, 'Expected no session drawer on an agent that hosts only jobs');

    await open('worker-opencode');
    await createMenu.click();
    h.assert((await page.getByRole('menuitem', { name: 'Job', exact: true }).count()) === 1, 'Expected Job in the Create menu of an agent that hosts both');
    h.assert((await page.getByRole('menuitem', { name: 'Session', exact: true }).count()) === 1, 'Expected Session in the Create menu of an agent that hosts both');
    await page.keyboard.press('Escape');

    await open('orch-antigravity');
    h.assert((await newSession.count()) > 0, 'Expected a session action on an agent that hosts sessions');
    h.assert((await createJob.count()) === 0, 'Expected no New Job action on an agent that hosts only sessions');
  });

  await h.step('ui_hindsight_no_bank_field', async () => {
    await page.goto(`${ctx.baseUrl}/jobs/create`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^New Job$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await expandAllSections(page);
    await page.getByText('Hindsight Memory').first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/Hindsight Memory/i.test(body), 'Expected the hindsight memory control');
    h.assert((await page.locator('#job-hindsightBank').count()) === 0, 'Expected no memory bank field: the bank is the one of the Project');
  });

  await h.step('ui_feature_gating', async () => {
    // The feature model gates the job create action server-side; the dashboard
    // exposes the create action as enabled (not disabled-with-reason) for a
    // ready worker Agent.
    await page.goto(`${ctx.baseUrl}/jobs/create`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^New Job$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    // The form's submit button is only disabled while a create is in flight.
    const submit = page.locator('form').getByRole('button', { name: 'Create' });
    await submit.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(await submit.first().isEnabled(), 'Expected the create action to be available');
  });

  await h.step('ui_wording_lint_no_internal_terms', async () => {
    const forbidden = [/\bspec\./, /\bdaemon\b/i, /\bpeerGroup\b/, /\bkubeopencode\b/i];
    const routes = ['/', '/jobs', '/agents', '/service-accounts', '/teams', '/projects', '/templates', '/cronjobs', '/config'];
    for (const route of routes) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
      const text = await page.locator('body').innerText();
      for (const re of forbidden) {
        h.assert(!re.test(text), `Forbidden internal term ${re} found on ${route}`);
      }
    }
  });

  await h.step('ui_sessions_page', async () => {
    await page.goto(`${ctx.baseUrl}/sessions`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Sessions$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const section = page.locator('[data-testid^="agent-sessions-section-"]').first();
    await section.waitFor({ state: 'visible', timeout: 10000 });
    const toggle = section.locator('button[aria-expanded]').first();
    h.assert((await toggle.getAttribute('aria-expanded')) === 'true', 'Expected orchestrator section to start expanded');
    await toggle.click();
    h.assert((await toggle.getAttribute('aria-expanded')) === 'false', 'Expected orchestrator section to collapse on click');
    await toggle.click();
    h.assert((await toggle.getAttribute('aria-expanded')) === 'true', 'Expected orchestrator section to re-expand on click');

    // A session with a display name shows both names in the list: the display
    // name as the label and the object name in muted text in the same row.
    const row = section.getByRole('button', { name: /session session-orch-01/ }).first();
    await row.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await row.getByText('Release retro').count()) > 0, 'Expected the session display name in the list row');
    h.assert((await row.getByText('(session-orch-01)').count()) > 0, 'Expected the session object name next to the display name');
  });

  // The state object is only available where the fixtures run in-process
  // (Playwright route interception); the MCP runner uses an external fixture
  // server and marks fixture mode with a plain boolean.
  if (ctx.fixtures && typeof ctx.fixtures === 'object') {
    await h.step('ui_empty_state_rendering', async () => {
      ctx.fixtures.emptyMode = true;
      await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs`);
      const body = await page.locator('body').innerText();
      h.assert(body.length > 20, 'Expected empty state to render cleanly');
      ctx.fixtures.emptyMode = false;
    });

    await h.step('ui_error_state_rendering', async () => {
      const agentsListPattern = /\/api\/v1\/(?:namespaces\/[^/]+\/)?agents(?:\?|$)/;
      const failAgents = async (route) => {
        if (route.request().method() === 'GET') {
          await route.fulfill({
            status: 500,
            contentType: 'application/json',
            body: JSON.stringify({ error: 'simulated 500' }),
          });
        } else {
          await route.fallback();
        }
      };
      await h.allowExpectedError({ status: 500, urlPattern: agentsListPattern }, async () => {
        await page.route(agentsListPattern, failAgents);
        try {
          await page.goto(`${ctx.baseUrl}/agents`, { waitUntil: 'domcontentloaded' });
          await page.getByText(/Error loading agents|error|failed|500/i).first().waitFor({ state: 'visible', timeout: 15000 });
          const body = await page.locator('body').innerText();
          h.assert(/error|failed|500/i.test(body), 'Expected error banner on 500 response');
        } finally {
          await page.unroute(agentsListPattern, failAgents);
        }
      });
    });
  }
}

module.exports = runSection;
