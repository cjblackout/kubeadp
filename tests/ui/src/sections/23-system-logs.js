// Covers the Logs page (/logs): the sidebar entry, the control-plane source
// list, one-shot rows, row expansion with additional fields, the level and
// search filters, the Follow toggle, and Previous Container availability
// based on the restart count of the selected source.

const { gotoAndWaitReady } = require('../lib');

const STEP_TIMEOUT = 20000;

async function runSection(page, h, ctx) {
  const { baseUrl } = ctx;

  await h.loginWithToken(page, baseUrl, ctx.token);

  // Single-namespace mode: the Agents group and the agent job/session links
  // only exist in a concrete namespace (the fixture agents live in ctx.ns).
  await page.context().addCookies([{ name: 'kubeadp_namespace', value: ctx.ns, url: baseUrl }]);

  await h.step('ui_logs_page_and_sidebar_entry', async () => {
    await gotoAndWaitReady(page, `${baseUrl}/logs`, { timeout: STEP_TIMEOUT });

    // The page renders a skeleton until the log-sources query resolves; the
    // heading, the controls and the sidebar entry all appear with it.
    const heading = page.getByRole('heading', { name: 'Logs', exact: true }).first();
    await heading.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });

    // The System section anchors at the bottom of the sidebar, outside the
    // main navigation element.
    const logsLink = page.locator('aside').first().getByRole('link', { name: 'Logs', exact: true });
    await logsLink.first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await logsLink.count()) > 0, 'Expected a Logs link in the sidebar');

    // The toolbar renders with the heading; wait for its first control so a
    // slow render cannot race the count checks of its siblings.
    await page.getByRole('button', { name: 'Source' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await page.getByRole('button', { name: 'Source' }).count()) > 0, 'Expected the Source select');
    h.assert((await page.getByRole('button', { name: 'Level' }).count()) > 0, 'Expected the Level select');
    h.assert((await page.getByRole('textbox', { name: 'Search log lines' }).count()) > 0, 'Expected the search field');
    h.assert((await page.getByRole('checkbox', { name: 'Follow', exact: true }).count()) > 0, 'Expected the Follow checkbox');
    h.assert(
      (await page.getByRole('checkbox', { name: 'Previous Container' }).count()) > 0,
      'Expected the Previous Container checkbox'
    );
    h.assert((await page.getByRole('button', { name: 'Download' }).count()) > 0, 'Expected the Download button');
  });

  await h.step('ui_logs_one_shot_rows_and_expansion', async () => {
    // Switch to one-shot mode so the row set is deterministic. The input is
    // visually hidden (sr-only), so the label toggles it.
    await page.getByText('Follow', { exact: true }).click();
    const rows = page.getByTestId('log-table').locator('tbody tr[role="button"]');
    await rows.filter({ hasText: 'Reconciling agent' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await rows.count()) >= 5, 'Expected the fixture log rows in the table');

    // Expand the error row to reveal the additional fields.
    const errorRow = rows.filter({ hasText: 'http request' }).first();
    await errorRow.click();
    await page.getByText('requestId', { exact: true }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await page.getByText('r-7', { exact: true }).count()) > 0, 'Expected requestId r-7 in the expanded row');
  });

  await h.step('ui_logs_level_filter', async () => {
    await page.getByRole('button', { name: 'Level' }).click();
    await page.getByRole('option', { name: 'Error', exact: true }).click();
    const rows = page.getByTestId('log-table').locator('tbody tr[role="button"]');
    await rows.filter({ hasText: 'Reconciling agent' }).first().waitFor({ state: 'hidden', timeout: STEP_TIMEOUT });
    h.assert(
      (await rows.filter({ hasText: 'Reconciling agent' }).count()) === 0,
      'Error level filter should hide the info rows'
    );
    await rows.filter({ hasText: 'http request' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert(
      (await rows.filter({ hasText: 'http request' }).count()) >= 1,
      'Error level filter should keep the error row'
    );
    // Reset to all levels.
    await page.getByRole('button', { name: 'Level' }).click();
    await page.getByRole('option', { name: 'All Levels', exact: true }).click();
    await rows.filter({ hasText: 'Reconciling agent' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
  });

  await h.step('ui_logs_search_filter', async () => {
    const search = page.getByRole('textbox', { name: 'Search log lines' });
    await search.fill('http request');
    const rows = page.getByTestId('log-table').locator('tbody tr[role="button"]');
    await rows.filter({ hasText: 'Reconciling agent' }).first().waitFor({ state: 'hidden', timeout: STEP_TIMEOUT });
    h.assert(
      (await rows.filter({ hasText: 'Reconciling agent' }).count()) === 0,
      'Search should hide non-matching rows'
    );
    h.assert(
      (await rows.filter({ hasText: 'http request' }).count()) === 2,
      'Search should keep both matching rows'
    );
    await search.fill('');
    await rows.filter({ hasText: 'Reconciling agent' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
  });

  await h.step('ui_logs_previous_container_availability', async () => {
    const previous = page.getByRole('checkbox', { name: 'Previous Container' });
    // The default source is the controller with 0 restarts: disabled.
    h.assert((await previous.isDisabled()) === true, 'Previous Container should be disabled for a source without restarts');

    // Switch to the tracker source (1 restart): enabled.
    await page.getByRole('button', { name: 'Source' }).click();
    await page.getByRole('option', { name: 'Tracker · kubeadp-tracker-bridge-5a6b7c8d9-ghi56' }).click();
    h.assert((await previous.isDisabled()) === false, 'Previous Container should be enabled for a source with restarts');
  });

  await h.step('ui_logs_agents_group', async () => {
    // The Source select offers an Agents group next to the Control Plane group.
    await page.getByRole('button', { name: 'Source' }).click();
    await page.getByRole('option', { name: 'All Agents' }).waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert(
      (await page.getByText('Agents', { exact: true }).count()) > 0,
      'Expected the Agents group in the Source select'
    );
    await page.getByRole('option', { name: 'All Agents' }).click();

    // The agent rows (and with them the Agent column) appear once the
    // per-agent entries have been fetched.
    await page
      .getByRole('columnheader', { name: 'Agent' })
      .first()
      .waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert(
      (await page.getByRole('columnheader', { name: 'Agent' }).count()) > 0,
      'Expected the Agent column in agent mode'
    );
    h.assert(
      (await page.getByRole('textbox', { name: 'Filter by job' }).count()) > 0,
      'Expected the job filter in agent mode'
    );
    h.assert(
      (await page.getByRole('textbox', { name: 'Filter by session' }).count()) > 0,
      'Expected the session filter in agent mode'
    );
    const rows = page.getByTestId('log-table').locator('tbody tr[role="button"]');
    await rows
      .filter({ hasText: 'Analyzing the dashboard header component.' })
      .first()
      .waitFor({ state: 'visible', timeout: STEP_TIMEOUT });

    // The Object cell links the control entry to its job by worker job id.
    h.assert(
      (await page.getByRole('cell').getByRole('button', { name: 'job-running-01' }).count()) > 0,
      'Expected a job link in the Object cell'
    );
  });

  await h.step('ui_logs_agent_tab_filters', async () => {
    await gotoAndWaitReady(page, `${baseUrl}/agents/${ctx.ns}/worker-opencode`);
    await page.getByRole('button', { name: 'Logs', exact: true }).first().click();
    const viewer = page.getByTestId('agent-pod-logs-viewer');
    await viewer.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    for (const label of ['Level', 'Component', 'Job or Session', 'Search messages']) {
      h.assert((await viewer.getByLabel(label).count()) > 0, `Expected the ${label} filter on the Logs tab of an agent`);
    }
    const rows = viewer.locator('tbody tr[role="button"]');
    await rows.filter({ hasText: 'listening' }).first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    await viewer.getByLabel('Search messages').fill('fetch failed');
    await rows.filter({ hasText: 'listening' }).first().waitFor({ state: 'hidden', timeout: STEP_TIMEOUT });
    h.assert((await rows.filter({ hasText: 'fetch failed' }).count()) > 0, 'Search should keep the matching row');
  });
}

module.exports = runSection;
