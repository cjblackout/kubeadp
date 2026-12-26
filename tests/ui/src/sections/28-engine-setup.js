// Data sharing appears on the Agent form only for an engine that offers it
// (Antigravity); a session accepts the terms by default and must accept them.
const { gotoAndWaitReady, expandAllSections } = require('../lib');

async function selectEngine(page, label) {
  await page.getByLabel('Engine', { exact: true }).click();
  await page.getByRole('option', { name: label, exact: true }).click();
}

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_agent_form_engine_terms_only_for_antigravity', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    await expandAllSections(page);
    const dataSharing = page.getByRole('checkbox', { name: /Data Sharing/ });
    for (const engine of ['OpenCode', 'Claude Code']) {
      await selectEngine(page, engine);
      h.assert((await dataSharing.count()) === 0, `Data Sharing must be hidden for ${engine}`);
    }
    await selectEngine(page, 'Antigravity');
    await dataSharing.waitFor({ state: 'attached' });
    h.assert(!(await dataSharing.isChecked()), 'Data Sharing must default to off');
  });

  await h.step('ui_session_form_terms_accepted_by_default_and_required', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions/create`);
    const accept = page.getByRole('checkbox', { name: /Accept Terms of Service/ });
    await accept.waitFor({ state: 'attached' });
    h.assert(await accept.isChecked(), 'the terms must be accepted by default');
    await page.getByText('Accept Terms of Service').click();
    await page.getByRole('button', { name: 'Create', exact: true }).last().click();
    await page.getByText('A session starts only with accepted terms.').first().waitFor({ state: 'visible' });
  });
}

module.exports = runSection;
