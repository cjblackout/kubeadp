// Mini harness for kubeadp UI Playwright & MCP execution.
// Works both standalone (inlined by build-mcp.js) and under @playwright/test.

function createHarness(section, knownDefects, opts = {}) {
  const cases = [];
  const consoleErrors = [];
  const networkFailures = [];
  const expectedErrors = [];

  let activePage = null;

  function matchesExpectedError(status, url) {
    return expectedErrors.some(
      (rule) =>
        (rule.status == null || rule.status === status) &&
        (!rule.urlPattern || rule.urlPattern.test(url || ''))
    );
  }

  function matchesExpectedConsoleError(text, locUrl) {
    return expectedErrors.some((rule) => {
      if (rule.textPattern) {
        return rule.textPattern.test(text);
      }
      const statusOk = rule.status == null || new RegExp(`\\b${rule.status}\\b`).test(text);
      const urlOk = !rule.urlPattern || !locUrl || rule.urlPattern.test(locUrl);
      return statusOk && urlOk && /Failed to load resource/i.test(text);
    });
  }

  async function allowExpectedError(rule, fn) {
    expectedErrors.push(rule);
    try {
      return await fn();
    } finally {
      const idx = expectedErrors.indexOf(rule);
      if (idx >= 0) expectedErrors.splice(idx, 1);
    }
  }

  function attachListeners(page) {
    activePage = page;
    page.on('console', (msg) => {
      if (msg.type() === 'error') {
        const text = msg.text();
        if (section === '01-login' && /401|Unauthorized|Failed to load resource.*401/i.test(text)) {
          return;
        }
        const locUrl = msg.location ? msg.location().url : '';
        if (matchesExpectedConsoleError(text, locUrl)) {
          return;
        }
        consoleErrors.push(text);
      }
    });
    page.on('response', (res) => {
      const status = res.status();
      if (status >= 400) {
        const url = res.url();
        // A 401 on the auth-probe endpoints is the sign-in flow working as
        // intended (no/invalid token), not a failed resource. The post-step
        // check that a page never ends on the sign-in screen still catches a
        // lost session; this only avoids counting the refusal as a failure.
        if (status === 401 && (url.includes('/auth/session') || url.includes('/api/v1/info'))) {
          return;
        }
        if (matchesExpectedError(status, url)) {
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
    // Seed the token the way the app reads it on boot, so every later navigation
    // of this page starts signed in.
    await page.addInitScript((t) => {
      try {
        localStorage.setItem('kubeadp.token', t);
      } catch {
        /* storage unavailable */
      }
    }, token);
    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' });
    const signedIn = page.locator('a[href="/jobs"]').first();
    await signedIn.waitFor({ state: 'visible', timeout: 20000 }).catch(() => {});
    if (!(await signedIn.isVisible().catch(() => false))) {
      const text = await page.locator('body').innerText().catch(() => '');
      throw new Error(`login did not reach the signed-in dashboard; page is at ${page.url()} showing: ${text.replace(/\s+/g, ' ').slice(0, 300)}`);
    }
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
    allowExpectedError,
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
