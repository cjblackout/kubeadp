// A2A Mesh page (M7): directory, A2APolicies CRUD, and audit "Audit is off" state.
const { test, expect } = require('@playwright/test');
const { createHarness } = require('../harness');
const { createFixtures, installMockRoutes } = require('../fixtures');
const { gotoAndWaitReady } = require('../lib');

const BASE_URL = process.env.BASE_URL || 'http://localhost:2746';
const TOKEN = process.env.TOKEN || 'mock-bearer-token';

test.describe('A2A Mesh page', () => {
  test('renders directory, policies, and audit-off state', async ({ page }) => {
    const fixtures = createFixtures();
    await installMockRoutes(page, fixtures);
    const h = createHarness('23-a2a', {});
    await h.loginWithToken(page, BASE_URL, TOKEN);

    await gotoAndWaitReady(page, `${BASE_URL}/a2a`);
    await expect(page.getByRole('heading', { name: /A2A Mesh/i })).toBeVisible();

    // Directory tab is active by default
    await expect(page.getByRole('heading', { name: /Mesh Directory/i })).toBeVisible();

    // Policies tab
    await page.getByRole('button', { name: /Policies/i }).click();
    await expect(page.getByRole('heading', { name: /A2APolicies/i })).toBeVisible();
    await expect(page.getByRole('button', { name: /Create Policy/i })).toBeVisible();

    // Audit tab
    await page.getByRole('button', { name: /Audit/i }).click();
    await expect(page.getByRole('heading', { name: /A2A Audit/i })).toBeVisible();
    // When audit is off by default, the "Audit is off" state is shown
    await expect(page.getByText('Audit is off', { exact: true })).toBeVisible();
  });
});
