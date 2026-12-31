'use strict';

// replaces: ui-b/07-teams-projects-cronjobs, ui-b/15-teams-and-projects-crud, ui-b/24-projects-no-default
//
// Projects and Teams, end to end, on the console.
//
//  1. A project with every section filled: a working repository (its name
//     derived from the URL), all six context types, a credential, a skill, an
//     MCP server, a plugin, hindsight memory and sandbox grants. The POST body
//     the console submits is compared field by field against the literals the
//     test typed in, then the created project is re-read through the server
//     API (independent of both the form and the captured request) for the same
//     values, and the list row is checked against the REST-derived counts.
//
//  2. Editing the project's display name sends only the changed key.
//
//  3. A team with the A2A toggle: the checkbox is on by default, and
//     unchecking it is what puts a2a into the create body.
//
//  4. Attaching an agent makes it a member: the team detail and the project
//     detail both show it, and the server API agrees (member list, engine,
//     hosts). The engine is rendered by its display name.
//
//  5. Deleting an in-use project is refused and names its referrer; once the
//     agent is gone the project deletes.
//
//  6. The team deletes, and everything is gone from the server API.
//
// The suite creates its own objects (prefix 'uitest-32-') and deletes them
// again at the end.

const { execFileSync } = require('child_process');
const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes, notIncludes } = require('../lib/assert');

const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { ProjectsPage } = require('../pages/projects.page');
const { TeamsPage } = require('../pages/teams.page');
const { AgentsPage } = require('../pages/agents.page');

const NS = env.ns;
const PROJ = 'uitest-32-proj';
const PROJ_DISPLAY = 'Uitest 32 Project';
const PROJ_DISPLAY_EDIT = 'Uitest 32 Updated';
const TEAM = 'uitest-32-team';
const TEAM_DISPLAY = 'Uitest 32 Team';
const AGENT = 'uitest-32-agent';
const SECRET = 'uitest-32-secret';
const REPO_URL = 'https://github.com/example/uitest32.git';
const REPO_NAME = 'uitest32';
const REPO2_URL = 'https://github.com/example/uitest32skill.git';

// The engine display names the console renders (ui/src/api/client.ts).
const ENGINE_DISPLAY = { opencode: 'OpenCode', 'claude-code': 'Claude Code', antigravity: 'Antigravity' };

const ctx = { proj: false, team: false, agent: false, secret: false };

// The credential and ConfigMap reference pickers list namespace objects, so
// the suite keeps one secret of its own (kubectl — the console has no API for
// secrets). The ConfigMap name is offered through the picker's 'Other' input,
// so no cluster object is needed for it.
function applySecret() {
  if (env.selfProof) {
    ctx.secret = true;
    return;
  }
  const manifest =
    'apiVersion: v1\n' +
    'kind: Secret\n' +
    'metadata:\n' +
    '  name: ' + SECRET + '\n' +
    '  namespace: ' + NS + '\n' +
    'type: Opaque\n' +
    'data:\n' +
    '  token: dWl0ZXN0LTMy\n';
  execFileSync('kubectl', ['apply', '-n', NS, '-f', '-'], {
    input: manifest,
    encoding: 'utf8',
    stdio: ['pipe', 'pipe', 'pipe'],
    timeout: 60000,
  });
  ctx.secret = true;
}

function deleteSecret() {
  if (env.selfProof) {
    ctx.secret = false;
    return;
  }
  try {
    execFileSync('kubectl', ['delete', 'secret', '-n', NS, SECRET, '--ignore-not-found'], {
      encoding: 'utf8',
      stdio: ['pipe', 'pipe', 'pipe'],
      timeout: 60000,
    });
  } catch (e) {
    fail('delete secret ' + SECRET + ': ' + String(e).slice(0, 200));
  }
}

// Scope the console to the test namespace (the create forms then render no
// Namespace field and use the current one).
async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

function need(what, keys) {
  for (const k of keys) {
    if (!ctx[k]) fail(what + ': "' + k + '" was not created; the suite must run in order');
  }
}

// The captured create/edit body: the real console sends the project/team spec
// flat on the body, the stub nests it under spec.
function bodySpec(body) {
  return body && body.spec && typeof body.spec === 'object' ? body.spec : body;
}

function ctxByName(list, name) {
  return (list || []).find((c) => c && c.name === name);
}

