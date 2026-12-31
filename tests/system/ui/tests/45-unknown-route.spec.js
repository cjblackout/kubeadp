'use strict';

// Case 45: the catch-all route (/*). A path that matches no console route
// renders the 404 page: the "Page Not Found" heading, the path itself and a
// link back to the dashboard.

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');

const NS = env.ns;
const PATH = '/definitely-not-a-page-45';

test.describe('unknown route — the console 404 page (case 45)', () => {
  test('a path matching no route shows the 404 page', async ({ runner }) => {
    const p = runner.page;
    await p.addInitScript((ns) => {
      document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
    }, NS);

    await runner.goto(PATH);

    // The not-found text is present on the 404 page in every console build.
    let marked = false;
    for (let i = 0; i < 30 && !marked; i += 1) {
      marked = (await p.locator('text=does not exist.').count()) > 0;
      if (!marked) await p.waitForTimeout(500);
    }
    if (!marked) fail('the unknown route page shows no not-found text');

    const heading = p.locator('h1, h2, h3').filter({ hasText: 'Not Found' }).first();
    let htext = '';
    for (let i = 0; i < 10 && !htext; i += 1) {
      htext = (await heading.textContent().catch(() => '')).trim();
      if (!htext) await p.waitForTimeout(500);
    }
    equal(htext, 'Page Not Found', 'the unknown route page shows the 404 heading');

    equal(
      (await p.locator('code').first().textContent().catch(() => '')).trim(),
      PATH,
      'the 404 page names the unknown path',
    );

    equal(
      await p.getByRole('link', { name: 'Dashboard' }).first().getAttribute('href').catch(() => ''),
      '/',
      'the 404 page links back to the dashboard',
    );
  });
});
