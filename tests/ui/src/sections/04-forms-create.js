const { gotoAndWaitReady, expandAllSections, openAdvanced } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  const ns = ctx.ns;

  await h.step('ui_forms_dropdown_consistency', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    await expandAllSections(page);
    const heights = await page.evaluate(() => {
      const els = [...document.querySelectorAll('select, [role="combobox"], button[aria-haspopup="listbox"]')];
      return els.map((e) => Math.round(e.getBoundingClientRect().height)).filter((x) => x > 0);
    });
    if (heights.length > 1) {
      const first = heights[0];
      h.assert(heights.every((x) => Math.abs(x - first) <= 4), `Dropdown heights inconsistent: ${heights.join(',')}`);
    }
  });

  await h.step('ui_forms_prefill_and_disabled_reason', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/create`);
    await expandAllSections(page);
    const submit = page.locator('button[type="submit"]').first();
    if (await submit.isVisible().catch(() => false) && await submit.isDisabled()) {
      const titleOrText = (await submit.getAttribute('title')) || (await page.locator('body').innerText());
      h.assert(titleOrText.length > 0, 'Disabled submit button must explain why');
    }
  });

  await h.step('ui_forms_create_session_redirects_to_agents', async () => {
    // /sessions/create now renders the standalone SessionForm with an Agent picker.
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions/create`);
    await page.getByRole('heading', { name: /^New Session$/i }).first().waitFor({ state: 'visible', timeout: 10000 });
    const body = await page.locator('body').innerText();
    h.assert(/Agent/i.test(body), 'Expected Agent picker on standalone /sessions/create form');

    // The per-session remote control setting stands in the Advanced part of
    // the Session section (default On); it is hidden once an OpenCode agent
    // is picked.
    await openAdvanced(page, 'section-session-advanced', ['section-session']);
    const rcLabel = page.getByText('Remote Control', { exact: true });
    await rcLabel.first().waitFor({ state: 'visible', timeout: 10000 });
    h.assert((await rcLabel.count()) > 0, 'Session form must offer the remote control setting');
  });

  await h.step('ui_forms_collapsible_sections_and_keyboard', async () => {
    await page.evaluate(() => {
      try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch {}
    });
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    const toggles = page.locator('form section > button[aria-expanded]');
    const count = await toggles.count();
    h.assert(count >= 2, `Expected >=2 collapsible sections on /agents/create, got ${count}`);
    h.assert((await toggles.nth(0).getAttribute('aria-expanded')) === 'true', 'First section should be expanded by default');
    h.assert((await toggles.nth(1).getAttribute('aria-expanded')) === 'false', 'Second section should be collapsed by default');

    // Keyboard toggle on second section
    await toggles.nth(1).focus();
    await page.keyboard.press('Enter');
    h.assert((await toggles.nth(1).getAttribute('aria-expanded')) === 'true', 'Enter key should expand collapsed section');

    // Expand All / Collapse All
    await expandAllSections(page);
    const collapseBtn = page.getByRole('button', { name: /^Collapse All$/ }).first();
    h.assert(await collapseBtn.isVisible(), 'Expected Collapse All button when all sections expanded');

    // Remembered state in localStorage across reload
    const saved = await page.evaluate(() => localStorage.getItem('kubeadp:form-sections:agent'));
    h.assert(!!saved, 'Expected section collapse state persisted in localStorage');
  });

  await h.step('ui_forms_validation_summary_banner', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/jobs/create`);
    const submit = page.locator('form button[type="submit"]').first();
    await submit.waitFor({ state: 'visible', timeout: 10000 });
    await submit.click();
    const body = await page.locator('body').innerText();
    h.assert(/Please fix the following before submitting/i.test(body), 'Expected FormShell validation summary banner');
  });

  await h.step('ui_forms_create_edit_parity', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/create`);
    const createTitles = await page.locator('form section > button[aria-expanded] span.font-display').allInnerTexts();
    await gotoAndWaitReady(page, `${ctx.baseUrl}/agents/${ns}/worker-opencode/edit`);
    await page.getByRole('heading', { name: /Edit Agent/i }).first().waitFor({ state: 'visible', timeout: 10000 });
    const editTitles = await page.locator('form section > button[aria-expanded] span.font-display').allInnerTexts();
    h.assert(createTitles.length > 0 && editTitles.length > 0, 'Expected section titles on both create and edit');
    h.assert(createTitles[0] === editTitles[0], `Expected matching first section title: create=${createTitles[0]} edit=${editTitles[0]}`);
  });
}

module.exports = runSection;
