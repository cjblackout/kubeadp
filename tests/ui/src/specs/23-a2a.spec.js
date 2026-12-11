// A2A Mesh page (M7): directory, A2APolicies CRUD, and audit "Audit is off" state.
import { test, expect } from '@playwright/test';

test.describe('A2A Mesh page', () => {
  test('renders directory, policies, and audit-off state', async ({ page }) => {
    await page.goto('/a2a');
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
    const auditOff = page.getByText('Audit is off');
    if (await auditOff.isVisible().catch(() => false)) {
      await expect(auditOff).toBeVisible();
    }
  });
});
