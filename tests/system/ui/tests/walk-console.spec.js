'use strict';

// walk-console.spec.js — deliverable 3: the console walk, run in each of the
// four Playwright projects (desktop/mobile x light/dark). One program over the
// generated console-table.json that walks every page per role, every control
// and every form field, and asserts three truths:
//   - the generated table matches the console catalogue the coverage gate
//     counts (41 pages, 559 controls = 1,118 control x device, 9 kinds);
//   - after the walk every page and every reachable control/field is
//     accounted for: used or reported unreached (never silently skipped);
//   - the browser is clean (zero console/page/network errors) on every page.
//
// The pod's browser does not sign in to the test cluster; the supervisor runs
// this spec there. Nothing here touches product code.

const { test, expect } = require('@playwright/test');
const { Walk, loadTable, deviceTheme } = require('../lib/walk-console');
const { equal, match } = require('../lib/assert');

const ROLES = ['nobody', 'viewer', 'operator', 'admin'];

test.describe('console walk', () => {
  const { device, theme, project } = deviceTheme();

  test(`the generated console table matches the catalogue on ${project}`, () => {
    const t = loadTable();
    // 41 dashboard routes, 559 controls (= 1,118 control x device), 9 kinds:
    // the same numbers coverage.gate counts for the console.
    equal(t.pages.length, 41, 'table lists the 41 console pages');
    equal(t.controls.length, 559, 'table lists every catalogue control (559)');
    equal(t.kinds.length, 9, 'table lists the nine object kinds');
    // device and theme come from the project name; both must be recognised.
    match(project, /(desktop|mobile)-(light|dark)/, 'project is device-theme');
    equal(['desktop', 'mobile'].indexOf(device) > -1, true, 'device is desktop|mobile');
    equal(['light', 'dark'].indexOf(theme) > -1, true, 'theme is light|dark');
  });

  test(`the console table is complete (routes, labels, fields) on ${project}`, () => {
    const t = loadTable();
    // Point 4: every control needs a route AND a label (or a documented
    // accepted reason); every kind needs at least as many form fields as the
    // catalogue counts. A missing route or label is an open point, not a skip.
    const noRoute = t.controls.filter((c) => !c.route);
    equal(noRoute.length, 0, 'every control has a route to reach it');
    const noLabelOpen = t.controls.filter((c) => !c.label && !c.accepted);
    equal(noLabelOpen.length, 0, 'every control has a label or is accepted-with-reason');
    // kind -> catalogue field count (the 1,152 field set in the console)
    const perKind = {};
    let total = 0;
    for (const k of t.kinds) {
      const n = (k.fields || k.create || k.edit || []).length;
      perKind[k.kind] = n;
      total += n;
      // fewer than the catalogue = the walk can never prove those points
      if (k.kind === 'Agent') equal(n >= 218, true, 'Agent has 218 catalogue fields');
      if (k.kind === 'Job') equal(n >= 150, true, 'Job has 150 catalogue fields');
      match(String(n), /^\d+$/, `kind ${k.kind} field count is numeric`);
    }
    equal(total, 1152, 'the table carries the full 1,152-field catalogue set');
  });

  test(`every page opens per role and stays clean on ${device}, ${theme}`, async ({ page }) => {
    const t = loadTable();
    const walk = new Walk(page, { defaultTheme: theme, roles: ROLES });
    for (const p of t.pages) {
      await walk.openPageForRoles(p.route);
    }
    equal(walk.pages.size, t.pages.length, 'every page of the table was opened');
    equal(
      Object.keys(walk.pagesByRole).length,
      t.pages.length * ROLES.length,
      'every page was opened as every role',
    );
  });

  test(`every control on every page is used or reported (${device})`, async ({ page }) => {
    const t = loadTable();
    const walk = new Walk(page, { defaultTheme: theme, roles: ['operator'] });
    await walk.driver.signIn('operator', { theme });
    // group controls by the route their file renders on
    const byRoute = {};
    for (const c of t.controls) {
      if (!c.route) continue;
      (byRoute[c.route] = byRoute[c.route] || []).push(c);
    }
    for (const route of Object.keys(byRoute)) {
      await walk.driver.openPage(route);
      await walk.walkControls(byRoute[route]);
    }
    // every control is either used or accounted as unreached; none is dropped.
    let total = 0;
    const addressed = new Set();
    for (const c of t.controls) {
      if (!c.route) continue;
      total++;
      const id = `${c.file} ${c.tag}#${c.n}`;
      if (walk.controlsUsed.has(`${id} on ${walk.device}`) || walk.controlsUnreached[id]) {
        addressed.add(id);
      }
    }
    equal(addressed.size, total, 'each routed control is used or reported unreached');
  });

  test(`every form field on every kind is set or reported (${device})`, async ({ page }) => {
    const t = loadTable();
    const walk = new Walk(page, { defaultTheme: theme, roles: ['operator'] });
    await walk.driver.signIn('operator', { theme });
    let expected = 0;
    let addressedFields = 0;
    for (const k of t.kinds) {
      const fields = (k.create && k.create.length ? k.create : k.edit) || [];
      if (fields.length === 0) continue;
      await walk.setFormFields(k.kind, fields);
      expected += fields.length;
      for (const path of fields) {
        const key = `${k.kind}\u0000${path}`;
        if (walk.fieldsSet.has(key) || walk.fieldsUnreached[key]) addressedFields++;
      }
    }
    equal(addressedFields, expected, 'each listed field is set or reported unreached');
  });

  test(`the browser is clean on every page (${device}, ${theme})`, async ({ page }) => {
    const t = loadTable();
    const walk = new Walk(page, { defaultTheme: theme, roles: ['admin'] });
    await walk.driver.signIn('admin', { theme });
    for (const p of t.pages) {
      await walk.driver.openPage(p.route);
      // assertClean throws on any console/page/network error or HTTP>=400, so
      // this fails the test by naming the page that broke.
      walk.driver.assertClean();
      const path = new URL(page.url()).pathname;
      equal(path.length > 0, true, `page ${p.route} has an address`);
    }
    await expect(page.locator('body')).toBeAttached();
  });
});
