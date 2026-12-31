'use strict';

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-56-role';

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
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (ok200(g)) return g.data;
    await p.waitForTimeout(3000);
  }
  return null;
}

test('the role edit form disables the name and scope and the availability flag round-trips', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-56-/ }]);
  try {
    // (1) Create the role through the API, not assignable at first.
    const cr = await consoleRest.post('/namespaces/' + NS + '/roles', {
      name: ROLE,
      rules: [{ apiGroups: ['kubeadp.io'], resources: ['jobs'], verbs: ['get', 'list'] }],
      availableForAccess: false,
    });
    if (cr.status !== 200 && cr.status !== 201) fail('role create refused (status ' + cr.status + ')');
    let role = await readRole(p);
    if (!role) fail('role not readable after create');
    equal(role.availableForAccess, false, 'role starts not assignable');

    // (2) The edit page prefills and locks the identity fields.
    const roles = new RolesPage(runner, p, NS);
    await roles.openEdit(ROLE);
    const heading = p.locator('h1,h2,h3').filter({ hasText: 'Edit ' + ROLE }).first();
    let headingShown = false;
    for (let i = 0; i < 40; i++) {
      headingShown = (await heading.count()) > 0;
      if (headingShown) break;
      await p.waitForTimeout(500);
    }
    equal(headingShown, true, 'role edit heading names the role');

    const nameI = p.locator('#role-name');
    equal(await nameI.inputValue(), ROLE, 'role name prefilled');
    equal(await nameI.isDisabled(), true, 'role name disabled in edit');
    equal(await p.locator('#role-scope').isDisabled(), true, 'role scope disabled in edit');

    // (3) Turn the role assignable; the API answers the change.
    await roles.checkAssignable(true);
    await roles.submit();
    role = await readRole(p);
    let up = false;
    for (let i = 0; i < 19; i++) {
      role = await readRole(p);
      if (role && role.availableForAccess === true) {
        up = true;
        break;
      }
      await p.waitForTimeout(3000);
    }
    equal(up, true, 'role assignable after first save');

    // (4) Turn it back off; the API answers the restore.
    await roles.openEdit(ROLE);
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
    equal(down, true, 'role not assignable after second save');

    // (5) Clean up through the list delete.
    await roles.openList();
    await roles.filterByName(ROLE);
    await roles.openDeleteDialog(ROLE);
    await roles.confirmDelete();
    let gone = false;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
      if (g.status === 404) {
        gone = true;
        break;
      }
      await p.waitForTimeout(2000);
    }
    equal(gone, true, 'role 404 after delete');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/roles/' + ROLE);
    restore();
  }
});
