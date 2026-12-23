// Teams and Projects pages: list, detail (members/topology/health), and the
// Project create/detail/edit/delete round-trip. Teams are computed from Agents
// (no dedicated create form in the dashboard), so the teams cases assert what
// exists and document the absence of a team create form.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_teams_list_page', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/teams`);
    await page.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const card = page.locator('a[href$="/teams/default/core-team"]');
    await card.first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/Teams of Agents that collaborate on shared work\./.test(body), 'Expected teams subtitle');
    h.assert((await card.count()) > 0, 'Expected a team card linking to the team detail page');
    h.assert(/core-team/.test(await card.first().innerText()), 'Expected the team group name on the card');
    h.assert(/Members/.test(body) && /Health/.test(body), 'Expected Members and Health rows on the team card');
    h.assert(/Orchestrators/.test(body), 'Expected an Orchestrators count on the team card');
  });

  await h.step('ui_teams_detail_members', async () => {
    await page.goto(`${ctx.baseUrl}/teams/${ns}/core-team`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^core-team$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/3 members/.test(body), 'Expected the member count subtitle');
    h.assert((await page.getByRole('heading', { name: /^Agents$/ }).count()) > 0, 'Expected the Agents table section');
    h.assert((await page.getByRole('heading', { name: /^Topology$/ }).count()) > 0, 'Expected the Topology section');
    const table = page.locator('table').first();
    await table.waitFor({ state: 'visible', timeout: 10000 });
    const headers = await table.locator('thead th').allInnerTexts();
    const headerText = headers.join(' ');
    h.assert(/Name/i.test(headerText) && /Role/i.test(headerText) && /Status/i.test(headerText) && /Engine/i.test(headerText),
      `Expected Name/Role/Status/Engine columns in Agents table, got: ${headerText}`);
    const rows = table.locator('tbody tr');
    h.assert((await rows.count()) >= 3, 'Expected at least 3 member rows in the Agents table');
    for (const member of ['orch-antigravity', 'worker-opencode', 'worker-claude']) {
      const link = table.locator(`a[href="/agents/${ns}/${member}"]`);
      h.assert((await link.count()) > 0, `Expected a link to member ${member}`);
    }
    const tableText = await table.innerText();
    h.assert(/\borchestrator\b/i.test(tableText) && /\bworker\b/i.test(tableText),
      'Expected both orchestrator and worker roles in the Agents table');
    const sessionLink = page.locator(`a[href*="?session=session-orch-01"]`);
    h.assert((await sessionLink.count()) > 0, 'Expected the orchestrator session link in the topology');
    h.assert(/job-running-01/.test(body), 'Expected the session job listed under the session node');
  });

  await h.step('ui_teams_detail_health_and_jobs', async () => {
    const body = await page.locator('body').innerText();
    h.assert(/Healthy/.test(body), 'Expected the team health to be Healthy');
    h.assert(/Running jobs/i.test(body) && /Queued jobs/i.test(body) && /Adopted jobs/i.test(body), 'Expected the job stat cards');
    const rowTexts = await page.locator('table tbody tr').allInnerTexts();
    const hasReadyActiveMember = rowTexts.some((t) => /\bReady\b/.test(t) && /\b1 active job\b/.test(t));
    h.assert(hasReadyActiveMember, `Expected a Ready member row with 1 active job, got rows: ${JSON.stringify(rowTexts)}`);
  });

  await h.step('ui_teams_create_form', async () => {
    // Teams are computed from Agents; the dashboard has no team create form.
    await page.goto(`${ctx.baseUrl}/teams`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const createBtn = page.getByRole('button', { name: /New Team|Create Team/i });
    h.assert((await createBtn.count()) === 0, 'Expected no team create form (teams are computed from Agents)');
  });

  await h.step('ui_projects_list_page', async () => {
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    const defaultCard = page.locator(`a[href$="/projects/${ns}/default"]`);
    const webAppCard = page.locator(`a[href$="/projects/${ns}/web-app"]`);
    await defaultCard.first().waitFor({ state: 'visible', timeout: 10000 });
    await webAppCard.first().waitFor({ state: 'visible', timeout: 10000 });
    const defaultText = (await defaultCard.first().textContent()) || '';
    const webAppText = (await webAppCard.first().textContent()) || '';
    h.assert(/Default Workspace/.test(defaultText), 'Expected the default project display name');
    h.assert(/Web App/.test(webAppText), 'Expected the web-app project display name');
    h.assert(/1 context\(s\) · 1 agent\(s\)/.test(defaultText), 'Expected the default project context/agent counts');
    h.assert(/1 context\(s\) · 0 agent\(s\)/.test(webAppText), 'Expected the web-app project context/agent counts');
  });

  await h.step('ui_projects_create_form', async () => {
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('link', { name: 'Create Project' }).click();
    await page.waitForURL(`${ctx.baseUrl}/projects/create`, { timeout: 10000 });
    await page.getByRole('heading', { name: /^New Project$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await expandAllSections(page);
    const nsSelect = page.locator('#namespace');
    if (await nsSelect.isVisible().catch(() => false)) {
      await nsSelect.click();
      await page.locator('[role="listbox"] [role="option"]', { hasText: ns }).first().click();
    }
    const nameInput = page.locator('#name');
    const displayInput = page.locator('#project-displayName');
    await nameInput.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await nameInput.count()) > 0, 'Expected the project name field');
    h.assert((await displayInput.count()) > 0, 'Expected the display name field');
    h.assert((await page.getByRole('button', { name: 'Cancel' }).count()) > 0 || (await page.getByRole('link', { name: 'Cancel' }).count()) > 0, 'Expected a Cancel action');
    h.assert((await page.getByRole('button', { name: 'Create Project', exact: true }).count()) > 0, 'Expected a Create Project button');
    await nameInput.fill('ui-demo');
    await displayInput.fill('UI Demo');
    await page.getByRole('button', { name: 'Create Project', exact: true }).click();
    await page.waitForURL(`${ctx.baseUrl}/projects/${ns}/ui-demo`, { timeout: 10000 });
    await page.getByRole('heading', { name: /^UI Demo$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
    const created = page.locator('a[href$="/projects/default/ui-demo"]');
    await created.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert(/UI Demo/.test(await created.first().innerText()), 'Expected the created project to appear in the list');
  });

  await h.step('ui_projects_detail_page', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /^Web App$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await page.getByRole('link', { name: 'Projects', exact: true }).count()) > 0, 'Expected Projects breadcrumb link');
    h.assert((await page.getByRole('button', { name: 'Delete Project' }).count()) > 0, 'Expected Delete Project');
    h.assert((await page.getByRole('link', { name: 'Edit', exact: true }).count()) > 0, 'Expected an Edit link to the unified edit page');
    h.assert((await page.getByRole('button', { name: 'Settings' }).count()) === 0, 'Expected no separate Settings tab (one edit page)');
  });

  await h.step('ui_projects_edit_form', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app/edit`, { waitUntil: 'domcontentloaded' });
    await expandAllSections(page);
    const displayName = page.locator('#project-displayName');
    await displayName.waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await displayName.inputValue()) === 'Web App', 'Expected the display name to be pre-filled');
    await displayName.fill('Web App Updated');
    await page.getByRole('button', { name: 'Save Changes' }).click();
    await page.getByRole('heading', { name: /^Web App Updated$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_projects_delete_confirm', async () => {
    await page.goto(`${ctx.baseUrl}/projects/${ns}/web-app`, { waitUntil: 'domcontentloaded' });
    await page.getByRole('heading', { name: /Web App/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Delete Project' }).click();
    // Deleting a project asks for confirmation; confirm inside the dialog.
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete Project' }).first().click();
    await page.waitForURL(`${ctx.baseUrl}/projects`, { timeout: 10000 });
    const webAppLink = page.locator('a[href$="/projects/default/web-app"]');
    h.assert((await webAppLink.count()) === 0, 'Expected the deleted project to be gone from the list');
  });
}

module.exports = runSection;
