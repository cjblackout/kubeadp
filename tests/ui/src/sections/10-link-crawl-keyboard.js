async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_link_crawl_internal', async () => {
    await page.goto(ctx.baseUrl, { waitUntil: 'domcontentloaded' });
    const hrefs = await page.evaluate(() =>
      [...document.querySelectorAll('a[href^="/"]')].map((a) => a.getAttribute('href')).filter(Boolean)
    );
    const unique = [...new Set(hrefs)].slice(0, 15);
    for (const href of unique) {
      await page.goto(`${ctx.baseUrl}${href}`, { waitUntil: 'domcontentloaded' });
      const body = await page.locator('body').innerText();
      h.assert(body.trim().length > 0, `Empty page at ${href}`);
    }
  });
}

module.exports = runSection;
