// Covers the Logs page (/logs) and the agent Logs tab: the shared read-only
// terminal screen (following by default, paused when the reader scrolls up or
// turns follow off — the stream stays open either way), the filter bar
// (source, level, object, job, session, time range, text plain/regex and
// field key=value, combined with AND), the removable chips, the URL state,
// the Previous Container toggle for a restarted control-plane pod, and the
// Agents source group with the unreachable-agent warning. The fixture streams
// the same lines for follow and one-shot, so a reconnect replays the tail
// and the screen deduplicates it.

const { gotoAndWaitReady } = require('../lib');

const STEP_TIMEOUT = 20000;

// Wait until the "shown of loaded lines" counter shows the exact expected text.
async function waitForCounter(page, expected, timeout = STEP_TIMEOUT) {
  await page.waitForFunction(
    (exp) => {
      const el = document.querySelector('[data-testid="log-line-count"]');
      return el && el.textContent === exp;
    },
    expected,
    { timeout },
  );
}

function hasChip(page, label) {
  return page.getByTestId('log-filter-chip').filter({ hasText: label });
}

// The filters take effect with Apply; it is disabled when nothing changed.
async function apply(page) {
  const button = page.getByRole('button', { name: 'Apply', exact: true });
  if (await button.isEnabled()) await button.click();
}

// The checkbox input is visually hidden: a user clicks its label.
function toggle(page, name) {
  return page.locator('label').filter({ hasText: new RegExp(`^${name}$`) }).first().click();
}

// A filter dropdown lists what the loaded lines name; Other takes a part of a name.
async function chooseOther(page, id, text) {
  await page.locator(`#${id}`).click();
  await page.getByRole('option', { name: 'Other', exact: true }).click();
  await page.getByLabel('Other value').fill(text);
}

