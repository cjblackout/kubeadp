// Copyright Contributors to the kubeadp project

// Console spec 38 — the server misbehaves while the user is working.
//
// replaces: ui-b/03-routes-errors-states (500 error banner, empty list)
// replaces: ui-b/24-provider-outage (provider down at login, in-app outage banner)
//
// The fault matrix: a slow server, 401, 403, 409, 429, 500, 503, an empty
// answer, and a lost connection — while the user is on a list, on a detail
// page, in a form mid-typing, or in a delete dialog. In every case:
//   * nothing typed is kept when the session itself is dead (401: the
//     session is discarded by design and the user signs in again);
//   * for every other fault, nothing typed is lost;
//   * the message names the cause (the server's own words, the namespace,
//     the lost connection) and the next step (Retry, Reload, sign in);
//   * the page recovers by itself: Retry once the fault clears, the delete
//     repeated once the fault clears, the sign-in after a 401.
//
// Faults are injected at the browser level (page.route); the server is
// untouched. The noise a fault produces (the console "Failed to load
// resource" lines, the requestfailed entries of an aborted connection) is
// windowed per test: beginFault() snapshots the runner's hygiene arrays,
// endFault() drops exactly the entries the fault caused.

'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, notIncludes } = require('../lib/assert');
const { env, newSuiteJobName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { JobDetailPage } = require('../pages/jobDetail.page');
const { RolesPage } = require('../pages/roles.page');

const NS = env.ns;
const JSON_HEADERS = { 'content-type': 'application/json' };
const RULE = { apiGroups: [''], resources: ['secrets'], verbs: ['get'] };
// What the login screen says after a mid-work 401.
const SIGN_IN_SUBTEXT = 'Your session has expired or was rejected. Sign in again to continue.';

// The list URL of a resource must not match its detail URL (a name after
// /jobs/ or /roles/). The detail URL matches both /namespaces/<ns>/<kind>/
// and the bare /<kind> shape.
const JOB_LIST_RE = /\/api\/v1\/(namespaces\/[^/]+\/)?jobs(\?|$)/;
const AGENTS_LIST_RE = /\/api\/v1\/(namespaces\/[^/]+\/)?agents(\?|$)/;
const ROLE_LIST_RE = /\/api\/v1\/(namespaces\/[^/]+\/)?roles(\?|$)/;
const REFRESH_RE = /\/auth\/refresh(\?|$)/;
const INFO_RE = /\/api\/v1\/info(\?|$)/;

function detailRe(kind, name) {
  return new RegExp('/api/v1/(namespaces/[^/]+/)?' + kind + '/' + name + '($|\\?)');
}

// Pin the console's namespace so the pages query the right one.
async function scopeNs(runner) {
  runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

// --- fault injection -------------------------------------------------------

// Intercept one URL (one method of it) with a fixed answer; everything else
// falls through to the server.
function faultStatus(p, re, method, status, body) {
  return p.route(re, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    return route.fulfill({ status: status, headers: JSON_HEADERS, body: JSON.stringify(body) });
  });
}

function faultAbort(p, re, method) {
  return p.route(re, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    return route.abort();
  });
}

// Let the request through, but slowly.
function faultDelay(p, re, method, ms) {
  return p.route(re, async (route) => {
    if (route.request().method() !== method) return route.fallback();
    await route.waitForTimeout(ms);
    return route.continue();
  });
}

// --- fault noise window ----------------------------------------------------

function beginFault(runner) {
  return { console: runner.consoleErrors.length, failed: runner.failedRequests.length };
}

