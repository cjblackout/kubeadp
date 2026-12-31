'use strict';

// replaces: ui-b/23-edit-forms-send-only-changes, ui-b/26-storage-and-forms
//
// An AgentTemplate from the console: a template with every setting the form
// offers, agents made from it, the template changed while an agent runs (the
// effect shown and then applied), refused values, and deletion while in use.
// Every value the console renders is compared against the object (the CR,
// read with kubectl) and the server (the REST API) — never against the page
// alone.
//
//  1. A template with every setting the form offers: the create request
//     carries the typed values, the server readback carries them, and the
//     list shows it unused.
//  2. Refused values never reach the server.
//  3. An agent made from the template inherits its settings: the controller
//     re-merges the template values into the agent object, and the template's
//     Agents tab lists the agent.
//  4. The template changed while the agent runs: the edit sends only the
//     changed key, the agent object is re-merged, the held pod-template
//     update is shown as UpdatePending, and once the job finishes the update
//     is applied and the condition clears.
//  5. Deleting a template that an agent still references must be refused.
//     The product has no such refusal — see the note in the test; the case
//     asserts the expected behaviour and fails until it exists.
//  6. Teardown: everything the suite created is gone from the server API.
//
// The suite creates its own objects (prefix 'uitest-34-') in the test
// namespace and deletes them again at the end. The long-running job is
// deterministic because the suite's mock LLM honours a "SLOW<n>" marker in
// the job prompt. The engine configuration is copied from the J1 journey's
// agent, whose provider points at that mock LLM.

const { execFileSync } = require('child_process');
const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes, notIncludes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { addRow } = require('../pages/console-form');
const { ProjectsPage } = require('../pages/projects.page');
const { TeamsPage } = require('../pages/teams.page');
const { AgentsPage } = require('../pages/agents.page');
const { TemplatesPage } = require('../pages/templates.page');
const { JobCreatePage } = require('../pages/jobCreate.page');
const { AgentDetailPage } = require('../pages/agentDetail.page');

const NS = env.ns;
const TEAM = 'uitest-34-team';
const TEAM_DISPLAY = 'Uitest 34 Team';
const PROJ = 'uitest-34-proj';
const PROJ_DISPLAY = 'Uitest 34 Project';
const TPL = 'uitest-34-tpl';
const AGENT = 'uitest-34-agent';
const SECRET = 'uitest-34-secret';
const JOB_A = 'uitest-34-job-a';

// The mock LLM takes 30 s per call for a prompt carrying this marker.
const SLOW = 'SLOW30';

const ctx = { team: false, proj: false, tpl: false, agent: false, secret: false, a: false };

