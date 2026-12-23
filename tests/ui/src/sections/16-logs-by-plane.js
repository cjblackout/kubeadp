// Logs by plane: the agent detail Logs tab shows the pod log viewer only
// (the structured control-plane entries live on the system Logs page, covered
// by section 23); the job detail page gates its tabs on phase (a lost job
// hides transcript/diff/files/todo/logs).
// The job-detail Logs tab streams over SSE and is intentionally not opened.

const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_logs_agent_tab_pod_log_only', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/orch-antigravity`);
    await page.getByRole('heading', { name: /^orch-antigravity$/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Logs', exact: true }).first().click();
    await page.locator('[data-testid="agent-pod-logs-viewer"]').waitFor({ state: 'visible', timeout: 10000 });
    h.assert(
      (await page.getByText('No pods found for this agent.').count()) > 0,
      'Expected the pod log viewer empty state (no fixture pods)',
    );
    h.assert(
      (await page.locator('[data-log-kind]').count()) === 0,
      'Expected no control-plane entries on the agent detail page',
    );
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
}

module.exports = runSection;