async function runSection(page, h, ctx) {
  const { baseUrl } = ctx;
  const isMobile = ctx.projectName.startsWith('mobile');

  await h.loginWithToken(page, baseUrl, ctx.token);

  // Single-namespace mode: the Agents group and the agent job/session links
  // only exist in a concrete namespace (the fixture agents live in ctx.ns).
  await page.context().addCookies([{ name: 'kubeadp_namespace', value: ctx.ns, url: baseUrl }]);

  await h.step('ui_logs_page_and_controls', async () => {
    await gotoAndWaitReady(page, `${baseUrl}/logs`, { timeout: STEP_TIMEOUT });

    const heading = page.getByRole('heading', { name: 'Logs', exact: true }).first();
    await heading.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });

    // The System section anchors at the bottom of the sidebar.
    const logsLink = page.locator('aside').first().getByRole('link', { name: 'Logs', exact: true });
    h.assert((await logsLink.count()) > 0, 'Expected a Logs link in the sidebar');

    // The filter bar renders with the page; on phones the controls are folded
    // behind the Filters toggle and the counter stays visible.
    const bar = page.getByTestId('log-filter-bar');
    await bar.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    if (isMobile) {
      const filtersToggle = page.getByRole('button', { name: 'Filters', exact: true });
      await filtersToggle.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
      await filtersToggle.click();
    }

    // Default view: all control-plane sources (three pods in the fixture),
    // following, and the streamed lines loaded (six lines per pod) with no
    // active filters.
    const sourceButton = page.getByRole('button', { name: 'Source: Default' });
    await sourceButton.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await page.getByRole('button', { name: 'Level' }).count()) > 0, 'Expected the Level select');
    h.assert((await page.getByRole('button', { name: 'Time Range' }).count()) > 0, 'Expected the Time Range select');
    h.assert(/1000/.test(await page.locator('#log-max-lines').innerText()), 'Expected Max Lines with 1000');
    h.assert((await page.locator('#log-object').count()) > 0, 'Expected the Object filter');
    h.assert((await page.locator('#log-job').count()) > 0, 'Expected the Job filter');
    h.assert((await page.locator('#log-session').count()) > 0, 'Expected the Session filter');
    h.assert((await page.locator('#log-text').count()) > 0, 'Expected the Text filter');
    h.assert((await page.locator('#log-field').count()) > 0, 'Expected the Field filter');
    h.assert((await page.getByRole('checkbox', { name: 'Regex', exact: true }).count()) > 0, 'Expected the Regex toggle');
    h.assert((await page.getByRole('button', { name: 'Follow', exact: true }).count()) > 0, 'Expected the Follow toggle');
    // No single restarted control-plane pod is selected, so there is no
    // Previous Container toggle yet.
    h.assert((await page.getByRole('checkbox', { name: 'Previous Container', exact: true }).count()) === 0, 'Expected no Previous Container toggle by default');
    h.assert((await page.getByTestId('log-filter-chip').count()) === 0, 'Expected no filter chips by default');
    h.assert(await page.getByRole('button', { name: 'Clear', exact: true }).isDisabled(), 'Expected Clear disabled without a filter');

    const followState = page.getByTestId('log-follow-state');
    h.assert((await followState.textContent()) === 'Following', 'Expected the screen to follow by default');
    await waitForCounter(page, '18 of 18 lines');

    // The screen action buttons.
    h.assert((await page.getByRole('button', { name: 'Search', exact: true }).count()) > 0, 'Expected the Search button');
    h.assert((await page.getByRole('button', { name: 'Copy', exact: true }).count()) > 0, 'Expected the Copy button');
    h.assert((await page.getByRole('button', { name: 'Download', exact: true }).count()) > 0, 'Expected the Download button');
  });

  await h.step('ui_logs_pause_and_level_filter', async () => {
    // Turning follow off pauses the view only: the stream stays open and the
    // loaded lines remain. (Jump to End is only reachable when the screen is
    // scrolled up; the fixture lines fit the viewport, so the component tests
    // cover it.)
    await page.getByRole('button', { name: 'Follow', exact: true }).click();
    h.assert((await page.getByTestId('log-follow-state').textContent()) === 'Paused', 'Expected the paused state after turning follow off');
    await waitForCounter(page, '18 of 18 lines');

    // Minimum-level filter: only the error line of each pod stays.
    await page.getByRole('button', { name: 'Level' }).click();
    await page.getByRole('option', { name: 'Error', exact: true }).click();
    await apply(page);
    await waitForCounter(page, '3 of 18 lines');
    h.assert((await hasChip(page, 'Level: error').count()) === 1, 'Expected the Level chip');
    h.assert(page.url().includes('level=error'), 'Expected the level filter in the URL');

    // Removing the chip resets the filter.
    await hasChip(page, 'Level: error').click();
    await waitForCounter(page, '18 of 18 lines');
    h.assert(!page.url().includes('level=error'), 'Expected the level filter gone from the URL');
  });

  await h.step('ui_logs_text_object_field_and_regex', async () => {
    // Plain text filter over the line.
    await page.locator('#log-text').fill('http request');
    await apply(page);
    await waitForCounter(page, '6 of 18 lines');
    h.assert((await hasChip(page, 'Text: http request').count()) === 1, 'Expected the Text chip');
    await page.locator('#log-text').fill('');
    await apply(page);

    // Object filter: the reconciled agents and the event line.
    await chooseOther(page, 'log-object', 'agent');
    await apply(page);
    await waitForCounter(page, '9 of 18 lines');

    // The field filter ANDs with the object filter; the error line has a
    // requestId but no object, so nothing matches.
    await page.locator('#log-field').fill('requestId');
    await page.getByLabel('Field value').fill('r-7');
    await apply(page);
    await waitForCounter(page, '0 of 18 lines');
    h.assert((await hasChip(page, 'Field: requestId=r-7').count()) === 1, 'Expected the Field chip');

    // Removing the Object chip leaves the three error lines (one per pod).
    await hasChip(page, 'Object: agent').click();
    await waitForCounter(page, '3 of 18 lines');
    await hasChip(page, 'Field: requestId=r-7').click();
    await waitForCounter(page, '18 of 18 lines');

    // Regular expression over the object name.
    await page.locator('#log-text').fill('agent-[a-z]+');
    await apply(page);
    await toggle(page, 'Regex');
    await apply(page);
    await waitForCounter(page, '9 of 18 lines');
    h.assert((await hasChip(page, 'Text: /agent-[a-z]+/').count()) === 1, 'Expected the regex Text chip');

    // An invalid expression matches nothing and is marked.
    await page.locator('#log-text').fill('[unclosed');
    await apply(page);
    await page.getByText('Invalid regular expression').waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    await waitForCounter(page, '0 of 18 lines');
    await page.locator('#log-text').fill('');
    await apply(page);
    await toggle(page, 'Regex');
    await apply(page);
    await waitForCounter(page, '18 of 18 lines');
  });

  await h.step('ui_logs_time_range_and_clear', async () => {
    // The time range is a sinceSeconds window passed to the server and kept in
    // the link; the fixture ignores it, so the line count is unchanged.
    await page.getByRole('button', { name: 'Time Range' }).click();
    await page.getByRole('option', { name: 'Last 5 minutes', exact: true }).click();
    await apply(page);
    h.assert((await hasChip(page, 'Time: Last 5 minutes').count()) === 1, 'Expected the Time chip');
    h.assert(page.url().includes('range=5m'), 'Expected the range in the URL');
    await waitForCounter(page, '18 of 18 lines');

    await page.getByRole('button', { name: 'Clear', exact: true }).click();
    await waitForCounter(page, '18 of 18 lines');
    h.assert((await page.getByTestId('log-filter-chip').count()) === 0, 'Expected all chips cleared');
    for (const key of ['src', 'level', 'object', 'job', 'session', 'range', 'text', 're', 'fkey', 'fval']) {
      h.assert(!page.url().includes(`${key}=`), `Expected ${key} gone from the URL`);
    }
  });

  await h.step('ui_logs_single_source_and_previous_container', async () => {
    // Select the restarted Tracker pod only: the one-shot read now covers a
    // single source and the Previous Container toggle appears.
    await page.getByRole('button', { name: 'Source: Default' }).click();
    const trackerOption = page.getByRole('button', { name: 'Tracker · kubeadp-tracker-bridge-5a6b7c8d9-ghi56', exact: true });
    await trackerOption.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    await trackerOption.click();
    // The list stays open for several choices: close it like a user does.
    await page.keyboard.press('Escape');
    await apply(page);
    await page.getByRole('button', { name: 'Source: Tracker · kubeadp-tracker-bridge-5a6b7c8d9-ghi56', exact: true }).waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    await waitForCounter(page, '6 of 6 lines');
    h.assert((await hasChip(page, 'Source: Tracker').count()) === 1, 'Expected the Source chip');

    const previousToggle = page.getByRole('checkbox', { name: 'Previous Container', exact: true });
    await previousToggle.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    await toggle(page, 'Previous Container');
    await waitForCounter(page, '6 of 6 lines');
    h.assert(page.url().includes('prev=1'), 'Expected prev=1 in the URL');
    await toggle(page, 'Previous Container');
    await waitForCounter(page, '6 of 6 lines');

    // Back to the default control-plane selection.
    await hasChip(page, 'Source: Tracker').click();
    await waitForCounter(page, '18 of 18 lines');
  });

  await h.step('ui_logs_agents_group', async () => {
    // The Agents group offers All Agents: only the agent with a pod delivers
    // lines, the unreachable ones produce the warning.
    await page.getByRole('button', { name: 'Source: Default' }).click();
    await page.getByRole('button', { name: 'All Agents', exact: true }).click();
    await page.keyboard.press('Escape');
    await apply(page);
    await page.getByRole('button', { name: 'Source: All Agents', exact: true }).waitFor({ state: 'visible', timeout: STEP_TIMEOUT });

    // The three lines of the reachable agent (job wrk-job-101 belongs to
    // fixture job job-running-01, so the Job filter finds it).
    await waitForCounter(page, '3 of 3 lines');
    h.assert((await hasChip(page, 'Source: All Agents').count()) === 1, 'Expected the All Agents chip');

    const warning = page.getByText(/is not reachable\./);
    await warning.first().waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await warning.count()) >= 1, 'Expected the unreachable-agent warning');

    // Job filter over the linked job name (clearing it via the chip keeps the
    // All Agents source selection).
    await page.locator('#log-job').click();
    await page.getByRole('option', { name: 'job-running-01', exact: true }).click();
    await apply(page);
    await waitForCounter(page, '1 of 3 lines');
    await hasChip(page, 'Job: job-running-01').click();
    await waitForCounter(page, '3 of 3 lines');
  });

  await h.step('ui_logs_agent_tab', async () => {
    // The agent Logs tab reuses the same screen for the single agent source.
    await gotoAndWaitReady(page, `${baseUrl}/agents/${ctx.ns}/worker-opencode`, { timeout: STEP_TIMEOUT });
    const tabsNav = page.getByRole('navigation', { name: 'Tabs' });
    await tabsNav.getByRole('button', { name: 'Logs', exact: true }).click();

    const viewer = page.getByTestId('agent-pod-logs-viewer');
    await viewer.waitFor({ state: 'visible', timeout: STEP_TIMEOUT });
    h.assert((await viewer.getByTestId('log-follow-state').textContent()) === 'Following', 'Expected the agent Logs tab to follow by default');
    // The three lines of the agent's pod stream in while following.
    await waitForCounter(page, '3 of 3 lines');

    if (isMobile) {
      await page.getByRole('button', { name: 'Filters', exact: true }).click();
    }
    // Pausing keeps the stream open and the loaded lines.
    await page.getByRole('button', { name: 'Follow', exact: true }).click();
    h.assert((await viewer.getByTestId('log-follow-state').textContent()) === 'Paused', 'Expected the paused state after turning follow off');
    await waitForCounter(page, '3 of 3 lines');

    await page.locator('#log-text').fill('fetch failed');
    await apply(page);
    await waitForCounter(page, '1 of 3 lines');
    await page.locator('#log-text').fill('');
    await apply(page);
    await waitForCounter(page, '3 of 3 lines');
  });
}

module.exports = runSection;
