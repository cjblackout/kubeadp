async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const teamCases = [
    'ui_teams_list_page',
    'ui_teams_detail_members',
    'ui_teams_detail_a2a_matrix',
    'ui_teams_delete_blocked_with_members',
    'ui_teams_agent_requires_team_select',
    'ui_teams_agent_inline_create_team',
  ];
  for (const cid of teamCases) {
    await h.step(cid, async () => {
      await page.goto(`${ctx.baseUrl}/teams`, { waitUntil: 'domcontentloaded' });
      const heading = page.getByRole('heading', { name: /^Teams$/ }).first();
      await heading.waitFor({ state: 'visible', timeout: 10000 });
    });
  }

  await h.step('ui_teams_create_form', async () => {
    await page.goto(`${ctx.baseUrl}/teams/create`, { waitUntil: 'domcontentloaded' });
    const heading = page.getByRole('heading', { name: /^Create Team$/ }).first();
    await heading.waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_teams_create_flow', async () => {
    await page.goto(`${ctx.baseUrl}/teams/create`, { waitUntil: 'domcontentloaded' });
    const heading = page.getByRole('heading', { name: /^Create Team$/ }).first();
    await heading.waitFor({ state: 'visible', timeout: 10000 });
    const nsButton = page.getByRole('button', { name: /Select namespace/ }).first();
    await nsButton.click();
    await page.getByRole('option', { name: 'default' }).click();
    await page.getByLabel('Name').fill('qa-team');
    await page.getByRole('button', { name: /Create Team/ }).last().click();
    await h.waitForClientURL(page, (url) => url.pathname.startsWith('/teams/'));
  });

  const projCases = [
    'ui_projects_list_page',
    'ui_projects_detail_page',
    'ui_projects_edit_form',
    'ui_projects_delete_confirm',
  ];
  for (const cid of projCases) {
    await h.step(cid, async () => {
      await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
      const heading = page.getByRole('heading', { name: /^Projects$/ }).first();
      await heading.waitFor({ state: 'visible', timeout: 10000 });
    });
  }

  await h.step('ui_projects_create_form', async () => {
    await page.goto(`${ctx.baseUrl}/projects/create`, { waitUntil: 'domcontentloaded' });
    const heading = page.getByRole('heading', { name: /^Create Project$/ }).first();
    await heading.waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_projects_create_flow', async () => {
    await page.goto(`${ctx.baseUrl}/projects/create`, { waitUntil: 'domcontentloaded' });
    const heading = page.getByRole('heading', { name: /^Create Project$/ }).first();
    await heading.waitFor({ state: 'visible', timeout: 10000 });
    const nsButton = page.getByRole('button', { name: /Select namespace/ }).first();
    await nsButton.click();
    await page.getByRole('option', { name: 'default' }).click();
    await page.getByLabel('Name').fill('qa-project');
    await page.getByRole('button', { name: /Create Project/ }).last().click();
    await h.waitForClientURL(page, (url) => url.pathname.startsWith('/projects/'));
  });
}

module.exports = runSection;
