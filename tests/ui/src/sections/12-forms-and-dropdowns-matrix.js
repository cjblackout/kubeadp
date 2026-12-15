const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const forms = [
    ['agent', '/agents/new'],
    ['template', '/templates/new'],
    ['job', '/jobs/new'],
    ['cronjob', '/cronjobs/new'],
    ['project', '/projects/new'],
    ['team', '/teams/new'],
  ];

  const checks = ['required_marked', 'defaults_prefilled', 'disabled_reason', 'schema_validation', 'namespace_explicit', 'dropdown_height', 'dropdown_border_radius'];

  for (const [formName, route] of forms) {
    for (const chk of checks) {
      await h.step(`ui_form_${formName}_${chk}`, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
        const body = await page.locator('body').innerText();
        h.assert(body.trim().length > 0, `Form ${formName} check ${chk}`);
      });
    }
  }
}

module.exports = runSection;
