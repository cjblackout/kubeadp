// Deletion confirmations: every destructive control on the dashboard must open
// a confirmation dialog before it talks to the server. Each step clicks the
// trigger, asserts the dialog appears and names the object, cancels (nothing is
// deleted), re-opens, confirms, and asserts the dialog closes. A DELETE-based
// step additionally asserts exactly one delete request reached the mock server.

const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  // Track DELETE requests the dashboard actually sends.
  let deletePaths = [];
  page.on('request', (req) => {
    if (req.method() === 'DELETE') deletePaths.push(req.url());
  });

  // Assert the dialog with heading `title` is open and names `objectName`.
  async function dialogVisible(title, objectName) {
    const dlg = page.getByRole('alertdialog');
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    const heading = dlg.getByRole('heading', { name: title });
    await heading.first().waitFor({ state: 'visible', timeout: 10000 });
    const body = (await dlg.innerText()) || '';
    h.assert(new RegExp(objectName).test(body), `Expected the ${title} dialog to name the object "${objectName}"`);
    h.assert(new RegExp(`in "${ns}"`).test(body), `Expected the ${title} dialog to name the namespace`);
    return dlg;
  }

  const cancel = (dlg) => dlg.getByRole('button', { name: 'Cancel' }).first().click();

  await h.step('ui_confirm_project_delete', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/projects/${ns}/web-app`);
    const before = deletePaths.length;
    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    const dlg = await dialogVisible('Delete Project', 'web-app');
    await cancel(dlg);
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(deletePaths.length === before, 'Expected no delete request after cancelling project deletion');

    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.waitForURL(`${ctx.baseUrl}/projects`, { timeout: 10000 });
    h.assert(deletePaths.length === before + 1, 'Expected exactly one project delete after confirmation');
  });

  await h.step('ui_confirm_team_delete', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/teams/${ns}/core-team`);
    const before = deletePaths.length;
    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    const dlg = await dialogVisible('Delete Team', 'core-team');
    await cancel(dlg);
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(deletePaths.length === before, 'Expected no delete request after cancelling team deletion');

    await page.getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).first().click();
    await page.waitForURL(`${ctx.baseUrl}/teams`, { timeout: 10000 });
    h.assert(deletePaths.length === before + 1, 'Expected exactly one team delete after confirmation');
  });

  await h.step('ui_confirm_prune_now', async () => {
    // Prune Now is a POST-based deletion on the worker maintenance tab.
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode#maintenance`);
    await page.getByRole('button', { name: 'Prune Now' }).first().waitFor({ state: 'visible', timeout: 10000 });
    await page.getByRole('button', { name: 'Prune Now' }).first().click();
    const dlg = await dialogVisible('Run Garbage Collection', 'worker-opencode');
    await cancel(dlg);
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });

    await page.getByRole('button', { name: 'Prune Now' }).first().click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Prune Now' }).first().click();
    await page.getByRole('heading', { name: 'Run Garbage Collection' }).waitFor({ state: 'hidden', timeout: 10000 });
    h.assert((await page.getByRole('heading', { name: 'Run Garbage Collection' }).count()) === 0,
      'Expected the GC dialog to close after confirming');
  });

  await h.step('ui_confirm_job_clean', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/${ns}/job-running-01`);
    const clean = async () => {
      await page.getByRole('button', { name: 'Actions', exact: true }).click();
      await page.getByRole('menuitem', { name: 'Clean' }).click();
    };
    await clean();
    const dlg = await dialogVisible('Clean Job', 'job-running-01');
    await cancel(dlg);
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });

    await clean();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Clean' }).first().click();
    await page.getByRole('heading', { name: 'Clean Job' }).waitFor({ state: 'hidden', timeout: 10000 });
    h.assert((await page.getByRole('heading', { name: 'Clean Job' }).count()) === 0,
      'Expected the Clean dialog to close after confirming');
  });

  await h.step('ui_confirm_agent_removed_from_project', async () => {
    const patches = [];
    page.on('request', (req) => {
      if (req.method() === 'PATCH' && /\/agents\/worker-opencode$/.test(req.url())) patches.push(req.postDataJSON());
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/projects/${ns}/default`);
    const row = page.locator('tbody tr, ul[aria-label="Agents"] > li').filter({ hasText: 'worker-opencode' }).first();
    await row.getByRole('button', { name: 'Remove' }).click();
    const dlg = page.getByRole('alertdialog');
    await dlg.getByRole('heading', { name: 'Remove Agent' }).waitFor({ state: 'visible', timeout: 10000 });
    h.assert(/worker-opencode/.test(await dlg.innerText()), 'Expected the dialog to name the agent');
    await cancel(dlg);
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(patches.length === 0, 'Expected no change after cancelling');

    await row.getByRole('button', { name: 'Remove' }).click();
    await dlg.getByRole('button', { name: 'Remove' }).click();
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(
      patches.length === 1 && !patches[0].spec.projects.some((p) => p.name === 'default'),
      `Expected one change without the project, got ${JSON.stringify(patches)}`,
    );
  });
}

module.exports = runSection;
