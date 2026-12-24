// Phone-width layout sweep + Raw/Edit icon placement checks.
//
// Runs under specific Playwright projects only (gated by ctx.projectName):
//   - mobile-light: widths 360/390/412, light theme, layout sweep of every route
//   - mobile-dark:  same widths, dark theme
//   - desktop-light: Raw/Edit icon order, accessible name, focus ring checks
// Other projects are a no-op pass so the same suite file still runs 4x
// without duplicating the expensive mobile sweep.

const {
  gotoAndWaitReady,
  assertNoHorizontalOverflow,
  waitForThemeApplied,
} = require('../lib');

const ROUTES = [
  '/',
  '/jobs',
  '/jobs/default/job-running-01',
  '/cronjobs',
  '/cronjobs/default/nightly-audit',
  '/agents',
  '/agents/default/worker-opencode',
  '/agents/default/orch-antigravity',
  '/service-accounts',
  '/teams',
  '/teams/default/core-team',
  '/messaging',
  '/projects',
  '/projects/default/web-app',
  '/templates',
  '/templates/default/tpl-default',
  '/sessions',
  '/registries',
  '/registries/default/official-catalog',
  '/config',
];

const PHONE_WIDTHS = [360, 390, 412];

// Make the orchestrator name long enough to overflow a phone-width header
// (used to verify the name truncates instead of squeezing the badges).
function renameFixtureForLongName(fixtures) {
  const oldName = 'orch-antigravity';
  const newName = 'very-long-orchestrator-agent-name-for-phone-check';
  const agent = fixtures.agents.find((a) => a.name === oldName);
  if (agent) agent.name = newName;
  for (const s of fixtures.sessions || []) {
    if (s.agentName === oldName) s.agentName = newName;
    if (s.spec && s.spec.agentRef === oldName) s.spec.agentRef = newName;
  }
  for (const t of fixtures.teams || []) {
    for (const m of t.members || []) {
      if (m.name === oldName) m.name = newName;
    }
  }
  return newName;
}

// Walks every visible interactive/text-bearing element and checks that no
// pair of two visible elements overlaps by more than a small threshold
// (intentionally stacked elements are rare; if a false positive appears it
// should be added to `IGNORE_PAIRS` with a reason). The function is
// serialized into the page, so it must be self-contained (no module-scope
// references).
function overlapsVisibleInteractives() {
  // getBoundingClientRect reports an inline element's full text box even when
  // an ancestor with overflow hidden/auto/scroll clips it (a long link
  // truncated by a `truncate` container still reports its unclipped width).
  // Intersect the element's rect with every clipping ancestor so overlaps are
  // judged on what is actually rendered.
  function visibleRect(el) {
    const b = el.getBoundingClientRect();
    const r = { left: b.left, top: b.top, right: b.right, bottom: b.bottom };
    let p = el.parentElement;
    while (p && p !== document.documentElement) {
      const cs = getComputedStyle(p);
      if (cs.overflowX !== 'visible' || cs.overflowY !== 'visible') {
        const c = p.getBoundingClientRect();
        r.left = Math.max(r.left, c.left);
        r.top = Math.max(r.top, c.top);
        r.right = Math.min(r.right, c.right);
        r.bottom = Math.min(r.bottom, c.bottom);
        if (r.right <= r.left || r.bottom <= r.top) break;
      }
      p = p.parentElement;
    }
    return {
      left: r.left,
      top: r.top,
      right: r.right,
      bottom: r.bottom,
      width: r.right - r.left,
      height: r.bottom - r.top,
    };
  }
  const els = Array.from(
    document.querySelectorAll('a[href], button, [role="button"]')
  ).filter((el) => {
    const r = visibleRect(el);
    return r.width > 2 && r.height > 2 && r.bottom > 0 && r.top < window.innerHeight;
  });
  const pairs = [];
  for (let i = 0; i < els.length; i++) {
    for (let j = i + 1; j < els.length; j++) {
      const a = visibleRect(els[i]);
      const b = visibleRect(els[j]);
      const interW = Math.min(a.right, b.right) - Math.max(a.left, b.left);
      const interH = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
      if (interW <= 0 || interH <= 0) continue;
      const inter = interW * interH;
      const minArea = Math.min(a.width * a.height, b.width * b.height);
      if (minArea > 0 && inter / minArea > 0.3) {
        pairs.push([els[i].tagName, els[j].tagName, inter / minArea]);
      }
    }
  }
  return pairs;
}