// Drop the hygiene entries the fault itself produced: the console lines of
// a refused/failed resource and the failed requests on the faulted URLs.
// Anything else stays: a real defect must still fail the run.
function endFault(runner, snap, urlRe) {
  const consoleKept = runner.consoleErrors.slice(0, snap.console);
  for (const line of runner.consoleErrors.slice(snap.console)) {
    if (!/Failed to load resource|net::ERR_/.test(line)) consoleKept.push(line);
  }
  runner.consoleErrors.length = 0;
  runner.consoleErrors.push(...consoleKept);
  const failedKept = runner.failedRequests.slice(0, snap.failed);
  for (const entry of runner.failedRequests.slice(snap.failed)) {
    if (!urlRe.test(entry)) failedKept.push(entry);
  }
  runner.failedRequests.length = 0;
  runner.failedRequests.push(...failedKept);
}

// --- REST existence checks (labeled) ---------------------------------------

function present(gr, label) {
  if (gr.status === 404) fail(label + ': not found (status 404)');
}

function absent(gr, label) {
  if (gr.status !== 404) fail(label + ': still present (status ' + gr.status + ')');
}

// --- fixture setup over REST -----------------------------------------------

function roleBody(name) {
  return { name: name, rules: [RULE], resourceVersion: '' };
}

async function restCreateRole(name) {
  let gr = await consoleRest.post('/namespaces/' + NS + '/roles', roleBody(name), { headers: JSON_HEADERS });
  if (gr.status === 409) {
    // A leftover of a previous run: remove it and create once more.
    await consoleRest.del('/namespaces/' + NS + '/roles/' + name);
    gr = await consoleRest.post('/namespaces/' + NS + '/roles', roleBody(name), { headers: JSON_HEADERS });
  }
  if (gr.status >= 400) fail('role ' + name + ': POST /roles -> ' + gr.status);
  const rg = await consoleRest.get('/namespaces/' + NS + '/roles/' + name);
  if (rg.status >= 400) fail('role ' + name + ' not readable after create (GET -> ' + rg.status + ')');
}

async function restDeleteRole(name) {
  const rd = await consoleRest.del('/namespaces/' + NS + '/roles/' + name);
  if (rd.status >= 400 && rd.status !== 404) fail('role ' + name + ': DELETE /roles -> ' + rd.status);
}

// --- the sign-in screen after a mid-work 401 --------------------------------

// After an expired session the user lands on the login screen. This signs
// in again with the runner token (switching to the token form when the
// cluster offers SSO first) and returns to the jobs list.
async function signInAgain(p) {
  const token = p.locator('#bearer-token');
  if (!(await token.isVisible())) {
    await p.getByRole('button', { name: 'Sign in with a Kubernetes token' }).click();
  }
  await token.fill(env.token);
  await p.getByRole('button', { name: 'Sign in', exact: true }).click();
}

// --- the tests ---------------------------------------------------------------

