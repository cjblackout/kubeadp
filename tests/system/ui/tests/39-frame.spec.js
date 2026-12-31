'use strict';
// Console system suite — spec 39: the frame.
//
// replaces: ui-b/08-theme-a11y
// replaces: ui-b/09-mobile-responsive
// replaces: ui-b/10-link-crawl-keyboard
// replaces: ui-b/19-phone-widths (the phone sweep over the pages this suite
//   runs on, at 360/390/412, plus the desktop Raw/Edit icon placement; the
//   old session-row touch targets are not carried - the product moved
//   sessions onto the agent detail page)
// replaces: ui-b/21-lists-and-sidebar (the /cronjobs list check runs in the
//   phone sweep - the stub has no Cron Jobs page, so the desktop table check
//   stays on the routes the stub renders)
// replaces: ui-b/29-search-menus-and-models (search and sidebar parts only;
//   the model picker, sessions table, stop confirmation, leaving-a-changed
//   form and placeholder steps belong to the forms/sessions areas)
//
// The frame the console draws around every page: the dashboard, the grouped
// sidebar (keyboard-collapsible, persisted, the active section unfolds),
// the theme group, the global search, addresses (the open tab and the sort
// state), back and forward, reload, a keyboard-only journey, phone layout,
// and the wording and contrast of user-facing text. Every link of every
// page leads somewhere: a crawl walks each address and every internal link
// it finds, and none of them may land on a dead page.
//
// Healthy server throughout - no injected faults.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');

const NS = env.ns;

// Internal terms the console must never show to users (old ui-b/08 lint).
const FORBIDDEN_TERM = /spec\.|status\.|peerGroup|daemon|supervis|reconcil|kubeopencode|\bPTY\b|CRD\b|KA-\d+|engine_ready|worker API|\bagy\b|\bclaude\b(?!\s+code|-code|-sonnet|-opus|-haiku)/i;

async function scopeNs(runner) {
  runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

// Page text with machine content stripped (old ui-b/08 wording check).
function bodyText(p) {
  return p.evaluate(() => {
    const clone = document.body.cloneNode(true);
    clone.querySelectorAll('pre, code, .cm-editor, .xterm').forEach((n) => n.remove());
    return clone.innerText || '';
  });
}

function nav(p) {
  return p.locator('nav[aria-label="Main navigation"]').first();
}

function nonEmpty(p) {
  return p.waitForFunction(() => document.body.innerText.trim().length > 0, null, { timeout: 20000 });
}

// Ported from the old ui-b/19 sweep: pairs of visible interactive elements
// that overlap by more than a small threshold (judged on what is actually
// rendered, i.e. the rect clipped by scrolling ancestors).
const OVERLAPS_EVAL = () => {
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
      left: r.left, top: r.top, right: r.right, bottom: r.bottom,
      width: r.right - r.left, height: r.bottom - r.top,
    };
  }
  const els = Array.from(document.querySelectorAll('a[href], button, [role="button"]')).filter((el) => {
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
        pairs.push([els[i].tagName, els[j].tagName, Math.round((inter / minArea) * 100) / 100]);
      }
    }
  }
  return pairs;
};

// Ported from the old ui-b/19 sweep: a visible truncated element must keep
// a readable width.
const SQUEEZED_EVAL = () => {
  const bad = [];
  for (const el of Array.from(document.querySelectorAll('.truncate'))) {
    if (!el.checkVisibility({ checkOpacity: false, checkVisibilityCSS: true })) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 8) bad.push({ cls: String(el.className).slice(0, 40), w: Math.round(r.width) });
  }
  return bad;
};

