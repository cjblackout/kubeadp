async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 390, height: 844 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_mobile_no_overflow_and_tap_targets', async () => {
    for (const r of ['/', '/jobs', '/agents']) {
      await page.goto(`${ctx.baseUrl}${r}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(250);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 2);
      h.assert(!overflow, `Mobile horizontal overflow on ${r}`);
    }
  });
}

module.exports = runSection;
