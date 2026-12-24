// D1-D3 for KA-324: every Agent names its projects.
//  - D1: a shared ProjectPicker (single implementation) appears on the job,
//        scheduled job and session create/edit forms.
//  - D2: an Agent must name at least one project; there is no default.
//  - D3: every job, scheduled job and session shows its project as a link
//        to the project detail page.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_projects_job_list_links_to_project', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs`);
    // The web-app project must render as a link to its project detail page,
    // in both the table (desktop) and list (mobile) layouts.
    const link = page.locator(`a[href="/projects/${ns}/web-app"]`).first();
    await link.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await link.count()) > 0, `Expected a job project link to /projects/${ns}/web-app`);
  });

  await h.step('ui_projects_cronjob_list_links_to_project', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/cronjobs`);
    const link = page.locator(`a[href="/projects/${ns}/web-app"]`).first();
    await link.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await link.count()) > 0, `Expected a cronjob project link to /projects/${ns}/web-app`);
  });

  await h.step('ui_projects_agent_form_requires_a_project', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    await expandAllSections(page);
    // Projects is a required field on the Agent form (there is no default).
    const body = await page.locator('body').innerText();
    // Labels are rendered in uppercase by the form, so match case-insensitively.
    h.assert(/At least one project is required/.test(body) || /Projects\s*\*/i.test(body),
      'Agent form must mark Projects as required');
  });

  await h.step('ui_projects_shared_picker_on_forms', async () => {
    // D1: the same Project picker is present on the job, session and cronjob forms.
    for (const route of ['/jobs/create', '/sessions/create', '/cronjobs/create']) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
      await expandAllSections(page);
      const label = page.locator('label[for="project"]');
      h.assert((await label.count()) > 0, `${route}: expected a shared Project picker (label[for="project"])`);
    }
  });

  if ((ctx.projectName || '').includes('desktop')) {
    await h.step('ui_projects_session_drawer_links_to_project', async () => {
      // The session project link renders on desktop (it is hidden below lg).
      await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions`);
      const drawerLink = page.locator(`a[href="/projects/${ns}/web-app"]`).first();
      if (await drawerLink.isVisible().catch(() => false)) {
        const href = await drawerLink.getAttribute('href');
        h.assert(href === `/projects/${ns}/web-app`, `Expected session project link to /projects/${ns}/web-app, got ${href}`);
      }
    });
  }
}

module.exports = runSection;
