// Logs by plane: the agent detail Logs tab shows the structured control-plane
// viewer (search, next-error, wrap, follow-tail, download, per-kind colours,
// collapsible tool/reasoning entries, clickable job links); the job detail page
// gates its tabs on phase (a lost job hides transcript/diff/files/todo/logs).
// The job-detail Logs tab streams over SSE and is intentionally not opened.

const { gotoAndWaitReady } = require('../lib');

async function openAgentControlLogs(page, h, ctx) {
  await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ctx.ns}/orch-antigravity`);
  await page.getByRole('heading', { name: /^orch-antigravity$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
  await page.getByRole('button', { name: 'Logs', exact: true }).first().click();
  await page.locator('[data-log-kind]').first().waitFor({ state: 'visible', timeout: 10000 });
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_logs_agent_tab_control_plane', async () => {
    await openAgentControlLogs(page, h, ctx);
    h.assert((await page.locator('[data-log-kind]').count()) >= 1, 'Expected control-plane log entries to render');
    h.assert((await page.locator('input[aria-label="Search logs"]').count()) > 0, 'Expected the log search field');
    h.assert((await page.getByRole('button', { name: 'Download' }).count()) > 0, 'Expected a Download button');
    h.assert((await page.locator('input[placeholder="Filter by job ID..."]').count()) > 0, 'Expected the job ID filter');
    h.assert((await page.locator('select[aria-label="Filter by level"]').count()) > 0, 'Expected the level filter');
    const body = await page.locator('body').innerText();
    h.assert(!/No control-plane log events\./.test(body), 'Expected log entries, not the empty message');
  });

  await h.step('ui_logs_job_tab_transcript_only', async () => {
    // A completed job exposes every tab.
    await page.goto(`${ctx.baseUrl}/jobs/${ns}/job-completed-02`, { waitUntil: 'domcontentloaded' });
    const nav = page.locator('nav[aria-label="Tabs"]');
    await nav.first().waitFor({ state: 'visible', timeout: 10000 });
    for (const tab of ['Overview', 'Diff', 'Files', 'Todo', 'Transcript', 'Logs']) {
      h.assert((await nav.getByRole('button', { name: tab, exact: true }).count()) > 0, `Expected the ${tab} tab on a completed job`);
    }
    h.assert((await page.getByRole('button', { name: 'Raw', exact: true }).count()) > 0, 'Expected the Raw button on a completed job');
    // A lost job keeps only Overview and the Raw header button.
    await page.goto(`${ctx.baseUrl}/jobs/${ns}/job-lost-03`, { waitUntil: 'domcontentloaded' });
    await page.locator('nav[aria-label="Tabs"]').first().waitFor({ state: 'visible', timeout: 10000 });
    for (const tab of ['Overview']) {
      h.assert((await nav.getByRole('button', { name: tab, exact: true }).count()) > 0, `Expected the ${tab} tab on a lost job`);
    }
    h.assert((await page.getByRole('button', { name: 'Raw', exact: true }).count()) > 0, 'Expected the Raw button on a lost job');
    for (const tab of ['Diff', 'Files', 'Todo', 'Transcript', 'Logs']) {
      h.assert((await nav.getByRole('button', { name: tab, exact: true }).count()) === 0, `Expected the ${tab} tab to be hidden on a lost job`);
    }
  });

  await h.step('ui_logs_transcript_and_report_readable', async () => {
    await page.goto(`${ctx.baseUrl}/jobs/${ns}/job-completed-02`, { waitUntil: 'domcontentloaded' });
    const nav = page.locator('nav[aria-label="Tabs"]');
    await nav.first().waitFor({ state: 'visible', timeout: 10000 });
    await nav.getByRole('button', { name: 'Transcript', exact: true }).click();
    await page.getByText('Inspecting the repository and its API route table now.').waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await page.getByText('read_file', { exact: true }).count()) === 1, 'Expected one row for the tool call and its result');
    await page.getByRole('heading', { name: 'Audit complete' }).waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Show Raw' }).click();
    await page.getByText('Step 1 completed').waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_logs_color_coded_kinds_distinct', async () => {
    await openAgentControlLogs(page, h, ctx);
    const kinds = await page.locator('[data-log-kind]').evaluateAll((entries) =>
      [...new Set(entries.map((e) => e.getAttribute('data-log-kind')))],
    );
    h.assert(kinds.length >= 3, `Expected at least 3 distinct log kinds, got ${kinds.length}`);
    const colors = await page.locator('[data-log-kind]').evaluateAll((entries) =>
      [...new Set(entries.map((e) => e.style.color || getComputedStyle(e).color))],
    );
    h.assert(colors.length >= 2, `Expected distinct colours across kinds, got ${colors.length}`);
  });

  await h.step('ui_logs_collapsible_tools_and_folded_reasoning', async () => {
    await openAgentControlLogs(page, h, ctx);
    // Each entry's first button is the job link, so target the fold button
    // directly by its label.
    const reasoning = page.locator('[data-log-kind="reasoning"]').first();
    h.assert((await reasoning.count()) > 0, 'Expected a reasoning entry');
    h.assert(
      /Expand/.test(await reasoning.locator('button', { hasText: /Collapse|Expand/ }).first().innerText()),
      'Expected the reasoning entry to be folded by default',
    );
    const toolCall = page.locator('[data-log-kind="tool_call"]').first();
    h.assert((await toolCall.count()) > 0, 'Expected a tool call entry');
    h.assert(
      /Collapse/.test(await toolCall.locator('button', { hasText: /Collapse|Expand/ }).first().innerText()),
      'Expected the tool call entry to be open by default',
    );
  });

  await h.step('ui_logs_search_jump_error_follow_tail', async () => {
    await openAgentControlLogs(page, h, ctx);
    const nextError = page.getByRole('button', { name: /Next error \(\d+\)/ });
    h.assert((await nextError.count()) > 0, 'Expected a Next error button');
    h.assert(await nextError.first().isEnabled(), 'Expected Next error to be enabled when errors exist');
    await nextError.first().click();
    const search = page.locator('input[aria-label="Search logs"]');
    const total = await page.locator('[data-log-kind]').count();
    await search.fill('read_file');
    const filtered = await page.locator('[data-log-kind]').count();
    h.assert(filtered >= 1 && filtered < total, `Expected search to narrow ${total} entries to ${filtered}`);
    await search.fill('');
    const pauseTail = page.getByRole('button', { name: 'Pause tail' });
    h.assert((await pauseTail.count()) > 0, 'Expected follow-tail to be active by default');
    await pauseTail.click();
    h.assert((await page.getByRole('button', { name: 'Follow tail' }).count()) > 0, 'Expected the tail to pause after the toggle');
  });

  await h.step('ui_logs_prefiltered_link_from_job', async () => {
    await openAgentControlLogs(page, h, ctx);
    const jobLink = page.locator('[data-log-kind] button', { hasText: 'job-running-01' });
    h.assert((await jobLink.count()) > 0, 'Expected a clickable job link in the control-plane viewer');
  });
}

module.exports = runSection;
