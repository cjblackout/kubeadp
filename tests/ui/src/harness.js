// Mini harness for kubeadp UI Playwright & MCP execution.
// Works both standalone (inlined by build-mcp.js) and under @playwright/test.

function createHarness(section, knownDefects, opts = {}) {
  const cases = [];
  const consoleErrors = [];
  const networkFailures = [];
  let ignoredSession401 = false;

  let activePage = null;

  function attachListeners(page) {
    activePage = page;
    page.on('console', (msg) => {
      if (msg.type() === 'error') {
        consoleErrors.push(msg.text());
      }
    });
    page.on('response', (res) => {
      const status = res.status();
      if (status >= 400) {
        const url = res.url();
        if (status === 401 && url.includes('/auth/session') && !ignoredSession401) {
          ignoredSession401 = true;
          return;
        }
        networkFailures.push(`${status} ${url}`);
      }
    });
  }

  async function step(id, fn) {
    const t0 = Date.now();
    const defect = knownDefects[id] || null;
    try {
      await fn();
      // A case that ends on the sign-in screen proved nothing about the page it named.
      if (activePage && !id.startsWith('ui_login_')) {
        const body = await activePage.locator('body').innerText().catch(() => '');
        assert(!/Sign in to continue/.test(body), `page shows the sign-in screen at ${activePage.url()} (not signed in)`);
      }
      const ms = Date.now() - t0;
      if (defect) {
        cases.push({ id, status: 'xpass', ms, message: `Known defect ${defect} passed unexpectedly; remove the xfail` });
      } else {
        cases.push({ id, status: 'pass', ms, message: '' });
      }
    } catch (err) {
      const ms = Date.now() - t0;
      const msg = err && err.message ? err.message : String(err);
      if (defect) {
        cases.push({ id, status: 'xfail', ms, message: `Known defect ${defect}: ${msg}` });
      } else {
        cases.push({ id, status: 'fail', ms, message: msg });
      }
    }
  }

  function assert(cond, msg) {
    if (!cond) throw new Error(msg || 'Assertion failed');
  }

  function guardStressName(name) {
    assert(typeof name === 'string' && name.startsWith('stress-'),
      `SAFETY GUARD: refused destructive action on non-stress object '${name}'`);
  }

  async function loginWithToken(page, baseUrl, token) {
    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' });
    const tokenBtn = page.getByRole('button', { name: /Use a Kubernetes bearer token instead/i });
    const signedIn = page.locator('a[href="/jobs"]').first();
    // Wait for the app to decide: the sign-in form or the signed-in shell.
    await Promise.race([
      tokenBtn.waitFor({ state: 'visible', timeout: 20000 }).catch(() => {}),
      signedIn.waitFor({ state: 'visible', timeout: 20000 }).catch(() => {}),
    ]);
    if (await tokenBtn.isVisible().catch(() => false)) {
      await tokenBtn.click();
      const input = page.locator('input[type="password"], input[name="token"], input[placeholder*="token" i]').first();
      await input.fill(token);
      await page.getByRole('button', { name: /Sign in/i }).click();
      await signedIn.waitFor({ state: 'visible', timeout: 20000 });
    }
    assert(await signedIn.isVisible().catch(() => false), 'login did not reach the signed-in dashboard');
  }

  async function waitForClientURL(page, predicate, timeout = 15000) {
    try {
      await page.waitForURL(predicate, { timeout, waitUntil: 'commit' });
    } catch (e) {
      const text = await page.locator('body').innerText().catch(() => '');
      throw new Error(`URL did not reach the expected target; page is at ${page.url()} showing: ${text.replace(/\s+/g, ' ').slice(0, 300)}`);
    }
  }

  return {
    section,
    cases,
    consoleErrors,
    networkFailures,
    attachListeners,
    step,
    assert,
    guardStressName,
    loginWithToken,
    waitForClientURL,
    result: () => ({ section, cases, consoleErrors: consoleErrors.length, networkFailures: networkFailures.length }),
  };
}

if (typeof module !== 'undefined') {
  module.exports = { createHarness };
}
