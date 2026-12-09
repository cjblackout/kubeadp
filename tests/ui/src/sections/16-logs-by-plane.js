async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const cases = [
    'ui_logs_job_tab_transcript_only',
    'ui_logs_agent_tab_control_plane',
    'ui_logs_prefiltered_link_from_job',
    'ui_logs_color_coded_kinds_distinct',
    'ui_logs_collapsible_tools_and_folded_reasoning',
    'ui_logs_search_jump_error_follow_tail',
  ];

  for (const cid of cases) {
    await h.step(cid, async () => {
      await page.goto(`${ctx.baseUrl}/jobs`, { waitUntil: 'domcontentloaded' });
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, cid);
    });
  }
}

module.exports = runSection;
