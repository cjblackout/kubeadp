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

module.exports = {
  gotoAndWaitReady,
  assertNoHorizontalOverflow,
};
