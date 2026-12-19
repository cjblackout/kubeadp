const { waitForText } = require('../lib');

async function runSection(page, h, ctx) {
  await h.step('ui_login_invalid_token_error', async () => {
    await page.goto(ctx.baseUrl, { waitUntil: 'domcontentloaded' });
    const btn = page.getByRole('button', { name: /Use a Kubernetes bearer token instead/i });
    const input0 = page.locator('input[type="password"], input[name="token"], input[placeholder*="token" i]').first();
    await Promise.race([
      btn.waitFor({ state: 'visible', timeout: 20000 }).catch(() => {}),
      input0.waitFor({ state: 'visible', timeout: 20000 }).catch(() => {}),
    ]);
    {
      if (await btn.isVisible().catch(() => false)) await btn.click();
      const input = page.locator('input[type="password"], input[name="token"], input[placeholder*="token" i]').first();
      await input.fill('invalid.garbage.token');
      await page.getByRole('button', { name: /Sign in/i }).click();
      await waitForText(page, /invalid|unauthorized|401|failed/i);
      const body = await page.locator('body').innerText();
      h.assert(/invalid|unauthorized|401|failed/i.test(body), 'Expected invalid token error message');
    }
  });

  await h.step('ui_login_bearer_token_success', async () => {
    await h.loginWithToken(page, ctx.baseUrl, ctx.token);
    const body = await page.locator('body').innerText();
    h.assert(body.length > 50, 'Dashboard rendered after login');
  });
}

module.exports = runSection;
