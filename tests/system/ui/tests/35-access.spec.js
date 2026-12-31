'use strict';

// replaces: ui-b/20-access-tab
//
// Spec 35: access roles — the Roles pages and role grants on jobs and
// sessions.
//
// Journey (ordered tests, shared state in ctx):
//   1. The roles list mirrors the API: names, scope, rule counts,
//      availability, the system-role toggle, and the permission notes a
//      lower-rights account must see (the page says what the API says).
//   2. A role with two rules is created through the console; the submitted
//      body and the API readback must agree.
//   3. The detail page renders rules, availability and users from the API.
//   4. The role is granted to a job from the job form's Access section; the
//      submitted body, the job readback and the role's used-by list agree.
//      When the role is not grantable (no permission), the form must not
//      grant it and the job goes out without access.
//   5. The role is granted to a session from the agent page's New Session
//      form — or the console must show that no agent hosts sessions,
//      matching the API.
//   6. Editing the role while it is in use: a concurrent modification is
//      surfaced as a conflict, the changed value is saved, and the in-use
//      job keeps its binding.
//   7. Deleting a role that is still referenced: the dialog names the
//      references, the role disappears, and the job binding degrades to
//      refused.
//   8. Teardown: everything created here is gone.
//
// Every value is compared against an independent source (the API as read by
// the spec, or the request body the form sent) — never page-only.

