// Shared condition-based wait and layout helpers for Playwright UI sections.

/**
 * Navigate to url and wait until the page body has non-empty rendered text.
 * Replaces fixed waitForTimeout calls with a bounded condition wait.
 */
async function gotoAndWaitReady(page, url, opts = {}) {
  const timeout = opts.timeout || 10000;
  await page.goto(url, { waitUntil: 'domcontentloaded' });
  await page.waitForFunction(
    () => document.body && document.body.innerText.trim().length > 0,
    undefined,
    { timeout }
  );
}

/**
 * Assert there is no horizontal overflow at the current viewport width.
 */
async function assertNoHorizontalOverflow(page, h, label) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth > window.innerWidth + 2
  );
  h.assert(!overflow, `No horizontal overflow on ${label}`);
}

/**
 * Wait until document.body has non-empty rendered text.
 */
async function waitForBodyReady(page, opts = {}) {
  const timeout = opts.timeout || 10000;
  await page.waitForFunction(
    () => document.body && document.body.innerText.trim().length > 0,
    undefined,
    { timeout }
  );
}

/**
 * Wait until document.body.innerText matches a string or RegExp.
 */
async function waitForText(page, pattern, opts = {}) {
  const timeout = opts.timeout || 10000;
  const isRegex = pattern instanceof RegExp;
  const src = isRegex ? pattern.source : String(pattern);
  const flags = isRegex ? pattern.flags : '';
  await page.waitForFunction(
    ({ src, flags, isRegex }) => {
      const txt = document.body ? document.body.innerText : '';
      return isRegex ? new RegExp(src, flags).test(txt) : txt.includes(src);
    },
    { src, flags, isRegex },
    { timeout }
  );
}

/**
 * Wait until dark/light theme class is reflected on <html>.
 */
async function waitForThemeApplied(page, expectedDark, opts = {}) {
  const timeout = opts.timeout || 5000;
  await page.waitForFunction(
    (wantDark) => document.documentElement.classList.contains('dark') === wantDark,
    expectedDark,
    { timeout }
  );
}

/**
 * Click a tab locator and wait for it to become active or for body content to render.
 */
async function clickTabAndWait(page, tabLocator, opts = {}) {
  const timeout = opts.timeout || 5000;
  await tabLocator.click();
  await page.waitForFunction(
    () => document.body && document.body.innerText.trim().length > 0,
    undefined,
    { timeout }
  );
}

/**
 * Expand all collapsed FormShell sections on the page, waiting for every
 * collapsible section button to report aria-expanded="true".
 */
async function expandAllSections(page, opts = {}) {
  const timeout = opts.timeout || 5000;
  // The form's sections mount only once the form data has loaded, so wait for
  // the first collapsible toggle before reading the page: deciding on an empty
  // DOM would race the render and leave sections collapsed.
  await page.locator('form section > button[aria-expanded]').first()
    .waitFor({ state: 'attached', timeout }).catch(() => {});
  const expandBtn = page.getByRole('button', { name: /^Expand All$/ }).first();
  if (await expandBtn.isVisible().catch(() => false)) {
    await expandBtn.click();
  }
  // Also expand any nested uncontrolled CollapsibleSection toggles (e.g. inside
  // ProjectSpecForm). Re-query the locator after every click: expanding a section
  // re-renders the DOM, so a snapshot taken beforehand goes stale.
  for (let i = 0; i < 40; i++) {
    const collapsed = page.locator('form section > button[aria-expanded="false"]');
    const count = await collapsed.count();
    if (count === 0) break;
    let clicked = false;
    for (let j = 0; j < count; j++) {
      const btn = collapsed.nth(j);
      if (await btn.isVisible().catch(() => false)) {
        await btn.click().catch(() => {});
        clicked = true;
        break;
      }
    }
    if (!clicked) break; // every collapsed toggle is hidden (inside a collapsed parent)
    await page.waitForTimeout(150);
  }
  await page.waitForFunction(
    () => {
      const btns = [...document.querySelectorAll('form section > button[aria-expanded]')];
      return btns.length === 0 || btns.every((b) => b.getAttribute('aria-expanded') === 'true');
    },
    undefined,
    { timeout }
  );
}

module.exports = {
  gotoAndWaitReady,
  assertNoHorizontalOverflow,
  waitForBodyReady,
  waitForText,
  waitForThemeApplied,
  clickTabAndWait,
  expandAllSections,
};
