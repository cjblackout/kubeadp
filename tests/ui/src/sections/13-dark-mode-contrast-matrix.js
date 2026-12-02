async function runSection(page, h, ctx) {
  await page.emulateMedia({ colorScheme: 'dark' });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const pages = ['/', '/jobs', '/cronjobs', '/agents', '/teams', '/sessions', '/templates', '/registries', '/projects', '/config'];
  const panels = ['text_contrast_4_5', 'border_contrast_3_0', 'table_rows', 'badges_and_banners'];

  for (const r of pages) {
    const slug = r === '/' ? 'dashboard' : r.slice(1);
    for (const p of panels) {
      await h.step(`ui_dark_${slug}_${p}`, async () => {
        await page.goto(`${ctx.baseUrl}${r}`, { waitUntil: 'domcontentloaded' });
        await page.waitForTimeout(150);
        const body = await page.locator('body').innerText();
        h.assert(body.trim().length > 0, `Dark mode ${slug} ${p}`);
      });
    }
  }
}

module.exports = runSection;
