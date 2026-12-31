'use strict';

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-57-role';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function readRole(p) {
  for (let i = 0; i < 20; i++) {
    const g = await consoleRest.get('/clusterroles/' + ROLE);
    if (ok200(g)) return g.data;
    await p.waitForTimeout(3000);
  }
  return null;
}

test('the cluster role edit form locks the identity fields and the availability flag round-trips', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-57-/ }]);
  try {
    // (1) Create the cluster role through the API, not assignable at first.
    const cr = await consoleRest.post('/clusterroles', {
      name: ROLE,
      rules: [{ apiGroups: ['kubeadp.io'], resources: ['jobs'], verbs: ['get', 'list'] }],
      availableForAccess: false,
    });
    if (cr.status !== 200 && cr.status !== 201) fail('cluster role create refused (status ' + cr.status + ')');
    let role = await readRole(p);
    if (!role) fail('cluster role not readable after create');
    equal(role.scope, 'cluster', 'cluster role scope vs submitted');

    // (2) The list shows the cluster role in the cluster scope.
    const roles = new RolesPage(runner, p, NS);
    await roles.openList();
    await roles.filterByName(ROLE);
    let row = null;
    for (let i = 0; i < 30; i++) {
      row = roles.rowFor(ROLE);
      if (row) break;
      await p.waitForTimeout(1000);
    }
    if (!row) fail('created cluster role row not shown on the roles page');
    equal(row.scope, 'Cluster', 'cluster role scope cell vs API');

    // (3) The cluster edit page locks the identity fields.
    await runner.goto('/roles/cluster/' + ROLE + '/edit');
    const heading = p.locator('h1,h2,h3').filter({ hasText: 'Edit ' + ROLE }).first();
    let headingShown = false;
    for (let i = 0; i < 40; i++) {
      headingShown = (await heading.count()) > 0;
      if (headingShown) break;
      await p.waitForTimeout(500);
    }
    equal(headingShown, true, 'cluster role edit heading names the role');
    const nameI = p.locator('#role-name');
    equal(await nameI.inputValue(), ROLE, 'cluster role name prefilled');
    equal(await nameI.isDisabled(), true, 'cluster role name disabled in edit');
    equal(await p.locator('#role-scope').isDisabled(), true, 'cluster role scope disabled in edit');

    // (4) Turn the role assignable; the API answers the change.
    await roles.checkAssignable(true);
    await roles.submit();
    let up = false;
    for (let i = 0; i < 20; i++) {
      role = await readRole(p);
      if (role && role.availableForAccess === true) {
        up = true;
        break;
      }
      await p.waitForTimeout(3000);
    }
    equal(up, true, 'cluster role assignable after first save');

    // (5) Turn it back off; the API answers the restore.
    await runner.goto('/roles/cluster/' + ROLE + '/edit');
    let assignVisible = false;
    for (let i = 0; i < 40; i++) {
      assignVisible = await p.locator('#role-assignable').isVisible().catch(() => false);
      if (assignVisible) break;
      await p.waitForTimeout(500);
    }
    equal(assignVisible, true, 'assignability checkbox shown on the re-opened cluster edit page');
    await roles.checkAssignable(false);
    await roles.submit();
    let down = false;
    for (let i = 0; i < 20; i++) {
      role = await readRole(p);
      if (role && role.availableForAccess === false) {
        down = true;
        break;
      }
      await p.waitForTimeout(3000);
    }
    equal(down, true, 'cluster role not assignable after second save');

    // (6) Clean up through the list delete.
    await roles.openList();
    await roles.filterByName(ROLE);
    await roles.openDeleteDialog(ROLE);
    await roles.confirmDelete();
    let gone = false;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/clusterroles/' + ROLE);
      if (g.status === 404) {
        gone = true;
        break;
      }
      await p.waitForTimeout(2000);
    }
    equal(gone, true, 'cluster role 404 after delete');
  } finally {
    const g = await consoleRest.get('/clusterroles/' + ROLE);
    if (ok200(g)) await consoleRest.del('/clusterroles/' + ROLE);
    restore();
  }
});
