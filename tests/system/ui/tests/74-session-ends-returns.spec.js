// Copyright Contributors to the kubeadp project
//
// "page of the console: a session that ends returns to the sign-in and then to
// the page". One loop over device (desktop / mobile) x theme (light / dark):
// the four Playwright projects each run this case. It proves the whole flow by
// effect: on a page and signed in, ending the session with the app's own
// sign-out shows the sign-in and remembers the page to return to, and signing
// in again lands back on that page.

const { test, expect } = require('./fixtures');
const env = require('../lib/env');
const P = require('../lib/pagebase');

test.describe('page of the console: a session that ends', () => {
  test('a session that ends returns to the sign-in and then to the page', async ({
    page, runner, base,
  }) => {
    if (env.selfProof) {
      test.skip(true, 'needs the product');
      return;
    }

    // On the page, signed in.
    await runner.goto(P.jobs);

    // End the session with the app's own sign-out: it invalidates the session
    // and returns to the sign-in, remembering the page to come back to.
    await page.getByRole('button', { name: 'Sign out' }).click();
    await page.waitForURL(/\/auth\/login/);

    // The sign-in is shown, and it carries the page the session was on.
    await expect(page.locator('#bearer-token')).toBeVisible();
    const returned = new URL(page.url()).searchParams.get('return');
    expect(returned, 'the sign-in remembers the page to return to').toContain(P.jobs);

    // Sign back in with the same token.
    await page.locator('#bearer-token').fill(env.token);
    const submit = page
      .getByRole('button', { name: /sign in|log in|continue|submit/i })
      .first();
    if (await submit.count()) {
      await submit.click();
    } else {
      await page.locator('#bearer-token').press('Enter');
    }

    // ... and the page the session was on comes back.
    await page.waitForURL(new RegExp(P.jobs.replace('/', '\\/') + '(\\?|$)'));
  });
});
