// Engine setup terms switches appear on the Agent create form only when the
// selected engine has a terms screen (Antigravity).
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

    await selectEngine(page, 'OpenCode');
    h.assert(
      (await page.getByTestId('agent-engine-terms-section').count()) === 0,
      'Engine Terms must be hidden for OpenCode',
    );

    await selectEngine(page, 'Claude Code');
    h.assert(
      (await page.getByTestId('agent-engine-terms-section').count()) === 0,
      'Engine Terms must be hidden for Claude Code',
    );

    await selectEngine(page, 'Antigravity');
    const section = page.getByTestId('agent-engine-terms-section');
    await section.waitFor({ state: 'visible' });

    const accepted = section.getByRole('switch', { name: /Terms Accepted/i });
    const dataSharing = section.getByRole('switch', { name: /Data Sharing/i });
    h.assert(
      (await accepted.getAttribute('aria-checked')) === 'false',
      'Terms Accepted must default to false',
    );
    h.assert(
      (await dataSharing.getAttribute('aria-checked')) === 'false',
      'Data Sharing must default to false',
    );

    const termsLink = section.getByRole('link', { name: /Antigravity Terms of Service/i });
    h.assert(
      (await termsLink.getAttribute('href')) === 'https://antigravity.google/terms',
      'Engine Terms link must point to the Antigravity terms',
    );
  });
}

module.exports = { runSection };