test.describe('frame (39)', () => {
  test('dashboard shows the jobs and the agents', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/');
    await p.getByRole('heading', { name: 'Dashboard' }).waitFor();
    const jobs = await p.getByRole('heading', { name: 'Recent Jobs' }).count();
    const agents = await p.getByRole('heading', { name: 'Agents' }).count();
    if (jobs < 1 && agents < 1) fail('dashboard: neither the jobs nor the agents section is shown');
    const text = await bodyText(p);
    if (jobs > 0) includes(text, fx.job.name, 'dashboard lists the fixture job');
    if (agents > 0) includes(text, fx.agent.name, 'dashboard lists the fixture agent');
  });

  test('sidebar groups every navigation entry', async ({ runner, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const n = nav(p);
    for (const label of ['Work', 'Agents', 'Organisation', 'System']) {
      await n.getByRole('button', { name: label, exact: true }).waitFor();
    }
    for (const label of ['Jobs', 'Cron Jobs', 'Sessions', 'Templates', 'Messaging', 'Projects', 'Teams', 'Roles']) {
      await n.getByRole('link', { name: label, exact: true }).waitFor();
    }
    equal(await n.getByRole('link', { name: 'Configuration' }).count(), 1, 'the System section links to Configuration');
    equal(await n.getByRole('link', { name: 'Service Accounts' }).count(), 0, 'no Service Accounts entry');
    equal(await p.locator('a[href^="/service-accounts"]').count(), 0, 'no link to /service-accounts');
  });

  test('sidebar sections collapse by keyboard and persist', async ({ runner, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/agents');
    await p.getByRole('heading', { name: 'Agents' }).waitFor();
    const work = nav(p).getByRole('button', { name: 'Work' });
    await work.focus();
    await p.keyboard.press('Enter');
    equal(await work.getAttribute('aria-expanded'), 'false', 'Enter collapses the section');
    await p.reload();
    await p.getByRole('heading', { name: 'Agents' }).waitFor();
    equal(await nav(p).getByRole('button', { name: 'Work' }).getAttribute('aria-expanded'), 'false', 'the collapsed state survives a reload');
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    equal(await nav(p).getByRole('button', { name: 'Work' }).getAttribute('aria-expanded'), 'true', 'the active section unfolds on its own');
  });

  test('theme group picks a mode and stores it', async ({ runner, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const grp = p.getByRole('group', { name: 'Theme' });
    await grp.waitFor();
    for (const m of ['System', 'Light', 'Dark']) {
      await grp.getByRole('button', { name: m }).waitFor();
    }
    await runner.setTheme('dark');
    const stored = await p.evaluate(() => localStorage.getItem('kubeadp-theme'));
    equal(stored, 'dark', 'the chosen theme is stored');
  });

  test('top bar names the namespace; phones fit, no overlap, menu opens', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    const phone = test.info().project.name.startsWith('mobile');
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const topText = await p.locator('header').first().innerText();
    includes(topText, NS, 'the top bar names the selected namespace');
    if (!phone) {
      equal(await p.getByRole('button', { name: 'Open navigation menu' }).count(), 0, 'no menu button on desktop');
      return;
    }
    // The old ui-b/19 sweep, restricted to the pages this suite runs on:
    // every shared route at each phone width must fit horizontally, keep its
    // controls from overlapping, and keep truncated text readable.
    const routes = [
      '/', '/jobs', '/agents',
      '/agents/' + NS + '/' + fx.agent.name,
      '/jobs/' + NS + '/' + fx.job.name,
      '/templates', '/projects', '/teams', '/roles', '/cronjobs',
    ];
    for (const width of [360, 390, 412]) {
      await p.setViewportSize({ width, height: 844 });
      for (const route of routes) {
        await runner.goto(route);
        await nonEmpty(p);
        const [scroll, inner] = await p.evaluate(() => [document.documentElement.scrollWidth, window.innerWidth]);
        if (scroll > inner + 1) fail('phone ' + width + 'px ' + route + ': horizontal overflow (' + scroll + ' > ' + inner + ')');
        const overlaps = await p.evaluate(OVERLAPS_EVAL);
        if (overlaps.length) fail('phone ' + width + 'px ' + route + ': overlapping controls ' + JSON.stringify(overlaps.slice(0, 3)));
        const squeezed = await p.evaluate(SQUEEZED_EVAL);
        if (squeezed.length) fail('phone ' + width + 'px ' + route + ': zero-width truncation ' + JSON.stringify(squeezed.slice(0, 3)));
      }
    }
    await p.setViewportSize({ width: 390, height: 844 });
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const menu = p.getByRole('button', { name: 'Open navigation menu' });
    await menu.waitFor();
    await menu.click();
    await nav(p).getByRole('link', { name: 'Jobs', exact: true }).waitFor({ state: 'visible' });
    await p.locator('[data-testid=theme-dark]').waitFor({ state: 'visible' });
  });

  test('detail pages place Raw and Edit icons for keyboard use', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    const routes = [
      ['/jobs/' + NS + '/' + fx.job.name, 'Edit Display Name'],
      ['/agents/' + NS + '/' + fx.agent.name, 'Edit'],
    ];
    for (const [route, editLabel] of routes) {
      await runner.goto(route);
      await nonEmpty(p);
      const raw = p.locator('[data-testid=raw-button]').first();
      await raw.waitFor();
      equal(await raw.getAttribute('aria-label'), 'Raw', 'the Raw icon names itself on ' + route);
      equal((await raw.getAttribute('title')) ? 1 : 0, 1, 'the Raw icon has a tooltip on ' + route);
      const edit = p.locator('[data-testid=edit-button]').first();
      await edit.waitFor();
      equal(await edit.getAttribute('aria-label'), editLabel, 'the Edit icon names its action on ' + route);
      const rawBox = await raw.boundingBox();
      const editBox = await edit.boundingBox();
      if (!rawBox || !editBox) fail('an icon has no box on ' + route);
      if (editBox.x < rawBox.x + rawBox.width - 2) fail('the Edit icon is not to the right of Raw on ' + route);
      if (Math.abs(editBox.y - rawBox.y) > 4) fail('the Edit and Raw icons are not aligned on ' + route);
      await raw.focus();
      equal(await p.evaluate(() => document.activeElement && document.activeElement.getAttribute('data-testid')), 'raw-button', 'Raw receives keyboard focus on ' + route);
    }
  });

  test('search finds an object, opens it, and names a miss', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    await p.getByRole('button', { name: 'Search', exact: true }).first().click();
    const dlg = p.getByRole('dialog', { name: 'Search' });
    await dlg.waitFor();
    const combo = dlg.getByRole('combobox');
    equal(await combo.getAttribute('aria-label'), 'Search all namespaces', 'the search field is labelled for every namespace');
    await combo.fill(fx.agent.name);
    const opt = dlg.getByRole('option').first();
    await opt.waitFor();
    includes(await opt.innerText(), fx.agent.name, 'the hit names the object');
    includes(await opt.innerText(), NS, 'the search hit names its namespace');
    await p.keyboard.press('Enter');
    await p.waitForURL('**/agents/' + NS + '/' + fx.agent.name);
    await p.keyboard.press('Control+k');
    await dlg.waitFor();
    await dlg.getByRole('combobox').fill('no-such-object-xyz');
    await p.getByText('No results.').waitFor();
    includes(await p.getByText('No results.').innerText(), 'No results.', 'a miss is named as a miss');
    await p.keyboard.press('Escape');
    await dlg.waitFor({ state: 'hidden' });
  });

  test('keyboard only: navigate, search, open', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const link = nav(p).getByRole('link', { name: 'Agents' });
    await link.focus();
    await p.keyboard.press('Enter');
    await p.getByRole('heading', { name: 'Agents' }).waitFor();
    await p.keyboard.press('Control+k');
    const dlg = p.getByRole('dialog', { name: 'Search' });
    await dlg.waitFor();
    await dlg.getByRole('combobox').fill(fx.agent.name);
    const opt = dlg.getByRole('option').first();
    await opt.waitFor();
    includes(await opt.innerText(), NS, 'the keyboard hit names its namespace');
    await p.keyboard.press('Enter');
    await p.waitForURL('**/agents/' + NS + '/' + fx.agent.name);
  });

  test('every link of every page leads somewhere', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    const targets = [
      '/', '/jobs', '/cronjobs', '/agents', '/sessions', '/teams', '/messaging',
      '/projects', '/templates', '/config', '/logs', '/roles',
      '/jobs/' + NS + '/' + fx.job.name, '/agents/' + NS + '/' + fx.agent.name,
    ];
    const visited = new Set();
    const queue = targets.slice();
    while (queue.length) {
      const t = queue.shift();
      if (visited.has(t)) continue;
      visited.add(t);
      await runner.goto(t);
      await nonEmpty(p);
      const dead = (await p.getByRole('heading', { name: 'Page Not Found' }).count())
        + (await p.getByRole('heading', { name: 'Job Not Found' }).count());
      equal(dead, 0, 'the address ' + t + ' is a dead page');
      const hrefs = await p.evaluate(() =>
        Array.from(new Set(
          Array.from(document.querySelectorAll('a[href^="/"]'))
            .map((a) => a.getAttribute('href'))
            .filter((h) => h && !h.startsWith('/s/') && h.indexOf('#') < 0)
        ))
      );
      for (const h of hrefs.slice(0, 30)) {
        if (!visited.has(h)) queue.push(h);
      }
    }
    if (visited.size < targets.length) fail('crawl: only ' + visited.size + ' of ' + targets.length + ' pages reached');
  });

  test('the open tab is in the address and reload keeps it', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs/' + NS + '/' + fx.job.name + '#logs');
    await p.getByRole('heading', { name: fx.job.name }).waitFor();
    const bar = p.locator('nav[aria-label="Tabs"]').first();
    await bar.getByRole('button', { name: 'Logs' }).waitFor();
    await bar.getByRole('button', { name: 'Logs' }).click();
    equal(await p.evaluate(() => location.hash), '#logs', 'the open tab is in the address');
    await p.reload();
    await p.getByRole('heading', { name: fx.job.name }).waitFor();
    equal(await p.evaluate(() => location.hash), '#logs', 'reload keeps the tab in the address');
  });

  test('sort state lives in the address and every list shows a table', async ({ runner, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    const thead = p.locator('thead').first();
    const nameBtn = thead.getByRole('button', { name: 'Name' });
    await nameBtn.waitFor();
    await nameBtn.click();
    await p.waitForFunction(() => {
      const u = new URL(location.href);
      return u.searchParams.get('sort') === 'name' && u.searchParams.get('order') === 'asc';
    }, null, { timeout: 10000 });
    await nameBtn.click();
    await p.waitForFunction(() => {
      const u = new URL(location.href);
      return u.searchParams.get('sort') === 'name' && u.searchParams.get('order') === 'desc';
    }, null, { timeout: 10000 });
    equal(await thead.locator('th[aria-sort]').count() > 0 ? 1 : 0, 1, 'the sorted column carries aria-sort');
    equal(await thead.getByRole('button', { name: 'State' }).count() > 0 ? 1 : 0, 1, 'the State column sorts like Name');
    for (const [route, heading] of [['/agents', 'Agents'], ['/templates', 'Templates'], ['/projects', 'Projects'], ['/teams', 'Teams'], ['/roles', 'Roles']]) {
      await runner.goto(route);
      await p.getByRole('heading', { name: heading }).waitFor();
      const tables = await p.getByRole('table').count();
      const text = await p.evaluate(() => document.body.innerText);
      if (tables < 1 && !/No /i.test(text)) fail('list ' + route + ' shows neither a table nor an empty state');
      // When the list sorts by Name, the sort state lives in the address.
      const nameBtn2 = p.locator('thead').first().getByRole('button', { name: 'Name', exact: true });
      if (await nameBtn2.count()) {
        await nameBtn2.click();
        await p.waitForFunction(() => new URL(location.href).searchParams.has('sort'), null, { timeout: 10000 }).catch(() => {});
        equal((await p.evaluate(() => new URL(location.href).searchParams.has('sort'))) ? 1 : 0, 1, 'sorting ' + route + ' writes the sort state to the address');
      }
    }
  });

  test('back and forward keep the journey', async ({ runner, fixture: fx, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    await p.getByRole('link', { name: fx.job.name }).first().click();
    await p.waitForURL('**/jobs/' + NS + '/' + fx.job.name);
    // The console is one page: back is a history step, not a new document.
    await p.evaluate(() => { window.spec39WindowAlive = true; });
    await p.goBack();
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    equal(await p.evaluate(() => location.pathname), '/jobs', 'back restores the list address');
    equal(await p.evaluate(() => (window.spec39WindowAlive ? 'alive' : 'reloaded')), 'alive', 'back is a history step, not a page load');
    await p.goForward();
    await p.waitForURL('**/jobs/' + NS + '/' + fx.job.name);
    await p.getByRole('heading', { name: fx.job.name }).waitFor();
  });

  test('no internal term in user-facing text', async ({ runner, page: p }) => {
    await scopeNs(runner);
    for (const route of ['/', '/jobs', '/agents']) {
      await runner.goto(route);
      await nonEmpty(p);
      const text = await bodyText(p);
      const m = text.match(FORBIDDEN_TERM);
      equal(m ? 0 : 1, 1, 'no internal term on ' + route + (m ? ' (found: ' + m[0] + ')' : ''));
    }
  });

  test('dark mode keeps readable contrast', async ({ runner, page: p }) => {
    await scopeNs(runner);
    await runner.goto('/jobs');
    await p.getByRole('heading', { name: 'Jobs' }).waitFor();
    await runner.setTheme('dark');
    await p.waitForTimeout(400);
    const bad = await p.evaluate(() => {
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
          if (ratio < 4.5) bad.push(el.tagName + ':' + ratio.toFixed(2));
        }
      }
      return bad.slice(0, 5);
    });
    equal(bad.length, 0, 'no low-contrast element in dark mode' + (bad.length ? ' (found: ' + bad.join(', ') + ')' : ''));
  });
});
