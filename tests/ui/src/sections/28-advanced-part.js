// The "Advanced" rule of the create and edit forms.
//
// Every form shows the usual fields of a section first and stands everything
// else in a closed part named "Advanced" inside that section. This suite
// checks, for every form, on the desktop and the phone project widths:
// the section shows its first-level fields, the Advanced part is closed at
// first, it opens by click and by keyboard, it shows the number of set
// values after a field is filled, it keeps its state after a reload, and no
// section is titled "Advanced". For the Agent form it additionally checks
// that the part opens by itself when a field in it is wrong at submit, and
// that a value typed in it reaches the API.

const {
  gotoAndWaitReady,
  openAdvanced,
  openCollapsible,
  isCollapsibleOpen,
  advancedBadge,
  resetFormState,
} = require('../lib');

// One entry per form. `topField` is a first-level field of the section that
// carries the Advanced part under test, `part` is the element id of the
// Advanced part and `fill` is one field in it whose value counts as set.
// `partAncestors` lists the sections that contain the part, outermost
// first; they are opened before the checks.
const forms = [
  {
    key: 'agent',
    label: 'Agent',
    url: '/agents/create',
    topField: '#agent-engine',
    part: 'section-engine-advanced',
    partAncestors: ['section-engine'],
    fill: ['#agent-workspace-dir', '/work/advanced'],
  },
  {
    key: 'agent_template',
    label: 'Agent Template',
    url: '/templates/create',
    topField: '#engine',
    part: 'section-engine-advanced',
    partAncestors: ['section-engine'],
    fill: ['#workspaceDir', '/work/advanced'],
  },
  {
    key: 'job',
    label: 'Job',
    url: '/jobs/create',
    topField: '#displayName',
    part: 'section-basics-advanced',
    partAncestors: ['section-basics'],
    fill: ['#name', 'ui-advanced-job'],
  },
  {
    key: 'cron_job',
    label: 'Cron Job',
    url: '/cronjobs/create',
    topField: '#name',
    part: 'section-schedule-advanced',
    partAncestors: ['section-schedule'],
    fill: ['#startingDeadlineSeconds', '300'],
  },
  {
    key: 'session',
    label: 'Session',
    url: '/sessions/create',
    topField: '#session-display-name',
    part: 'section-session-advanced',
    partAncestors: ['section-session'],
    fill: ['#session-name', 'ui-advanced-session'],
  },
  {
    key: 'project',
    label: 'Project',
    url: '/projects/create',
    topField: '#hindsight-bank',
    part: 'project-hindsight-advanced',
    partAncestors: ['section-spec', 'project-sub-hindsight'],
    fill: ['#hindsight-tag', 'backend'],
  },
  {
    key: 'cluster_config',
    label: 'Cluster Configuration',
    url: '/config#settings',
    topField: '#cfg-wd-model',
    part: 'section-worker-defaults-advanced',
    partAncestors: ['section-worker-defaults'],
    fill: ['#cfg-wd-gc', '7'],
  },
];

// The "N Set" badge value of an Advanced part; 0 while the badge is absent.
async function badgeCount(page, partId) {
  const badge = advancedBadge(page, partId);
  if ((await badge.count()) === 0) return 0;
  const m = /(\d+)\s+Set/.exec((await badge.first().innerText()).trim());
  return m ? Number(m[1]) : 0;
}

