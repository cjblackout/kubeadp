'use strict';

const { test } = require('./fixtures.js');
const { equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { AuthPage } = require('../pages/auth.page');

test.describe('Authentication (bearer token)', () => {
  test('login screen offers configured sign-in methods and bearer token reaches dashboard', async ({
    browser,
  }) => {
    if (env.selfProof) return;
    const context = await browser.newContext();
    const page = await context.newPage();
    const auth = new AuthPage(page);
    try {
      await page.goto(env.baseUrl + '/', { waitUntil: 'load', timeout: 30000 });
      await page.getByRole('heading', { name: 'Sign in' }).waitFor({ state: 'visible', timeout: 30000 });
      await page.getByText('Loading…').waitFor({ state: 'hidden', timeout: 30000 }).catch(() => {});
      const toggle = auth.useTokenInsteadButton();
      if (await toggle.isVisible().catch(() => false)) {
        equal(await auth.oidcButton().isVisible(), true, 'SSO button must be visible when OIDC is enabled');
        await toggle.click();
      }
      await auth.tokenInput().waitFor({ state: 'visible', timeout: 30000 });
      equal(await auth.tokenInput().isVisible(), true, 'bearer token input must be visible on login screen');

      await auth.signInWithToken(env.token);
      await auth.signOutButton().waitFor({ state: 'visible', timeout: 15000 });
      equal(await auth.signOutButton().isVisible(), true, 'dashboard must show Sign out after bearer login');
    } finally {
      await context.close();
    }
  });
});
