'use strict';

// UIRunner: shared page plumbing.
//  - login by pre-seeding localStorage 'kubeadp.token' (the app's auth.ts
//    treats a present token as signed-in and never opens the login form);
//    falls back to the bearer-token login form if no token is configured.
//  - theme switching by operating the real theme control on desktop and by
//    the stored-theme mechanism on mobile (the sidebar is hidden <lg).
//  - zero-console-error / zero-failed-request enforcement: every console error,
//    uncaught page error, network-failed request, and >=400 response is
//    collected and fails the test that produced it (small explicit allow-list
//    for the probes the app itself makes).

const { fail } = require('./assert');

class UIRunner {
  constructor(page, token, defaultTheme = 'system') {
    this.page = page;
    this.token = token;
    this.defaultTheme = defaultTheme;
    this.consoleErrors = [];
    this.pageErrors = [];
    this.failedRequests = [];
    this.httpErrors = [];
    this.allowedGoneJobs = new Set();
    this.allowedHttp = [];
    this.allowed404Count = 0;
    // Allowed >=400 responses, by status: the browser also logs a
    // 'Failed to load resource: ... <status>' console.error for every one of
    // them, and that line must not become a hygiene violation either.
    this.allowedStatusCount = {};
    this.theme = defaultTheme;
    // Every concrete pathname the page visits (for the coverage records).
    this.visited = new Set();
  }

  // Record one visit by URL (only the pathname is kept).
  _visit(url) {
    try {
      const u = new URL(url);
      this.visited.add(u.pathname || '/');
    } catch {
      /* about:blank and friends */
    }
  }

  // The distinct pathnames visited so far, including the current URL.
  visitedPaths() {
    this._visit(this.page.url());
    return [...this.visited];
  }

