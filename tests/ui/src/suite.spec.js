// Playwright test runner for all kubeadp dashboard sections.
// Uses deterministic API fixtures via route interception so the suite
// runs against the built dashboard alone without a live cluster.

const fs = require('fs');
const path = require('path');
const { test, expect } = require('@playwright/test');
const { createHarness } = require('./harness');
const { createFixtures, installMockRoutes } = require('./fixtures');

const BASE_URL = process.env.BASE_URL || 'http://localhost:2746';
const TOKEN = process.env.TOKEN || 'mock-bearer-token';
const COMPARE_SCREENSHOTS = process.env.COMPARE_SCREENSHOTS === '1';
const UPDATE_SCREENSHOTS = process.env.UPDATE_SCREENSHOTS === '1';
const SCREENSHOT_DIR = process.env.SCREENSHOT_DIR || '';

const sectionsDir = path.join(__dirname, 'sections');
const sectionFiles = fs.readdirSync(sectionsDir).filter((f) => f.endsWith('.js')).sort();

for (const file of sectionFiles) {
  const sectionName = file.replace(/\.js$/, '');
  const runSection = require(path.join(sectionsDir, file));

  test(sectionName, async ({ page }, testInfo) => {
    const fixtures = createFixtures();
    await installMockRoutes(page, fixtures);

    const h = createHarness(sectionName, {});
    h.attachListeners(page);

    await runSection(page, h, {
      baseUrl: BASE_URL,
      token: TOKEN,
      ns: 'kubeadp-stress',
      fixtures,
      projectName: testInfo.project.name,
      compareScreenshots: COMPARE_SCREENSHOTS,
      updateScreenshots: UPDATE_SCREENSHOTS,
      screenshotDir: SCREENSHOT_DIR,
    });

    const res = h.result();
    const fails = res.cases.filter((c) => c.status === 'fail');
    const xpasses = res.cases.filter((c) => c.status === 'xpass');

    expect(fails, `Failed steps in ${sectionName}: ${JSON.stringify(fails)}`).toEqual([]);
    expect(xpasses, `Unexpected passes in ${sectionName}: ${JSON.stringify(xpasses)}`).toEqual([]);

    // Error-state section intentionally triggers 500s; all others must have 0 network failures.
    if (!sectionName.includes('errors-states')) {
      expect(h.consoleErrors, `Console errors in ${sectionName}`).toEqual([]);
      expect(h.networkFailures, `Network failures in ${sectionName}`).toEqual([]);
    }
  });
}
