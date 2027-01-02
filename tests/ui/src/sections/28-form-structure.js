// The structure every create and edit form shares: the sections everybody fills
// in stand first and are always open, the optional ones are closed and say how
// many of their values are set. What is missing is named before the button,
// errors stand at their fields, and nothing typed gets lost.

const {
  gotoAndWaitReady,
  openCollapsible,
  closeCollapsible,
  isCollapsibleOpen,
  setBadge,
  resetFormState,
} = require('../lib');

// `first` is a field that must be visible at once, `section` an optional
// section and `fill` one field in it.
const forms = [
  { key: 'agent', url: '/agents/create', first: '#agent-name', section: 'section-image', fill: ['#workspaceDir', '/work/x'] },
  { key: 'agent_template', url: '/templates/create', first: '#name', section: 'section-image', fill: ['#workspaceDir', '/work/x'] },
  { key: 'job', url: '/jobs/create', first: '#job-description', section: 'section-hindsight', fill: ['#job-hindsight-query', 'recent failures'] },
  { key: 'cron_job', url: '/cronjobs/create', first: '#job-description', section: 'section-runs', fill: ['#startingDeadlineSeconds', '5'] },
  { key: 'session', url: '/sessions/create', first: '#session-displayName', section: 'section-lifecycle', fill: ['#session-hangTimeoutSecs', '90'] },
  { key: 'project', url: '/projects/create', first: '#project-displayName', section: 'section-hindsight', fill: ['#hindsight-tag', 'backend'] },
  { key: 'cluster_config', url: '/config#settings', first: '#cleanup-ttlSecondsAfterFinished', section: 'section-worker-defaults', fill: ['#workerDefaults-maxRuntime', '45'] },
];

async function badgeCount(page, id) {
  const badge = setBadge(page, id);
  if ((await badge.count()) === 0) return 0;
  return Number(/(\d+)\s+Set/.exec(await badge.first().innerText())?.[1] ?? 0);
}

