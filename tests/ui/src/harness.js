// Mini harness for kubeadp UI Playwright & MCP execution.
// Works both standalone (inlined by build-mcp.js) and under @playwright/test.

function createHarness(section, knownDefects, opts = {}) {
  const cases = [];
  const consoleErrors = [];
  const networkFailures = [];
  let ignoredSession401 = false;

  function attachListeners(page) {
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
    if (await tokenBtn.isVisible({ timeout: 3000 }).catch(() => false)) {
      await tokenBtn.click();
      const input = page.locator('input[type="password"], input[name="token"], input[placeholder*="token" i]').first();
      await input.fill(token);
      await page.getByRole('button', { name: /Sign in/i }).click();
      await page.waitForLoadState('networkidle', { timeout: 10000 }).catch(() => {});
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