function checkTruncatesHaveWidth() {
  // Any *visible* .truncate element with a text node should not be squeezed
  // to zero. Elements hidden at this breakpoint (display:none, e.g. the
  // sm-only pagination footer or sm-only row meta) have no rendered box and
  // cannot be squeezed.
  const bad = [];
  for (const el of Array.from(document.querySelectorAll('.truncate'))) {
    if (!el.checkVisibility({ checkOpacity: false, checkVisibilityCSS: true })) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 8) bad.push({ cls: el.className, w: r.width });
  }
  return bad;
}

async function sweepPhone(page, h, ctx, theme, orchName) {
  const expectedDark = theme === 'dark';
  await page.emulateMedia({ colorScheme: theme });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);
  await waitForThemeApplied(page, expectedDark);

  const routes = ROUTES.map((r) =>
    r === '/agents/default/orch-antigravity' && orchName
      ? `/agents/default/${orchName}`
      : r
  );

  for (const width of PHONE_WIDTHS) {
    await page.setViewportSize({ width, height: 844 });
    for (const route of routes) {
      await h.step(`ui_phone_${theme}_${width}_${route.replace(/[^a-z0-9]+/gi, '_') || 'home'}`, async () => {
        await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
        await assertNoHorizontalOverflow(page, h, `phone ${width}px ${route}`);
        const overlaps = await page.evaluate(overlapsVisibleInteractives);
        if (overlaps.length) {
          throw new Error(
            `overlap at ${width}px on ${route}: ${JSON.stringify(overlaps.slice(0, 3))}`
          );
        }
        const badTrunc = await page.evaluate(checkTruncatesHaveWidth);
        if (badTrunc.length) {
          throw new Error(
            `zero-width truncate at ${width}px on ${route}: ${JSON.stringify(badTrunc.slice(0, 3))}`
          );
        }
      });
    }
  }

  // Sessions defect case: name on its own line (with Open Agent), badges on
  // a second line, name has real visible width, at 390px.
  await page.setViewportSize({ width: 390, height: 844 });
  await h.step('ui_phone_sessions_group_header_phone_layout', async () => {
    await gotoAndWaitReady(page, `${ctx.baseUrl}/sessions`);
    const section = page.locator('[data-testid^="agent-sessions-section-"]').first();
    await section.waitFor({ timeout: 10000 });
    const name = section.locator('button span.font-display.text-sm.font-semibold').first();
    const link = section.locator('a:has-text("Open Agent")').first();
    const badges = section.locator('[data-testid="agent-sessions-mobile-badges"] span').first();
    const nameBox = await name.boundingBox();
    const linkBox = await link.boundingBox();
    const badgeBox = await badges.boundingBox();
    if (!nameBox || !linkBox) throw new Error('name or Open Agent link not found');
    if (!badgeBox) throw new Error('mobile badges container not visible on phone');
    if (nameBox.width < 40) {
      throw new Error(`session agent name width ${nameBox.width}px < 40px`);
    }
    if (Math.abs(nameBox.y - linkBox.y) > 8) {
      throw new Error(`name y=${nameBox.y} and Open Agent y=${linkBox.y} not on same line`);
    }
    if (nameBox.x + nameBox.width > linkBox.x + 1) {
      throw new Error(`name right=${nameBox.x + nameBox.width} overlaps link left=${linkBox.x}`);
    }
    if (badgeBox.y < nameBox.y + nameBox.height - 2) {
      throw new Error(
        `badge y=${badgeBox.y} should be below name (name bottom=${nameBox.y + nameBox.height})`
      );
    }
  });

  // Session drawer row touch targets: on phone, action buttons are >=40px.
  await h.step('ui_phone_session_row_touch_targets', async () => {
    // Session section defaults to expanded; expand explicitly if needed.
    const section = page.locator('[data-testid^="agent-sessions-section-"]').first();
    const toggle = section.locator('button[aria-expanded]').first();
    if ((await toggle.getAttribute('aria-expanded')) !== 'true') {
      await toggle.click();
    }
    const stopBtn = page.locator('button[aria-label^="Stop session"]').first();
    const restartBtn = page.locator('button[aria-label^="Restart session"]').first();
    const deleteBtn = page.locator('button[aria-label^="Delete session"]').first();
    const rawBtn = page.locator('[data-testid="raw-button"]').first();
    for (const [label, btn] of [
      ['Stop', stopBtn],
      ['Restart', restartBtn],
      ['Delete', deleteBtn],
      ['Raw', rawBtn],
    ]) {
      const box = await btn.boundingBox();
      if (!box) throw new Error(`${label} action button not visible on session row`);
      if (box.height < 40 || box.width < 40) {
        throw new Error(`${label} action target ${box.width}x${box.height} < 40px`);
      }
    }
  });
}

