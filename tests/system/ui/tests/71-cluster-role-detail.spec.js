// Copyright Contributors to the kubeadp project
//
// The /roles/cluster/:name surface: a user who manages a role that applies to
// every namespace opens its detail page. The case creates the cluster role
// over the API with two rules and availability on, then proves the detail page
// renders exactly that: the name with the cluster scope badge (and no
// namespace chip, which only namespace roles have), the availability state,
// each rule with its groups, resources and verbs, and the empty user list.

'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, notIncludes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-71-role';
const RULES = [
  { apiGroups: ['kubeadp.io'], resources: ['agents'], verbs: ['get', 'list'] },
  { resources: ['secrets'], verbs: ['get', 'list'] },
];

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('cluster role detail: the page renders the cluster-scoped rules and state', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(ROLE) }]);
  const roles = new RolesPage(runner, p, NS);
  try {
    const c = await consoleRest.post('/clusterroles', {
      name: ROLE,
      rules: RULES,
      availableForAccess: true,
    });
    if (!ok200(c)) fail('create cluster role refused (status ' + c.status + '): ' + JSON.stringify(c.data));
    const g = await consoleRest.get('/clusterroles/' + ROLE);
    if (!ok200(g)) fail('cluster role readback failed (status ' + g.status + ')');
    equal(g.data.scope, 'cluster', 'the role is cluster scoped');
    equal(g.data.availableForAccess, true, 'the role is available for access');

    await runner.goto('/roles/cluster/' + ROLE);
    const text = await roles.detailText();
    includes(text, ROLE, 'the detail names the role');
    includes(text, 'Cluster Role', 'the scope badge says cluster role');
    equal(await p.getByTestId('fact-namespace').count(), 0, 'a cluster role has no namespace chip');
    const avail = await roles.availableState();
    includes(avail, 'Available', 'the availability badge says available');
    notIncludes(avail, 'Not Available', 'the role is not shown as unavailable');

    const ruleRows = (await roles.detailRules()).map((r) => (Array.isArray(r) ? r.join(' ') : String(r)));
    equal(ruleRows.length, 2, 'the rules card shows two rules');
    const jAgents = ruleRows.find((t) => t.includes('agents'));
    const jSecrets = ruleRows.find((t) => t.includes('secrets'));
    if (!jAgents || !jSecrets) fail('the rules card does not show both rules');
    includes(jAgents, 'kubeadp.io', 'the agents rule shows its API group');
    notIncludes(jSecrets, 'kubeadp.io', 'the secrets rule stays on the core group');

    const used = await roles.detailUsedBy();
    equal(used.empty, true, 'a new cluster role has no users yet');
    includes(text, 'No session, job or cron job references this role.', 'the detail says the role has no users');
  } finally {
    const g = await consoleRest.get('/clusterroles/' + ROLE);
    if (ok200(g)) await consoleRest.del('/clusterroles/' + ROLE);
    restore();
  }
});