test.describe('server faults while working (38)', () => {

  test('jobs list: the server is over capacity (503)', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 503, re: JOB_LIST_RE }]);
      await faultStatus(p, JOB_LIST_RE, 'GET', 503, { message: 'the server is over capacity' });
      await jobs.open();
      const retry = p.getByRole('button', { name: 'Retry' });
      await retry.waitFor({ state: 'visible', timeout: 15000 });
      // The message names the cause (the server's own words) and the next
      // step (Retry).
      const main = await p.locator('main').innerText();
      includes(main, 'Error loading jobs: the server is over capacity', 'list error names cause and next step');
      // The fault clears: Retry recovers the list.
      await p.unroute(JOB_LIST_RE);
      await retry.click();
      await jobs.waitForRow(NS, fixture.job.name);
      const listed = await jobs.listedJobs();
      equal(listed.some((j) => j.name === fixture.job.name), true, 'list recovered with the fixture job');
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('agents list: the server errors (500)', async ({ runner, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 500, re: AGENTS_LIST_RE }]);
      await faultStatus(p, AGENTS_LIST_RE, 'GET', 500, { message: 'the server broke' });
      await runner.goto('/agents');
      // The stub has no error UI of its own: never wait for it.
      await p.waitForFunction(() => /Error loading agents/.test(document.body.innerText || ''), null, { timeout: 5000 }).catch(() => {});
      const main = await p.locator('body').innerText();
      includes(main, 'Error loading agents: the server broke', 'the agents list names cause and next step');
      // The fault clears: Retry recovers the list with the fixture agent.
      const retry = p.getByRole('button', { name: 'Retry' });
      await retry.waitFor({ state: 'visible', timeout: 5000 });
      await p.unroute(AGENTS_LIST_RE);
      await retry.click();
      await p.waitForFunction((name) => (document.body.innerText || '').indexOf(name) >= 0, fixture.agent.name, { timeout: 10000 });
    } finally {
      await p.unroute(AGENTS_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, AGENTS_LIST_RE);
    }
  });

  test('jobs list: the account is not allowed (403)', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 403, re: JOB_LIST_RE }]);
      await faultStatus(p, JOB_LIST_RE, 'GET', 403, { message: 'not allowed' });
      await jobs.open();
      const retry = p.getByRole('button', { name: 'Retry' });
      await retry.waitFor({ state: 'visible', timeout: 15000 });
      const main = await p.locator('main').innerText();
      includes(main, 'Error loading jobs: not allowed', 'list error names the refusal');
      includes(main, 'Select a namespace your account has access to.', 'list error points to the fix');
      await p.unroute(JOB_LIST_RE);
      await retry.click();
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('jobs list: the server rate-limits (429)', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 429, re: JOB_LIST_RE }]);
      await faultStatus(p, JOB_LIST_RE, 'GET', 429, { message: 'slow down' });
      await jobs.open();
      const retry = p.getByRole('button', { name: 'Retry' });
      await retry.waitFor({ state: 'visible', timeout: 15000 });
      const main = await p.locator('main').innerText();
      includes(main, 'Error loading jobs: slow down', 'list error names the rate limit');
      await p.unroute(JOB_LIST_RE);
      await retry.click();
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('jobs list: a slow server loses nothing', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    try {
      await faultDelay(p, JOB_LIST_RE, 'GET', 6000);
      await jobs.open();
      // The list renders once the slow answer arrives: no premature error.
      await jobs.waitForRow(NS, fixture.job.name, 30000);
      const thead = await p.locator('table thead').innerText();
      includes(thead, 'State', 'list renders with the State column');
      const main = await p.locator('main').innerText();
      notIncludes(main, 'Error loading jobs', 'no error box after a slow load');
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('jobs list: the server answers empty', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    try {
      await p.route(JOB_LIST_RE, async (route) => {
        if (route.request().method() !== 'GET') return route.fallback();
        return route.fulfill({ status: 200, headers: JSON_HEADERS, body: JSON.stringify({ jobs: [] }) });
      });
      await jobs.open();
      await p.getByText(/no jobs/i).first().waitFor({ state: 'visible', timeout: 10000 });
      // The empty state is titled and says what is missing and what a job is.
      const heading = await p.getByRole('heading', { name: 'No Jobs Found' }).count();
      equal(heading, 1, 'empty state is a titled state');
      const main = await p.locator('main').innerText();
      includes(main, 'Non-interactive runs of an agent.', 'empty state explains what a job is');
      await p.getByRole('link', { name: 'View Agents' }).first().waitFor({ state: 'visible', timeout: 5000 });
      // The answer returns: the real list is back.
      await p.unroute(JOB_LIST_RE);
      await runner.goto('/jobs');
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('jobs list: the connection is lost', async ({ runner, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const snap = beginFault(runner);
    try {
      await faultAbort(p, JOB_LIST_RE, 'GET');
      await jobs.open();
      const retry = p.getByRole('button', { name: 'Retry' });
      // The console retries a lost connection a couple of times before it
      // gives up.
      await retry.waitFor({ state: 'visible', timeout: 25000 });
      const main = await p.locator('main').innerText();
      includes(main, 'Error loading jobs: Failed to fetch', 'lost connection names cause and next step');
      await p.unroute(JOB_LIST_RE);
      await retry.click();
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      endFault(runner, snap, /jobs/);
    }
  });

  test('job detail: the job is gone (404)', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    runner.allowGoneJob(name);
    const dp = new JobDetailPage(runner, p, NS, name);
    await dp.expectNotFound();
    // The 404 page orients: breadcrumbs, the exact missing job, and a way
    // back to the list. It has no Retry: a gone job does not come back.
    const crumbs = await p.locator('nav[aria-label="Breadcrumb"]').count();
    if (crumbs < 1) fail('404 page: breadcrumb navigation missing');
    const main = await p.locator('main').innerText();
    includes(main, 'The job "' + name + '" in namespace "' + NS + '" does not exist.', '404 names the missing job and namespace');
    await p.getByRole('link', { name: 'Jobs' }).first().waitFor({ state: 'visible', timeout: 5000 });
    const retryCount = await p.getByRole('button', { name: 'Retry' }).count();
    equal(retryCount, 0, 'a 404 has no Retry');
  });

  test('job detail: a server error (500), recovered by going back', async ({ runner, fixture, jobs }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    const re = detailRe('jobs', name);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 500, re: re }]);
      await faultStatus(p, re, 'GET', 500, { message: 'internal boom' });
      await runner.goto('/jobs/' + NS + '/' + name);
      const back = p.getByRole('link', { name: 'Jobs' }).first();
      await back.waitFor({ state: 'visible', timeout: 15000 });
      const main = await p.locator('main').innerText();
      includes(main, 'Connection Problem', 'detail error names the cause class');
      includes(main, 'internal boom', 'detail error carries the server message');
      // Recovery: back to the list, where the world is still there.
      await p.unroute(re);
      await back.click();
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(re).catch(() => {});
      restore();
      endFault(runner, snap, re);
    }
  });

  test('job create: a server error keeps the typed draft', async ({ runner, jobCreate, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      restore = patchAllows(runner, [{ status: 500, re: JOB_LIST_RE }]);
      await faultStatus(p, JOB_LIST_RE, 'POST', 500, { message: 'nope' });
      await jobCreate.open();
      await jobCreate.fill({
        name: name,
        description: 'keep me',
        agentLabel: NS + '/' + fixture.agent.name,
        namespaceLabel: NS,
      });
      await p.getByRole('button', { name: 'Create' }).first().click();
      const toast = await runner.toastText(/Failed to create job/, { timeout: 15000 });
      includes(toast, 'Failed to create job: nope', 'create failure names the server message');
      equal(await p.locator('#description').inputValue(), 'keep me', 'typed prompt is kept after a failed create');
      absent(await consoleRest.get('/namespaces/' + NS + '/jobs/' + name), 'job ' + name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, JOB_LIST_RE);
    }
  });

  test('role create: a name conflict keeps the typed draft', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);
    const R = 'uitest-38-dup';
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await restCreateRole(R);
      restore = patchAllows(runner, [{ status: 409, re: ROLE_LIST_RE }]);
      await faultStatus(p, ROLE_LIST_RE, 'POST', 409, { message: 'name taken' });
      await roles.openCreate();
      await roles.fillName(R);
      await roles.addRule({ resources: ['secrets'], verbs: ['get'] });
      await roles.submitCreate();
      const toast = await runner.toastText(/Failed to/, { timeout: 15000 });
      includes(toast, 'Failed to create role: name taken', 'create failure names the server message');
      equal(await p.locator('#role-name').inputValue(), R, 'typed role name is kept after a failed create');
    } finally {
      await p.unroute(ROLE_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, ROLE_LIST_RE);
      await restDeleteRole(R);
    }
  });

  test('role edit: a concurrent change shows the conflict', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);
    const R = 'uitest-38-edit';
    const re = detailRe('roles', R);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await restCreateRole(R);
      restore = patchAllows(runner, [{ status: 409, re: re }]);
      await faultStatus(p, re, 'PUT', 409, { message: 'changed' });
      await roles.openEdit(R);
      await roles.submit();
      // The conflict banner names the cause and the next step.
      const reload = p.getByRole('button', { name: 'Reload' });
      await reload.waitFor({ state: 'visible', timeout: 10000 });
      const alert = await p.getByRole('alert').first().innerText();
      includes(alert, 'This role was modified by another user. Reload to load the current version.', 'conflict names cause and next step');
      // Loading the current version clears the conflict.
      await p.unroute(re);
      await reload.click();
      await p.getByRole('alert').first().waitFor({ state: 'hidden', timeout: 10000 });
      equal(await p.locator('#role-name').inputValue(), R, 'form reloaded with the stored name');
    } finally {
      await p.unroute(re).catch(() => {});
      restore();
      endFault(runner, snap, re);
      await restDeleteRole(R);
    }
  });

  test('role delete: a server error keeps the dialog and the role', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const roles = new RolesPage(runner, p, NS);
    const R = 'uitest-38-del';
    const re = detailRe('roles', R);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await restCreateRole(R);
      await roles.openList();
      await roles.openDeleteDialog(R);
      restore = patchAllows(runner, [{ status: 500, re: re }]);
      await faultStatus(p, re, 'DELETE', 500, { message: 'delete exploded' });
      await roles.confirmDelete();
      const toast = await runner.toastText(/delete/i, { timeout: 15000 });
      includes(toast, 'Could not delete role: delete exploded', 'delete failure names the server message');
      // The dialog is still open: the delete can be repeated.
      await p.getByText('Deleting ' + R).first().waitFor({ state: 'visible', timeout: 5000 });
      present(await consoleRest.get('/namespaces/' + NS + '/roles/' + R), 'role ' + R);
      // The fault clears: the repeated delete works.
      await p.unroute(re);
      await roles.confirmDelete();
      const done = await runner.toastText(/deleted/, { timeout: 15000 });
      includes(done, 'deleted', 'delete succeeds after the fault clears');
      absent(await consoleRest.get('/namespaces/' + NS + '/roles/' + R), 'role ' + R);
    } finally {
      await p.unroute(re).catch(() => {});
      restore();
      endFault(runner, snap, re);
      await restDeleteRole(R);
    }
  });

  test('job delete: a server error keeps the job', async ({ runner, jobCreate, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    const re = detailRe('jobs', name);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await jobCreate.create({
        name: name,
        description: 'delete me',
        agentLabel: NS + '/' + fixture.agent.name,
        namespaceLabel: NS,
      });
      const dp = new JobDetailPage(runner, p, NS, name);
      await dp.open();
      restore = patchAllows(runner, [{ status: 500, re: re }]);
      await faultStatus(p, re, 'DELETE', 500, { message: 'delete exploded' });
      await p.getByRole('button', { name: 'Delete' }).first().click();
      await p.getByText('Delete Job').first().waitFor({ state: 'visible', timeout: 10000 });
      await p.getByRole('button', { name: 'Delete' }).last().click();
      const toast = await runner.toastText(/delete|failed/i, { timeout: 15000 });
      includes(toast, 'Failed to delete job: delete exploded', 'delete failure names the server message');
      present(await consoleRest.get('/namespaces/' + NS + '/jobs/' + name), 'job ' + name);
      // The fault clears: the delete works on the next attempt.
      await p.unroute(re);
      runner.allowGoneJob(name);
      await p.getByRole('button', { name: 'Delete' }).first().click();
      await p.getByText('Delete Job').first().waitFor({ state: 'visible', timeout: 10000 });
      await p.getByRole('button', { name: 'Delete' }).last().click();
      await runner.toastText(/deleted/, { timeout: 15000 });
      absent(await consoleRest.get('/namespaces/' + NS + '/jobs/' + name), 'job ' + name);
    } finally {
      await p.unroute(re).catch(() => {});
      restore();
      endFault(runner, snap, re);
    }
  });

  test('job delete: the session expires mid-flight', async ({ runner, jobCreate, jobs, fixture }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    const re = detailRe('jobs', name);
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await jobCreate.create({
        name: name,
        description: 'expires',
        agentLabel: NS + '/' + fixture.agent.name,
        namespaceLabel: NS,
      });
      const dp = new JobDetailPage(runner, p, NS, name);
      await dp.open();
      restore = patchAllows(runner, [
        { status: 401, re: re },
        { status: 401, re: INFO_RE },
        { status: 400, re: REFRESH_RE },
        { status: 401, re: REFRESH_RE },
        { status: 403, re: REFRESH_RE },
        { status: 404, re: REFRESH_RE },
        { status: 500, re: REFRESH_RE },
      ]);
      await faultStatus(p, re, 'DELETE', 401, { message: 'token expired' });
      await p.getByRole('button', { name: 'Delete' }).first().click();
      await p.getByText('Delete Job').first().waitFor({ state: 'visible', timeout: 10000 });
      await p.getByRole('button', { name: 'Delete' }).last().click();
      // The expired session ends at the sign-in screen, which explains why
      // and what to do.
      await p.getByRole('heading', { name: /sign in/i }).first().waitFor({ state: 'visible', timeout: 20000 });
      const body = await p.locator('body').innerText();
      includes(body, SIGN_IN_SUBTEXT, 'login screen explains the expired session');
      // The delete did not happen with the dead session.
      present(await consoleRest.get('/namespaces/' + NS + '/jobs/' + name), 'job ' + name);
      // Sign in again: the job is still there.
      await signInAgain(p);
      await p.unroute(re);
      await jobs.open();
      await jobs.waitForRow(NS, name);
    } finally {
      await p.unroute(re).catch(() => {});
      restore();
      endFault(runner, snap, /jobs|auth\/refresh|info|auth/);
      // The stub marks a rejected session in localStorage; clear it so a
      // failed run cannot sign the next test out. A no-op in the real console.
      await p.evaluate(() => localStorage.removeItem('kubeadp.rejected')).catch(() => {});
      await consoleRest.del('/namespaces/' + NS + '/jobs/' + name);
    }
  });

  test('job create: the session expires mid-form', async ({ runner, jobCreate, fixture, jobs }) => {
    const p = runner.page;
    await scopeNs(runner);
    const name = newSuiteJobName();
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await jobCreate.open();
      await jobCreate.fill({
        name: name,
        description: 'will be dropped by design',
        agentLabel: NS + '/' + fixture.agent.name,
        namespaceLabel: NS,
      });
      restore = patchAllows(runner, [
        { status: 401, re: JOB_LIST_RE },
        { status: 401, re: INFO_RE },
        { status: 400, re: REFRESH_RE },
        { status: 401, re: REFRESH_RE },
        { status: 403, re: REFRESH_RE },
        { status: 404, re: REFRESH_RE },
        { status: 500, re: REFRESH_RE },
      ]);
      await faultStatus(p, JOB_LIST_RE, 'POST', 401, { message: 'token expired' });
      await p.getByRole('button', { name: 'Create' }).first().click();
      await p.getByRole('heading', { name: /sign in/i }).first().waitFor({ state: 'visible', timeout: 20000 });
      const body = await p.locator('body').innerText();
      includes(body, SIGN_IN_SUBTEXT, 'login screen explains the expired session');
      // The typed draft is dropped on purpose: an expired session is
      // discarded (its query cache with it), and the user signs in again.
      absent(await consoleRest.get('/namespaces/' + NS + '/jobs/' + name), 'job ' + name);
      await signInAgain(p);
      await p.unroute(JOB_LIST_RE);
      await jobs.open();
      await jobs.waitForRow(NS, fixture.job.name);
    } finally {
      await p.unroute(JOB_LIST_RE).catch(() => {});
      restore();
      endFault(runner, snap, /jobs|auth\/refresh|info|auth/);
      await p.evaluate(() => localStorage.removeItem('kubeadp.rejected')).catch(() => {});
    }
  });

  test('login: the identity provider is down', async ({ runner, browser }) => {
    // A second, token-less context: the login screen with the provider
    // unreachable. The runner page (and its hygiene) is not involved.
    const c2 = await browser.newContext();
    try {
      const p2 = await c2.newPage();
      await p2.route(/\/auth\/config(\?|$)/, async (route) => route.fulfill({
        status: 200,
        headers: JSON_HEADERS,
        body: JSON.stringify({
          enabled: true,
          issuer: 'https://idp.example.com',
          providerAvailable: false,
          providerCheckedAt: new Date().toISOString(),
        }),
      }));
      await p2.goto(env.baseUrl);
      await p2.getByText('Identity Provider Unavailable').first().waitFor({ state: 'visible', timeout: 15000 });
      const body = await p2.locator('body').innerText();
      includes(body, 'Last checked', 'provider-down login names when it last looked');
      await p2.locator('[data-testid="login-provider-retry"]').first().waitFor({ state: 'visible', timeout: 5000 });
      equal(await p2.getByRole('button', { name: 'Sign in with SSO' }).count(), 0, 'no SSO button while the provider is down');
      equal(new URL(p2.url()).origin, new URL(env.baseUrl).origin, 'no SSO redirect while the provider is down');
    } finally {
      await c2.close();
    }
  });

  // Last: it leaves a provider-outage banner behind that the next test
  // would otherwise inherit.
  test('signed in: the identity provider outage banner', async ({ runner, fixture, jobs }) => {
    const p = runner.page;
    await scopeNs(runner);
    // Defensive: a crashed session test must not sign this one out (stub only).
    await p.evaluate(() => localStorage.removeItem('kubeadp.rejected')).catch(() => {});
    const snap = beginFault(runner);
    let restore = () => {};
    try {
      await jobs.open();
      await jobs.waitForRow(NS, fixture.job.name);
      // The app announces the outage without touching the user's session.
      await p.evaluate(() => window.dispatchEvent(new CustomEvent('kubeadp-provider-unavailable', { detail: { at: Date.now() } })));
      const banner = p.locator('[data-testid="provider-down-banner"]');
      await banner.waitFor({ state: 'visible', timeout: 10000 });
      const btext = await banner.innerText();
      includes(btext, 'Identity Provider Unavailable', 'the banner names the outage');
      includes(btext, 'Last attempt', 'outage banner names when it last tried');
      // The session survives the outage: the list is still there.
      await jobs.row(NS, fixture.job.name).waitFor({ state: 'visible', timeout: 5000 });
      // Retry while the provider is still down: the banner stays.
      restore = patchAllows(runner, [{ status: 503, re: REFRESH_RE }]);
      await p.route(REFRESH_RE, async (route) => {
        if (route.request().method() !== 'POST') return route.fallback();
        return route.fulfill({ status: 503, headers: JSON_HEADERS, body: JSON.stringify({ code: 'identity_provider_unavailable' }) });
      });
      await banner.getByRole('button', { name: 'Retry' }).click();
      // Let this refresh answer so the next one starts from a clean state.
      await p.waitForResponse((r) => REFRESH_RE.test(r.url()), { timeout: 5000 });
      await banner.waitFor({ state: 'visible', timeout: 5000 });
      // The provider is back: the next retry ends the outage.
      await p.unroute(REFRESH_RE);
      await banner.getByRole('button', { name: 'Retry' }).click();
      await banner.waitFor({ state: 'hidden', timeout: 15000 });
      await jobs.row(NS, fixture.job.name).waitFor({ state: 'visible', timeout: 5000 });
    } finally {
      await p.unroute(REFRESH_RE).catch(() => {});
      restore();
      endFault(runner, snap, /auth\/refresh/);
      await p.evaluate(() => window.dispatchEvent(new CustomEvent('kubeadp-provider-available'))).catch(() => {});
    }
  });
});
