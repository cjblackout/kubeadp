'use strict';
// 48-service-accounts.spec.js -- the /service-accounts route.
//
// /service-accounts is not a page of its own: the console routes it to the
// agents page (App.tsx: <Route path="service-accounts" element={<Navigate to=
// "/agents" replace />} />). The case visits the route and proves that is what
// happens: the browser lands on /agents, the route's documented effect.
const { test } = require('./fixtures.js');
const { includes } = require('../lib/assert');

test.describe('48 service-accounts route', () => {
  test.setTimeout(120000);

  test('the service-accounts route redirects to the agents page', async ({ runner }) => {
    const p = runner.page;
    await p.goto('/service-accounts');
    await runner.waitFor(
      () => p.url().includes('/agents'),
      { timeout: 20000, message: 'the /service-accounts route redirects to /agents' },
    );
    includes(p.url(), '/agents', 'the /service-accounts route redirects to /agents');
  });
});
