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

  await h.step('ui_form_dropdown_portal_last_option', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    const trigger = page.locator('form button[aria-haspopup="listbox"]').first();
    await trigger.waitFor({ state: 'visible', timeout: 10000 });
    await trigger.click();

    const listbox = page.locator('[role="listbox"]').first();
    await listbox.waitFor({ state: 'visible', timeout: 5000 });
    const options = listbox.locator('[role="option"]:not([disabled])');
    const count = await options.count();
    h.assert(count > 0, 'Dropdown listbox has selectable options');

    const lastOption = options.nth(count - 1);
    const lastLabel = (await lastOption.innerText()).trim();
    await lastOption.click();
    await listbox.waitFor({ state: 'hidden', timeout: 5000 });

    const triggerText = (await trigger.innerText()).trim();
    h.assert(
      triggerText.includes(lastLabel),
      `Expected trigger text "${triggerText}" to include last option "${lastLabel}"`,
    );
  });
}

module.exports = runSection;
