// Search over all namespaces, the model dropdown, the sessions table, the job
// actions menu, and the questions before a job is stopped or a form is left.
const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_search_opens_an_object', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs`);
    await page.keyboard.press('Control+k');
    const box = page.getByRole('combobox', { name: 'Search all namespaces' });
    await box.waitFor({ state: 'visible', timeout: 10000 });
    await box.fill('worker-opencode');
    await page.getByRole('option', { name: /Agent.*worker-opencode/ }).first().waitFor({ state: 'visible', timeout: 10000 });
    await box.press('Enter');
    await page.waitForURL(new RegExp(`/agents/${ns}/worker-opencode$`), { timeout: 10000 });
  });

  await h.step('ui_search_nothing_found', async () => {
    await page.getByRole('button', { name: 'Search', exact: true }).first().click();
    const box = page.getByRole('combobox', { name: 'Search all namespaces' });
    await box.fill('no-such-object');
    await page.getByText('Nothing found.').waitFor({ state: 'visible', timeout: 10000 });
    await box.press('Escape');
    await box.waitFor({ state: 'hidden', timeout: 5000 });
  });

  await h.step('ui_model_dropdown_lists_the_models', async () => {
    // Under All Namespaces a form starts in the namespace chosen last.
    await page.evaluate((v) => localStorage.setItem('kubeadp:last-namespace', v), ns);
    for (const [path, id] of [
      [`/jobs/create?agent=${ns}/worker-opencode`, '#job-model'],
      ['/sessions/create', '#session-model'],
    ]) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${path}`);
      const trigger = page.locator(id);
      await trigger.waitFor({ state: 'visible', timeout: 10000 });
      if (await trigger.isDisabled()) {
        await page.locator('#session-agent').click();
        await page.getByRole('option', { name: 'orch-antigravity' }).first().click();
      }
      await page.waitForFunction((s) => !document.querySelector(s).disabled, id, { timeout: 10000 });
      await trigger.click();
      for (const name of [/Claude Opus/, /Gemini Helium/, /GPT-5/, /Other/]) {
        h.assert((await page.getByRole('option', { name }).count()) === 1, `Expected ${name} in the models of ${path}`);
      }
      await page.getByRole('option', { name: /Claude Opus/ }).click();
      h.assert(/Claude Opus/.test(await trigger.innerText()), 'Expected the chosen model in the box');
    }
  });

  await h.step('ui_leaving_a_changed_form_asks', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/create`);
    await page.locator('#description').fill('changed');
    await page.locator('form').getByRole('button', { name: 'Cancel', exact: true }).click();
    const dialog = page.getByRole('alertdialog');
    await dialog.getByRole('button', { name: 'Keep Editing' }).click();
    h.assert((await page.locator('#description').inputValue()) === 'changed', 'Expected the input to stay');
    await page.locator('form').getByRole('button', { name: 'Cancel', exact: true }).click();
    await dialog.getByRole('button', { name: 'Discard' }).click();
    await page.waitForURL((u) => !u.pathname.endsWith('/create'), { timeout: 10000 });
  });

  await h.step('ui_sessions_table', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions`);
    const row = page.locator('tr, li').filter({ hasText: 'session-orch-01' }).filter({ visible: true }).first();
    await row.waitFor({ state: 'visible', timeout: 10000 });
    await row.getByRole('button', { name: 'Delete session-orch-01' }).click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click();
    await page.getByRole('link', { name: /session-orch-01|Orch/ }).filter({ visible: true }).first().click();
    // The agent page opens the session and drops the parameter from the address.
    await page.waitForURL(/\/agents\//, { timeout: 10000 });
    await page.getByRole('button', { name: 'Stop session session-orch-01' }).waitFor({ state: 'visible', timeout: 10000 });
  });

  await h.step('ui_session_edit_and_no_dots_in_fields', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions`);
    await page.getByRole('link', { name: 'Edit session-orch-01' }).filter({ visible: true }).first().click();
    await page.getByRole('heading', { name: /Edit Session/ }).waitFor({ state: 'visible', timeout: 10000 });
    for (const path of ['/sessions', '/jobs/create', '/sessions/create', '/agents/create', '/logs']) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${path}`);
      const dotted = await page.locator('input, textarea').evaluateAll((els) =>
        els.map((e) => e.placeholder).filter((t) => /(\.\.\.|…)$/.test(t)));
      h.assert(dotted.length === 0, `Expected no dots in the text boxes of ${path}: ${dotted}`);
    }
  });

  await h.step('ui_job_stop_asks', async () => {
    const stops = [];
    page.on('request', (r) => {
      if (/\/jobs\/job-running-01\/stop$/.test(r.url())) stops.push(r.url());
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/job-running-01`);
    await page.getByRole('button', { name: 'Stop', exact: true }).first().click();
    const dialog = page.getByRole('alertdialog');
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    h.assert(stops.length === 0, 'Expected no stop before the question is answered');
    await page.getByRole('button', { name: 'Stop', exact: true }).first().click();
    await dialog.getByRole('button', { name: 'Stop', exact: true }).click();
    await dialog.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(stops.length === 1, `Expected one stop request, got ${stops.length}`);
  });
}

module.exports = runSection;
