// Run settings (contexts, skills, MCP servers, instructions, sandbox grants)
// are entered on the Project, Job, Cron Job, and Agent Session forms and shown
// with their source on the Job and Agent Session detail pages.
const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function sectionTitles(page) {
  return page.locator('form section > button[aria-expanded] span.font-display').allInnerTexts();
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_job_form_run_settings_sections', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/create`);
    await expandAllSections(page);
    const titles = await sectionTitles(page);
    for (const t of ['Skills', 'MCP Servers', 'Instructions']) {
      h.assert(titles.includes(t), `Job form must have a ${t} section, got: ${titles.join(', ')}`);
    }
    h.assert(titles.includes('Sandbox Grants'), 'Job form must always show the Sandbox Grants section');

    // The sandbox select stands in the Execution part of Model and Execution.
    await page.getByLabel('Engine Sandbox', { exact: true }).click();
    await page.getByRole('option', { name: 'On', exact: true }).click();
    const titles2 = await sectionTitles(page);
    h.assert(titles2.includes('Sandbox Grants'), 'Sandbox Grants section must stay visible when the sandbox is on');

    const grantsHeader = page.locator('form section > button[aria-expanded]', { hasText: 'Sandbox Grants' });
    if ((await grantsHeader.getAttribute('aria-expanded')) === 'false') {
      await grantsHeader.click();
    }
    for (const ph of ['/opt/tools', '/workspace/cache']) {
      h.assert((await page.getByPlaceholder(ph).count()) > 0, `Sandbox Grants must offer ${ph}`);
    }
  });

  await h.step('ui_cronjob_form_run_settings_sections', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/cronjobs/create`);
    await expandAllSections(page);
    const titles = await sectionTitles(page);
    for (const t of ['Skills', 'MCP Servers', 'Instructions', 'Sandbox Grants']) {
      h.assert(titles.includes(t), `Cron Job form must have a ${t} section, got: ${titles.join(', ')}`);
    }
  });

  await h.step('ui_session_form_run_settings_sections', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions/create`);
    await expandAllSections(page);
    const titles = await sectionTitles(page);
    for (const t of ['Contexts', 'Skills', 'MCP Servers', 'Sandbox Grants']) {
      h.assert(titles.includes(t), `Session form must have a ${t} section, got: ${titles.join(', ')}`);
    }
  });

  await h.step('ui_project_form_run_settings_sections', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/projects/create`);
    await page.getByRole('button', { name: /MCP Servers \(0\)/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await page.getByRole('button', { name: /MCP Servers \(0\)/ }).count()) > 0, 'Project form must render an MCP Servers section');
    h.assert((await page.getByRole('button', { name: 'Instructions', exact: true }).count()) > 0, 'Project form must render an Instructions section');
    h.assert((await page.getByRole('button', { name: 'Sandbox Grants', exact: true }).count()) > 0, 'Project form must render a Sandbox Grants section');
  });

  await h.step('ui_job_detail_effective_settings', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/job-running-01`);
    await page.getByRole('heading', { name: 'Effective Settings' }).first().waitFor({ state: 'visible', timeout: 10000 });
    for (const col of ['Name', 'Type', 'Source']) {
      h.assert((await page.getByRole('columnheader', { name: col, exact: true }).count()) > 0, `Effective Settings table must have a ${col} column`);
    }
    const body = await page.locator('body').innerText();
    for (const src of ['Project', 'Agent', 'Job', 'Config']) {
      h.assert(new RegExp(`\\b${src}\\b`).test(body), `Effective Settings table must show the source ${src}`);
    }
    h.assert(/\bMCP Server\b/.test(body), 'Effective Settings table must list MCP server entries');
    h.assert(/\bContext\b/.test(body), 'Effective Settings table must list context entries');
  });
}

module.exports = runSection;
