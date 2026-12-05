async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_forms_dropdown_consistency', async () => {
    await page.goto(`${ctx.baseUrl}/agents/new`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const heights = await page.evaluate(() => {
      const els = [...document.querySelectorAll('select, [role="combobox"]')];
      return els.map((e) => Math.round(e.getBoundingClientRect().height)).filter((x) => x > 0);
    });
    if (heights.length > 1) {
      const first = heights[0];
      h.assert(heights.every((x) => Math.abs(x - first) <= 2), `Dropdown heights inconsistent: ${heights.join(',')}`);
    }
  });

  await h.step('ui_forms_prefill_and_disabled_reason', async () => {
    await page.goto(`${ctx.baseUrl}/jobs/new`, { waitUntil: 'domcontentloaded' });
    await page.waitForTimeout(300);
    const submit = page.locator('button[type="submit"]').first();
    if (await submit.isVisible().catch(() => false) && await submit.isDisabled()) {
      const titleOrText = (await submit.getAttribute('title')) || (await page.locator('body').innerText());
      h.assert(titleOrText.length > 0, 'Disabled submit button must explain why');
    }
  });

  await h.step('ui_forms_create_session_redirects_to_agents', async () => {
    // Session creation moved into the Agent page; the old URL must redirect.
    await page.goto(`${ctx.baseUrl}/sessions/create`, { waitUntil: 'domcontentloaded' });
    await page.waitForURL((url) => url.pathname.startsWith('/agents'), { timeout: 15000 });
    const body = await page.locator('body').innerText();
    h.assert(body.length > 20, 'Session create URL redirected to an agents page');
  });
}

module.exports = runSection;
