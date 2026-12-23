// The cron job, registry and config edit forms send only what the user changed.
// Each patch is intercepted and answered with a conflict, so no fixture is mutated.

const { gotoAndWaitReady, expandAllSections } = require('../lib');

// Intercept PATCH to `pattern`, capture the JSON body, and answer with a 409.
// Returns a Promise that resolves the first time the PATCH is observed.
function interceptPatch(page, pattern) {
  const state = { body: undefined };
  let resolveCalled;
  const called = new Promise((resolve) => { resolveCalled = resolve; });
  page.route(pattern, (route) => {
    if (route.request().method() !== 'PATCH') return route.fallback();
    state.body = route.request().postDataJSON();
    resolveCalled();
    return route.fulfill({ status: 409, contentType: 'application/json', body: '{"error":"Conflict"}' });
  });
  return { state, called, pattern };
}

async function clickSave(page) {
  await page.getByRole('button', { name: 'Save Changes' }).click();
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_cronjob_edit_sends_only_changes', async () => {
    const name = 'nightly-audit';
    const it = interceptPatch(page, `**/api/v1/namespaces/${ns}/cronjobs/${name}`);
    // The conflict below is the case under test.
    await h.allowExpectedError({ status: 409, urlPattern: /cronjobs/ }, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/cronjobs/${ns}/${name}/edit`);
      await expandAllSections(page);
      await page.getByPlaceholder('0 9 * * 1-5').fill('0 9 * * 1');
      await clickSave(page);
      await Promise.race([it.called, page.waitForTimeout(8000)]);
    });
    await page.unroute(it.pattern);
    h.assert(
      JSON.stringify(it.state.body?.spec) === '{"schedule":"0 9 * * 1"}',
      `Expected only the changed field, got ${JSON.stringify(it.state.body)}`,
    );
  });

  await h.step('ui_registry_edit_sends_only_changes', async () => {
    const name = 'official-catalog';
    const it = interceptPatch(page, `**/api/v1/namespaces/${ns}/registries/${name}`);
    // The conflict below is the case under test.
    await h.allowExpectedError({ status: 409, urlPattern: /registries/ }, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/registries/${ns}/${name}/edit`);
      await expandAllSections(page);
      const checkInterval = page.getByPlaceholder('10m');
      await checkInterval.waitFor({ state: 'visible', timeout: 10000 });
      await checkInterval.fill('5m');
      await clickSave(page);
      await Promise.race([it.called, page.waitForTimeout(8000)]);
    });
    await page.unroute(it.pattern);
    h.assert(
      JSON.stringify(it.state.body?.spec) === '{"checkInterval":"5m"}',
      `Expected only the changed field, got ${JSON.stringify(it.state.body)}`,
    );
  });

  await h.step('ui_config_edit_sends_only_changes', async () => {
    const it = interceptPatch(page, '**/api/v1/config');
    // The conflict below is the case under test.
    await h.allowExpectedError({ status: 409, urlPattern: /\/api\/v1\/config/ }, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}/config`);
      const settingsTab = page.getByRole('tab', { name: /Settings/i }).or(page.getByRole('button', { name: /Settings/i }));
      await settingsTab.first().waitFor({ state: 'visible', timeout: 15000 });
      await settingsTab.first().click();
      const clusterDomain = page.getByLabel(/Cluster Domain/i);
      await clusterDomain.waitFor({ state: 'visible', timeout: 10000 });
      await clusterDomain.fill('example.internal');
      await clickSave(page);
      await Promise.race([it.called, page.waitForTimeout(8000)]);
    });
    await page.unroute(it.pattern);
    h.assert(
      JSON.stringify(it.state.body?.spec) === '{"clusterDomain":"example.internal"}',
      `Expected only the changed field, got ${JSON.stringify(it.state.body)}`,
    );
  });
}

module.exports = runSection;
