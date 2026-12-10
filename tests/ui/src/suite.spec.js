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
      ns: 'default',
      fixtures,
      projectName: testInfo.project.name,
      compareScreenshots: COMPARE_SCREENSHOTS,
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

if (COMPARE_SCREENSHOTS) {
  test('visual-baselines', async ({ page }, testInfo) => {
    const fixtures = createFixtures();
    await installMockRoutes(page, fixtures);
    const h = createHarness('visual-baselines', {});
    await h.loginWithToken(page, BASE_URL, TOKEN);

    const routes = [
      ['dashboard', '/'],
      ['jobs', '/jobs'],
      ['agents', '/agents'],
      ['service-accounts', '/service-accounts'],
      ['teams', '/teams'],
      ['templates', '/templates'],
      ['cronjobs', '/cronjobs'],
      ['registries', '/registries'],
      ['config', '/config'],
    ];

    for (const [name, route] of routes) {
      await page.goto(`${BASE_URL}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      await expect(page).toHaveScreenshot(`${name}-${testInfo.project.name}.png`, {
        fullPage: true,
        animations: 'disabled',
      });
    }
  });
}
