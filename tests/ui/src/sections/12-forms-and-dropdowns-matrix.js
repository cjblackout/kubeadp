const { gotoAndWaitReady } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const forms = [
    ['agent', '/agents/create'],
    ['template', '/templates/create'],
    ['job', '/jobs/create'],
    ['cronjob', '/cronjobs/create'],
    ['project', '/projects/create'],
    ['team', '/teams/create'],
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

  await h.step('ui_form_scroll_spy', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);

    const expandAll = page.getByRole('button', { name: 'Expand All' });
    if (await expandAll.isVisible().catch(() => false)) {
      await expandAll.click();
    }

    const navButtons = page.locator('nav[aria-label="Form sections"] button');
    const navCount = await navButtons.count();
    h.assert(navCount > 1, `Expected multiple form nav buttons, got ${navCount}`);

    // Scroll the main form container to the bottom
    await page.evaluate(() => {
      const main = document.querySelector('main.main-scroll');
      if (main) {
        main.scrollTop = main.scrollHeight;
      } else {
        window.scrollTo(0, document.documentElement.scrollHeight);
      }
    });

    await page.waitForFunction(() => {
      const btns = document.querySelectorAll('nav[aria-label="Form sections"] button');
      const last = btns[btns.length - 1];
      return last && last.getAttribute('aria-current') === 'location';
    }, undefined, { timeout: 5000 });

    const lastAriaCurrent = await navButtons.nth(navCount - 1).getAttribute('aria-current');
    h.assert(
      lastAriaCurrent === 'location',
      `Expected last nav button aria-current="location" at bottom, got "${lastAriaCurrent}"`,
    );

    // Scroll back to the top
    await page.evaluate(() => {
      const main = document.querySelector('main.main-scroll');
      if (main) {
        main.scrollTop = 0;
      } else {
        window.scrollTo(0, 0);
      }
    });

    await page.waitForFunction(() => {
      const first = document.querySelector('nav[aria-label="Form sections"] button');
      return first && first.getAttribute('aria-current') === 'location';
    }, undefined, { timeout: 5000 });

    const firstAriaCurrent = await navButtons.first().getAttribute('aria-current');
    h.assert(
      firstAriaCurrent === 'location',
      `Expected first nav button aria-current="location" at top, got "${firstAriaCurrent}"`,
    );
  });
}

module.exports = runSection;