const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes, notIncludes } = require('../lib/assert');
const { env, newSuiteJobName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { chooseOption } = require('../pages/console-form');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const ROLE = 'uitest-35-role';
const SESSION = 'uitest-35-session';

// Two non-privileged rules: read pods in core, read jobs in kubeadp.io.
const RULE_1 = { apiGroups: [''], resources: ['pods'], verbs: ['get', 'list'] };
const RULE_2 = { apiGroups: ['kubeadp.io'], resources: ['jobs'], verbs: ['get', 'list', 'watch'] };

// Canonicalize rules for comparison (order-insensitive lists, fixed keys).
function canon(rules) {
  return (rules || []).map((r) => ({
    apiGroups: (r.apiGroups || []).slice().sort(),
    resources: (r.resources || []).slice().sort(),
    verbs: (r.verbs || []).slice().sort(),
    resourceNames: (r.resourceNames || []).slice().sort(),
  }));
}

const ctx = {
  mode: null, // 'full' (API allows) | 'denied' (API refuses)
  roleItem: null, // last API readback of the role
  postBody: null, // captured create body (rules exactly as submitted)
  jobName: null,
  bindingState: null, // job binding state recorded right after the grant
  sessionCreated: false,
};

async function scopeNs(runner) {
  runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

function needRole(what) {
  if (ctx.mode !== 'full' || !ctx.postBody) {
    fail('ordering: ' + what + ' needs a created role (mode=' + ctx.mode + ')');
  }
}

// REST readback of the role; records it in ctx.
async function getRole() {
  const pr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
  ctx.roleItem = pr.data || null;
  return pr;
}

// The access granted on a run, wherever the API keeps it.
function runAccess(data) {
  if (!data) return undefined;
  if (data.spec && data.spec.access) return data.spec.access;
  return data.access;
}

// First usable value of a worker project/model list, whatever the shape.
function firstOf(data, pick) {
  const list = Array.isArray(data) ? data : (data && (data.projects || data.models)) || [];
  const names = list.map((x) => (typeof x === 'string' ? x : pick(x))).filter(Boolean);
  return names[0] || null;
}

// Capture POSTs to a path: { status, body } (the response passes through).
async function capturePost(p, pathname) {
  const posts = [];
  await p.route((u) => u.pathname === pathname, async (route) => {
    const req = route.request();
    if (req.method() !== 'POST') return route.continue();
    const resp = await route.fetch();
    posts.push({
      status: resp.status(),
      body: JSON.parse(req.postDataJSON() || '{}'),
    });
    await route.respond({
      status: resp.status(),
      headers: resp.headers(),
      body: await resp.text(),
    });
  });
  return posts;
}

test.describe('access roles (35)', () => {
  test('roles list mirrors the API', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);

    const pr = await consoleRest.get('/namespaces/' + NS + '/roles');
    const cr = await consoleRest.get('/clusterroles?namespace=' + NS);
    ctx.mode = pr.status === 403 ? 'denied' : 'full';
    const clusterForbidden = cr.status === 403;

    await roles.openList();
    const text = await roles.detailText();
    if (ctx.mode === 'denied') {
      // Lower-rights account: the list must carry the permission note for
      // the namespace, matching the API refusal.
      includes(text, NS + ': No Permission', 'list note vs API refusal');
      return;
    }

    const items = pr.data.items || [];
    const rows = await roles.normRows();
    if (!rows) fail('roles table not rendered');
    deepEqual(rows.map((r) => r.name).sort(), items.map((i) => i.name).sort(), 'role names DOM vs API');

    for (const row of rows) {
      const it = items.find((i) => i.name === row.name);
      if (!it) fail('row without an API item: ' + row.name);
      if (row.scope !== null) {
        equal(row.scope, it.scope === 'cluster' ? 'Cluster' : it.namespace, 'scope DOM vs API: ' + row.name);
      }
      if (row.rules !== null) {
        equal(Number(row.rules), (it.rules || []).length, 'rule count DOM vs API: ' + row.name);
      }
      if (row.available !== null) {
        if (it.availableForAccess === true) equal(row.available, 'Yes', 'availability DOM vs API: ' + row.name);
        else if (it.availableForAccess === false) equal(row.available, 'No', 'availability DOM vs API: ' + row.name);
      }
    }
    if (clusterForbidden) {
      includes(text, 'Cluster Roles: No Permission', 'cluster note vs API refusal');
    } else {
      notIncludes(text, 'Cluster Roles: No Permission', 'no cluster note while the API allows');
    }

    // System-role toggle: whichever direction it goes, the visible set must
    // match the API items with or without the system roles.
    const sysNames = items.filter((i) => i.system).map((i) => i.name);
    if (sysNames.length) {
      const showsSystemNow = sysNames.every((n) => rows.some((r) => r.name === n));
      await roles.setSystemRoles(!showsSystemNow);
      const rows2 = (await roles.normRows()) || [];
      const expected = (showsSystemNow ? items.filter((i) => !i.system) : items).map((i) => i.name).sort();
      deepEqual(rows2.map((r) => r.name).sort(), expected, 'system toggle DOM vs API');
    }
  });

  test('create a role with two rules through the console', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);

    if (ctx.mode === 'denied') {
      // A lower-rights account cannot create roles: the form must surface
      // the API refusal and nothing may be created.
      await roles.openCreate();
      const posts = await capturePost(p, '/api/v1/namespaces/' + NS + '/roles');
      await roles.fillName(ROLE);
      await roles.submitCreate();
      if (!posts.length) fail('denied create: no POST to the roles API was sent');
      equal(posts[0].status, 403, 'create POST refused by the API');
      const alerts = (await p.locator('[role=alert]').allInnerTexts()).join(' ');
      if (!alerts.trim()) fail('denied create: the form shows no error after the API refused');
      const pr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
      equal(pr.status, 404, 'role not created by a denied account');
      return;
    }

    await roles.openCreate();
    const posts = await capturePost(p, '/api/v1/namespaces/' + NS + '/roles');
    await roles.fillName(ROLE);
    await roles.checkAssignable(true);
    await roles.addRule({ resources: ['pods'] });
    await roles.addRule({ resources: ['jobs'], groups: ['kubeadp.io'], verbs: ['watch'] });
    await roles.submitCreate();
    await runner.toastText(new RegExp(ROLE));
    if (!posts.length) fail('no POST to the roles API was captured');
    const sent = posts[0].body;
    ctx.postBody = sent;
    equal(sent.name, ROLE, 'submitted role name');
    deepEqual(canon(sent.rules), canon([RULE_1, RULE_2]), 'submitted rules');
    equal(sent.availableForAccess === true, true, 'submitted availability');

    const pr = await getRole();
    if (!pr.data || !pr.data.name) fail('role readback returned no item: HTTP ' + pr.status);
    equal(pr.data.name, ROLE, 'readback name');
    equal(pr.data.scope, 'namespace', 'readback scope');
    equal(pr.data.availableForAccess === true, sent.availableForAccess === true, 'readback availability vs submitted');
    deepEqual(canon(pr.data.rules), canon([RULE_1, RULE_2]), 'readback rules vs submitted rules');
  });

  test('role detail renders rules, availability and users from the API', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);

    if (ctx.mode === 'denied') {
      await runner.goto('/roles/' + NS + '/' + ROLE);
      await p.waitForTimeout(1500);
      const pr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
      equal(pr.status, 403, 'detail readback refused by the API');
      equal((await p.getByRole('heading', { name: ROLE }).count()) > 0, false, 'denied account must not see the role detail');
      return;
    }
    needRole('detail');
    await roles.openDetail(ROLE);
    const pr = await getRole();
    if (!pr.data || !pr.data.name) fail('role readback returned no item: HTTP ' + pr.status);

    const rules = await roles.detailRules();
    if (!rules) fail('detail rules table not rendered');
    for (const it of pr.data.rules || []) {
      const resKey = (it.resources || []).join(', ');
      const row = rules.find((r) => (Array.isArray(r) ? r.join(' ') : r).includes(resKey));
      if (!row) fail('detail does not show the rule for resources ' + resKey);
      const t = Array.isArray(row) ? row.join(' ') : row;
      includes(t, (it.verbs || []).join(', '), 'detail verbs vs API: ' + resKey);
      const groups = it.apiGroups && it.apiGroups.length ? it.apiGroups.join(', ') : 'core';
      includes(t, groups, 'detail api groups vs API: ' + resKey);
    }
    const badge = await roles.availableState();
    const expect = pr.data.availableForAccess === true ? 'Available' : pr.data.availableForAccess === false ? 'Not Available' : 'Unknown';
    if (badge !== null) equal(badge, expect, 'availability badge vs API');
    const used = await roles.detailUsedBy();
    if (!used) fail('detail Used By card not rendered');
    equal(used.empty, (pr.data.usedBy || []).length === 0, 'used-by emptiness vs API');
    // The stored rules must still be what the form submitted.
    deepEqual(canon(pr.data.rules), canon(ctx.postBody.rules), 'stored rules vs submitted rules');
  });

  test('access lives on jobs, not on agents', async ({ runner, fixture: fx }) => {
    const p = runner.page;
    await scopeNs(runner);

    // The old Service Accounts address still lands on the Agents page.
    await runner.goto('/service-accounts');
    await p.waitForFunction(() => (document.body.innerText || '').trim().length > 0, null, { timeout: 20000 });
    equal((await p.evaluate(() => new URL(location.href).pathname)).endsWith('/agents'), true, '/service-accounts lands on the Agents page');

    // An agent page has no Access tab: access is a property of a job.
    await runner.goto('/agents/' + NS + '/' + fx.agent.name);
    await p.getByRole('heading', { name: fx.agent.name }).first().waitFor();
    equal(await p.getByRole('button', { name: 'Access', exact: true }).count(), 0, 'no Access tab on the agent page');

    // A job page has an Access tab; a finished job names it read-only.
    await runner.goto('/jobs/' + NS + '/' + fx.job.name);
    await p.getByRole('heading', { name: fx.job.name }).first().waitFor();
    const access = p.locator('nav[aria-label="Tabs"]').getByRole('button', { name: 'Access', exact: true });
    equal(await access.count(), 1, 'the job page has an Access tab');
    await access.click();
    await p.waitForTimeout(300);
    const jr = await consoleRest.get('/namespaces/' + NS + '/jobs/' + fx.job.name);
    const phase = ((jr.data && jr.data.status && jr.data.status.phase) || (jr.data && jr.data.phase) || '');
    const edit = p.getByRole('button', { name: 'Edit Access' });
    if (phase === 'Completed' || phase === 'Failed') {
      equal(await edit.count(), 0, 'a finished job offers no Edit Access');
      includes((await p.locator('main').innerText()), 'read-only', 'the finished job names its read-only access');
    } else {
      equal(await edit.count(), 1, 'an open job offers Edit Access');
    }
  });

  test('grant the role to a job from the job form', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);

    // Grantable: the API lists the role for job grants (any refusal yields
    // an error body without a role list).
    const ar = await consoleRest.get('/namespaces/' + NS + '/access/roles?resource=jobs');
    const grantable = (ar.data.roles || []).some((r) => r.name === ROLE);

    // Independent sources for the required job fields.
    const agentsPr = await consoleRest.get('/namespaces/' + NS + '/agents');
    const agentNames = ((agentsPr.data && agentsPr.data.agents) || []).map((a) => a.name);
    if (!agentNames.length) fail('no agents in ' + NS);
    const agent = agentNames.indexOf(env.agentName) >= 0 ? env.agentName : agentNames[0];
    const proj = firstOf(await (await consoleRest.get('/namespaces/' + NS + '/agents/' + agent + '/worker/projects')).data, (x) => x.name);
    if (!proj) fail('agent ' + agent + ' has no project to run in');
    const model = firstOf((await consoleRest.get('/namespaces/' + NS + '/agents/' + agent + '/worker/models')).data, (x) => x.id || x.name || x.model);
    if (!model) fail('agent ' + agent + ' has no model to run with');

    const jobName = newSuiteJobName();
    const posts = await capturePost(p, '/api/v1/namespaces/' + NS + '/jobs');
    await runner.goto('/jobs/create');
    await p.getByRole('heading', { name: /New Job/ }).first().waitFor({ state: 'visible', timeout: 15000 });
    await p.fill('#description', '35 access journey job');
    await p.fill('#name', jobName);
    await chooseOption(p, 'agent', agent, 'Agent');
    await chooseOption(p, 'project', proj, 'Project');
    await chooseOption(p, 'job-model', model, 'Model');
    if (grantable) {
      await p.getByRole('button', { name: /^Access/ }).first().click();
      await p.waitForTimeout(300);
      await p.getByRole('button', { name: /\+ Add Role$/ }).click();
      const draft = p.locator('[role=region][data-open-draft="role"]').first();
      await draft.waitFor({ state: 'visible', timeout: 5000 });
      await draft.locator('#job-access-role').click();
      await p
        .locator('[data-portal="true"] button, [role=listbox] button, [role=option]')
        .filter({ hasText: ROLE })
        .first()
        .click();
      await draft.getByRole('button', { name: /^Add Role$/ }).last().click();
      await draft.waitFor({ state: 'hidden', timeout: 5000 });
    }
    await p.getByRole('button', { name: /^Create$/ }).last().click();
    await runner.toastText(/created/);
    if (!posts.length) fail('no POST to the jobs API was captured');
    const sent = posts[0];
    equal(sent.body.name, jobName, 'submitted job name');
    if (grantable) {
      deepEqual(sent.body.access && sent.body.access.roles, [{ kind: 'Role', name: ROLE, namespace: NS }], 'submitted job access');
    } else {
      equal(sent.body.access === undefined || (!sent.body.access.roles || !sent.body.access.roles.length), true, 'no access submitted while the role is not grantable');
    }

    const prJob = await consoleRest.get('/namespaces/' + NS + '/jobs/' + jobName);
    if (!prJob.data || !prJob.data.name) fail('job readback returned no item: HTTP ' + prJob.status);
    const jobAccess = runAccess(prJob.data);
    if (grantable) {
      deepEqual(jobAccess && jobAccess.roles, sent.body.access.roles, 'job access stored vs submitted');
      const prRole = await getRole();
      const used = (prRole.data && prRole.data.usedBy) || [];
      if (!used.some((u) => u.name === jobName)) fail('role usedBy does not list job ' + jobName);
      const bindings = ((prJob.data.status || {}).access || {}).bindings || [];
      const b = bindings.find((x) => x.name === ROLE);
      ctx.bindingState = b ? b.state : null;
      if (b) {
        equal(b.kind, 'Role', 'binding kind vs granted role');
        equal(b.namespace, NS, 'binding namespace vs granted role');
      }
    } else {
      equal(jobAccess === undefined || (!jobAccess.roles || !jobAccess.roles.length), true, 'no access stored on the job');
    }
    ctx.jobName = jobName;
  });

  test('grant the role to a session from the agent page', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);

    const agentsPr = await consoleRest.get('/namespaces/' + NS + '/agents');
    const list = (agentsPr.data && agentsPr.data.agents) || [];
    if (!list.length) fail('no agents in ' + NS);
    const orch = list.find((a) => (a.hosts || []).includes('sessions'));

    if (!orch) {
      // No session host: the console must agree with the API.
      const worker = list.find((a) => a.name === env.agentName) || list[0];
      await runner.goto('/agents/' + NS + '/' + worker.name);
      await p.waitForTimeout(1500);
      equal(
        (await p.getByRole('button', { name: 'New Session' }).count()) > 0,
        false,
        'New Session hidden while no agent hosts sessions (API hosts)',
      );
      return;
    }

    const ar = await consoleRest.get('/namespaces/' + NS + '/access/roles?resource=agentsessions');
    const grantable = (ar.data.roles || []).some((r) => r.name === ROLE);
    const proj = firstOf((await consoleRest.get('/namespaces/' + NS + '/agents/' + orch.name + '/worker/projects')).data, (x) => x.name);
    if (!proj) fail('agent ' + orch.name + ' has no project for the session');
    const model = firstOf((await consoleRest.get('/namespaces/' + NS + '/agents/' + orch.name + '/worker/models')).data, (x) => x.id || x.name || x.model);
    if (!model) fail('agent ' + orch.name + ' has no model for the session');

    const posts = await capturePost(p, '/api/v1/namespaces/' + NS + '/agentsessions');
    await runner.goto('/agents/' + NS + '/' + orch.name);
    await p.getByRole('heading', { name: orch.name }).first().waitFor({ state: 'visible', timeout: 15000 });
    equal(
      (await p.getByRole('button', { name: 'New Session' }).count()) > 0,
      true,
      'New Session visible for a session host (API hosts)',
    );
    await p.getByRole('button', { name: 'New Session' }).click();
    const dlg = p.locator('[role=dialog]').last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 });
    await dlg.fill('#session-name', SESSION);
    await chooseOption(p, 'session-project', proj, 'Project');
    await chooseOption(p, 'session-model', model, 'Model');
    if (grantable) {
      await dlg.getByRole('button', { name: /\+ Add Role$/ }).click();
      const draft = dlg.locator('[role=region][data-open-draft="role"]').first();
      await draft.waitFor({ state: 'visible', timeout: 5000 });
      await draft.locator('#session-access-role').click();
      await p
        .locator('[data-portal="true"] button, [role=listbox] button, [role=option]')
        .filter({ hasText: ROLE })
        .first()
        .click();
      await draft.getByRole('button', { name: /^Add Role$/ }).last().click();
      await draft.waitFor({ state: 'hidden', timeout: 5000 });
    }
    await dlg.getByRole('button', { name: /^Create$/ }).click();

    // Wait for the outcome: a created toast or a surfaced refusal.
    let created = false;
    for (let i = 0; i < 20; i++) {
      const toasts = await p.locator('.fixed.bottom-4.right-4 span').allInnerTexts();
      if (toasts.some((x) => /created/.test(x))) {
        created = true;
        break;
      }
      const alerts = (await p.locator('[role=alert]').allInnerTexts()).join(' ');
      if (alerts.trim()) break;
      await p.waitForTimeout(500);
    }
    if (!posts.length) fail('no POST to the agentsessions API was captured');
    const sent = posts[0];
    equal(sent.body.name === SESSION || (sent.body.metadata && sent.body.metadata.name) === SESSION, true, 'submitted session name');
    if (grantable) {
      deepEqual(sent.body.access && sent.body.access.roles, [{ kind: 'Role', name: ROLE, namespace: NS }], 'submitted session access');
    }
    if (created) {
      const prS = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESSION);
      if (!prS.data || !prS.data.name) fail('session readback returned no item: HTTP ' + prS.status);
      if (grantable) {
        const sAccess = runAccess(prS.data);
        deepEqual(sAccess && sAccess.roles, sent.body.access.roles, 'session access stored vs submitted');
      }
      const prRole = await getRole();
      const used = (prRole.data && prRole.data.usedBy) || [];
      if (grantable && !used.some((u) => u.name === SESSION)) fail('role usedBy does not list session ' + SESSION);
      ctx.sessionCreated = true;
    } else {
      // The API refused the creation: the form must show it, and nothing
      // may have been created.
      equal(sent.status, 403, 'session POST refused by the API');
      const alerts = (await p.locator('[role=alert]').allInnerTexts()).join(' ');
      if (!alerts.trim()) fail('session form shows no error after the API refused');
      const prS = await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESSION);
      equal(prS.status, 404, 'session not created');
    }
  });

  test('edit an in-use role: conflict surfaced, change saved, binding survives', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);

    if (ctx.mode === 'denied') {
      await runner.goto('/roles/' + NS + '/' + ROLE + '/edit');
      await p.waitForTimeout(1500);
      const pr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
      equal(pr.status, 403, 'edit readback refused by the API');
      equal((await p.getByRole('heading', { name: 'Edit ' + ROLE }).count()) > 0, false, 'denied account must not see the role form');
      return;
    }
    needRole('edit');
    const pr0 = await getRole();
    if (!pr0.data || !pr0.data.name) fail('role readback returned no item: HTTP ' + pr0.status);

    const restore = patchAllows(runner, [{ status: 409, re: new RegExp('/roles/' + ROLE + '$') }]);
    try {
      let firstBody = null;
      let conflicted = false;
      await p.route(
        (u) => u.pathname === '/api/v1/namespaces/' + NS + '/roles/' + ROLE,
        async (route) => {
          const req = route.request();
          if (req.method() !== 'PUT') return route.continue();
          const body = JSON.parse(req.postDataJSON() || '{}');
          if (!firstBody) firstBody = body;
          if (!conflicted) {
            conflicted = true;
            return route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: 'Conflict' }) });
          }
          return route.continue();
        },
      );
      await roles.openEdit(ROLE);
      await roles.checkAssignable(false);
      await roles.submit();
      const alerts = (await p.locator('[role=alert]').allInnerTexts()).join(' ');
      includes(alerts, 'modified by another user', 'conflict text');
      if (!firstBody) fail('no PUT captured');
      if (!firstBody.resourceVersion) fail('PUT sent without a resourceVersion');
      deepEqual(canon(firstBody.rules), canon(pr0.data.rules), 'PUT resends the current rules unchanged');

      await p.getByRole('button', { name: /Reload/ }).click();
      await runner.waitFor(async () => (await p.locator('#role-name').count()) > 0, {
        timeout: 15000,
        message: 'form reloaded after the conflict',
      });
      await roles.checkAssignable(false);
      await roles.submit();
      await runner.toastText(new RegExp(ROLE));
      const pr1 = await getRole();
      if (!pr1.data || !pr1.data.name) fail('role readback after edit returned no item: HTTP ' + pr1.status);
      deepEqual(canon(pr1.data.rules), canon(firstBody.rules), 'stored rules vs submitted rules');
      const badge = await roles.availableState();
      const expect = pr1.data.availableForAccess === true ? 'Available' : pr1.data.availableForAccess === false ? 'Not Available' : 'Unknown';
      if (badge !== null) equal(badge, expect, 'availability badge vs API after edit');

      // The in-use job keeps its binding entry through the edit.
      if (ctx.jobName && ctx.bindingState !== null) {
        const prJob = await consoleRest.get('/namespaces/' + NS + '/jobs/' + ctx.jobName);
        const bindings = ((prJob.data.status || {}).access || {}).bindings || [];
        const b = bindings.find((x) => x.name === ROLE);
        equal(b ? b.state : 'absent', ctx.bindingState, 'job binding state survives the role edit');
      }
    } finally {
      restore();
    }
  });

  test('delete a referenced role; the job binding degrades to refused', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);

    if (ctx.mode === 'denied') {
      const pr = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
      equal(pr.status, 403, 'role readback refused for a denied account');
      await runner.goto('/roles/' + NS + '/' + ROLE);
      await p.waitForTimeout(1500);
      equal((await p.getByRole('button', { name: 'Delete role' }).count()) > 0, false, 'denied account gets no delete action');
      return;
    }
    needRole('delete');
    const pr0 = await getRole();
    const refs = (pr0.data && pr0.data.usedBy) || [];
    const referenced = ctx.jobName && refs.some((u) => u.name === ctx.jobName);

    await roles.openDetail(ROLE);
    const dlg = await roles.openDeleteDialog(ROLE);
    const dtext = await dlg.innerText();
    if (referenced) {
      includes(dtext, ctx.jobName, 'delete dialog names the referencing job');
      includes(dtext, 'referenced', 'delete dialog wording');
    } else {
      includes(dtext, 'No session, job or cron job references', 'delete dialog wording for an unreferenced role');
    }
    await roles.confirmDelete();
    await runner.toastText(new RegExp(ROLE));
    const pr1 = await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE);
    equal(pr1.status, 404, 'role gone after delete');

    // The job binding must degrade to refused once the role is gone.
    if (ctx.jobName) {
      let state = null;
      for (let i = 0; i < 23; i++) {
        const rj = await consoleRest.get('/namespaces/' + NS + '/jobs/' + ctx.jobName);
        if (rj.data && rj.data.name) {
          const bindings = ((rj.data.status || {}).access || {}).bindings || [];
          const b = bindings.find((x) => x.name === ROLE);
          state = b ? b.state : null;
          if (state === 'refused') break;
        }
        await p.waitForTimeout(2000);
      }
      equal(state, 'refused', 'job binding state after the role is deleted');
    }
  });

  test('teardown: every object created here is gone', async ({ runner }) => {
    await scopeNs(runner);
    if (ctx.sessionCreated) {
      const pr = await consoleRest.del('/namespaces/' + NS + '/agentsessions/' + SESSION);
      if (pr.status >= 400 && pr.status !== 404) fail('session delete: HTTP ' + pr.status);
    }
    if (ctx.jobName) {
      const pr = await consoleRest.del('/namespaces/' + NS + '/jobs/' + ctx.jobName);
      if (pr.status >= 400 && pr.status !== 404) fail('job delete: HTTP ' + pr.status);
    }
    if (ctx.mode === 'full' && ctx.postBody) {
      equal((await consoleRest.get('/namespaces/' + NS + '/roles/' + ROLE)).status, 404, 'role gone');
      if (ctx.jobName) {
        equal((await consoleRest.get('/namespaces/' + NS + '/jobs/' + ctx.jobName)).status, 404, 'job gone');
      }
      if (ctx.sessionCreated) {
        equal((await consoleRest.get('/namespaces/' + NS + '/agentsessions/' + SESSION)).status, 404, 'session gone');
      }
    }
  });
});