// While the agent pod boots or rolls out, its worker endpoint is briefly
// unavailable; the console refetches it and the transient 5xx is expected
// (the tests assert the eventual state, not the blip).
const WORKER_RE = new RegExp('/namespaces/' + NS + '/agents/' + AGENT + '/(worker|quota|pods)');
function workerAllow() {
  return [
    { status: 502, re: WORKER_RE },
    { status: 503, re: WORKER_RE },
    { status: 504, re: WORKER_RE },
  ];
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

// The Opaque secret the template's credential references.
function applySecret() {
  if (env.selfProof) {
    ctx.secret = true;
    return;
  }
  const manifest = [
    'apiVersion: v1',
    'kind: Secret',
    'metadata:',
    '  name: ' + SECRET,
    '  namespace: ' + NS,
    'type: Opaque',
    'data:',
    '  token: dWl0ZXN0LTM0',
  ].join('\n');
  execFileSync('kubectl', ['apply', '-f', '-'], { input: manifest, encoding: 'utf8', timeout: 60000 });
  ctx.secret = true;
}

function deleteSecret() {
  if (env.selfProof) return;
  execFileSync('kubectl', ['delete', 'secret', SECRET, '-n', NS, '--ignore-not-found'], {
    encoding: 'utf8',
    timeout: 60000,
  });
  ctx.secret = false;
}

// The worker reports itself ready and the agent is not suspended.
async function waitAgentReady(rest, runner, timeout) {
  await runner.waitFor(
    async () => {
      const a = await rest.agent(NS, AGENT).catch(() => null);
      if (!a) return false;
      const reach = (a.conditions || []).find((c) => c.type === 'WorkerReachable');
      return (
        !!(a.serverStatus && a.serverStatus.ready) &&
        !(a.serverStatus && a.serverStatus.suspended) &&
        (!reach || reach.status === 'True')
      );
    },
    { timeout: timeout || 240000, interval: 5000, message: 'agent ' + AGENT + ' worker ready' },
  );
}

async function waitPhase(rest, runner, name, phase, timeout) {
  await runner.waitFor(
    async () => {
      const j = await rest.job(NS, name).catch(() => null);
      return j && j.phase === phase;
    },
    { timeout, interval: 3000, message: name + ' phase ' + phase },
  );
}

// Create a job from the console: pick the agent, pick the model the agent's
// worker reports, submit.
async function createJob(runner, p, rest, key, name, description) {
  const jobCreate = new JobCreatePage(runner, p);
  await jobCreate.open();
  await jobCreate.fill({ name, description, agentLabel: AGENT });
  let modelId = '';
  try {
    const m = await rest.agentWorkerModels(NS, AGENT);
    const list = Array.isArray(m) ? m : (m && m.models) || [];
    if (list.length > 0) modelId = String(list[0].id || '');
  } catch (e) {
    modelId = '';
  }
  if (modelId) await jobCreate.pickModel(modelId);
  await p.waitForFunction(
    (dp) => {
      const b = document.querySelector('#project');
      return b && (b.textContent || '').indexOf(dp) >= 0;
    },
    PROJ_DISPLAY,
    { timeout: 30000 },
  );
  const btn = p.getByRole('button', { name: /^Create$/ }).last();
  if (!(await btn.isEnabled().catch(() => false))) fail('job create for ' + name + ' is disabled');
  const nav = p
    .waitForURL(new RegExp('/jobs/' + NS + '/' + name + '$'), { timeout: 30000 })
    .then(() => true)
    .catch(() => false);
  await btn.click();
  if (!(await nav)) fail('job create did not navigate to ' + name);
  ctx[key] = true;
}

// A validation message of the form (field-level text on the console).
async function expectMessage(p, msg, label) {
  const t = p.getByText(msg).first();
  await t.waitFor({ state: 'visible', timeout: 20000 });
  includes(((await t.innerText().catch(() => '')) || ''), msg, label);
}

// Poll a GET until it answers 404 (deletions with finalizers are async).
async function waitGone(runner, path, what, timeout) {
  await runner.waitFor(
    async () => (await consoleRest.get(path)).status === 404,
    { timeout: timeout || 120000, interval: 3000, message: what + ' gone from the server API' },
  );
}

// The dd next to a dt in the template detail Configuration list.
function ddOf(p, dtText) {
  return p.locator('dt', { hasText: new RegExp('^' + dtText) }).first().locator('xpath=following-sibling::dd[1]');
}

// Pick the unit of a duration field (the console renders it as a Select whose
// label is "<field label> Unit").
async function chooseUnit(p, label, option) {
  const el = p.getByLabel(label).first();
  await el.waitFor({ state: 'visible', timeout: 20000 });
  const tag = (await el.evaluate((e) => e.tagName).catch(() => '')) || '';
  if (tag === 'SELECT') {
    await el.selectOption({ label: option });
    return;
  }
  await el.click();
  const opt = p.locator('[role=listbox] [role=option]', { hasText: option }).first();
  await opt.waitFor({ state: 'visible', timeout: 10000 });
  await opt.click();
}

// Console quality: no horizontal overflow and no browser-styled controls.
async function pageQuality(p, runner, paths) {
  for (const path of paths) {
    await runner.goto(path);
    const problems = await p.evaluate(() => {
      const out = [];
      const main = document.querySelector('main.main-scroll') || document.querySelector('main');
      if (main && main.scrollWidth > main.clientWidth + 1) out.push('horizontal overflow');
      const plain = [...document.querySelectorAll('input[type=checkbox], input[type=radio], select')]
        .filter((e) => !e.classList.contains('sr-only') && getComputedStyle(e).appearance !== 'none')
        .map((e) => e.id || e.outerHTML.slice(0, 60));
      if (plain.length > 0) out.push('browser-styled controls: ' + plain.join(', '));
      return out;
    });
    equal(problems.length, 0, path + ' renders without overflow or plain controls');
  }
}

test.describe('agent templates — console vs object vs server', () => {
  test.setTimeout(420000);
  test('a template with every setting the form offers', async ({ runner, rest, k8s, fixture }) => {
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow().concat([{ status: 404, re: /uitest-34-/ }]));
    const posts = [];
    try {
      await scopeNs(runner);
      await p.route('**/api/v1/namespaces/' + NS + '/agenttemplates', (route) => {
        const req = route.request();
        if (req.method() === 'POST') {
          const raw = req.postData();
          if (raw) {
            try {
              posts.push(JSON.parse(raw));
            } catch (e) {
              posts.push(raw);
            }
          }
        }
        return route.fallback();
      });

      // The J1 journey's agent is configured for the suite's mock LLM; copy
      // its engine configuration into the template so the agent made from it
      // runs deterministic jobs. A template without a configuration cannot
      // steer its agents at the provider level, so the config is always set.
      const base = k8s.agentCR(NS, fixture.agent.name);
      const cfg = base.spec && base.spec.config;
      const cfgObj = cfg && typeof cfg === 'object' && Object.keys(cfg).length > 0 ? cfg : { theme: 'system' };
      const cfgJson = JSON.stringify(cfgObj);

      const team = new TeamsPage(runner, p, NS);
      await team.openCreate();
      await team.fillName(TEAM);
      await team.fillDisplayName(TEAM_DISPLAY);
      await team.fillDescription('spec 34 team');
      await team.submit('Create');
      await runner.toastText(/created/);
      await team.openList();
      await team.waitForRow(TEAM);
      ctx.team = true;

      const proj = new ProjectsPage(runner, p, NS);
      await proj.openCreate();
      await proj.fillName(PROJ);
      await proj.fillDisplayName(PROJ_DISPLAY);
      await proj.fillDescription('spec 34 bare project');
      await proj.submit('Create');
      await runner.toastText(/created/);
      await proj.openList();
      await proj.waitForRow(PROJ);
      ctx.proj = true;

      applySecret();

      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.openCreate();
      await tpl.fillName(TPL);
      await tpl.chooseNamespace(NS);

      // scope defaults to every agent of the namespace
      const scopeBtn = p.locator('#template-scope').first();
      await scopeBtn.waitFor({ state: 'visible', timeout: 15000 });
      includes((await scopeBtn.innerText()) || '', 'All Agents of the Namespace', 'default scope');

      await tpl.chooseEngine('OpenCode');
      await tpl.setHosts(true, true);
      equal(await p.locator('#template-hosts-jobs').isChecked(), true, 'hosts jobs set');
      equal(await p.locator('#template-hosts-sessions').isChecked(), true, 'hosts sessions set');
      await tpl.expandAll();

      // the storage section and its update-delay field are part of the form
      for (const id of [
        'storage-sessions-size',
        'storage-sessions-class',
        'storage-sessions-deletion-policy',
        'storage-workspace-size',
        'storage-workspace-class',
        'storage-workspace-deletion-policy',
      ]) {
        await p.locator('#' + id).first().waitFor({ state: 'visible', timeout: 15000 });
      }
      includes((await p.locator('label[for="updatePolicy-maxWait"]').innerText()) || '', 'Update Delay', 'update delay label');

      // every setting the form offers (kubeadpImage is left unset — an
      // inherited image must stay pullable on the cluster; the podSpec YAML
      // editor, proxy and stall policy are not exercised here)
      await tpl.fill('maxConcurrentJobs', '2', 'Maximum Concurrent Jobs');
      await tpl.choose('worker-defaultEffort', 'High', 'Effort');
      await tpl.fill('worker-maxRuntime', '10', 'Maximum Runtime');
      await tpl.fill('sessions-preview-portStart', '19100', 'First Preview Port');
      await tpl.fill('sessions-preview-portEnd', '19119', 'Last Preview Port');
      await tpl.openSectionAdvanced('section-quota');
      await tpl.fill('quota-maxJobStarts', '8', 'Job Start Limit');
      await tpl.fill('quota-windowSeconds', '240', 'Time Window');
      await tpl.fill('compaction-thresholdTokens', '120000', 'Threshold');
      await tpl.choose('worker-hindsight-enabled', 'On', 'Memory');
      await tpl.fill('worker-hindsight-tag', 'tpl34', 'Tag');
      await addRow(p, '+ Add Credential', 'Add Credential', [
        { label: 'Name', value: 'tpl-cred' },
        { label: 'Secret', choose: SECRET },
        { label: 'Available As', choose: 'All keys as environment variables' },
      ]);
      await addRow(p, '+ Add Plugin', 'Add Plugin', [
        { label: 'Package', value: '@scope/tplpkg' },
        { label: 'Scope', choose: 'Jobs and sessions' },
      ]);
      const ta = p.locator('#agent-config-json');
      if (!(await ta.isVisible().catch(() => false))) {
        await tpl.choose('config-source', 'Inline', 'Configuration');
      }
      await ta.waitFor({ state: 'visible', timeout: 10000 });
      await ta.fill(cfgJson);
      await tpl.fill('workspaceDir', '/workspace-34-a', 'Workspace Directory');
      await tpl.fill('storage-sessions-size', '1Gi', 'Size');
      await tpl.fill('storage-workspace-size', '2Gi', 'Size');
      await tpl.choose('storage-workspace-deletion-policy', 'Retain volume', 'Deletion Policy');
      await addRow(p, '+ Add Port', 'Add Port', [
        { label: 'Name', value: 'metrics' },
        { label: 'Port', value: '9463' },
        { label: 'Protocol', choose: 'TCP' },
      ]);
      // pick the unit first (the default is rendered in hours), then the amount
      await chooseUnit(p, 'Update Delay Unit', 'minutes');
      await tpl.fill('updatePolicy-maxWait', '30', 'Update Delay');

      await tpl.submit('Create');
      await runner.toastText(/created/);
      await tpl.openList();
      await tpl.waitForRow(TPL);
      ctx.tpl = true;

      // the create request carries the typed values
      if (posts.length < 1) fail('no POST /agenttemplates request captured');
      const body = posts[posts.length - 1];
      if (typeof body !== 'object') fail('template create body is not a JSON object');
      const spec = body.spec ? body.spec : body;
      equal(String(spec.engine), 'opencode', 'create body engine');
      deepEqual(spec.hosts, ['jobs', 'sessions'], 'create body hosts');
      equal(spec.maxConcurrentJobs, 2, 'create body maxConcurrentJobs');
      equal(spec.workspaceDir, '/workspace-34-a', 'create body workspaceDir');
      match(String(spec.worker.maxRuntime), /^10m$/, 'create body maxRuntime');
      equal(spec.worker.defaultEffort, 'high', 'create body defaultEffort');
      equal(spec.worker.hindsight.enabled, true, 'create body hindsight enabled');
      equal(spec.worker.hindsight.tag, 'tpl34', 'create body hindsight tag');
      deepEqual(spec.sessions.preview, { portStart: 19100, portEnd: 19119 }, 'create body preview ports');
      equal(spec.quota.maxJobStarts, 8, 'create body quota starts');
      match(String(spec.quota.windowSeconds), /^240$/, 'create body quota window');
      equal(spec.compaction.thresholdTokens, 120000, 'create body compaction threshold');
      deepEqual(spec.credentials, [{ name: 'tpl-cred', secretRef: { name: SECRET } }], 'create body credential');
      equal(spec.plugins[0].name, '@scope/tplpkg', 'create body plugin');
      equal(spec.plugins[0].target, 'server', 'create body plugin scope');
      deepEqual(spec.config, cfgObj, 'create body config');
      equal(spec.persistence.sessions.size, '1Gi', 'create body sessions storage');
      equal(spec.persistence.sessions.deletionPolicy, 'Delete', 'create body sessions policy');
      equal(spec.persistence.workspace.size, '2Gi', 'create body workspace storage');
      equal(spec.persistence.workspace.deletionPolicy, 'Retain', 'create body workspace policy');
      deepEqual(spec.extraPorts, [{ name: 'metrics', port: 9463, protocol: 'TCP' }], 'create body extra port');
      match(String(spec.updatePolicy.maxWait), /^30m$/, 'create body update delay');

      // the server readback carries the same values
      const t = await consoleRest.template(NS, TPL);
      equal(t.status, 200, 'template readback status');
      const ts = t.data.spec ? t.data.spec : t.data;
      equal(t.data.agentCount, 0, 'template has no agents yet (server)');
      equal(String(t.data.engine), 'opencode', 'template engine (server)');
      deepEqual(t.data.hosts, ['jobs', 'sessions'], 'template hosts (server)');
      equal(t.data.workspaceDir, '/workspace-34-a', 'template workspaceDir (server)');
      equal(t.data.credentialsCount, 1, 'template credential count (server)');
      equal(t.data.pluginsCount, 1, 'template plugin count (server)');
      deepEqual(t.data.config, cfgObj, 'template config (server)');
      equal(ts.maxConcurrentJobs, 2, 'template maxConcurrentJobs (server)');
      match(String(ts.worker.maxRuntime), /^10m$/, 'template maxRuntime (server)');
      equal(ts.worker.defaultEffort, 'high', 'template defaultEffort (server)');
      equal(ts.worker.hindsight.tag, 'tpl34', 'template hindsight tag (server)');
      deepEqual(ts.sessions.preview, { portStart: 19100, portEnd: 19119 }, 'template preview ports (server)');
      equal(ts.quota.maxJobStarts, 8, 'template quota starts (server)');
      match(String(ts.quota.windowSeconds), /^240$/, 'template quota window (server)');
      deepEqual(ts.credentials, [{ name: 'tpl-cred', secretRef: { name: SECRET } }], 'template credential (server)');
      equal(ts.plugins[0].name, '@scope/tplpkg', 'template plugin (server)');
      deepEqual(ts.persistence.sessions, { size: '1Gi', deletionPolicy: 'Delete' }, 'template sessions storage (server)');
      deepEqual(ts.persistence.workspace, { size: '2Gi', deletionPolicy: 'Retain' }, 'template workspace storage (server)');
      deepEqual(ts.extraPorts, [{ name: 'metrics', port: 9463, protocol: 'TCP' }], 'template extra port (server)');
      match(String(ts.updatePolicy.maxWait), /^30m$/, 'template update delay (server)');

      // the list shows the template as available to every agent and unused
      const rowText = (await tpl.row(TPL).innerText().catch(() => '')) || '';
      includes(rowText, 'Every Agent', 'list Used By cell');
      includes(rowText, '0', 'list Agents cell');
    } finally {
      restore();
    }
  });

  test.setTimeout(300000);
  test('refused values never reach the server', async ({ runner }) => {
    const p = runner.page;
    const restore = patchAllows(runner, []);
    const posts = [];
    try {
      await scopeNs(runner);
      await p.route('**/api/v1/namespaces/' + NS + '/agenttemplates', (route) => {
        const req = route.request();
        if (req.method() === 'POST') {
          posts.push(req.postData() || '');
        }
        return route.fallback();
      });

      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.openCreate();
      const submit = async () => {
        await p.getByRole('button', { name: /^Create$/ }).last().click();
      };

      // an invalid name is refused live (the input lowercases; the underscore
      // survives and fails the DNS name rule)
      await tpl.fillName('Bad_Name');
      await expectMessage(p, 'Lowercase letters, digits and hyphens only.', 'name (live)');
      equal(posts.length, 0, 'no POST after the live name error');

      // an empty name is refused on submit
      await p.locator('#name').fill('');
      await submit();
      await expectMessage(p, 'Name is required.', 'name required');
      equal(posts.length, 0, 'no POST after the empty name');
      await tpl.fillName(TPL);

      // a team scope without a team
      await tpl.chooseScope('One Team');
      await submit();
      await expectMessage(p, 'Select the team the template is for.', 'scope team required');
      equal(posts.length, 0, 'no POST after the missing team');
      await tpl.chooseScope('All Agents of the Namespace');

      await tpl.expandAll();

      // a non-absolute workspace directory
      await tpl.fill('workspaceDir', 'relative/dir', 'Workspace Directory');
      await submit();
      await expectMessage(p, 'An absolute path is required.', 'workspaceDir');
      equal(posts.length, 0, 'no POST after the relative workspaceDir');
      await p.locator('#workspaceDir').fill('');

      // the quota pair: only one of the two values
      await tpl.openSectionAdvanced('section-quota');
      await tpl.fill('quota-maxJobStarts', '5', 'Job Start Limit');
      await submit();
      await expectMessage(p, 'Job Start Limit and Time Window must be set together.', 'quota pair');
      equal(posts.length, 0, 'no POST after the lone quota limit');
      await p.locator('#quota-maxJobStarts').fill('');

      // the preview port pair: only one of the two values
      await tpl.fill('sessions-preview-portStart', '19200', 'First Preview Port');
      await submit();
      await expectMessage(p, 'First and last port must be set together.', 'preview port pair');
      equal(posts.length, 0, 'no POST after the lone preview port');
      await p.locator('#sessions-preview-portStart').fill('');

      // the preview port pair out of order
      await tpl.fill('sessions-preview-portStart', '20000', 'First Preview Port');
      await tpl.fill('sessions-preview-portEnd', '19199', 'Last Preview Port');
      await submit();
      await expectMessage(p, 'The last port must not be lower than the first.', 'preview port order');
      equal(posts.length, 0, 'no POST after the inverted preview ports');
      await p.locator('#sessions-preview-portStart').fill('');
      await p.locator('#sessions-preview-portEnd').fill('');

      // broken engine configuration
      const cfg = p.locator('#agent-config-json');
      if (!(await cfg.isVisible().catch(() => false))) {
        await tpl.choose('config-source', 'Inline', 'Configuration');
      }
      await cfg.waitFor({ state: 'visible', timeout: 10000 });
      await cfg.fill('{bad');
      await submit();
      await expectMessage(p, 'Configuration must be valid JSON.', 'config JSON');
      equal(posts.length, 0, 'no POST after the broken config');
    } finally {
      restore();
    }
  });

  test.setTimeout(540000);
  test('an agent made from the template inherits its settings', async ({ runner, rest, k8s }) => {
    need('agent from template', ['tpl', 'proj', 'team']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);

      const ag = new AgentsPage(runner, p, NS);
      await ag.openCreate();
      await ag.fillName(AGENT);
      await ag.fillPurpose('uitest 34 agent from template');
      await ag.chooseProject(PROJ_DISPLAY);
      await ag.chooseTeam(TEAM);
      // the template is offered to agents it fits (engine, team, project)
      await ag.chooseTemplate(TPL);
      await ag.submit('Create');
      await runner.toastText(/created/);
      await ag.openList();
      await ag.waitForRow(AGENT);
      ctx.agent = true;

      // pod start + worker boot can take minutes
      await waitAgentReady(rest, runner, 480000);

      // object: the controller re-merged the template values into the agent
      const cr = k8s.agentCR(NS, AGENT);
      equal((cr.spec.templateRef && cr.spec.templateRef.name) || '', TPL, 'agent templateRef (object)');
      equal((cr.metadata.labels || {})['kubeadp.io/agent-template'] || '', TPL, 'template label (object)');
      equal(cr.spec.maxConcurrentJobs, 2, 'inherited maxConcurrentJobs (object)');
      equal(cr.spec.workspaceDir, '/workspace-34-a', 'inherited workspaceDir (object)');
      equal(cr.spec.worker.maxRuntime, '10m', 'inherited maxRuntime (object)');
      equal(cr.spec.worker.defaultEffort, 'high', 'inherited defaultEffort (object)');

      // server: the same values
      const a = await rest.agent(NS, AGENT);
      equal((a.templateRef && a.templateRef.name) || '', TPL, 'agent templateRef (server)');
      equal(a.maxConcurrentJobs, 2, 'inherited maxConcurrentJobs (server)');
      equal(String(a.engine), 'opencode', 'agent engine (server)');

      // the template detail lists the agent on its Agents tab
      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.openDetail(TPL);
      const tabBtn = p.locator('nav[aria-label="Tabs"] button', { hasText: /^Agents/ }).first();
      await tabBtn.waitFor({ state: 'visible', timeout: 20000 });
      await tabBtn.click();
      await p
        .locator('a[href="/agents/' + NS + '/' + AGENT + '"]')
        .first()
        .waitFor({ state: 'visible', timeout: 60000 });
      includes((await tabBtn.innerText()) || '', '1', 'Agents tab badge');

      // the overview configuration shows the template's values
      const ovBtn = p.locator('nav[aria-label="Tabs"] button', { hasText: /^Overview/ }).first();
      await ovBtn.click();
      equal(((await ddOf(p, 'Engine').innerText().catch(() => '')) || '').trim(), 'OpenCode', 'detail Engine');
      equal(((await ddOf(p, 'Available To').innerText().catch(() => '')) || '').trim(), 'Every Agent', 'detail Available To');
    } finally {
      restore();
    }
  });

  test.setTimeout(600000);
  test('the template changed while the agent runs: shown and applied', async ({ runner, rest, k8s }) => {
    need('template change', ['agent', 'tpl']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    const patches = [];
    try {
      await scopeNs(runner);
      await waitAgentReady(rest, runner, 240000);
      await p.route('**/api/v1/namespaces/' + NS + '/agenttemplates/' + TPL, (route) => {
        const req = route.request();
        if (req.method() === 'PATCH') {
          const raw = req.postData();
          if (raw) {
            try {
              patches.push(JSON.parse(raw));
            } catch (e) {
              patches.push(raw);
            }
          }
        }
        return route.fallback();
      });

      // a long-running job keeps the agent busy while the change propagates
      await createJob(runner, p, rest, 'a', JOB_A, SLOW + ' Probe A: runs across a template change.');
      await waitPhase(rest, runner, JOB_A, 'Running', 240000);

      // change exactly one template setting from the console
      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.openEdit(TPL);
      await tpl.expandAll();
      await tpl.fill('workspaceDir', '/workspace-34-b', 'Workspace Directory');
      await tpl.submit('Save Changes');
      await runner.toastText(/updated/);

      // the edit sends only the changed key
      if (patches.length < 1) fail('no PATCH /agenttemplates/' + TPL + ' request captured');
      const b = patches[patches.length - 1];
      if (typeof b !== 'object' || b.spec === undefined) fail('template edit body has no spec');
      equal(typeof b.generation, 'number', 'edit body generation');
      deepEqual(Object.keys(b.spec).sort(), ['workspaceDir'], 'edit body sends only the changed key');
      equal(b.spec.workspaceDir, '/workspace-34-b', 'edit body workspaceDir');

      // shown: the template detail carries the new value
      await tpl.openDetail(TPL);
      equal(((await ddOf(p, 'Workspace Directory').innerText().catch(() => '')) || '').trim(), '/workspace-34-b', 'detail Workspace Directory after edit');

      // applied to the object: the agent spec is re-merged
      await runner.waitFor(
        async () => (k8s.agentCR(NS, AGENT).spec || {}).workspaceDir === '/workspace-34-b',
        { timeout: 120000, message: 'agent spec re-merged from the template (object)' },
      );

      // the pod-template change is held while the job runs: UpdatePending
      await runner.waitFor(
        async () => {
          const cr = k8s.agentCR(NS, AGENT);
          const c = (cr.status.conditions || []).find((x) => x.type === 'UpdatePending');
          return c && c.status === 'True';
        },
        { timeout: 180000, message: 'UpdatePending True (object)' },
      );
      const a = await rest.agent(NS, AGENT);
      const ra = (a.conditions || []).find((x) => x.type === 'UpdatePending');
      if (!ra || ra.status !== 'True') fail('server: UpdatePending is not True');
      const detail = new AgentDetailPage(runner, p, NS, AGENT);
      await detail.open('overview');
      const banner = p.locator('[data-testid="agent-update-pending"]');
      await banner.waitFor({ state: 'visible', timeout: 60000 });

      // applied: once the job finishes, the update proceeds and clears
      await waitPhase(rest, runner, JOB_A, 'Completed', 300000);
      await runner.waitFor(
        async () => {
          const cr = k8s.agentCR(NS, AGENT);
          const c = (cr.status.conditions || []).find((x) => x.type === 'UpdatePending');
          return !c || c.status !== 'True';
        },
        { timeout: 120000, message: 'UpdatePending cleared (object)' },
      );
      await runner.waitFor(
        async () => !(await banner.isVisible().catch(() => false)),
        { timeout: 60000, message: 'update banner gone' },
      );
      await waitAgentReady(rest, runner, 300000);
      const a2 = await rest.agent(NS, AGENT);
      equal(String(a2.workspaceDir || ''), '/workspace-34-b', 'agent workspaceDir after the template change (server)');
    } finally {
      restore();
    }
  });

  test.setTimeout(420000);
  test('deletion is refused while an agent still uses the template', async ({ runner, rest }) => {
    need('in-use deletion', ['agent', 'tpl']);
    const p = runner.page;
    const restore = patchAllows(
      runner,
      [{ status: 409, re: /agenttemplates\/uitest-34-tpl$/ }, { status: 404, re: /uitest-34-/ }].concat(workerAllow()),
    );
    try {
      await scopeNs(runner);
      // let the running job finish so the flow below only deals with the template
      await waitPhase(rest, runner, JOB_A, 'Completed', 300000);

      // The product has no refusal here: the server's Delete handler performs
      // a plain k8s delete with no check of the agents that still reference
      // the template (internal/server/handlers/agenttemplate_handler.go,
      // Delete, lines 225-246; no validating webhook, no finalizer).
      // Deleting an in-use template strands those agents. This case asserts
      // the behaviour the template should have — a 409 refusal, as the
      // in-use project delete has — and fails until it exists.
      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.deleteTemplate(TPL);
      await runner.toastText(/Failed to delete template/);
      const t = await consoleRest.template(NS, TPL);
      equal(t.status, 200, 'in-use template still exists (server)');
      if (typeof t.data.agentCount !== 'number' || t.data.agentCount < 1) {
        fail('in-use template must still reference at least one agent, got ' + JSON.stringify(t.data.agentCount));
      }
      await tpl.openList();
      await tpl.waitForRow(TPL);

      // once the agent is gone, the deletion succeeds
      const ag = new AgentsPage(runner, p, NS);
      await ag.openDetail(AGENT);
      await ag.deleteAgent(AGENT);
      await waitGone(runner, '/namespaces/' + NS + '/agents/' + AGENT, 'agent');
      ctx.agent = false;
      await runner.waitFor(
        async () => {
          const r = await consoleRest.template(NS, TPL);
          return r.status < 400 && r.data && r.data.agentCount === 0;
        },
        { timeout: 60000, message: 'template no longer referenced' },
      );
      await tpl.deleteTemplate(TPL);
      await runner.toastText(/deleted/);
      await waitGone(runner, '/namespaces/' + NS + '/agenttemplates/' + TPL, 'template');
      ctx.tpl = false;
    } finally {
      restore();
    }
  });

  test.setTimeout(300000);
  test('the template form has the shared form structure', async ({ runner }) => {
    const p = runner.page;
    try {
      await scopeNs(runner);
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agenttemplate'); } catch (e) {}
      });
      await runner.goto('/templates/create');
      await p.locator('form').first().waitFor({ state: 'visible', timeout: 15000 });

      // Top-level section titles only: 'Advanced' is the reserved name of a
      // subsection and must not name a section of its own.
      const titles = await p.evaluate(() =>
        [...document.querySelectorAll('form [data-section-title]')]
          .map((el) => {
            const sec = el.closest('section');
            return [el.textContent.trim(), sec ? sec.getAttribute('data-collapsible-level') : ''];
          })
          .filter(([, level]) => level === 'section')
          .map(([title]) => title)
      );
      notIncludes(titles, 'Advanced', 'no top-level section titled Advanced');
      const kinds = await p.locator('form section[data-collapsible-level="section"]').evaluateAll((all) =>
        all.map((s) => (s.querySelector(':scope > button[aria-expanded]') ? 'optional' : 'main'))
      );
      if (kinds.length < 2) fail('expected multiple form sections on the template form');
      equal(kinds[0], 'main', 'the first section stands open');
      const firstOptional = kinds.indexOf('optional');
      if (firstOptional >= 0) {
        equal(kinds.slice(firstOptional).includes('main'), false, 'main sections come before the optional ones');
      }

      // an optional section starts closed, opens by keyboard, and counts its values
      const sec = p.locator('section#section-image > button[aria-expanded]').first();
      if (await sec.count()) {
        equal(await sec.getAttribute('aria-expanded'), 'false', 'optional section closed at first');
        await sec.focus();
        await p.keyboard.press('Enter');
        equal(await sec.getAttribute('aria-expanded'), 'true', 'optional section opens by keyboard');
        const countOf = async () => Number((/(\d+)\s+Set/.exec((await sec.innerText()) || '') || [0, '0'])[1]);
        const before = await countOf();
        await p.locator('#workspaceDir').fill('/work-34-struct');
        equal(await countOf(), before + 1, 'the section counts the new value');
      }

    } finally {
      await runner.goto('/templates');
    }
  });

  test.setTimeout(300000);
  test('deleting a template asks first and names the template', async ({ runner }) => {
    need('in-use deletion dialog', ['tpl']);
    const p = runner.page;
    const deletes = [];
    try {
      await scopeNs(runner);
      await p.route('**/api/v1/namespaces/' + NS + '/agenttemplates/' + TPL, (route) => {
        const req = route.request();
        if (req.method() === 'DELETE') deletes.push(1);
        return route.fallback();
      });
      const tpl = new TemplatesPage(runner, p, NS);
      await tpl.openDetail(TPL);
      const del = p.getByRole('button', { name: /^Delete$/ }).first();
      await del.waitFor({ state: 'visible', timeout: 15000 });
      await del.click();
      const dlg = p.locator('[role="alertdialog"]').first();
      await dlg.waitFor({ state: 'visible', timeout: 10000 });
      const text = (await dlg.innerText()) || '';
      includes(text, TPL, 'dialog names the template');
      includes(text, NS, 'dialog names the namespace');
      await dlg.getByRole('button', { name: /^Cancel$/ }).click();
      await dlg.waitFor({ state: 'hidden', timeout: 10000 });
      equal(deletes.length, 0, 'no delete request after cancelling');
    } finally {
      await p.unroute('**/api/v1/namespaces/' + NS + '/agenttemplates/' + TPL).catch(() => {});
    }
  });

  test.setTimeout(300000);
  test('template pages render without overflow or browser-styled controls', async ({ runner }) => {
    need('template pages', ['tpl']);
    const p = runner.page;
    try {
      await scopeNs(runner);
      await pageQuality(p, runner, [
        '/templates',
        '/templates/create',
        '/templates/' + NS + '/' + TPL,
        '/templates/' + NS + '/' + TPL + '/edit',
      ]);
    } finally {
      await runner.goto('/templates');
    }
  });

  test.setTimeout(420000);
  test('teardown: jobs, agent, template, project and team are gone', async ({ runner, rest }) => {
    const p = runner.page;
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-34-/ }].concat(workerAllow()));
    try {
      await scopeNs(runner);

      if (ctx.a) {
        await rest.stopJob(NS, JOB_A).catch(() => {});
        await rest.deleteJob(NS, JOB_A).catch(() => {});
      }
      if (ctx.agent) {
        const ag = new AgentsPage(runner, p, NS);
        await ag.openDetail(AGENT);
        await ag.deleteAgent(AGENT);
        await waitGone(runner, '/namespaces/' + NS + '/agents/' + AGENT, 'agent');
      }
      if (ctx.tpl) {
        const tpl = new TemplatesPage(runner, p, NS);
        await tpl.deleteTemplate(TPL);
        await waitGone(runner, '/namespaces/' + NS + '/agenttemplates/' + TPL, 'template');
      }
      if (ctx.proj) {
        const proj = new ProjectsPage(runner, p, NS);
        await proj.deleteProject(PROJ);
        await waitGone(runner, '/namespaces/' + NS + '/projects/' + PROJ, 'project');
      }
      if (ctx.team) {
        const team = new TeamsPage(runner, p, NS);
        await team.deleteTeam(TEAM);
        await waitGone(runner, '/namespaces/' + NS + '/teams/' + TEAM, 'team');
      }
      if (ctx.secret) deleteSecret();
    } finally {
      restore();
    }
  });
});