async function checkDesktopIconPlacement(page, h, ctx) {
  // Detail pages should always show [Raw, Edit] icon buttons in that order,
  // top-right, with accessible names, tooltips and keyboard focus rings.
  const detailRoutes = [
    '/agents/default/worker-opencode',
    '/agents/default/orch-antigravity',
    '/templates/default/tpl-default',
    '/projects/default/web-app',
    '/teams/default/core-team',
    '/cronjobs/default/nightly-audit',
    '/jobs/default/job-running-01',
    '/registries/default/official-catalog',
    '/config',
  ];

  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  for (const route of detailRoutes) {
    await h.step(`ui_desktop_icon_placement_${route.replace(/[^a-z0-9]+/gi, '_') || 'home'}`, async () => {
      await gotoAndWaitReady(page, `${ctx.baseUrl}${route}`);
      const raw = page.locator('[data-testid="raw-button"]').first();
      await raw.waitFor({ timeout: 10000 });
      if (!(await raw.isVisible())) throw new Error('Raw icon not visible');
      const rawBox = await raw.boundingBox();
      if (!rawBox) throw new Error('Raw icon has no bounding box');
      if (!(await raw.getAttribute('title'))) throw new Error('Raw icon missing title tooltip');
      const rawAria = await raw.getAttribute('aria-label');
      if (rawAria !== 'Raw') throw new Error(`Raw icon aria-label=${rawAria}`);

      // Edit icon is expected on every detail page (on a job it edits the display name) except Config
      // (uses inline Edit tab).
      const editLabel = route.startsWith('/jobs/') ? 'Edit Display Name' : 'Edit';
      const hasEdit = route !== '/config';
      if (hasEdit) {
        const edit = page.locator('[data-testid="edit-button"]').first();
        await edit.waitFor({ timeout: 10000 });
        const editBox = await edit.boundingBox();
        if (!editBox) throw new Error('Edit icon has no bounding box');
        if (editBox.x < rawBox.x + rawBox.width - 2) {
          throw new Error(`Edit icon x=${editBox.x} should be to the right of Raw (right=${rawBox.x + rawBox.width})`);
        }
        if (Math.abs(editBox.y - rawBox.y) > 4) {
          throw new Error(`Edit y=${editBox.y} and Raw y=${rawBox.y} not aligned`);
        }
        if ((await edit.getAttribute('aria-label')) !== editLabel) {
          throw new Error(`Edit icon aria-label is not "${editLabel}"`);
        }
      } else {
        const edit = page.locator('[data-testid="edit-button"]');
        if ((await edit.count()) > 0) {
          throw new Error(`unexpected Edit icon on ${route}`);
        }
      }

      // Keyboard focus ring: tab to Raw and confirm it receives focus.
      await raw.focus();
      const focused = await page.evaluate(() => {
        const el = document.activeElement;
        return el && el.getAttribute && el.getAttribute('data-testid');
      });
      if (focused !== 'raw-button') {
        throw new Error(`Raw icon did not receive keyboard focus (focused=${focused})`);
      }
    });
  }
}

async function runSection(page, h, ctx) {
  const proj = ctx.projectName || '';
  if (proj.startsWith('mobile-light')) {
    const newName = renameFixtureForLongName(ctx.fixtures);
    await sweepPhone(page, h, ctx, 'light', newName);
  } else if (proj.startsWith('mobile-dark')) {
    const newName = renameFixtureForLongName(ctx.fixtures);
    await sweepPhone(page, h, ctx, 'dark', newName);
  } else if (proj.startsWith('desktop-light')) {
    await checkDesktopIconPlacement(page, h, ctx);
  } else {
    // No-op pass for the remaining project.
    await h.step('ui_phone_widths_noop', async () => {
      h.assert(true, 'section not run under this project');
    });
  }
}

module.exports = runSection;