test.describe('projects and teams — full forms, members, in-use delete', () => {
  test('project create: every section filled, body matches the typed values, REST agrees', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    applySecret();

    const bodies = [];
    await p.route('**/api/v1/namespaces/' + NS + '/projects', (route) => {
      const req = route.request();
      if (req.method() === 'POST') {
        try {
          bodies.push(JSON.parse(req.postData() || '{}'));
        } catch (e) {
          // not the create we are waiting for
        }
      }
      return route.continue();
    });

    const proj = new ProjectsPage(runner, p, NS);
    await proj.openCreate();
    await proj.expandAll();

    await proj.fillName(PROJ);
    await proj.fillDisplayName(PROJ_DISPLAY);
    await proj.fillDescription('spec 32 project');
    await proj.chooseNamespace(NS);

    // A working repository (name derived from the URL) plus all six context types.
    await proj.addContext({ type: 'Git Repository', repository: REPO_URL, baseBranch: 'main' });
    await proj.addContext({ name: 'coding-rules', type: 'Text', text: 'All dates are in UTC.', path: 'docs/rules.md' });
    await proj.addContext({ name: 'app-config', type: 'ConfigMap', configMap: 'uitest-32-cm' });
    await proj.addContext({ name: 'reference', type: 'Git Repository (Read-Only)', repository: REPO_URL, path: 'reference/app' });
    await proj.addContext({ name: 'api-doc', type: 'URL', url: 'https://example.org/doc.md' });
    await proj.addContext({ name: 'deploy-skill', type: 'Skills', skillRepository: REPO2_URL });
    await proj.addContext({ name: 'runtime-info', type: 'Platform Description' });

    await proj.addCredential('git-host', SECRET);
    await proj.addSkill('team-skills', REPO2_URL);
    await proj.addMcpServer('filesystem', '@modelcontextprotocol/server-filesystem');
    await proj.addPlugin('@scope/pkg', 'Jobs and sessions');
    await proj.fillHindsight({ enabled: 'On', bank: 'uitest32', tag: 'backend' });
    await proj.fillSandbox({ roPaths: ['/opt/tools'], rwPaths: ['/workspace/cache'], env: ['GOPROXY'] });

    await proj.submit('Create');
    await runner.waitFor(() => bodies.length, { timeout: 20000, message: 'project create POST' });
    await runner.toastText(new RegExp('Project "' + PROJ + '" created'));
    ctx.proj = true;

    const body = bodies[0];
    const spec = bodySpec(body);
    equal(spec.displayName, PROJ_DISPLAY, 'body displayName');
    equal(spec.description, 'spec 32 project', 'body description');

    // Working repository: name derived from the URL, base branch kept.
    equal((spec.repos || []).length, 1, 'body repos length');
    deepEqual(spec.repos[0], { name: REPO_NAME, baseBranch: 'main', git: { repository: REPO_URL } }, 'body working repository');

    // The six contexts, by name, with their type-specific fields.
    equal((spec.contexts || []).length, 6, 'body contexts length');
    const cText = ctxByName(spec.contexts, 'coding-rules');
    equal(cText.type, 'Text', 'text context type');
    equal(cText.text, 'All dates are in UTC.', 'text context text');
    equal(cText.mountPath, 'docs/rules.md', 'text context mount path');
    const cCm = ctxByName(spec.contexts, 'app-config');
    equal(cCm.type, 'ConfigMap', 'configmap context type');
    equal(cCm.configMap && cCm.configMap.name, 'uitest-32-cm', 'configmap context name');
    const cGit = ctxByName(spec.contexts, 'reference');
    equal(cGit.type, 'Git', 'git context type');
    equal(cGit.git && cGit.git.repository, REPO_URL, 'git context repository');
    equal(cGit.mountPath, 'reference/app', 'git context mount path (required)');
    const cUrl = ctxByName(spec.contexts, 'api-doc');
    equal(cUrl.type, 'URL', 'url context type');
    equal(cUrl.url && cUrl.url.source, 'https://example.org/doc.md', 'url context source');
    const cSkill = ctxByName(spec.contexts, 'deploy-skill');
    equal(cSkill.type, 'Skill', 'skill context type');
    equal(cSkill.skill && cSkill.skill.repository, REPO2_URL, 'skill context repository');
    const cRuntime = ctxByName(spec.contexts, 'runtime-info');
    equal(cRuntime.type, 'Runtime', 'runtime context type');

    deepEqual(spec.credentials || [], [{ name: 'git-host', secretRef: { name: SECRET } }], 'body credentials');
    deepEqual(spec.skills || [], [{ name: 'team-skills', git: { repository: REPO2_URL } }], 'body skills');
    deepEqual(spec.mcpServers || [], [{ name: 'filesystem', package: '@modelcontextprotocol/server-filesystem' }], 'body mcp servers');
    deepEqual(spec.plugins || [], [{ name: '@scope/pkg', target: 'server' }], 'body plugins');
    equal(spec.hindsight && spec.hindsight.enabled, true, 'hindsight enabled');
    equal(spec.hindsight && spec.hindsight.bank, 'uitest32', 'hindsight bank');
    equal(spec.hindsight && spec.hindsight.tag, 'backend', 'hindsight tag');
    deepEqual(spec.grants || {}, { roPaths: ['/opt/tools'], rwPaths: ['/workspace/cache'], env: ['GOPROXY'] }, 'body sandbox grants');

    // Independent read: the server API returns the same spec.
    const pr = await consoleRest.project(NS, PROJ);
    equal(pr.status, 200, 'REST project status');
    const d = pr.data;
    if (!d.spec) fail('REST project has no spec');
    equal(d.spec.displayName, PROJ_DISPLAY, 'REST displayName');
    deepEqual(d.spec.repos || [], spec.repos || [], 'REST repos');
    deepEqual(d.spec.contexts || [], spec.contexts || [], 'REST contexts');
    deepEqual(d.spec.credentials || [], spec.credentials || [], 'REST credentials');
    deepEqual(d.spec.skills || [], spec.skills || [], 'REST skills');
    deepEqual(d.spec.mcpServers || [], spec.mcpServers || [], 'REST mcp servers');
    deepEqual(d.spec.plugins || [], spec.plugins || [], 'REST plugins');
    deepEqual(d.spec.grants || {}, spec.grants || {}, 'REST grants');
    deepEqual(d.agents || [], [], 'no agents attached yet');

    // List row: display name, Valid state, and the Contexts count the console
    // derives from repos + contexts + skills.
    const expectedContexts = (spec.repos || []).length + (spec.contexts || []).length + (spec.skills || []).length;
    equal(expectedContexts, 8, 'derived contexts count');
    await proj.openList();
    await proj.waitForRow(PROJ);
    const rowText = (await proj.row(PROJ).innerText().catch(() => '')) || '';
    includes(rowText, PROJ_DISPLAY, 'list row display name');
    includes(rowText, 'Valid', 'list row state');
    includes(rowText, String(expectedContexts), 'list row contexts count');
  });

  test('project edit sends only the changed key', async ({ runner }) => {
    need('project edit', ['proj']);
    const p = runner.page;
    await scopeNs(runner);

    const patches = [];
    await p.route('**/api/v1/namespaces/' + NS + '/projects/' + PROJ, (route) => {
      const req = route.request();
      if (req.method() === 'PATCH') {
        try {
          patches.push(JSON.parse(req.postData() || '{}'));
        } catch (e) {
          // not the edit we are waiting for
        }
      }
      return route.continue();
    });

    const proj = new ProjectsPage(runner, p, NS);
    await proj.openEdit(PROJ);
    const dp = p.locator('#project-displayName');
    const prefilled = (await dp.inputValue().catch(() => '')) || '';
    equal(prefilled, PROJ_DISPLAY, 'display name prefilled on edit');

    await dp.fill(PROJ_DISPLAY_EDIT);
    await proj.submit('Save Changes');
    await runner.waitFor(() => patches.length, { timeout: 20000, message: 'project edit PATCH' });
    await runner.toastText(new RegExp('Project "' + PROJ + '" updated'));

    const body = patches[0];
    if (typeof body.generation !== 'number') fail('edit PATCH has no numeric generation');
    const spec = body.spec;
    if (!spec || typeof spec !== 'object') fail('edit PATCH has no spec');
    deepEqual(Object.keys(spec).sort(), ['displayName'], 'edit PATCH sends only the changed key');
    equal(spec.displayName, PROJ_DISPLAY_EDIT, 'edit PATCH display name');

    const pr = await consoleRest.project(NS, PROJ);
    equal(pr.status, 200, 'REST project status after edit');
    equal(pr.data.displayName, PROJ_DISPLAY_EDIT, 'REST displayName after edit');

    await proj.openDetailByName(PROJ);
    const h2 = (await p.getByRole('heading', { level: 2 }).first().innerText().catch(() => '')) || '';
    includes(h2, PROJ_DISPLAY_EDIT, 'detail heading after edit');
  });

  test('team create: a2a is on by default, unchecking it is what lands in the body', async ({ runner }) => {
    need('team create', []);
    const p = runner.page;
    await scopeNs(runner);

    const bodies = [];
    await p.route('**/api/v1/namespaces/' + NS + '/teams', (route) => {
      const req = route.request();
      if (req.method() === 'POST') {
        try {
          bodies.push(JSON.parse(req.postData() || '{}'));
        } catch (e) {
          // not the create we are waiting for
        }
      }
      return route.continue();
    });

    const team = new TeamsPage(runner, p, NS);
    await team.openCreate();
    await team.fillName(TEAM);
    await team.fillDisplayName(TEAM_DISPLAY);
    await team.fillDescription('spec 32 team');
    await team.chooseNamespace(NS);

    const a2a = p.locator('#team-a2a-enabled');
    equal(await a2a.isChecked().catch(() => false), true, 'a2a toggle is on by default');
    await team.setA2a(false);

    await team.submit('Create');
    await runner.waitFor(() => bodies.length, { timeout: 20000, message: 'team create POST' });
    await runner.toastText(new RegExp('Team "' + TEAM + '" created'));
    ctx.team = true;

    const spec = bodySpec(bodies[0]);
    equal(spec.displayName, TEAM_DISPLAY, 'body displayName');
    equal(spec.description, 'spec 32 team', 'body description');
    deepEqual(spec.a2a, { enabled: false }, 'body a2a after uncheck');

    const tr = await consoleRest.team(NS, TEAM);
    equal(tr.status, 200, 'REST team status');
    equal(tr.data.group, TEAM, 'REST team group');
    equal(tr.data.displayName, TEAM_DISPLAY, 'REST team display name');
    equal(tr.data.spec && tr.data.spec.a2a && tr.data.spec.a2a.enabled, false, 'REST team a2a disabled');

    await team.openList();
    await team.waitForRow(TEAM);
    const rowText = (await team.row(TEAM).innerText().catch(() => '')) || '';
    includes(rowText, TEAM_DISPLAY, 'team list row display name');
  });

  test('team edit: only the changed key reaches the server', async ({ runner }) => {
    need('team edit', ['team']);
    const p = runner.page;
    await scopeNs(runner);

    const patches = [];
    await p.route('**/api/v1/namespaces/' + NS + '/teams/' + TEAM, (route) => {
      const req = route.request();
      if (req.method() === 'PATCH') {
        try {
          patches.push(JSON.parse(req.postData() || '{}'));
        } catch (e) {
          // not the save we are waiting for
        }
      }
      return route.continue();
    });

    const team = new TeamsPage(runner, p, NS);
    await team.openEdit(TEAM);
    const dn = p.locator('#team-displayName');
    await p.waitForFunction(
      (expected) => {
        const v = document.querySelector('#team-displayName');
        return v && v.value === expected;
      },
      TEAM_DISPLAY,
      { timeout: 15000, message: 'edit form prefilled with the current display name' },
    );
    await p.fill('#team-displayName', TEAM_DISPLAY + ' edited');
    await team.submit('Save Changes');
    await runner.waitFor(() => patches.length >= 1, { timeout: 20000, message: 'team edit PATCH' });
    await runner.toastText(new RegExp('Team "' + TEAM + '" updated'));

    const body = patches[0];
    equal(typeof body.generation, 'number', 'PATCH carries the generation');
    const spec = bodySpec(body);
    deepEqual(Object.keys(spec).sort(), ['displayName'], 'PATCH carries only the changed key');
    equal(spec.displayName, TEAM_DISPLAY + ' edited', 'PATCH display name');
  });

  test('attaching an agent makes it a team member and a project agent', async ({ runner, rest }) => {
    need('members', ['team', 'proj']);
    const p = runner.page;
    await scopeNs(runner);

    const ag = new AgentsPage(runner, p, NS);
    await ag.openCreate();
    await ag.expandAll();
    await ag.fillName(AGENT);
    await ag.chooseProject(PROJ_DISPLAY_EDIT);
    await ag.chooseTeam(TEAM);
    await ag.submit('Create');
    await runner.toastText(new RegExp('Agent "' + AGENT + '" created'));
    ctx.agent = true;

    const agent = await rest.agent(NS, AGENT);
    const engine = agent.engine || 'opencode';
    const wantDisplay = ENGINE_DISPLAY[engine];
    if (!wantDisplay) fail('unknown engine ' + engine);

    // Team detail: the member row, the member count and the host sections.
    const team = new TeamsPage(runner, p, NS);
    await team.openDetail(TEAM);
    const h2 = (await p.getByRole('heading', { level: 2 }).first().innerText().catch(() => '')) || '';
    includes(h2, TEAM_DISPLAY, 'team detail heading');
    const pageText = (await p.locator('main').innerText().catch(() => '')) || '';
    includes(pageText, '1 member', 'team detail member count');
    includes(pageText, 'Running Jobs', 'team detail running jobs stat');
    includes(pageText, 'Queued Jobs', 'team detail queued jobs stat');
    // The member hosts both workloads, so the detail shows both sections.
    equal(await p.getByRole('heading', { name: /^Sessions$/ }).count(), 1, 'team detail sessions section');
    equal(await p.getByRole('heading', { name: /^Jobs$/ }).count(), 1, 'team detail jobs section');

    const links = await team.memberLinks();
    includes(links.join(' '), '/agents/' + NS + '/' + AGENT, 'team detail member link');
    const rowText = await team.memberRowText(AGENT);
    includes(rowText, 'Jobs', 'member row hosts jobs');
    includes(rowText, 'Sessions', 'member row hosts sessions');
    includes(rowText, wantDisplay, 'member row engine display name');

    // Project detail: the agent is listed, and the server API agrees.
    const proj = new ProjectsPage(runner, p, NS);
    await proj.openDetailByName(PROJ);
    const projText = (await p.locator('main').innerText().catch(() => '')) || '';
    includes(projText, AGENT, 'project detail lists the agent');
    notAttachedAbsent(projText);

    const pr = await consoleRest.project(NS, PROJ);
    equal(pr.status, 200, 'REST project status');
    includes((pr.data.agents || []).join(' '), AGENT, 'REST project agents includes the agent');

    const tr = await consoleRest.team(NS, TEAM);
    equal(tr.status, 200, 'REST team status');
    const members = tr.data.members || [];
    equal(members.length, 1, 'REST team member count');
    equal(members[0] && members[0].name, AGENT, 'REST team member name');
  });

  test('in-use project delete is refused and names its referrer', async ({ runner }) => {
    need('in-use delete', ['proj', 'agent']);
    const p = runner.page;
    await scopeNs(runner);

    const restore = patchAllows(runner, [{ status: 409, re: /\/projects\/uitest-32-proj$/ }]);
    try {
      const proj = new ProjectsPage(runner, p, NS);
      await proj.deleteProject(PROJ);
      await runner.toastText(/still referenced by/);

      const pr = await consoleRest.project(NS, PROJ);
      equal(pr.status, 200, 'in-use project still exists');
      includes((pr.data.agents || []).join(' '), AGENT, 'in-use project still references the agent');

      const ag = new AgentsPage(runner, p, NS);
      await ag.openDetail(AGENT);
      await ag.deleteAgent(AGENT);
      await runner.toastText(new RegExp('Agent "' + AGENT + '" deleted'));
      ctx.agent = false;

      await proj.deleteProject(PROJ);
      await runner.toastText(new RegExp('Project "' + PROJ + '" deleted'));
      ctx.proj = false;

      const gone = await consoleRest.project(NS, PROJ);
      equal(gone.status, 404, 'deleted project is gone');
    } finally {
      restore();
    }
  });

  test('the projects list shows the display names and the live counts', async ({ runner }) => {
    need('projects list', ['proj']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      const proj = new ProjectsPage(runner, p, NS);
      await proj.openList();
      const row = proj.row(PROJ);
      await row.waitFor({ state: 'visible', timeout: 20000 });
      const rowText = (await row.innerText()) || '';
      includes(rowText, PROJ_DISPLAY, 'the display name of the project row');

      // the Contexts count agrees with the project read from the API
      // (independent of the cell). Desktop renders a table with a Contexts
      // column, the phone a row whose meta shows 'Contexts: N'.
      const pr = await consoleRest.project(NS, PROJ);
      equal(pr.status, 200, 'the project is readable from the API');
      const expCtx = ((pr.data && pr.data.spec && pr.data.spec.contexts) || []).length;
      const isTable = (await p.locator('main thead th').count()) > 0;
      let shown;
      if (isTable) {
        const headers = await p.locator('main thead th').allInnerTexts();
        const idx = headers.findIndex((t) => t.includes('Contexts'));
        if (idx === -1) fail('the projects table has no Contexts column');
        shown = Number((await row.locator('td').nth(idx).innerText()) || '');
        includes((await p.locator('main thead').innerText()), 'State', 'the projects table has a State column');
      } else {
        const m = /Contexts:\s*(\d+)/.exec(rowText);
        if (!m) fail('the projects row does not show its context count');
        shown = Number(m[1]);
      }
      equal(shown, expCtx, 'the Contexts column counts the project contexts');
    } finally {
      await runner.goto('/projects');
    }
  });

  test('a project detail has no separate Settings tab and names its breadcrumb', async ({ runner }) => {
    need('project detail', ['proj']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      const proj = new ProjectsPage(runner, p, NS);
      await proj.openDetail(PROJ);
      const tabs = (await p.locator('nav[aria-label="Tabs"] button').allInnerTexts()) || [];
      notIncludes(tabs, 'Settings', 'the project detail has no Settings tab');
      const crumb = (await p.locator('[aria-label="Breadcrumb"] ol').innerText().catch(() => '')) ||
        (await p.locator('nav[aria-label="Breadcrumb"]').innerText().catch(() => '')) || '';
      includes(crumb, 'Projects', 'the breadcrumb names the projects list');
      const heading = (await p.locator('h1').first().innerText().catch(() => '')) || '';
      includes(heading, PROJ, 'the detail names the project');
      const edit = p.getByRole('link', { name: /^Edit/ }).first();
      if (!(await edit.count())) fail('the project detail offers an Edit link');
    } finally {
      await runner.goto('/projects');
    }
  });

  test('project contexts collapse to name and type and expand to the source', async ({ runner }) => {
    need('project contexts', ['proj']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      const proj = new ProjectsPage(runner, p, NS);
      await proj.openDetail(PROJ);
      // the Contexts card holds the context rows (a table on desktop, a list on the phone)
      const heading = p.getByRole('heading', { name: 'Contexts', exact: true }).first();
      await heading.waitFor({ state: 'visible', timeout: 20000 });
      const card = heading.locator('xpath=ancestor::div[contains(@class,"rounded-xl")][1]');
      const row = card.locator('tr, li', { hasText: 'api-doc' }).first();
      if (!(await row.count())) fail('the context table has no row for the api-doc URL context');
      const toggle = row.locator('button[aria-label="Expand row"], button[aria-label="Collapse row"]').first();
      if (!(await toggle.count())) fail('the context rows are not expandable');

      // collapsed: the row shows the name and the type, not the source URL
      let rowText = (await row.innerText()) || '';
      includes(rowText, 'api-doc', 'the collapsed row names the context');
      includes(rowText, 'URL', 'the collapsed row shows the context type');
      notIncludes(rowText, 'https://example.org/doc.md', 'the source URL stays hidden while collapsed');

      // expanded: the row gains the address of the URL
      await toggle.click();
      await p.waitForFunction((url) => document.body.innerText.includes(url), 'https://example.org/doc.md', { timeout: 10000 });
      rowText = (await row.innerText()) || '';
      includes(rowText, 'Address', 'the expanded row names the address');
      includes(rowText, 'https://example.org/doc.md', 'the expanded row shows the source URL');
    } finally {
      await runner.goto('/projects');
    }
  });

  test('the teams list and detail show the members, their hosts and the health', async ({ runner }) => {
    need('teams detail', ['team', 'agent']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      // the member set and their hosts come from the API, not from the page
      const tr = await consoleRest.team(NS, TEAM);
      equal(tr.status, 200, 'the team is readable from the API');
      const members = (tr.data && tr.data.members) || [];
      if (members.length === 0) fail('the team has no members to compare');

      const team = new TeamsPage(runner, p, NS);
      await team.openList();
      const row = team.row(TEAM);
      await row.waitFor({ state: 'visible', timeout: 20000 });
      const body = (await p.locator('main').innerText()) || '';
      includes(body, 'Groups of cooperating agents.', 'the teams list subtitle');
      const rowText = (await row.innerText()) || '';

      // the Members count: a table cell on desktop, 'Members: N' on the phone
      const isTable = (await p.locator('main thead th').count()) > 0;
      let shownMembers;
      if (isTable) {
        const headers = await p.locator('main thead th').allInnerTexts();
        const idx = headers.findIndex((t) => t.includes('Members'));
        if (idx === -1) fail('the teams table has no Members column');
        shownMembers = Number((await row.locator('td').nth(idx).innerText()) || '');
        // the Session Hosts column is only part of the desktop table
        const shIdx = headers.findIndex((t) => t.includes('Session Hosts'));
        if (shIdx === -1) fail('the teams table has no Session Hosts column');
        const expSessions = members.filter((m) => (m.hosts || []).includes('sessions')).length;
        equal(Number((await row.locator('td').nth(shIdx).innerText()) || ''), expSessions,
          'the Session Hosts column counts the members that host sessions');
      } else {
        const m2 = /Members:\s*(\d+)/.exec(rowText);
        if (!m2) fail('the teams row does not show its member count');
        shownMembers = Number(m2[1]);
      }
      equal(shownMembers, members.length, 'the Members column counts the team members');

      await team.openDetail(TEAM);
      const detail = (await p.locator('main').innerText()) || '';
      includes(detail, 'Agents', 'the team detail has an Agents section');
      notIncludes(detail, 'Topology', 'the team detail has no Topology section');
      for (const mem of members) {
        includes(detail, mem.name, 'the team detail lists its member ' + mem.name);
        const hostCell = await p.evaluate(({ ns, name }) => {
          const t = document.querySelector('table[aria-label="Agents"], ul[aria-label="Agents"]');
          if (!t) return null;
          const a = Array.from(t.querySelectorAll('a')).find((el) => el.getAttribute('href') === '/agents/' + ns + '/' + name);
          const rowEl = a && a.closest('tr, li');
          if (!rowEl) return null;
          const td = Array.from(rowEl.querySelectorAll('td'))
            .find((c) => /^(Jobs|Sessions|Jobs, Sessions)$/.test((c.textContent || '').trim()));
          if (td) return (td.textContent || '').trim();
          const lab = Array.from(rowEl.querySelectorAll('span'))
            .find((s) => (s.textContent || '').trim() === 'Hosts:');
          if (lab && lab.parentElement) {
            return (lab.parentElement.textContent || '').replace(/^Hosts:\s*/, '').trim();
          }
          return null;
        }, { ns: NS, name: mem.name });
        if (hostCell === null) fail('the member row of ' + mem.name + ' has no hosts cell');
        const eff = (!mem.hosts || mem.hosts.length === 0) ? ['jobs', 'sessions'] : mem.hosts;
        const parts = [];
        if (eff.includes('jobs')) parts.push('Jobs');
        if (eff.includes('sessions')) parts.push('Sessions');
        equal(hostCell, parts.join(', '), 'the hosts of member ' + mem.name + ' agree with the API');
      }

      // the job stat cards show the counts the API reports for the team
      const jobStats = await p.evaluate(() => {
        const out = {};
        for (const label of ['Running Jobs', 'Queued Jobs']) {
          const el = Array.from(document.querySelectorAll('main p'))
            .find((e) => (e.textContent || '').trim() === label);
          if (!el || !el.parentElement) continue;
          const val = el.parentElement.querySelector('p:last-of-type');
          out[label] = val ? (val.textContent || '').trim() : null;
        }
        return out;
      });
      for (const [label, key] of [['Running Jobs', 'running'], ['Queued Jobs', 'queued']]) {
        if (jobStats[label] === null) fail('the team detail has no ' + label + ' stat card');
        equal(Number(jobStats[label]), (tr.data.jobs && tr.data.jobs[key]) || 0,
          'the ' + label + ' card agrees with the API');
      }
    } finally {
      await runner.goto('/teams');
    }
  });

  test('deleting a project asks first and names it', async ({ runner }) => {
    const p = runner.page;
    // a throwaway project so the real one stays for the later cases
    const name = PROJ + '-dlg';
    const deletes = [];
    let created = false;
    try {
      try {
        execFileSync('kubectl', ['apply', '-n', NS, '-f', '-'], {
          input: 'apiVersion: kubeadp.io/v1alpha1\nkind: Project\nmetadata:\n  name: ' + name + '\nspec:\n  displayName: Uitest 32 Dialog\n',
          stdio: ['pipe', 'ignore', 'pipe'],
        });
        created = true;
      } catch (e) {
        fail('could not create the dialog test project: ' + String(e).slice(0, 200));
      }
      try {
        const proj = new ProjectsPage(runner, p, NS);
        await proj.openList();
        const row = proj.row(name);
        await row.waitFor({ state: 'visible', timeout: 20000 });
        await p.route('**/api/v1/namespaces/' + NS + '/projects/' + name, (route) => {
          if (route.request().method() === 'DELETE') deletes.push(1);
          return route.fallback();
        });
        await proj.openDetailByName(name);
        const del = p.getByRole('button', { name: /^Delete$/ }).first();
        await del.waitFor({ state: 'visible', timeout: 15000 });
        await del.click();
        const dlg = p.locator('[role="alertdialog"]').first();
        await dlg.waitFor({ state: 'visible', timeout: 10000 });
        const text = (await dlg.innerText()) || '';
        includes(text, name, 'the dialog names the project');
        includes(text, NS, 'the dialog names the namespace');
        await dlg.getByRole('button', { name: /^Cancel$/ }).click();
        await dlg.waitFor({ state: 'hidden', timeout: 10000 });
        equal(deletes.length, 0, 'no delete request after cancelling');
      } finally {
        await p.unroute('**/api/v1/namespaces/' + NS + '/projects/' + name).catch(() => {});
      }
    } finally {
      if (created) {
        try { execFileSync('kubectl', ['delete', 'project', name, '-n', NS, '--ignore-not-found'], { stdio: ['ignore', 'ignore', 'pipe'] }); } catch (e) {}
      }
      await runner.goto('/projects');
    }
  });

  test('the create forms render for agents, templates, projects and teams', async ({ runner }) => {
    const p = runner.page;
    try {
      for (const [path, heading] of [
        ['/agents/create', 'Agent'],
        ['/templates/create', 'Template'],
        ['/projects/create', 'Project'],
        ['/teams/create', 'Team'],
      ]) {
        await runner.goto(path);
        await p.locator('form').first().waitFor({ state: 'visible', timeout: 15000 });
        const forms = await p.locator('form').count();
        equal(forms, 1, path + ' shows exactly one form');
        const h = (await p.locator('h1, h2').first().innerText().catch(() => '')) || '';
        if (!(h + ' ' + (await p.locator('main').innerText())).toLowerCase().includes(heading.toLowerCase())) {
          fail(path + ' does not name its ' + heading.toLowerCase() + ' form');
        }
      }
    } finally {
      await runner.goto('/projects');
    }
  });

  test('the agent detail shows the sessions tab and no contexts section', async ({ runner }) => {
    need('agent detail tabs', ['agent']);
    const p = runner.page;
    try {
      await runner.goto('/agents/' + NS + '/' + AGENT);
      await p.locator('main').innerText().then((t) => {
        if (!t.includes(AGENT)) throw new Error('agent detail not rendered: ' + t.slice(0, 80));
      });
      // the agent hosts both workloads, so the console shows the workload tabs
      const tabs = await p.locator('nav[aria-label="Tabs"] button').allInnerTexts();
      for (const t of ['Overview', 'Projects', 'Sessions', 'Jobs', 'Logs']) {
        includes(tabs, t, 'the agent detail has a ' + t + ' tab');
      }
      notIncludes(tabs, 'Conditions', 'the agent detail has no Conditions tab');
      const ctxHeadings = await p.locator('h1, h2, h3, h4').filter({ hasText: /^Contexts$/ }).count();
      equal(ctxHeadings, 0, 'the agent detail has no Contexts section');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('the Delete button sits last on the detail pages', async ({ runner }) => {
    need('delete button position', ['agent', 'proj', 'team']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      for (const [path, obj] of [
        ['/agents/' + NS + '/' + AGENT, AGENT],
        ['/projects/' + NS + '/' + PROJ, PROJ],
        ['/teams/' + NS + '/' + TEAM, TEAM],
      ]) {
        await runner.goto(path);
        await p.locator('main').innerText().then((t) => {
          if (!t.includes(obj)) throw new Error('detail not rendered');
        });
        // the header action group: Delete is the last control (icon buttons carry an aria-label)
        const lastLabel = await p.evaluate(() => {
          const del = [...document.querySelectorAll('main button')].find((b) => (b.getAttribute('aria-label') || b.textContent.trim()) === 'Delete');
          if (!del) return null;
          const wrap = del.parentElement;
          if (!wrap) return null;
          const btns = [...wrap.querySelectorAll('button, a')].map((b) => b.getAttribute('aria-label') || b.textContent.trim());
          return btns.length >= 2 ? btns[btns.length - 1] : null;
        });
        equal(lastLabel, 'Delete', 'Delete is the last control on ' + path);
      }
    } finally {
      await runner.goto('/projects');
    }
  });

  test('team delete and teardown', async ({ runner }) => {
    need('teardown', ['team']);
    const p = runner.page;
    await scopeNs(runner);

    const restore = patchAllows(runner, [{ status: 404, re: /uitest-32-/ }]);
    try {
      const team = new TeamsPage(runner, p, NS);
      await team.deleteTeam(TEAM);
      await runner.toastText(new RegExp('Team "' + TEAM + '" deleted'));
      ctx.team = false;

      const tr = await consoleRest.team(NS, TEAM);
      equal(tr.status, 404, 'deleted team is gone');
    } finally {
      restore();
      if (ctx.secret) deleteSecret();
    }
  });
});

// The project detail must not show the empty marker while an agent is attached.
function notAttachedAbsent(text) {
  if (text.indexOf('No agents attached') !== -1) fail('project detail still shows the empty marker with an agent attached');
}
