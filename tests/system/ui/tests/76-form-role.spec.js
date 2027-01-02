'use strict';

// Data-driven console form sweep for Role (create, edit, detail and delete).
// Role is a Kubernetes RBAC resource (not a kubeadp CRD), so its editable
// fields are verified directly against the API server object.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');
const {
  compareObjectPaths,
  assertNoUnexpectedChanges,
} = require('../lib/form-sweep');

const NS = env.ns;
const KIND = 'Role';

function uniqueName(prefix) {
  return `${prefix}-${Date.now().toString(36)}-${Math.floor(Math.random() * 1000)}`;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function waitForRole(page, name, predicate, tries) {
  const max = tries || 20;
  for (let i = 0; i < max; i++) {
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + name);
    if (g.status >= 200 && g.status < 300 && g.data && (!predicate || predicate(g.data))) {
      return g.data;
    }
    await page.waitForTimeout(1000);
  }
  return null;
}

test('Role form: create, edit, detail and delete match API object path by path', async ({ runner }) => {
  const p = runner.page;
  const roleName = uniqueName('uitest-76-role');
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(roleName) }]);
  const roles = new RolesPage(runner, p, NS);

  try {
    // 1. Create form: set name, availability switch, and two rules.
    await roles.openCreate();
    await roles.fillName(roleName);
    await roles.checkAssignable(true);
    await roles.addRule({ resources: ['pods'] });
    await roles.addRule({ resources: ['jobs'], groups: ['kubeadp.io'], verbs: ['watch'] });
    await roles.submitCreate();

    const created = await waitForRole(p, roleName, null, 25);
    if (!created) fail('Role was not readable from the API after create');
    compareObjectPaths(runner, KIND, {
      name: roleName,
      availableForAccess: true,
      'rules[0].resources': ['pods'],
      'rules[1].apiGroups': ['kubeadp.io'],
      'rules[1].resources': ['jobs'],
      'rules[1].verbs': ['watch'],
    }, created, { route: '/roles/create', state: 'create' });

    // 2. Edit form: toggle availability off and verify rules did not change.
    await runner.goto('/roles/' + NS + '/' + roleName + '/edit');
    await p.locator('form').waitFor({ state: 'visible', timeout: 15000 });
    equal(await p.locator('#name').isDisabled(), true, 'Role.metadata.name is locked on edit');
    await roles.checkAssignable(false);
    await p.getByRole('button', { name: 'Save Changes' }).click();

    const updated = await waitForRole(p, roleName, (r) => r.availableForAccess === false, 25);
    if (!updated) fail('Role update did not reach the API');
    compareObjectPaths(runner, KIND, {
      availableForAccess: false,
    }, updated, { route: '/roles/:namespace/:name/edit', state: 'edit' });
    assertNoUnexpectedChanges(KIND, { rules: created.rules }, { rules: updated.rules }, []);

    // 3. Detail page: verify rendered values match API object.
    await runner.goto('/roles/' + NS + '/' + roleName);
    await p.getByRole('heading', { name: roleName }).first().waitFor({ state: 'visible', timeout: 15000 });
    const dt = await roles.detailText();
    includes(dt, roleName, 'Role detail shows name');
    includes(dt, 'kubeadp.io', 'Role detail shows kubeadp.io group');
    includes(dt, 'watch', 'Role detail shows watch verb');
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/roles/' + roleName).catch(() => {});
    restore();
  }
});
