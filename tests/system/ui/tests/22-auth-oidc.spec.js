'use strict';

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { env } = require('../lib/env');
const { AuthPage } = require('../pages/auth.page');

function ok(cond, msg) {
  if (!cond) fail(msg);
}

test.describe('Authentication (OIDC)', () => {
  test('OIDC browser login, identity, admin pages, CSRF header, reload persistence, and logout', async ({
    browser,
  }) => {
    if (env.selfProof) return;
    const dashUrl = process.env.KUBEADP_OIDC_DASHBOARD_URL.replace(/\/+$/, '');
    const user = process.env.KUBEADP_OIDC_USER;
    const password = process.env.KUBEADP_OIDC_PASSWORD;

    const context = await browser.newContext();
    const page = await context.newPage();
    const auth = new AuthPage(page);

    const csrfHeaders = [];
    page.on('request', (req) => {
      if (['POST', 'PUT', 'PATCH', 'DELETE'].includes(req.method()) && req.url().startsWith(dashUrl)) {
        csrfHeaders.push({
          url: req.url(),
          header: req.headers()['x-requested-with'] || '',
        });
      }
    });

    try {
      await page.goto(dashUrl + '/', { waitUntil: 'domcontentloaded' });
      await auth.oidcButton().waitFor({ state: 'visible', timeout: 15000 });
      await auth.startOidcLogin();
      await auth.fillKeycloakCredentials(user, password);

      await page.waitForURL((u) => u.toString().startsWith(dashUrl), { timeout: 30000 });
      await auth.signOutButton().waitFor({ state: 'visible', timeout: 15000 });

      const bodyText = await page.locator('body').innerText();
      ok(
        bodyText.includes(`oidc:${user}`) || bodyText.includes(user),
        `expected oidc:${user} or ${user} to be visible in dashboard`,
      );

      // Session persistence across reload
      await page.reload({ waitUntil: 'domcontentloaded' });
      await auth.signOutButton().waitFor({ state: 'visible', timeout: 15000 });

      // API-level OIDC checks using the HttpOnly session cookie + CSRF header
      const sessionRes = await context.request.get(`${dashUrl}/auth/session`);
      equal(sessionRes.status(), 200, '/auth/session must return 200 when signed in');
      const sessionJson = await sessionRes.json();
      ok(
        JSON.stringify(sessionJson).includes(user),
        `/auth/session must include ${user}`,
      );

      const teamsRes = await context.request.get(`${dashUrl}/api/v1/teams`);
      equal(teamsRes.status(), 200, 'admin group must allow GET /api/v1/teams via session cookie');

      const noCsrfRes = await context.request.post(`${dashUrl}/auth/logout`);
      equal(noCsrfRes.status(), 403, 'write without X-Requested-With CSRF header must be rejected (403)');

      const pageToken = await page.evaluate(() => window.localStorage.getItem('kubeadp.token') || '');
      if (pageToken) {
        const bearerRes = await context.request.get(`${dashUrl}/api/v1/teams`, {
          headers: { Authorization: `Bearer ${pageToken}` },
        });
        equal(bearerRes.status(), 200, 'page-held ID token must also work as Bearer token');
      }

      // Logout returns to login screen and clears session cookie
      await auth.signOut();
      await auth.tokenInput().waitFor({ state: 'visible', timeout: 15000 });
      const cookies = await context.cookies(dashUrl);
      const sessionCookie = cookies.find((c) => c.name === 'kubeadp_session');
      equal(sessionCookie, undefined, 'kubeadp_session cookie must be cleared on logout');

      ok(
        csrfHeaders.some((h) => h.header.length > 0),
        'write requests (such as /auth/logout) must send X-Requested-With CSRF header',
      );
    } finally {
      await context.close();
    }
  });

  test('OIDC wrong password shows provider error without dashboard session', async ({ browser }) => {
    if (env.selfProof) return;
    const dashUrl = process.env.KUBEADP_OIDC_DASHBOARD_URL.replace(/\/+$/, '');
    const user = process.env.KUBEADP_OIDC_USER;

    const context = await browser.newContext();
    const page = await context.newPage();
    const auth = new AuthPage(page);
    try {
      await page.goto(dashUrl + '/', { waitUntil: 'domcontentloaded' });
      await auth.startOidcLogin();
      await auth.fillKeycloakCredentials(user, 'wrong-password-for-test');

      const errorLocator = page.locator('.kc-feedback-text, .alert-error, [role="alert"]').first();
      await errorLocator.waitFor({ state: 'visible', timeout: 15000 });
      ok(await errorLocator.isVisible(), 'provider error must be visible on wrong password');

      const cookies = await context.cookies(dashUrl);
      const sessionCookie = cookies.find((c) => c.name === 'kubeadp_session');
      equal(sessionCookie, undefined, 'no kubeadp_session cookie should be set on failed login');
    } finally {
      await context.close();
    }
  });
});
