// Playwright spec for real (non-mocked) Registry creation via the dashboard form (KA-248 P1).
import { test, expect } from '@playwright/test';

test.describe('Registry create form (real server)', () => {
  test('creates a registry via the dashboard form and navigates to detail', async ({ page }) => {
    const regName = `ui-reg-${Date.now()}`;
    await page.goto('/registries/create');
    await expect(page.getByLabel(/Name/i)).toBeVisible();
    await page.getByLabel(/Name/i).fill(regName);

    const createBtn = page.getByRole('button', { name: /Create Registry/i });
    await createBtn.click();

    await expect(page).toHaveURL(new RegExp(`/registries/[^/]+/${regName}`), { timeout: 15000 });
    await expect(page.getByText(regName)).toBeVisible();
  });
});
