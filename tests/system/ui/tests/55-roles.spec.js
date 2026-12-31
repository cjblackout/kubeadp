'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-55-role';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the roles list shows the created role with the API values and the delete dialog removes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-55-/ }]);
  try {
    // (1) Create the role through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/roles', {
      name: ROLE,
      rules: [{ apiGroups: ['kubeadp.io'], resources: ['jobs'], verbs: ['get', 'list'] }],
      availableForAccess: true,
    });
    if (cr.status !== 200 && cr.status !== 201) fail('role create refused (status ' + cr.status + ')');
    const gr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (!ok200(gr)) fail('role not readable after create (status ' + gr.status + ')');
    const role = gr.data;
    equal(role.name, ROLE, 'role name vs submitted');
    equal(role.scope, 'namespace', 'role scope vs submitted');

    // (2) The list shows the role with the API's values.
    const roles = new RolesPage(runner, p, NS);
    await roles.openList();
    await roles.filterByName(ROLE);
    let row = null;
    for (let i = 0; i < 30; i++) {
      row = roles.rowFor(ROLE);
      if (row) break;
      await p.waitForTimeout(1000);
    }
    if (!row) fail('created role row not shown on the roles page');
    equal(row.name, ROLE, 'role name cell vs API');
    equal(row.scope, NS, 'role scope cell vs API');
    equal(row.rules, String(role.rules.length), 'role rules count cell vs API');
    equal(row.available, role.availableForAccess === true ? 'Yes' : 'No', 'role availability cell vs API');

    const raw = await roles.rows();
    const rawRow = (raw || []).find((c) => c[0] === ROLE);
    if (!rawRow || rawRow.length < 6) fail('role row has no age cell');
    match(rawRow[5].trim(), /\S/, 'role age cell is shown');

    // (3) The delete dialog names the scope and the known references.
    await roles.openDeleteDialog(ROLE);
    const dlgText = await roles.dialogText();
    includes(dlgText, 'removes it from ' + NS, 'delete dialog names the scope');
    includes(dlgText, 'No session, job or cron job references this role.', 'delete dialog reports no references');
    await roles.confirmDelete();

    // (4) The API agrees.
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
