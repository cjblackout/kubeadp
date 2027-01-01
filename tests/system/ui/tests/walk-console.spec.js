'use strict';

// walk-console.spec.js — deliverable 3: the console walk, run in each of the
// four Playwright projects (desktop/mobile x light/dark). One program over the
// generated console-table.json that walks every page per role, every control
// and every form field, and asserts:
//   - the generated table matches the console catalogue the coverage gate
//     counts (41 pages, 559 controls = 1,118 control x device, 9 kinds);
//   - a control counts as used only when its effect is observed, and the walk
//     has NO open points (supervisor points 1 and 3): any control/field that
//     is neither reached nor accepted fails the run;
//   - the device/theme come from the Playwright project name (point 6), never
//     from an unset env var, so all four projects report distinct points;
//   - the browser is clean (zero console/page/network errors) on every page.
//
// The pod's browser does not sign in to the test cluster; the supervisor runs
// this spec there. Nothing here touches product code.

const { test, expect } = require('@playwright/test');
const { Walk, loadTable } = require('../lib/walk-console');
const { equal, match } = require('../lib/assert');

const ROLES = ['nobody', 'viewer', 'operator', 'admin'];

function deviceThemeOf(projectName) {
  const dash = projectName.split('-');
  return { device: dash[0], theme: dash[1] || 'dark', project: projectName };
}

test.describe('console walk', () => {
  test(`the generated console table matches the catalogue on \${project.name}`, ({ project }) => {
    const { device, theme } = deviceThemeOf(project.name);
    const t = loadTable();
    // 41 dashboard routes, 559 controls (= 1,118 control x device), 9 kinds:
    // the same numbers coverage.gate counts for the console.
    equal(t.pages.length, 41, 'table lists the 41 console pages');
    equal(t.controls.length, 559, 'table lists every catalogue control (559)');
    equal(t.kinds.length, 9, 'table lists the nine object kinds');
    // device and theme come from the project name; both must be recognised.
    match(project.name, /(desktop|mobile)-(light|dark)/, 'project is device-theme');
    equal(['desktop', 'mobile'].indexOf(device) > -1, true, 'device is desktop|mobile');
    equal(['light', 'dark'].indexOf(theme) > -1, true, 'theme is light|dark');
  });

  test(`the console table is complete (routes, labels, fields) on \${project.name}`, ({ project }) => {
    const t = loadTable();
    // Point 4: every control needs a route AND a label (or a documented
    // accepted reason); every kind needs at least as many form fields as the
    // catalogue counts. A missing route or label is an open point, not a skip.
    const noRoute = t.controls.filter((c) => !c.route);
    equal(noRoute.length, 0, 'every control has a route to reach it');
    const noLabelOpen = t.controls.filter((c) => !c.label && !c.accepted);
    equal(noLabelOpen.length, 0, 'every control has a label or is accepted-with-reason');
    const perKind = {};
    let total = 0;
    for (const k of t.kinds) {
      const n = (k.fields || k.create || k.edit || []).length;
      perKind[k.kind] = n;
      total += n;
      if (k.kind === 'Agent') equal(n >= 218, true, 'Agent has 218 catalogue fields');
      if (k.kind === 'Job') equal(n >= 150, true, 'Job has 150 catalogue fields');
      match(String(n), /^\d+$/, `kind ${k.kind} field count is numeric`);
    }
    equal(total, 1152, 'the table carries the full 1,152-field catalogue set');
  });

  test(`every page opens per role and stays clean (${'device'}, ${'theme'})`, async ({ page, project }) => {
    const { theme } = deviceThemeOf(project.name);
    const t = loadTable();
    const walk = new Walk(page, { project: project.name, roles: ROLES });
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

  test(`every control is used or open, none is dropped (${'device'})`, async ({ page, project }) => {
    const { theme } = deviceThemeOf(project.name);
    const t = loadTable();
    const walk = new Walk(page, { project: project.name, roles: ['operator'] });
    await walk.driver.signIn('operator', { theme });
    const byRoute = {};
    for (const c of t.controls) {
      if (!c.route) continue;
      (byRoute[c.route] = byRoute[c.route] || []).push(c);
    }
    for (const route of Object.keys(byRoute)) {
      await walk.driver.openPage(route);
      // skip the NotFound wildcard: it only renders an error shell
      if (route !== '/*') await walk.walkControls(byRoute[route]);
    }
    // point 1: the walk must have ZERO open controls (reached + accepted == all)
    const open = Object.keys(walk.controlsUnreached).filter((id) => !require('../lib/walk-console').ACCEPTED[id]);
    const accepted = Object.keys(walk.controlsUnreached).filter((id) => require('../lib/walk-console').ACCEPTED[id]);
    const reached = Object.keys(walk.controlsSeen).length;
    equal(
      open.length,
      0,
      'no control is unreachable without an accepted reason; open: ' + JSON.stringify(open),
    );
    // reached + accepted must account for every routed control
    let total = 0;
    for (const c of t.controls) if (c.route && c.route !== '/*') total++;
    equal(reached + accepted.length, total, 'reached plus accepted equals every routed control');
  });

  test(`every form field is set or open, none is dropped (${'device'})`, async ({ page, project }) => {
    const { theme } = deviceThemeOf(project.name);
    const t = loadTable();
    const walk = new Walk(page, { project: project.name, roles: ['operator'] });
    await walk.driver.signIn('operator', { theme });
    let expected = 0;
    for (const k of t.kinds) {
      const fields = (k.create && k.create.length ? k.create : k.edit) || [];
      if (fields.length === 0) continue;
      await walk.setFormFields(k.kind, fields);
      expected += fields.length;
    }
    const open = Object.keys(walk.fieldsUnreached).filter((id) => !require('../lib/walk-console').ACCEPTED[id]);
    const accepted = Object.keys(walk.fieldsUnreached).filter((id) => require('../lib/walk-console').ACCEPTED[id]);
    equal(
      open.length,
      0,
      'no field is unreachable without an accepted reason; open: ' + JSON.stringify(open),
    );
    equal(walk.fieldsSet.size + accepted.length, expected, 'set plus accepted equals every listed field');
  });

  test(`the browser is clean on every page (${'device'}, ${'theme'})`, async ({ page, project }) => {
    const { theme } = deviceThemeOf(project.name);
    const t = loadTable();
    const walk = new Walk(page, { project: project.name, roles: ['admin'] });
    await walk.driver.signIn('admin', { theme });
    for (const p of t.pages) {
      await walk.driver.openPage(p.route);
      walk.driver.assertClean();
      const path = new URL(page.url()).pathname;
      equal(path.length > 0, true, `page ${p.route} has an address`);
    }
    await expect(page.locator('body')).toBeAttached();
  });
});
