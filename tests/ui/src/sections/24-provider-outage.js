// Identity-provider outage UI: the session is kept (no sign-out) and an
// "Identity Provider Unavailable" state is shown, both in the signed-in app
// (banner) and on the sign-in page. Runs on desktop/mobile, light/dark.
const { waitForText } = require('../lib');

const DOWN_EVENT = 'kubeadp-provider-unavailable';
const UP_EVENT = 'kubeadp-provider-available';

function dispatchEvent(page, name, detail) {
  return page.evaluate(
    ({ name, detail }) =>
      window.dispatchEvent(new CustomEvent(name, detail ? { detail } : undefined)),
    { name, detail }
  );
}

async function runSection(page, h, ctx) {
  // 1) Sign-in page: when the server reports the provider as down, explain the
  //    outage and offer a retry INSTEAD of redirecting to a provider that will
  //    not answer.
  await h.step('ui_login_provider_unavailable_state', async () => {
    await page.route('**/auth/config', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          enabled: true,
          issuer: 'https://idp.example.com',
          providerAvailable: false,
          providerCheckedAt: Math.floor(Date.now() / 1000),
        }),
      })
    );
    // Fresh visit, no token: the sign-in screen renders.
    await page.goto(ctx.baseUrl, { waitUntil: 'domcontentloaded' });
    await waitForText(page, /Identity Provider Unavailable/i);
    const body = await page.locator('body').innerText();
    h.assert(/Identity Provider Unavailable/i.test(body), 'sign-in page must explain the outage');

    const sso = page.getByRole('button', { name: /Sign in with SSO/i });
    h.assert(!(await sso.isVisible().catch(() => false)), 'SSO button must be hidden while the provider is down');

    const retry = page.locator('[data-testid="login-provider-retry"]');
    await retry.waitFor({ state: 'visible', timeout: 10000 });

    // It must stay on the sign-in screen, not redirect to the provider.
    h.assert(
      new URL(page.url()).origin === new URL(ctx.baseUrl).origin,
      `sign-in page must not redirect to the provider (at ${page.url()})`
    );
    await page.unroute('**/auth/config');
  });

  // 2) Signed-in app: a refresh outage shows the banner and keeps the user
  //    signed in (the session is valid, so no sign-out / no redirect).
  await h.step('ui_provider_banner_in_app_no_signout', async () => {
    await h.loginWithToken(page, ctx.baseUrl, ctx.token);
    const signedIn = () => page.locator('a[href="/jobs"]').first().isVisible().catch(() => false);
    h.assert(await signedIn(), 'signed in before the outage');

    // Only now make /auth/refresh fail like a provider outage, so the login
    // above is never interrupted.
    let refreshHits = 0;
    await page.route('**/auth/refresh', (route) => {
      refreshHits++;
      return route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ code: 'identity_provider_unavailable' }),
      });
    });

    const banner = page.locator('[data-testid="provider-down-banner"]');

    await dispatchEvent(page, DOWN_EVENT, { at: Date.now() });
    await banner.waitFor({ state: 'visible', timeout: 10000 });
    const bannerText = await banner.innerText();
    h.assert(/Identity Provider Unavailable/i.test(bannerText), 'banner must explain the outage');
    h.assert(/Last attempt/i.test(bannerText), 'banner must show the last attempt time');
    h.assert(await signedIn(), 'user must stay signed in while the provider is down');

    // Retry re-tries the refresh (a real 503 here) and still does not sign out.
    await h.allowExpectedError({ status: 503, urlPattern: /\/auth\/refresh/ }, async () => {
      await page.locator('[data-testid="provider-retry"]').click();
      await page.waitForTimeout(200);
    });
    h.assert(refreshHits >= 1, 'Retry must call /auth/refresh');
    h.assert(await signedIn(), 'user must stay signed in after a failed retry');

    // The provider recovers: the banner goes away, session intact.
    await dispatchEvent(page, UP_EVENT);
    await banner.waitFor({ state: 'hidden', timeout: 10000 });
    h.assert(await signedIn(), 'user must stay signed in after recovery');

    await page.unroute('**/auth/refresh');
  });
}

module.exports = runSection;
