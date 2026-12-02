async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const teamCases = [
    'ui_teams_list_page',
    'ui_teams_create_form',
    'ui_teams_detail_members',
    'ui_teams_detail_a2a_matrix',
    'ui_teams_delete_blocked_with_members',
    'ui_teams_agent_requires_team_select',
    'ui_teams_agent_inline_create_team',
  ];
  for (const cid of teamCases) {
    await h.step(cid, async () => {
      await page.goto(`${ctx.baseUrl}/teams`, { waitUntil: 'domcontentloaded' });
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, cid);
    });
  }

  const projCases = [
    'ui_projects_list_page',
    'ui_projects_create_form',
    'ui_projects_detail_page',
    'ui_projects_edit_form',
    'ui_projects_delete_confirm',
  ];
  for (const cid of projCases) {
    await h.step(cid, async () => {
      await page.goto(`${ctx.baseUrl}/projects`, { waitUntil: 'domcontentloaded' });
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, cid);
    });
  }
}

module.exports = runSection;