  // Attach error collectors. Call once per page in beforeEach.
  attach() {
    const p = this.page;
    // Full-document navigations (location.assign, reload, the stub SPA's
    // location.href moves).
    p.on('framenavigated', (frame) => {
      if (frame === p.mainFrame()) this._visit(p.url());
    });
    p.on('console', (msg) => {
      // SPA route changes: the goto() init script wraps history.pushState /
      // replaceState and reports them on a dedicated console marker channel
      // (type "log", so it never reaches the error collectors).
      const text0 = msg.text();
      if (text0.startsWith('kubeadp-route::')) {
        const m = text0.slice('kubeadp-route::'.length).match(/^([^?#]*)/);
        if (m) this.visited.add(m[1] || '/');
        return;
      }
      if (msg.type() === 'error') {
        const text = msg.text();
        const m = text.match(/Failed to load resource: the server responded with a status of (\d{3})/);
        if (m && (this.allowedStatusCount[Number(m[1])] || 0) > 0) {
          this.allowedStatusCount[Number(m[1])]--;
          return;
        }
        if (
          text.includes('Failed to load resource: the server responded with a status of 404') &&
          this.allowed404Count > 0
        ) {
          this.allowed404Count--;
          return;
        }
        this.consoleErrors.push(text);
      }
    });
    // SPA route changes (the console is a single-page app: React Router
    // moves through history.pushState, which fires no framenavigated).
    p.addInitScript(() => {
      try {
        const mark = () => {
          try {
            console.log('kubeadp-route::' + location.pathname);
          } catch {
            /* ignore */
          }
        };
        const push = history.pushState.bind(history);
        const replace = history.replaceState.bind(history);
        history.pushState = function () {
          const r = push.apply(this, arguments);
          mark();
          return r;
        };
        history.replaceState = function () {
          const r = replace.apply(this, arguments);
          mark();
          return r;
        };
        window.addEventListener('popstate', mark);
        mark();
      } catch {
        /* storage/history unavailable */
      }
    });
    p.on('pageerror', (err) => {
      this.pageErrors.push(String(err && err.message ? err.message : err));
    });
    p.on('requestfailed', async (req) => {
      const failure = req.failure();
      const res = await req.response().catch(() => null);
      const answered = res ? `answered ${res.status()}` : 'never answered';
      // A request the server answered successfully reached its destination: the
      // browser reports ERR_ABORTED for it only when the page moved on while the
      // empty response was being closed. That is not a failed request.
      if (res && res.status() < 400 && failure && failure.errorText === 'net::ERR_ABORTED') return;
      this.failedRequests.push(`${req.method()} ${req.url()} :: ${failure ? failure.errorText : 'unknown'} (${answered}, page at ${p.url()})`);
    });
    p.on('response', (res) => {
      if (res.status() >= 400) {
        const url = res.url();
        if (this._allowed(url, res.status())) {
          if (res.status() === 404) this.allowed404Count++;
          this.allowedStatusCount[res.status()] = (this.allowedStatusCount[res.status()] || 0) + 1;
          return;
        }
        this.httpErrors.push(`${res.status()} ${res.request().method()} ${url}`);
      }
    });
  }

  _allowed(url, status) {
    // Allow-listed by the test itself: expected errors the case produces
    // (for example probing an invalid share link).
    if (this.allowedHttp.some((e) => e.status === status && e.re.test(url))) return true;
    // The app probes the auth session without a token first; a 401 there is
    // expected app behaviour, not a defect.
    if (status === 401 && /\/auth\/session(\?|$)/.test(url)) return true;
    if (status === 404 && /\/favicon-?\d*\.png(\?|$)/.test(url)) return true;
    // After the suite deletes one of its own j1-ui-* jobs, the app's react-query
    // refetch of that job legitimately 404s.
    if (status === 404) {
      const m = url.match(/\/jobs\/(j1-ui-[a-z0-9]+)/);
      if (m && this.allowedGoneJobs.has(m[1])) return true;
    }
    return false;
  }

  allowGoneJob(name) {
    this.allowedGoneJobs.add(name);
  }

  // Allow one (url pattern, status) pair in the error collectors. pattern is
  // a RegExp or a string (treated as a RegExp).
  allowHttp(pattern, status) {
    const re = pattern instanceof RegExp ? pattern : new RegExp(pattern);
    this.allowedHttp.push({ re, status });
  }

  // Fail the current test if anything was collected. Called in afterEach.
  assertClean() {
    const problems = [];
    for (const e of this.consoleErrors) problems.push(`console.error: ${e.slice(0, 300)}`);
    for (const e of this.pageErrors) problems.push(`pageerror: ${e.slice(0, 300)}`);
    for (const e of this.failedRequests) problems.push(`requestfailed: ${e.slice(0, 300)}`);
    for (const e of this.httpErrors) problems.push(`http >=400: ${e.slice(0, 300)}`);
    if (problems.length) {
      fail('page hygiene violated:\n  - ' + problems.join('\n  - '));
    }
  }

  // Seed storage, then navigate. Storage is set via addInitScript so it is
  // present before any app code runs (the app reads the token on boot).
  async goto(path, { theme = this.defaultTheme } = {}) {
    const p = this.page;
    const token = this.token;
    const themeVal = theme;
    // The stub pass mode's visit beacon tags each visit with the playwright
    // project (set by the runner fixture); absent in other modes.
    const project = process.env.UI_PLAYWRIGHT_PROJECT || '';
    await p.addInitScript(([t, th, pr]) => {
      try {
        if (t) localStorage.setItem('kubeadp.token', t);
        localStorage.setItem('kubeadp-theme', th);
        window.__visitProject = pr || '';
      } catch {
        /* storage unavailable */
      }
    }, [token, themeVal, project]);
    await p.goto(path, { waitUntil: 'domcontentloaded' });
    await p.waitForLoadState('networkidle', { timeout: 20000 }).catch(() => {});
    this.theme = themeVal;
  }

  async login() {
    if (this.token) {
      return; // token is pre-seeded by goto(); the app is signed in on boot.
    }
    // Fallback: operate the bearer-token login form.
    const p = this.page;
    await p.goto('/login', { waitUntil: 'domcontentloaded' }).catch(() => {});
    await p.waitForSelector('#bearer-token', { timeout: 10000 });
    await p.fill('#bearer-token', this.token);
    await p.getByRole('button', { name: /sign in/i }).click();
    await p.waitForLoadState('networkidle', { timeout: 20000 }).catch(() => {});
  }

  // Read a data-testid panel and return its text content.
  panelText(testid) {
    return this.page.locator(`[data-testid=${testid}]`).innerText({ timeout: 10000 });
  }

  // Operate the theme control and verify the effect on <html class>.
  async setTheme(mode) {
    const p = this.page;
    const btn = p.locator(`[data-testid=theme-${mode}]`);
    if (await btn.isVisible({ timeout: 3000 }).catch(() => false)) {
      await btn.click();
    } else {
      // Mobile: sidebar hidden. Use the stored-theme mechanism, then reload.
      await p.evaluate((m) => localStorage.setItem('kubeadp-theme', m), mode);
      await p.reload({ waitUntil: 'domcontentloaded' });
      await p.waitForLoadState('networkidle', { timeout: 20000 }).catch(() => {});
    }
    const isDark = await p.evaluate(() =>
      document.documentElement.classList.contains('dark'),
    );
    if (mode === 'dark' && !isDark) fail('theme: clicked/selected dark but <html> has no .dark class');
    if (mode === 'light' && isDark) fail('theme: clicked/selected light but <html> still has .dark class');
    this.theme = mode;
  }

  // Wait until a predicate on the page resolves true (polling).
  async waitFor(fn, { timeout = 20000, interval = 250, message = 'condition' } = {}) {
    const deadline = Date.now() + timeout;
    let last;
    for (;;) {
      try {
        last = await fn();
        if (last) return last;
      } catch (e) {
        last = e;
      }
      if (Date.now() > deadline) {
        fail(`timed out after ${timeout}ms waiting for ${message}`);
      }
      await new Promise((r) => setTimeout(r, interval));
    }
  }

  // Toast helper: the app renders toasts in a fixed bottom-right container.
  async toastText(pattern, { timeout = 8000 } = {}) {
    return this.waitFor(async () => {
      const texts = await this.page
        .locator('.fixed.bottom-4.right-4 span')
        .allInnerTexts()
        .catch(() => []);
      const hit = texts.find((t) => pattern.test(t));
      return hit || null;
    }, { timeout, message: `toast matching ${pattern}` });
  }
}

/**
 * Click a tab locator and wait for document.body to have non-empty rendered text.
 * Self-contained inside tests/system/ui/ so packaged pod runs have no out-of-tree requires.
 */
async function clickTabAndWait(page, tabLocator, opts = {}) {
  const timeout = opts.timeout || 5000;
  await tabLocator.click();
  await page.waitForFunction(
    () => document.body && document.body.innerText.trim().length > 0,
    { timeout }
  );
}

/**
 * Expand all collapsed FormShell sections on the page, waiting for every
 * collapsible section button to report aria-expanded="true".
 */
async function expandAllSections(page, opts = {}) {
  const timeout = opts.timeout || 5000;
  const expandBtn = page.getByRole('button', { name: /^Expand All$/ }).first();
  if (await expandBtn.isVisible().catch(() => false)) {
    await expandBtn.click();
    await page.waitForFunction(
      () => {
        const btns = [...document.querySelectorAll('form section > button[aria-expanded]')];
        return btns.length === 0 || btns.every((b) => b.getAttribute('aria-expanded') === 'true');
      },
      { timeout }
    );
  }
}

module.exports = { UIRunner, clickTabAndWait, expandAllSections };
