'use strict';

// replaces: ui-b/05-agent-detail-tabs, ui-b/07-teams-projects-cronjobs, ui-b/22-agent-edit-saves-changes,
//           ui-a/07-j3-projects.spec/project cards and the worker projects endpoint match the fixture,
//           ui-a/13-d7-workspace-project.spec/no project card (and no REST project) is the default workspace,
//           ui-a/15-d9-storage-dash.spec/the Storage Free cell shows the worker disk figure (dashboard and REST),
//           ui-a/18-dc-agent-conditions.spec/missing global instructions and invisible mounts show as False conditions on API and overview
//
// Agents console — the full lifecycle on the console itself (create chain,
// list, detail tabs, edit, suspend/resume, in-use project refusal, teardown),
// plus the agent-detail tab journeys that used to live in the fixture-based
// specs 07/13/15/18. Every value the console renders is compared with an
// independent source: the REST API, the kubectl CR or the fixture manifest.
//
// The suite creates its own project / team / template / agent (prefix
// 'uitest-30-') in the test namespace and deletes everything again; the
// fixture agent (j1) is only read, never modified.

const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes, notIncludes, match } = require('../lib/assert');
const { conditionLabel, reasonLabel } = require('../lib/conditions');
const { env, engineDisplayName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { AgentsPage } = require('../pages/agents.page');
const { ProjectsPage } = require('../pages/projects.page');
const { TeamsPage } = require('../pages/teams.page');
const { TemplatesPage } = require('../pages/templates.page');

const NS = env.ns;
const PROJ = 'uitest-30-proj';
const TEAM = 'uitest-30-team';
const TPL = 'uitest-30-tpl';
const AGENT = 'uitest-30-agent';
const PROJ2 = 'uitest-30-proj2';
const AGENT2 = 'uitest-30-agent2';
const PROJ_DISPLAY = 'Uitest 30 Project';
const PROJ2_DISPLAY = 'Uitest 30 Project 2';

// Parses a binary size string ("N B", "N.N KiB" .. "N.N TiB") into bytes.
function parseSizeBytes(s) {
  const m = String(s).match(/^(\d+(?:\.\d+)?)\s*(B|KiB|MiB|GiB|TiB)$/);
  if (!m) return null;
  const factor = { B: 0, KiB: 1, MiB: 2, GiB: 3, TiB: 4 }[m[2]];
  return Math.round(parseFloat(m[1]) * Math.pow(1024, factor));
}

// Journey state shared across the ordered tests (server-side objects).
const ctx = { proj: false, team: false, tpl: false, agent: false, proj2: false, agent2: false };

// Scope the console to the test namespace (kubeadp_namespace cookie) so the
// lists and the REST ns reads cover the same set. A fresh page is created per
// test, so the init script is registered per test, before the first goto.
async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function needCreated(what) {
  if (!ctx.agent && !ctx.proj) {
    // A restarted worker (an environmental browser or worker crash) loses this
    // module's ctx, but the objects test 1 created are still on the server —
    // recover the gate from there. Self-proof keeps the strict gate: the stub
    // holds the created objects there too, and recovery would let a broken
    // form past the gate.
    if (!env.selfProof) {
      const a = await consoleRest.request('GET', '/namespaces/' + NS + '/agents/' + AGENT);
      if (a.data && a.data.name === AGENT) ctx.agent = true;
      const pr = await consoleRest.request('GET', '/namespaces/' + NS + '/projects/' + PROJ);
      if (pr.data && pr.data.name === PROJ) ctx.proj = true;
    }
    if (!ctx.agent && !ctx.proj) {
      fail(what + ': the create chain (first test) did not complete; the suite must run in order');
    }
  }
}

// Names of the agents rendered by the list, in row order.
async function listNames(agentPage) {
  return (await agentPage.nameLinks()).map((h) => h.split('/').pop());
}

test.describe('agents console — lifecycle, list and detail tabs', () => {
  test('creates the chain project, team, template and an agent from the template', async ({ fixture, rest, k8s, runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const projPage = new ProjectsPage(runner, p, NS);
    const teamPage = new TeamsPage(runner, p, NS);
    const tplPage = new TemplatesPage(runner, p, NS);
    const agentPage = new AgentsPage(runner, p, NS);

    // Capture every POST body the console sends in this namespace; the
    // request bodies are an independent view of what the form submitted.
    const posts = [];
    await p.route(
      (u) => u.pathname.startsWith('/api/v1/namespaces/' + NS + '/'),
      async (route) => {
        const req = route.request();
        if (req.method() === 'POST') {
          posts.push({ path: new URL(req.url()).pathname, body: req.postDataJSON() || {} });
        }
        await route.continue();
      },
    );
    const postFor = (suffix) => {
      const hit = posts.find((x) => x.path === '/api/v1/namespaces/' + NS + '/' + suffix);
      if (!hit) fail('no POST captured for /' + suffix);
      return hit.body;
    };

    // ---- project ----
    await projPage.openCreate();
    await projPage.fillDisplayName(PROJ_DISPLAY);
    await projPage.fillName(PROJ);
    await projPage.fillDescription('spec 30 project');
    await projPage.chooseNamespace(NS);
    await projPage.submit('Create');
    await runner.toastText(new RegExp('Project "' + PROJ + '" created'));
    const projBody = postFor('projects');
    equal(projBody.name, PROJ, 'project POST body name');
    equal(projBody.displayName, PROJ_DISPLAY, 'project POST body displayName');
    equal(projBody.description, 'spec 30 project', 'project POST body description');
    let pr = await consoleRest.project(NS, PROJ);
    equal(pr.status, 200, 'project GET after create');
    equal(pr.data.name, PROJ, 'project name (REST readback)');
    equal(pr.data.displayName, PROJ_DISPLAY, 'project displayName (REST readback)');
    equal(pr.data.description, 'spec 30 project', 'project description (REST readback)');
    ctx.proj = true;

    // ---- team ----
    await teamPage.openCreate();
    await teamPage.fillDisplayName('Uitest 30 Team');
    await teamPage.fillName(TEAM);
    await teamPage.fillDescription('spec 30 team');
    await teamPage.chooseNamespace(NS);
    await teamPage.submit('Create');
    await runner.toastText(new RegExp('Team "' + TEAM + '" created'));
    const teamBody = postFor('teams');
    equal(teamBody.name, TEAM, 'team POST body name');
    const tr = await consoleRest.team(NS, TEAM);
    equal(tr.status, 200, 'team GET after create');
    equal(tr.data.group, TEAM, 'team group (REST readback)');
    equal(tr.data.displayName, 'Uitest 30 Team', 'team displayName (REST readback)');
    ctx.team = true;

    // ---- template (namespace scope; the agent below is created from it) ----
    await tplPage.openCreate();
    await tplPage.fillName(TPL);
    await tplPage.chooseNamespace(NS);
    await tplPage.submit('Create');
    await runner.toastText(new RegExp('Template "' + TPL + '" created'));
    const tplBody = postFor('agenttemplates');
    const tplNameInBody = tplBody.metadata ? tplBody.metadata.name : tplBody.name;
    equal(tplNameInBody, TPL, 'template POST body name');
    const tplr = await consoleRest.template(NS, TPL);
    equal(tplr.status, 200, 'template GET after create');
    equal(tplr.data.name, TPL, 'template name (REST readback)');
    ctx.tpl = true;

    // ---- agent from the template ----
    await agentPage.openCreate();
    await agentPage.chooseNamespace(NS);
    await agentPage.fillName(AGENT);
    await agentPage.chooseProject(PROJ_DISPLAY);
    await agentPage.chooseTeam(TEAM);
    await agentPage.chooseTemplate(TPL);
    await agentPage.fillPurpose('spec 30 agent');
    await agentPage.submit('Create');
    await runner.toastText(new RegExp('Agent "' + AGENT + '" created'));
    const agentBody = postFor('agents');
    equal(agentBody.metadata.name, AGENT, 'agent POST body name');
    equal(agentBody.spec.teamRef.name, TEAM, 'agent POST body teamRef');
    equal(agentBody.spec.templateRef.name, TPL, 'agent POST body templateRef');
    equal(agentBody.spec.projects[0].name, PROJ, 'agent POST body project');
    equal(agentBody.spec.profile, 'spec 30 agent', 'agent POST body purpose');

    // REST readback of the created agent.
    const ar = await rest.agent(NS, AGENT);
    equal(ar.name, AGENT, 'agent name (REST readback)');
    equal(ar.teamRef.name, TEAM, 'agent teamRef (REST readback)');
    equal(ar.templateRef.name, TPL, 'agent templateRef (REST readback)');
    deepEqual(ar.projects.map((x) => x.name), [PROJ], 'agent projects (REST readback)');
    equal(ar.profile, 'spec 30 agent', 'agent purpose (REST readback)');
    match(ar.engine, /^(opencode|claude-code|antigravity)$/, 'agent engine resolved');

    // The kubectl CR is the independent ground truth for the refs.
    const cr = await k8s.agentCR(NS, AGENT);
    equal(cr.spec.teamRef.name, TEAM, 'agent CR teamRef');
    equal(cr.spec.templateRef.name, TPL, 'agent CR templateRef');
    equal(cr.spec.profile, 'spec 30 agent', 'agent CR purpose');
    deepEqual(cr.spec.projects.map((x) => x.name), [PROJ], 'agent CR projects');
    ctx.agent = true;
  });

  test('list: filter, sort and pagination agree with the REST list', async ({ fixture, rest, runner }) => {
    await needCreated('list');
    const p = runner.page;
    await scopeNs(runner);
    const agentPage = new AgentsPage(runner, p, NS);
    await agentPage.openList();

    // The default list is name-ascending and matches the REST list exactly.
    const restNames = (await rest.agents(NS)).agents.map((a) => a.name).sort();
    deepEqual(await listNames(agentPage), restNames, 'default list order (name asc, vs REST)');

    // Name filter: the own agent stays, the fixture agent disappears.
    await agentPage.filterByName(AGENT);
    await agentPage.waitForRow(AGENT);
    await runner.waitFor(async () => (await agentPage.hasRow(fixture.agent.name)) === false, {
      message: 'filter to hide the fixture agent',
    });
    await agentPage.clearFilter();
    await agentPage.waitForRow(fixture.agent.name);

    // Sorting by Name flips the order to the strict reverse.
    const before = await listNames(agentPage);
    await agentPage.sortButton('Name').click();
    await runner.waitFor(async () => (await listNames(agentPage)).join('|') !== before.join('|'), {
      timeout: 10000,
      message: 'sort by name to flip the order',
    });
    deepEqual(await listNames(agentPage), restNames.slice().reverse(), 'sort by name desc (vs REST)');

    // Pagination: one page of 20 by default.
    const total = (await rest.agents(NS)).total;
    const next = agentPage.nextButton();
    if (!(await next.count())) fail('no Next pagination button on the agents list');
    const summary = p.getByText(/\d+ - \d+ of \d+/).first();
    if (!(await summary.isVisible().catch(() => false))) fail('no pagination summary text on the agents list');
    if (total <= 20) {
      equal(await next.isDisabled(), true, 'Next is disabled when all rows fit one page');
    } else {
      equal(await next.isDisabled(), false, 'Next is enabled while more rows remain');
      await next.click();
      equal(await agentPage.prevButton().isDisabled(), false, 'Previous is enabled on page 2');
      await agentPage.prevButton().click();
    }

    // The other collection pages render (old 07-teams-projects-cronjobs).
    await runner.goto('/teams');
    await p.getByRole('heading', { name: /^Teams$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
    await runner.goto('/projects');
    await p.getByRole('heading', { name: /^Projects$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
    await runner.goto('/cronjobs');
    await p.getByRole('heading', { name: /^Cron Jobs$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
  });

  test('detail tabs render what the REST endpoints report', async ({ fixture, rest, runner, agentDetail }) => {
    const p = runner.page;
    await scopeNs(runner);
    const fx = fixture;
    const ns = fx.namespace;
    const agent = fx.agent.name;

    // (ui-b/05a) the list must not leak the internal engine name.
    const agentPage = new AgentsPage(runner, p, ns);
    await agentPage.openList();
    notIncludes((await p.locator('main').innerText()).toLowerCase(), 'kubeopencode', 'agent list wording');

    // (ui-b/05b) opening the detail and the Quota tab must not force a fresh
    // provider quota fetch (fresh=true is only for the explicit refresh).
    const freshQuota = [];
    p.on('response', (r) => {
      if (r.url().includes('quota') && r.url().includes('fresh=true')) freshQuota.push(r.url());
    });
    await agentDetail.open('overview');
    await agentDetail.switchTab('Quota');
    equal(freshQuota.length, 0, 'no fresh=true quota request on tab open');

    // Quota pane: enforcement badge and staleness agree with the REST quota.
    const quota = await rest.getAgentQuota(ns, agent);
    const qstate = await agentDetail.quotaState();
    equal(qstate.enforcement, quota.enforcement || 'Off', 'quota enforcement badge vs REST');
    const panelText = (await p.locator('[data-testid="quota-panel"]').allInnerTexts()).join(' ');
    if (quota.decision && quota.decision.stale === true) {
      includes(panelText, 'Stale', 'stale quota is marked in the pane');
    } else {
      notIncludes(panelText, 'Stale', 'fresh quota is not marked stale');
    }

    // (ui-a/07) project rows match the fixture and the REST worker projects;
    // (ui-a/13) the default workspace is not listed as a project anywhere.
    // The dashboard lists the agent's Projects (name link + Contexts); the
    // fixture/REST worker keys <project>/<context> map to them per project part.
    await agentDetail.open('projects');
    const entries = await agentDetail.projectEntries();
    const want = fx.projects || [];
    if (!want.length) fail('fixture has no projects; cannot compare the Projects tab');
    const projectParts = [];
    for (const w of want) {
      const part = String(w.name).split('/')[0];
      if (projectParts.indexOf(part) === -1) projectParts.push(part);
    }
    equal(entries.length, projectParts.length, 'project row count vs fixture');
    for (let i = 0; i < projectParts.length; i++) {
      equal(entries[i].name, projectParts[i], 'project row name vs fixture [' + i + ']');
    }
    const rl = await rest.getAgentWorkerProjects(ns, agent);
    const rows = Array.isArray(rl) ? rl : rl.projects || [];
    equal(rows.length, want.length, 'REST worker projects count vs fixture');
    for (const e of entries) {
      if (!rows.some((r) => r.name === e.name || String(r.name).indexOf(e.name + '/') === 0)) {
        fail('dashboard project ' + e.name + ' has no REST worker project entry');
      }
    }
    notIncludes(rows.map((r) => r.name).join(' '), fx.workspace.name, 'REST worker projects: default workspace absent');
    notIncludes(entries.map((e) => e.name).join(' '), fx.workspace.name, 'project rows: default workspace absent');

    // (ui-a/15) the Storage Free cell shows the worker disk figure.
    const api = await rest.agent(ns, agent);
    const disk = api.workerStatus && api.workerStatus.disk;
    if (!disk || disk.totalBytes === undefined) fail('REST agent has no worker disk figure');
    if (fx.workerDisk) equal(disk.totalBytes, fx.workerDisk.totalBytes, 'worker disk total vs fixture');
    await agentDetail.open('overview');
    const free = await agentDetail.storageFree();
    const freeBytes = parseSizeBytes(free);
    if (freeBytes === null) fail('storage free cell ' + free + ' is not a binary size figure');
    const apiBytes = disk.freeBytes;
    const tolBytes = Math.max(0.05 * 1024 * 1024 * 1024, apiBytes * 0.05);
    if (Math.abs(freeBytes - apiBytes) > tolBytes) {
      fail('storage free cell ' + free + ' (' + freeBytes + ' bytes) is more than ' + tolBytes + ' bytes off the REST figure ' + apiBytes + ' bytes');
    }

    // (ui-a/18) health conditions on the overview match the REST conditions.
    const wantConds = (fx.conditions || []).filter((c) => c.type === 'InstructionsLoaded' || c.type === 'MountsVisible');
    if (!wantConds.length) fail('fixture has no InstructionsLoaded/MountsVisible conditions');
    const condRows = await agentDetail.conditionsState();
    for (const w of wantConds) {
      const apiCond = (api.conditions || []).find((c) => c.type === w.type);
      if (!apiCond) fail('REST agent has no condition ' + w.type);
      equal(apiCond.status, w.status, 'REST condition status vs fixture: ' + w.type);
      equal(apiCond.reason, w.reason, 'REST condition reason vs fixture: ' + w.type);
      const row = condRows.find((r) => r.label === conditionLabel(w.type));
      if (!row) fail('overview does not show the condition ' + conditionLabel(w.type));
      equal(row.status, w.status, 'dashboard condition status vs fixture: ' + w.type);
      equal(row.reason, reasonLabel(w.reason), 'dashboard condition reason vs fixture: ' + w.type);
    }

    // (ui-b/05f) the agent detail never talks about Contexts (moved to Project).
    const overviewText = (await p.locator('main').innerText());
    notIncludes(overviewText, 'Contexts', 'agent detail overview wording');

    // The Sessions/Jobs tabs exist exactly when the agent hosts them.
    const hosts = api.hosts || [];
    equal((await agentDetail.tabButton('Sessions').count()) > 0, hosts.includes('sessions'), 'Sessions tab presence vs hosts');
    equal((await agentDetail.tabButton('Jobs').count()) > 0, hosts.includes('jobs'), 'Jobs tab presence vs hosts');
    if (hosts.includes('sessions')) {
      const srows = await agentDetail.sessionRows();
      const all = await rest.agentSessions(ns);
      const slist = all.sessions || all;
      const mine = slist.filter((s) => s.agentName === agent);
      for (const r of srows) {
        const found = mine.find((s) => s.name === r.name);
        if (!found) fail('session row without a REST entry: ' + r.name);
        const eng = await agentDetail.sessionEngine(r.name);
        equal(eng, engineDisplayName(found.engine), 'session engine vs REST: ' + r.name);
      }
    }

    // The /sessions page renders in place.
    await runner.goto('/sessions');
    await p.getByRole('heading', { name: /^Sessions$/ }).first().waitFor({ state: 'visible', timeout: 15000 });
    match(p.url(), /\/sessions$/, 'sessions page url stays /sessions');
  });

  test('edit sends only the changed field and surfaces a conflict', async ({ fixture, rest, runner }) => {
    await needCreated('edit');
    const p = runner.page;
    await scopeNs(runner);
    const agentPage = new AgentsPage(runner, p, NS);
    const restore = patchAllows(runner, [{ status: 409, re: new RegExp('/agents/' + AGENT + '$') }]);
    try {
      let firstBody = null;
      let conflicted = false;
      await p.route(
        (u) => u.pathname === '/api/v1/namespaces/' + NS + '/agents/' + AGENT,
        async (route) => {
          const req = route.request();
          if (req.method() !== 'PATCH') return route.continue();
          const body = req.postDataJSON() || {};
          if (!firstBody) firstBody = body;
          if (!conflicted) {
            conflicted = true;
            return route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ error: 'Conflict' }) });
          }
          return route.continue();
        },
      );
      await agentPage.openEdit(AGENT);
      await agentPage.expandAll();
      await agentPage.fill('maxConcurrentJobs', '3', 'Max Concurrent Jobs');
      await agentPage.submit('Save Changes');

      // The conflict is surfaced to the user (toast and/or form error).
      const shown = (await p.locator('div[role="alert"]').allInnerTexts().catch(() => []))
        .join(' ') + ' ' + (await p.locator('.fixed.bottom-4.right-4').innerText().catch(() => ''));
      includes(shown, 'The agent was modified by another user', '409 conflict message shown');

      // The PATCH body carried exactly the changed key (old 22-agent-edit).
      if (!firstBody) fail('no PATCH captured from the edit form');
      deepEqual(firstBody.spec, { maxConcurrentJobs: 3 }, 'PATCH body sends only the changed keys');
      if (typeof firstBody.generation !== 'number') fail('PATCH body is missing the optimistic generation');

      // Save again (now allowed): the value lands and the REST readback agrees.
      await agentPage.fill('maxConcurrentJobs', '5', 'Max Concurrent Jobs');
      await agentPage.submit('Save Changes');
      await runner.toastText(new RegExp('Agent "' + AGENT + '" updated'));
      const ar = await rest.agent(NS, AGENT);
      equal(ar.maxConcurrentJobs, 5, 'maxConcurrentJobs (REST readback after edit)');
    } finally {
      restore();
    }
  });

  test('suspend and resume flip the server state', async ({ fixture, rest, runner }) => {
    await needCreated('suspend');
    await scopeNs(runner);
    const agentPage = new AgentsPage(runner, runner.page, NS);
    await agentPage.openDetail(AGENT);
    equal(await agentPage.suspendButton().getAttribute('aria-label'), 'Suspend', 'button label before suspend');
    await agentPage.clickSuspend();
    let ar = await rest.agent(NS, AGENT);
    equal(ar.serverStatus.suspended, true, 'serverStatus.suspended after suspend');
    equal(await agentPage.suspendButton().getAttribute('aria-label'), 'Resume', 'button label after suspend');
    await agentPage.clickSuspend();
    ar = await rest.agent(NS, AGENT);
    equal(ar.serverStatus.suspended, false, 'serverStatus.suspended after resume');
  });

  test('deleting a project that agents still reference is refused', async ({ fixture, rest, runner }) => {
    await needCreated('in-use delete');
    const p = runner.page;
    await scopeNs(runner);
    const projPage = new ProjectsPage(runner, p, NS);
    const agentPage = new AgentsPage(runner, p, NS);
    const restore = patchAllows(runner, [
      { status: 409, re: new RegExp('/projects/' + PROJ2 + '$') },
      { status: 404, re: /uitest-30-/ },
    ]);
    try {
      await projPage.openCreate();
      await projPage.fillDisplayName(PROJ2_DISPLAY);
      await projPage.fillName(PROJ2);
      await projPage.chooseNamespace(NS);
      await projPage.submit('Create');
      await runner.toastText(new RegExp('Project "' + PROJ2 + '" created'));
      ctx.proj2 = true;

      await agentPage.openCreate();
      await agentPage.chooseNamespace(NS);
      await agentPage.fillName(AGENT2);
      await agentPage.chooseProject(PROJ2_DISPLAY);
      await agentPage.chooseTeam(TEAM);
      await agentPage.submit('Create');
      await runner.toastText(new RegExp('Agent "' + AGENT2 + '" created'));
      ctx.agent2 = true;

      // The in-use project cannot be deleted: the console shows the refusal
      // and the project is still there, still listing its agent.
      await projPage.deleteProject(PROJ2);
      await runner.toastText(/still referenced by/);
      let pr = await consoleRest.project(NS, PROJ2);
      equal(pr.status, 200, 'project still exists after the refused delete');
      includes((pr.data.agents || []).join(' '), AGENT2, 'project still lists the referencing agent');

      // Once the agent is gone the delete goes through.
      await agentPage.openDetail(AGENT2);
      await agentPage.deleteAgent(AGENT2);
      ctx.agent2 = false;
      await projPage.deleteProject(PROJ2);
      pr = await consoleRest.project(NS, PROJ2);
      equal(pr.status, 404, 'project gone after the delete');
      ctx.proj2 = false;
    } finally {
      restore();
    }
  });

  test('teardown deletes the chain and everything is gone', async ({ fixture, rest, runner }) => {
    if (!ctx.proj) return; // nothing was created; nothing to clean up
    const p = runner.page;
    await scopeNs(runner);
    const agentPage = new AgentsPage(runner, p, NS);
    const projPage = new ProjectsPage(runner, p, NS);
    const teamPage = new TeamsPage(runner, p, NS);
    const tplPage = new TemplatesPage(runner, p, NS);
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-30-/ }]);
    try {
      const gone = (res) => res.status === 404;
      if (ctx.agent2 && !gone(await consoleRest.request('GET', '/namespaces/' + NS + '/agents/' + AGENT2))) {
        await agentPage.openDetail(AGENT2);
        await agentPage.deleteAgent(AGENT2);
      }
      if (ctx.agent && !gone(await consoleRest.request('GET', '/namespaces/' + NS + '/agents/' + AGENT))) {
        await agentPage.openDetail(AGENT);
        await agentPage.deleteAgent(AGENT);
      }
      if (ctx.tpl && !gone(await consoleRest.template(NS, TPL))) await tplPage.deleteTemplate(TPL);
      if (ctx.team && !gone(await consoleRest.team(NS, TEAM))) await teamPage.deleteTeam(TEAM);
      if (ctx.proj2 && !gone(await consoleRest.project(NS, PROJ2))) await projPage.deleteProject(PROJ2);
      if (ctx.proj && !gone(await consoleRest.project(NS, PROJ))) await projPage.deleteProject(PROJ);

      equal((await consoleRest.request('GET', '/namespaces/' + NS + '/agents/' + AGENT)).status, 404, 'agent 404 after delete');
      if (ctx.proj2) equal((await consoleRest.project(NS, PROJ2)).status, 404, 'second project 404 after delete');
      equal((await consoleRest.template(NS, TPL)).status, 404, 'template 404 after delete');
      equal((await consoleRest.team(NS, TEAM)).status, 404, 'team 404 after delete');
      equal((await consoleRest.project(NS, PROJ)).status, 404, 'project 404 after delete');
    } finally {
      restore();
    }
  });
});
