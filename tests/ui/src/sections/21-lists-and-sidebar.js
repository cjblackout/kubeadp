// Verify unified ResourceTable list pages and collapsible sidebar sections
// across desktop, phone, light, dark, and keyboard interactions.

const LIST_ROUTES = [
  { route: '/jobs', heading: 'Jobs', tableLabel: 'Jobs' },
  { route: '/cronjobs', heading: 'Scheduled Jobs', tableLabel: 'Scheduled Jobs' },
  { route: '/agents', heading: 'Agents', tableLabel: 'Agents' },
  { route: '/templates', heading: 'Templates', tableLabel: 'Templates' },
  { route: '/registries', heading: 'Registries', tableLabel: 'Registries' },
  { route: '/projects', heading: 'Projects', tableLabel: 'Projects' },
  { route: '/teams', heading: 'Teams', tableLabel: 'Teams' },
];

async function runListsAndSidebar(page, h, ctx) {
  const { baseUrl } = ctx;

  await h.step('ui_sidebar_sections_and_persistence', async () => {
    await page.goto(`${baseUrl}/`, { waitUntil: 'load' });
    await page.waitForSelector('nav[aria-label="Main navigation"]');

    const nav = page.locator('nav[aria-label="Main navigation"]').first();
    for (const section of ['Work', 'Agents', 'Organisation']) {
      const btn = nav.getByRole('button', { name: section });
      if ((await btn.count()) === 0) throw new Error(`Missing sidebar section: ${section}`);
    }
    const sysBtn = page.locator('button[aria-controls="sidebar-section-system"]');
    if ((await sysBtn.count()) === 0) throw new Error('Missing System sidebar section');

    // Service Accounts page no longer exists.
    if ((await page.getByRole('link', { name: /Service Accounts/i }).count()) > 0) {
      throw new Error('Service Accounts link should not appear in sidebar');
    }

    // Collapse Work via keyboard (Enter), reload, and assert persistence.
    const workBtn = nav.getByRole('button', { name: 'Work' });
    await workBtn.focus();
    await page.keyboard.press('Enter');
    const expandedAfter = await workBtn.getAttribute('aria-expanded');
    if (expandedAfter !== 'false') {
      throw new Error(`Expected Work section collapsed, got aria-expanded=${expandedAfter}`);
    }

    await page.reload({ waitUntil: 'load' });
    const workBtnAfterReload = page.locator('nav[aria-label="Main navigation"]').first().getByRole('button', { name: 'Work' });
    if ((await workBtnAfterReload.getAttribute('aria-expanded')) !== 'false') {
      throw new Error('Expected Work section collapse choice to persist across reload');
    }

    // Navigating to /jobs must force Work open even though collapsed in localStorage.
    await page.goto(`${baseUrl}/jobs`, { waitUntil: 'load' });
    const workBtnOnJobs = page.locator('nav[aria-label="Main navigation"]').first().getByRole('button', { name: 'Work' });
    if ((await workBtnOnJobs.getAttribute('aria-expanded')) !== 'true') {
      throw new Error('Expected active Work section to unfold automatically on /jobs');
    }
  });

  await h.step('ui_unified_list_tables_desktop', async () => {
    for (const item of LIST_ROUTES) {
      await page.goto(`${baseUrl}${item.route}`, { waitUntil: 'load' });
      const heading = page.getByRole('heading', { name: item.heading }).first();
      await heading.waitFor({ state: 'visible', timeout: 15000 });

      const table = page.getByRole('table', { name: item.tableLabel });
      if ((await table.count()) === 0) {
        const hasEmpty = await page.getByText(/No /i).first().isVisible().catch(() => false);
        if (!hasEmpty) {
          throw new Error(`${item.route}: expected table "${item.tableLabel}" or empty state`);
        }
      } else {
        // Verify URL sort persistence when clicking Name column if sortable.
        const nameSortBtn = table.locator('thead button', { hasText: 'Name' });
        if ((await nameSortBtn.count()) > 0) {
          await nameSortBtn.click();
          const url = new URL(page.url());
          if (!url.searchParams.has('sort')) {
            throw new Error(`${item.route}: expected sort param in URL after sorting`);
          }
        }
      }
    }
  });

  await h.step('ui_list_tables_mobile_no_overflow', async () => {
    await page.setViewportSize({ width: 390, height: 844 });
    for (const item of LIST_ROUTES) {
      await page.goto(`${baseUrl}${item.route}`, { waitUntil: 'load' });
      await page.getByRole('heading', { name: item.heading }).first().waitFor({ state: 'visible', timeout: 15000 });
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth > window.innerWidth + 1
      );
      if (overflow) {
        throw new Error(`${item.route}: horizontal overflow detected at 390px`);
      }
    }
  });
}

module.exports = runListsAndSidebar;