async function freshForm(page, ctx, url) {
  await gotoAndWaitReady(page, `${ctx.baseUrl}${url}`);
  await resetFormState(page);
  await page.reload();
  await gotoAndWaitReady(page, `${ctx.baseUrl}${url}`);
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  for (const form of forms) {
    await h.step(`ui_form_structure_${form.key}`, async () => {
      await freshForm(page, ctx, form.url);
      await page.locator(form.first).waitFor({ state: 'visible', timeout: 10000 });
      const titles = await page.locator('form [data-section-title]').allInnerTexts();
      h.assert(!titles.includes('Advanced'), `No section may be titled Advanced, got: ${titles.join(', ')}`);

      // The sections to fill in come before the optional ones.
      const kinds = await page.locator('form section[data-collapsible-level="section"]').evaluateAll((all) =>
        all.map((s) => (s.querySelector(':scope > button[aria-expanded]') ? 'optional' : 'main')));
      h.assert(kinds[0] === 'main', 'The first section must be open without a toggle');
      h.assert(!kinds.slice(kinds.indexOf('optional')).includes('main'), `Main sections must come first, got: ${kinds.join(', ')}`);

      // An optional section starts closed and opens by click and by keyboard.
      h.assert(!(await isCollapsibleOpen(page, form.section)), `${form.section} must be closed at first`);
      await openCollapsible(page, form.section);
      await closeCollapsible(page, form.section);
      await page.locator(`section#${form.section} > button`).focus();
      await page.keyboard.press('Enter');
      h.assert(await isCollapsibleOpen(page, form.section), `${form.section} must open by keyboard`);

      const before = await badgeCount(page, form.section);
      await page.locator(form.fill[0]).fill(form.fill[1]);
      const after = await badgeCount(page, form.section);
      h.assert(after === before + 1, `${form.section} must count the new value: ${before} -> ${after}`);

      // Equal columns: the fields of a grid have the same width.
      const uneven = await page.locator('form .grid').evaluateAll((grids) =>
        grids.flatMap((grid) => {
          const cells = [...grid.children].filter((c) => c.offsetWidth > 0 && !/col-span/.test(c.className));
          const widths = cells.map((c) => c.offsetWidth);
          return widths.length > 1 && Math.max(...widths) - Math.min(...widths) > 2 ? [widths.join('/')] : [];
        }));
      h.assert(uneven.length === 0, `Fields of one row must be equally wide, got: ${uneven.join(', ')}`);
    });
  }

  await h.step('ui_form_names_what_is_missing', async () => {
    await freshForm(page, ctx, '/jobs/create');
    const open = page.getByTestId('form-open-fields');
    for (const field of ['Prompt', 'Agent', 'Project', 'Model']) {
      h.assert((await open.innerText()).includes(field), `Expected ${field} to be named as missing`);
    }
    await open.getByRole('button', { name: 'Prompt' }).click();
    // The form moves the focus after it has opened the section of the field.
    const led = await page.waitForFunction(() => document.activeElement?.id === 'job-description', null, { timeout: 5000 }).then(() => true, () => false);
    h.assert(led, 'The name of a missing field must lead to it');
    await page.keyboard.type('Check the links');
    h.assert(!(await open.innerText()).includes('Prompt'), 'A filled field is no longer missing');
  });

  await h.step('ui_form_error_opens_its_section', async () => {
    await freshForm(page, ctx, '/agents/create');
    await openCollapsible(page, 'section-image');
    await page.locator('#workspaceDir').fill('relative/path');
    await closeCollapsible(page, 'section-image');
    await page.locator('form button[type="submit"]').first().click();
    await page.locator('#section-image-content').getByText('An absolute path is required.').first().waitFor({ state: 'visible' });
  });

  await h.step('ui_form_keeps_an_entry_that_was_not_added', async () => {
    await freshForm(page, ctx, '/projects/create');
    await page.locator('#project-displayName').fill('Draft check');
    await page.getByRole('button', { name: '+ Add Context' }).click();
    await page.locator('#context-git-repository').fill('https://example.org/org/app.git');
    await page.locator('form button[type="submit"]').first().click();
    await page.getByText('The context has not been added. Add or cancel it first.').first().waitFor({ state: 'visible' });
    h.assert(page.url().endsWith('/projects/create'), 'The form must not be sent while an entry is open');
  });

  await h.step('ui_credentials_offer_known_values', async () => {
    const choose = async (id, option) => {
      await page.locator(`#${id}`).click();
      await page.getByRole('option', { name: option, exact: true }).click();
    };
    await freshForm(page, ctx, '/projects/create');
    await page.locator('#project-displayName').fill('Choices');
    if (await page.locator('#namespace').count()) await choose('namespace', ns);
    await openCollapsible(page, 'section-credentials');
    await page.getByRole('button', { name: '+ Add Credential' }).click();
    await page.locator('#credential-name').fill('github');
    await choose('credential-secret', 'github-token');
    await choose('credential-key', 'token');
    await page.locator('#credential-env').fill('GITHUB_TOKEN');
    await page.getByRole('button', { name: 'Add Credential', exact: true }).click();

    await page.getByRole('button', { name: '+ Add Credential' }).click();
    await choose('credential-type', 'External Secret');
    await page.locator('#external-name').fill('registry');
    await choose('external-store', 'openbao');
    await page.locator('#external-dataFrom').fill('team/registry');
    await page.getByRole('button', { name: 'Add Credential', exact: true }).click();

    const rows = await page.locator('#section-credentials table').first().innerText().catch(() => page.locator('form').innerText());
    for (const text of ['github-token/token', 'External Secret', 'openbao', 'choices-registry']) {
      h.assert(rows.includes(text), `Expected "${text}" in the credentials, got: ${rows}`);
    }
  });

  await h.step('ui_empty_lists_have_one_create_button', async () => {
    if (!ctx.fixtures || typeof ctx.fixtures !== 'object') return;
    ctx.fixtures.emptyMode = true;
    try {
      for (const path of ['/agents', '/jobs', '/sessions', '/cronjobs', '/templates', '/projects', '/teams', '/roles']) {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${path}`);
        const count = await page.locator(`main a[href$="${path}/create"]`).count();
        h.assert(count <= 1, `${path}: expected one create button, found ${count}`);
      }
    } finally {
      ctx.fixtures.emptyMode = false;
    }
  });

  await h.step('ui_project_edit_keeps_every_field', async () => {
    const pattern = `**/api/v1/namespaces/${ns}/projects/web-app`;
    let body = null;
    await page.route(pattern, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      body = route.request().postDataJSON();
      return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"Conflict"}' });
    });
    await h.allowExpectedError({ status: 409, urlPattern: /projects/ }, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/projects/${ns}/web-app/edit`);
      await page.locator('#project-description').fill('Only the description');
      await page.getByRole('button', { name: 'Save Changes' }).click();
      await page.waitForTimeout(1000);
    });
    await page.unroute(pattern);
    h.assert(
      JSON.stringify(body?.spec) === '{"description":"Only the description"}',
      `Expected only the changed field, got ${JSON.stringify(body)}`,
    );
  });

  await h.step('ui_agent_form_values_reach_the_api', async () => {
    await freshForm(page, ctx, '/agents/create');
    let created = null;
    const pattern = `**/api/v1/namespaces/${ns}/agents`;
    await page.route(pattern, async (route) => {
      if (route.request().method() === 'POST') created = route.request().postDataJSON();
      await route.fallback();
    });
    await page.locator('#agent-name').fill('ui-structure-agent');
    await page.locator('#agent-namespace').click();
    await page.getByRole('option', { name: ns, exact: true }).first().click();
    // The only team of the namespace is chosen by itself.
    await page.waitForFunction(() => document.getElementById('agent-team')?.textContent.includes('core-team'), undefined, { timeout: 10000 });
    await page.locator('#agent-projects').click();
    await page.locator('[data-portal="true"] button').filter({ hasText: /^(web-app|Web App.*)$/ }).first().click();
    await page.keyboard.press('Escape');
    await openCollapsible(page, 'section-messaging');
    await openCollapsible(page, 'section-messaging-advanced');
    await page.locator('#sessions-a2a-port').fill('4097');
    await openCollapsible(page, 'section-image');
    await page.locator('#updatePolicy-maxWait').fill('2');
    await page.locator('form button[type="submit"]').first().click();
    await page.waitForTimeout(1500);
    await page.unroute(pattern);
    h.assert(created?.spec?.sessions?.a2a?.port === 4097, `Expected the port in ${JSON.stringify(created?.spec?.sessions)}`);
    h.assert(created?.spec?.updatePolicy?.maxWait === '2h', `Expected the delay in ${JSON.stringify(created?.spec?.updatePolicy)}`);
  });
}

module.exports = runSection;
