const { gotoAndWaitReady, assertNoHorizontalOverflow } = require('../lib');

async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 390, height: 844 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_mobile_no_overflow_and_tap_targets', async () => {
    for (const r of ['/', '/jobs', '/agents']) {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${r}`);
      await assertNoHorizontalOverflow(page, h, `mobile ${r}`);
    }
  });
}

module.exports = runSection;
