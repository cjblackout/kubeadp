// Copyright Contributors to the kubeadp project
//
// The /roles/:namespace/:name surface: a user who created a role for their
// runs opens its detail page. The case creates the role over the API with two
// rules and availability on, then proves the detail page renders exactly that:
// the name, the namespace scope, the availability state, each rule with its
// groups, resources and verbs, and the empty user list. The delete dialog is
// opened and read (not confirmed), so the role still exists after the case.

'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, notIncludes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-70-role';
const RULES = [
  { apiGroups: ['kubeadp.io'], resources: ['jobs'], verbs: ['get', 'list'] },
  { resources: ['pods'], verbs: ['get', 'list', 'watch'] },
];

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('role detail: the page renders the rules and state of the API object', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(ROLE) }]);
  const roles = new RolesPage(runner, p, NS);
  try {
    const c = await consoleRest.post('/namespaces/' + NS + '/roles', {
      name: ROLE,
      rules: RULES,
      availableForAccess: true,
    });
    if (!ok200(c)) fail('create role refused (status ' + c.status + '): ' + JSON.stringify(c.data));
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (!ok200(g)) fail('role readback failed (status ' + g.status + ')');
    equal(g.data.scope, 'namespace', 'the role is namespace scoped');
    equal(g.data.availableForAccess, true, 'the role is available for access');
    equal((g.data.rules || []).length, 2, 'the role has two rules');

    await roles.openDetail(ROLE);
    const text = await roles.detailText();
    includes(text, ROLE, 'the detail names the role');
    const nsChip = p.getByTestId('fact-namespace').first();
    await nsChip.waitFor({ state: 'visible', timeout: 10000 });
    includes(await nsChip.innerText(), NS, 'the namespace chip shows the namespace');
    const avail = await roles.availableState();
    includes(avail, 'Available', 'the availability badge says available');
    notIncludes(avail, 'Not Available', 'the role is not shown as unavailable');

    const ruleRows = (await roles.detailRules()).map((r) => (Array.isArray(r) ? r.join(' ') : String(r)));
    equal(ruleRows.length, 2, 'the rules card shows two rules');
    const jJobs = ruleRows.find((t) => t.includes('jobs'));
    const jPods = ruleRows.find((t) => t.includes('pods'));
    if (!jJobs || !jPods) fail('the rules card does not show both rules');
    includes(jJobs, 'kubeadp.io', 'the jobs rule shows its API group');
    notIncludes(jJobs, 'watch', 'the jobs rule has no watch verb');
    includes(jPods, 'watch', 'the pods rule shows its watch verb');

    const used = await roles.detailUsedBy();
    equal(used.empty, true, 'a new role has no users yet');
    includes(text, 'No session, job or cron job references this role.', 'the detail says the role has no users');
    notIncludes(text, 'Cluster Role', 'a namespace role is not a cluster role');

    // The delete dialog names the role and its namespace; the case cancels it.
    const del = p.getByRole('button', { name: 'Delete' }).first();
    await del.click();
    const dlg = p.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    const dtext = (await dlg.innerText()).replace(/\s+/g, ' ');
    includes(dtext, 'removes it from', 'the delete dialog explains the scope');
    includes(dtext, NS, 'the delete dialog names the namespace');
    await dlg.getByRole('button', { name: 'Cancel' }).click();
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });
    const still = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (!ok200(still)) fail('cancelling the delete dialog deleted the role');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/roles/' + ROLE);
    restore();
  }
});