// Start the form with no remembered open states, so the Advanced parts are
// closed at first.
async function freshForm(page, ctx, url) {
  await gotoAndWaitReady(page, `${ctx.baseUrl}${url}`);
  await resetFormState(page);
  await page.reload();
  await gotoAndWaitReady(page, `${ctx.baseUrl}${url}`);
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  for (const form of forms) {
    await h.step(`ui_advanced_${form.key}_rule`, async () => {
      await freshForm(page, ctx, form.url);

      // The section shows its first-level fields.
      for (const id of form.partAncestors) {
        await openCollapsible(page, id);
      }
      await page.locator(form.topField).first().waitFor({ state: 'visible', timeout: 10000 });

      // The Advanced part stands in the section and is closed at first.
      const partButton = page.locator(`section#${form.part} > button`);
      await partButton.first().waitFor({ state: 'visible', timeout: 10000 });
      h.assert(
        (await partButton.first().getAttribute('aria-expanded')) === 'false',
        `The Advanced part of ${form.label} must be closed at first`,
      );
      h.assert(
        await page.locator(`#${form.part}-content`).isHidden(),
        `The Advanced part of ${form.label} must be hidden at first`,
      );

      // It opens by click.
      await partButton.first().click();
      h.assert(
        (await partButton.first().getAttribute('aria-expanded')) === 'true',
        `The Advanced part of ${form.label} must open by click`,
      );
      await page.locator(`#${form.part}-content`).waitFor({ state: 'visible', timeout: 5000 });

      // It opens by keyboard.
      await partButton.first().click();
      await page.locator(`#${form.part}-content`).waitFor({ state: 'hidden', timeout: 5000 });
      await partButton.first().focus();
      await page.keyboard.press('Enter');
      h.assert(
        (await partButton.first().getAttribute('aria-expanded')) === 'true',
        `The Advanced part of ${form.label} must open by keyboard`,
      );

      // It shows the number of set values after a field is filled.
      const before = await badgeCount(page, form.part);
      await page.locator(form.fill[0]).first().fill(form.fill[1]);
      const after = await badgeCount(page, form.part);
      h.assert(after === before + 1, `The Advanced part of ${form.label} must count the new value: ${before} -> ${after}`);

      // It keeps its state after a reload.
      await page.reload();
      await gotoAndWaitReady(page, `${ctx.baseUrl}${form.url}`);
      await partButton.first().waitFor({ state: 'attached', timeout: 10000 });
      h.assert(
        await isCollapsibleOpen(page, form.part),
        `The Advanced part of ${form.label} must stay open after a reload`,
      );

      // No section is titled "Advanced".
      const sectionTitles = await page.evaluate(() =>
        [...document.querySelectorAll('form section[data-collapsible-level="section"] > button span')]
          .map((el) => el.textContent.trim()),
      );
      h.assert(
        !sectionTitles.includes('Advanced'),
        `No section of the ${form.label} form may be titled Advanced, got: ${sectionTitles.join(', ')}`,
      );
    });
  }

  // A wrong value in the Agent Advanced part opens it by itself at submit.
  await h.step('ui_advanced_agent_opens_on_submit_error', async () => {
    await freshForm(page, ctx, forms[0].url);
    await openCollapsible(page, 'section-engine');
    await openAdvanced(page, 'section-engine-advanced', ['section-engine']);
    await page.locator('#agent-workspace-dir').first().fill('relative/path');

    await page.locator('section#section-engine-advanced > button').first().click();
    await page.locator('#section-engine-advanced-content').waitFor({ state: 'hidden', timeout: 5000 });

    await page.locator('form button[type="submit"]').first().click();
    const error = page.getByText('Workspace directory must be an absolute path starting with /.', { exact: false });
    await error.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(
      (await page.locator('section#section-engine-advanced > button').first().getAttribute('aria-expanded')) === 'true',
      'The Advanced part must open by itself when its field is wrong at submit',
    );
  });

  // A value typed in an Agent Advanced part reaches the API.
  await h.step('ui_advanced_agent_values_reach_the_api', async () => {
    const ns = ctx.ns;
    await freshForm(page, ctx, forms[0].url);

    let createBody = null;
    const pattern = `**/api/v1/namespaces/${ns}/agents`;
    await page.route(pattern, async (route) => {
      if (route.request().method() === 'POST') {
        createBody = route.request().postDataJSON();
      }
      await route.fallback();
    });

    await page.locator('#agent-name').first().fill('ui-adv-agent');
    await page.locator('#agent-namespace').first().click();
    await page.getByRole('option', { name: ns, exact: true }).first().click();
    await page.locator('#agent-namespace').first().waitFor({ state: 'visible', timeout: 5000 });

    // The projects and teams of the picked namespace must be loaded first.
    await openCollapsible(page, 'section-projects-team');
    await page.waitForFunction(
      () => {
        const el = document.getElementById('agent-team');
        return !!el && el.textContent.includes('Select team...');
      },
      undefined,
      { timeout: 10000 },
    );

    await page.locator('#agent-projects').first().click();
    await page.locator('[data-portal="true"] button').filter({ hasText: /^web-app$/ }).first().click();
    await page.locator('#agent-team').first().click();
    await page.getByRole('option', { name: 'core-team', exact: true }).first().click();

    await openAdvanced(page, 'section-sessions-advanced', ['section-sessions']);
    await page.locator('#orch-a2a-port').first().fill('4097');
    await openAdvanced(page, 'section-standby-lifecycle-advanced', ['section-standby-lifecycle']);
    await page.locator('#agent-update-max-wait').first().fill('90m');

    await page.locator('form button[type="submit"]').first().click();
    await page.waitForTimeout(1500);
    await page.unroute(pattern);

    h.assert(createBody !== null, 'The form must send the agent to the API');
    h.assert(
      createBody?.spec?.sessions?.a2a?.port === 4097,
      `The A2A port typed in the Advanced part must reach the API, got ${JSON.stringify(createBody?.spec?.sessions)}`,
    );
    h.assert(
      createBody?.spec?.updatePolicy?.maxWait === '90m',
      `The maximum update delay typed in the Advanced part must reach the API, got ${JSON.stringify(createBody?.spec?.updatePolicy)}`,
    );
  });
}

module.exports = runSection;
