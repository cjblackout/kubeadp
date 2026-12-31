// Copyright Contributors to the kubeadp project
//
// The /roles/create surface: a user who needs a role for their runs defines it
// through the console form — a name, the availability switch and two rules with
// different resources, groups and verbs. The case proves that the body the form
// sends carries exactly what was typed, and that the detail page the create
// lands on renders that rule set. The independent truth is the captured POST
// body and the role's detail rendering, not the object read back.

'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, notIncludes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-69-role';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('role create: the form sends the typed rules and the detail renders them', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(ROLE) }]);
  const roles = new RolesPage(runner, p, NS);
  const posts = [];
  await p.route('**/api/v1/namespaces/' + NS + '/roles', (route) => {
    const req = route.request();
    if (req.method() === 'POST') {
      try {
        posts.push(JSON.parse(req.postData() || '{}'));
      } catch (e) {
        // not the create we are waiting for
      }
    }
    return route.continue();
  });
  try {
    await roles.openCreate();
    await roles.fillName(ROLE);
    await roles.checkAssignable(true);
    // Rule 1: pods with the default verbs (get, list).
    await roles.addRule({ resources: ['pods'] });
    // Rule 2: kubeadp.io jobs watched, not only read.
    await roles.addRule({ resources: ['jobs'], groups: ['kubeadp.io'], verbs: ['watch'] });
    await roles.submitCreate();
    await runner.toastText(new RegExp(ROLE));

    equal(posts.length, 1, 'one create request was sent');
    const body = posts[0];
    equal(body.name, ROLE, 'submitted role name');
    equal(body.availableForAccess, true, 'the role is assignable as toggled');
    const rules = body.rules || [];
    equal(rules.length, 2, 'two rules were sent');
    const rPods = rules.find((r) => (r.resources || []).includes('pods'));
    const rJobs = rules.find((r) => (r.resources || []).includes('jobs'));
    if (!rPods || !rJobs) fail('the sent rules do not name pods and jobs');
    equal((rPods.verbs || []).includes('get') && (rPods.verbs || []).includes('list'), true,
      'the pods rule keeps the default verbs');
    equal((rJobs.apiGroups || []).includes('kubeadp.io'), true, 'the jobs rule is on the kubeadp.io group');
    equal((rJobs.verbs || []).includes('watch'), true, 'the jobs rule adds watch');

    // The create lands on the role detail, which renders the rule set.
    await p.waitForURL('**/roles/' + NS + '/' + ROLE, { timeout: 15000 });
    await p.getByRole('heading', { name: ROLE }).first().waitFor({ state: 'visible', timeout: 15000 });
    const avail = await roles.availableState();
    includes(avail, 'Available', 'the availability badge says available');
    const ruleRows = await roles.detailRules();
    const joined = ruleRows.map((r) => (Array.isArray(r) ? r.join(' ') : String(r)));
    const jPods = joined.find((t) => t.includes('pods'));
    const jJobs = joined.find((t) => t.includes('jobs'));
    if (!jPods || !jJobs) fail('the detail rules table does not show both rules');
    includes(jJobs, 'kubeadp.io', 'the detail shows the kubeadp.io group of the jobs rule');
    includes(jJobs, 'watch', 'the detail shows the watch verb of the jobs rule');
    const used = await roles.detailUsedBy();
    equal(used.empty, true, 'a new role has no users yet');
    const dt = await roles.detailText();
    includes(dt, 'No session, job or cron job references this role.', 'the detail says the role has no users');
    notIncludes(dt, 'Cluster Role', 'a namespace role is not a cluster role');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/roles/' + ROLE);
    restore();
  }
});
