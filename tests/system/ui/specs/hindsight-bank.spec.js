// Playwright spec for Hindsight bank display and overrides (KA-180).
import { test, expect } from '@playwright/test';

test.describe('Hindsight bank resolution', () => {
  test('job create form accepts Hindsight bank override', async ({ page }) => {
    await page.goto('/jobs/new');
    await expect(page.getByText('Hindsight Bank')).toBeVisible();
  });
});
