const { gotoAndWaitReady, waitForThemeApplied } = require('../lib');

async function runSection(page, h, ctx) {
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  await h.step('ui_theme_switch_desktop_mobile', async () => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(ctx.baseUrl, { waitUntil: 'domcontentloaded' });
    // The switch is a group of mode buttons in the sidebar.
    const toggle = page.locator('[data-testid="theme-dark"]').first();
    h.assert(await toggle.isVisible({ timeout: 3000 }).catch(() => false), 'Theme switch visible on desktop');

    // On mobile the sidebar is behind the navigation menu.
    await page.setViewportSize({ width: 390, height: 844 });
    const navBtn = page.getByRole('button', { name: 'Open navigation menu' });
    await navBtn.waitFor({ state: 'visible', timeout: 5000 });
    await navBtn.click();
    const mobileToggle = page.locator('[data-testid="theme-dark"]:visible').first();
    h.assert(await mobileToggle.isVisible({ timeout: 3000 }).catch(() => false), 'Theme switch visible on mobile');
  });

  await h.step('ui_a11y_dark_mode_contrast', async () => {
    await page.emulateMedia({ colorScheme: 'dark' });
    await gotoAndWaitReady(page, ctx.baseUrl);
    // The dark class is applied by the app after mount and the UI transitions
    // colors, so wait for the theme to be applied and the transition to settle
    // before measuring: an in-flight blend is not the dark theme.
    await waitForThemeApplied(page, true);
    await page.waitForTimeout(400);
    const lowContrast = await page.evaluate(() => {
      function lum(rgb) {
        const m = rgb.match(/\d+/g);
        if (!m) return 0;
        const [r, g, b] = m.slice(0, 3).map((v) => {
          const c = Number(v) / 255;
          return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
        });
        return 0.2126 * r + 0.7152 * g + 0.0722 * b;
      }
      const bad = [];
      for (const el of document.querySelectorAll('h1,h2,h3,p,span,a,button,label')) {
        const st = getComputedStyle(el);
        if (st.display === 'none' || st.visibility === 'hidden' || !el.innerText.trim()) continue;
        const l1 = lum(st.color);
        const l2 = lum(st.backgroundColor);
        if (st.backgroundColor !== 'rgba(0, 0, 0, 0)' && st.backgroundColor !== 'transparent') {
          const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
          if (ratio < 4.5) bad.push(`${el.tagName}:${ratio.toFixed(2)}`);
        }
      }
      return bad.slice(0, 5);
    });
    h.assert(lowContrast.length === 0, `Low contrast elements in dark mode: ${lowContrast.join(', ')}`);
  });

  await h.step('ui_wording_lint', async () => {
    await page.goto(ctx.baseUrl, { waitUntil: 'domcontentloaded' });
    const text = await page.evaluate(() => {
      const clone = document.body.cloneNode(true);
      clone.querySelectorAll('pre, code, .cm-editor, .xterm').forEach((n) => n.remove());
      return clone.innerText || '';
    });
    const bad = text.match(/spec\.|status\.|peerGroup|daemon|supervis|reconcil|kubeopencode|\bPTY\b|CRD\b|KA-\d+|engine_ready|worker API|\bagy\b|\bclaude\b(?!\s+code|-code|-sonnet|-opus|-haiku)/i);
    h.assert(!bad, `Forbidden internal term in UI: ${bad && bad[0]}`);
  });
}

module.exports = runSection;
