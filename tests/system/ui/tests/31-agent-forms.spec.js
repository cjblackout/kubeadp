'use strict';

// replaces: ui-b/26-storage-and-forms
//
// The agent create form, section by section. Two journeys:
//
//  1. Refused values. Every invalid combination the form can express (bad
//     name, missing name/project/team/hosts, relative workspace directory,
//     quota start-limit without window, preview first-port without last,
//     inverted preview port pair, broken config JSON) must show its
//     validation message and must NOT send a create request. A POST spy on
//     the agents endpoint must stay at zero for the whole journey. The old
//     ui-b/26 checks (empty projects-picker text, storage field ids, the
//     'Update Delay' label) run here too.
//
//  2. A valid agent with every section filled. The POST body the console
//     submits is compared field by field against the literals the test typed
//     in, and the created agent is then re-read through the server API
//     (independent of both the form and the captured request) for the same
//     values.
//
// The suite creates its own project, team and agent (prefix 'uitest-31-')
// and deletes everything again at the end.

const { execFileSync } = require('child_process');
const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes, notIncludes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { AgentsPage } = require('../pages/agents.page');
const { ProjectsPage } = require('../pages/projects.page');
const { TeamsPage } = require('../pages/teams.page');

const NS = env.ns;
const PROJ = 'uitest-31-proj';
const TEAM = 'uitest-31-team';
const AGENT = 'uitest-31-agent';
const SECRET = 'uitest-31-secret';
const PROJ_DISPLAY = 'Uitest 31 Project';

const ctx = { proj: false, team: false, agent: false, secret: false };

// The credential draft's Secret field is a picker over the namespace's
// secrets, so the suite keeps one secret of its own (kubectl — the console
// has no API for secrets).
function applySecret() {
  // In self-proof there is no cluster to put the secret into; the stub
  // console offers the name as a picker option instead, so the create body
  // is what the self-proof comparison fails on.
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
    '  token: dWl0ZXN0LTMx\n';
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

// The validation message of a failed submit. The console renders each
// rejected value as a message next to its field (and the stub into a
// role=alert), so the test requires the exact text to be visible on the page
// and records it with the assert library.
async function expectMessage(p, msg, label) {
  const loc = p.getByText(msg).first();
  await loc.waitFor({
    state: 'visible',
    timeout: 8000,
    message: 'validation message: ' + msg,
  });
  const n = await p.getByText(msg).count();
  if (n < 1) fail(label + ': "' + msg + '" is not shown');
  includes((await loc.innerText().catch(() => '')) || '', msg, label);
}

test.describe('agent form — refused values and a fully filled create', () => {
  test('every refused value shows its message and sends no create request', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const projPage = new ProjectsPage(runner, p, NS);
    const teamPage = new TeamsPage(runner, p, NS);
    const agentPage = new AgentsPage(runner, p, NS);

    // The create request must never happen while the form is invalid.
    let posts = 0;
    await p.route(
      (u) => u.pathname === '/api/v1/namespaces/' + NS + '/agents',
      async (route) => {
        if (route.request().method() === 'POST') posts += 1;
        await route.continue();
      },
    );

    // Own project and team for the form pickers.
    await projPage.openCreate();
    await projPage.fillName(PROJ);
    await projPage.fillDisplayName(PROJ_DISPLAY);
    await projPage.chooseNamespace(NS);
    await projPage.submit('Create');
    await runner.toastText(new RegExp('Project "' + PROJ + '" created'), { timeout: 15000 });
    ctx.proj = true;

    await teamPage.openCreate();
    await teamPage.fillName(TEAM);
    await teamPage.chooseNamespace(NS);
    await teamPage.submit('Create');
    await runner.toastText(new RegExp('Team "' + TEAM + '" created'), { timeout: 15000 });
    ctx.team = true;

    await agentPage.openCreate();
    const pEl = p.locator('#agent-projects').first();

    // ui-b/26: the empty projects picker says to select a project, and never
    // claims all projects are selected.
    const ptext = (await pEl.innerText().catch(() => '')) || '';
    includes(ptext, 'Select project', 'projects picker empty text');
    notIncludes(ptext, 'All', 'projects picker empty text without "All"');

    await agentPage.fillName(AGENT);
    await agentPage.chooseProject(PROJ_DISPLAY);
    await agentPage.chooseTeam(TEAM);
    await agentPage.expandAll();

    // ui-b/26: the storage fields of both volumes are present on the create
    // form, and the update-policy duration is labelled 'Update Delay'.
    for (const id of [
      'storage-sessions-size',
      'storage-sessions-deletion-policy',
      'storage-sessions-class',
      'storage-workspace-size',
      'storage-workspace-deletion-policy',
      'storage-workspace-class',
    ]) {
      const loc = p.locator('#' + id).first();
      if (!(await loc.isVisible().catch(() => false))) fail('storage field #' + id + ' not visible on the agent create form');
    }
    const updLabel = (await p.locator('label[for="updatePolicy-maxWait"]').first().innerText().catch(() => '')) || '';
    includes(updLabel, 'Update Delay', 'update policy label');

    // (a) name that violates the DNS rule — live validation.
    await agentPage.fillName('Bad_Name');
    await p.getByText('Lowercase letters, digits and hyphens only.').first().waitFor({
      state: 'visible',
      timeout: 8000,
      message: 'live name error',
    });
    equal(posts, 0, 'no POST after invalid name');

    // (b) empty name on submit.
    await agentPage.fill('agent-name', '', 'Name');
    await agentPage.submit('Create');
    await expectMessage(p, 'Name is required.', 'empty name');
    equal(posts, 0, 'no POST after empty name');
    await agentPage.fillName(AGENT);

    // (c) relative workspace directory.
    await agentPage.fill('workspaceDir', 'relative/dir', 'Workspace Directory');
    await agentPage.submit('Create');
    await expectMessage(p, 'An absolute path is required.', 'relative workspaceDir');
    equal(posts, 0, 'no POST after relative workspaceDir');
    await agentPage.fill('workspaceDir', '', 'Workspace Directory');

    // (d) quota start-rate pair: start limit without time window.
    await agentPage.openSectionAdvanced('section-quota');
    await agentPage.fill('quota-maxJobStarts', '12', 'Job Start Limit');
    await agentPage.submit('Create');
    await expectMessage(p, 'Job Start Limit and Time Window must be set together.', 'quota half pair');
    equal(posts, 0, 'no POST after quota half pair');
    await agentPage.fill('quota-maxJobStarts', '', 'Job Start Limit');

    // (e) preview ports: first without last.
    await agentPage.fill('sessions-preview-portStart', '18100', 'First Preview Port');
    await agentPage.submit('Create');
    await expectMessage(p, 'First and last port must be set together.', 'preview half pair');
    equal(posts, 0, 'no POST after preview half pair');

    // (f) preview ports: inverted pair.
    await agentPage.fill('sessions-preview-portEnd', '18119', 'Last Preview Port');
    await agentPage.fill('sessions-preview-portStart', '20000', 'First Preview Port');
    await agentPage.submit('Create');
    await expectMessage(p, 'The last port must not be lower than the first.', 'inverted preview pair');
    equal(posts, 0, 'no POST after inverted preview pair');
    await agentPage.fill('sessions-preview-portStart', '', 'First Preview Port');
    await agentPage.fill('sessions-preview-portEnd', '', 'Last Preview Port');

    // (g) engine configuration that is not a JSON object.
    await agentPage.fill('agent-config-json', '{bad', 'Configuration');
    await agentPage.submit('Create');
    await expectMessage(p, 'Configuration must be valid JSON.', 'broken config JSON');
    equal(posts, 0, 'no POST after broken config JSON');
    await agentPage.fill('agent-config-json', '', 'Configuration');

    // (h) no host at all: the form refuses to submit.
    await agentPage.check('agent-hosts-jobs', false, 'Jobs');
    await agentPage.check('agent-hosts-sessions', false, 'Sessions');
    await p.getByText('Choose jobs, sessions or both.').first().waitFor({
      state: 'visible',
      timeout: 8000,
      message: 'hosts error',
    });
    if (!(await agentPage.submitDisabled())) fail('submit must be disabled with no hosts');
    equal(posts, 0, 'no POST with no hosts');
    await agentPage.check('agent-hosts-jobs', true, 'Jobs');
    await agentPage.check('agent-hosts-sessions', true, 'Sessions');

    // (i) no project selected.
    await agentPage.clearProjects();
    await agentPage.submit('Create');
    await expectMessage(p, 'At least one project is required.', 'no project');
    equal(posts, 0, 'no POST with no project');
    await agentPage.chooseProject(PROJ_DISPLAY);

    // (j) no team selected — only reachable when the console did not
    // auto-select one (a namespace with several teams does not auto-select).
    if (await agentPage.teamUnselected()) {
      await agentPage.submit('Create');
      await expectMessage(p, 'Team is required.', 'no team');
      equal(posts, 0, 'no POST with no team');
      await agentPage.chooseTeam(TEAM);
    }

    equal(posts, 0, 'no create request at all while the form was invalid');
  });

  test('every section filled with valid values creates one agent that matches the sent request', async ({ rest, runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    need('valid create', ['proj', 'team']);
    const agentPage = new AgentsPage(runner, p, NS);

    applySecret();

    // Capture the create request body the console sends.
    const posts = [];
    await p.route(
      (u) => u.pathname === '/api/v1/namespaces/' + NS + '/agents',
      async (route) => {
        const req = route.request();
        if (req.method() === 'POST') posts.push(req.postDataJSON() || {});
        await route.continue();
      },
    );

    await agentPage.openCreate();
    await agentPage.fillName(AGENT);
    await agentPage.fillPurpose('spec 31 purpose');
    await agentPage.chooseProject(PROJ_DISPLAY);
    await agentPage.chooseTeam(TEAM);
    await agentPage.expandAll();
    await agentPage.openSectionAdvanced('section-quota');

    // Jobs section.
    await agentPage.fill('maxConcurrentJobs', '4', 'Maximum Concurrent Jobs');
    await agentPage.choose('worker-defaultEffort', 'High', 'Effort');
    await agentPage.fill('worker-maxRuntime', '10', 'Maximum Runtime');

    // Sessions section.
    await agentPage.fill('sessions-preview-portStart', '18100', 'First Preview Port');
    await agentPage.fill('sessions-preview-portEnd', '18119', 'Last Preview Port');

    // Quota section (advanced).
    await agentPage.fill('quota-maxJobStarts', '12', 'Job Start Limit');
    await agentPage.fill('quota-windowSeconds', '300', 'Time Window');

    // Compaction.
    await agentPage.fill('compaction-thresholdTokens', '150000', 'Threshold');

    // Memory.
    await agentPage.choose('worker-hindsight-enabled', 'On', 'Memory');
    await agentPage.fill('worker-hindsight-tag', 'spec31', 'Tag');

    // Suspension and Standby.
    await agentPage.fill('standby-idleTimeout', '15', 'Idle Timeout');

    // Credentials: the Secret field is a picker over the namespace's secrets.
    const { addRow } = require('../pages/console-form');
    await addRow(p, '+ Add Credential', 'Add Credential', [
      { label: 'Name', value: 'api-key' },
      { label: 'Secret', choose: SECRET },
      { label: 'Available As', choose: 'All keys as environment variables' },
    ]);

    // Plugins.
    await addRow(p, '+ Add Plugin', 'Add Plugin', [
      { label: 'Package', value: '@scope/pkg' },
      { label: 'Scope', choose: 'Jobs and sessions' },
    ]);

    // Engine configuration (inline JSON).
    await agentPage.fill('agent-config-json', '{"theme": "system"}', 'Configuration');

    // Image and workspace.
    await agentPage.fill('kubeadpImage', 'ghcr.io/example/kubeadp-agent:spec31', 'Image');
    await agentPage.fill('workspaceDir', '/workspace-31', 'Workspace Directory');

    // Storage.
    await agentPage.fill('storage-sessions-size', '2Gi', 'Size');
    await agentPage.fill('storage-workspace-size', '20Gi', 'Size');
    await agentPage.choose('storage-workspace-deletion-policy', 'Retain volume', 'Deletion Policy');

    // Network: extra port.
    await addRow(p, '+ Add Port', 'Add Port', [
      { label: 'Name', value: 'metrics' },
      { label: 'Port', value: '9464' },
      { label: 'Protocol', choose: 'TCP' },
    ]);

    await agentPage.submit('Create');
    await runner.toastText(new RegExp('Agent "' + AGENT + '" created'), { timeout: 20000 });
    ctx.agent = true;

    // ---- The captured POST body vs the typed literals ----
    if (posts.length !== 1) fail('expected exactly one create POST, saw ' + posts.length);
    const body = posts[0];
    const spec = body.spec || body;
    equal(spec.profile, 'spec 31 purpose', 'body profile');
    equal(spec.maxConcurrentJobs, 4, 'body maxConcurrentJobs');
    equal(spec.workspaceDir, '/workspace-31', 'body workspaceDir');
    equal(spec.kubeadpImage, 'ghcr.io/example/kubeadp-agent:spec31', 'body kubeadpImage');
    match(String(spec.worker && spec.worker.maxRuntime), /^10m$/, 'body worker.maxRuntime');
    equal(spec.worker && spec.worker.defaultEffort, 'high', 'body worker.defaultEffort');
    equal(spec.worker && spec.worker.hindsight && spec.worker.hindsight.enabled, true, 'body hindsight enabled');
    equal(spec.worker && spec.worker.hindsight && spec.worker.hindsight.tag, 'spec31', 'body hindsight tag');
    deepEqual(spec.sessions && spec.sessions.preview, { portStart: 18100, portEnd: 18119 }, 'body sessions.preview');
    equal(spec.quota && spec.quota.maxJobStarts, 12, 'body quota.maxJobStarts');
    match(String(spec.quota && spec.quota.windowSeconds), /^300/, 'body quota.windowSeconds');
    equal(spec.compaction && spec.compaction.thresholdTokens, 150000, 'body compaction.thresholdTokens');
    match(String(spec.standby && spec.standby.idleTimeout), /^15m$/, 'body standby.idleTimeout');
    deepEqual(spec.credentials, [{ name: 'api-key', secretRef: { name: SECRET } }], 'body credentials');
    if (!spec.plugins || spec.plugins.length !== 1) fail('body plugins: expected one row');
    equal(spec.plugins[0].name, '@scope/pkg', 'body plugins[0].name');
    equal(spec.plugins[0].target, 'server', 'body plugins[0].target');
    deepEqual(spec.config, { theme: 'system' }, 'body config');
    deepEqual(spec.persistence && spec.persistence.sessions, { size: '2Gi', deletionPolicy: 'Delete' }, 'body persistence.sessions');
    deepEqual(spec.persistence && spec.persistence.workspace, { size: '20Gi', deletionPolicy: 'Retain' }, 'body persistence.workspace');
    deepEqual(spec.extraPorts, [{ name: 'metrics', port: 9464, protocol: 'TCP' }], 'body extraPorts');
    const projNames = (spec.projects || []).map((x) => (typeof x === 'string' ? x : x.name));
    deepEqual(projNames, [PROJ], 'body projects');
    equal(spec.teamRef && spec.teamRef.name, TEAM, 'body teamRef');

    // ---- The created agent re-read through the server API ----
    const ag = await rest.agent(NS, AGENT);
    const s = ag.spec || {};
    equal(s.profile, 'spec 31 purpose', 'agent profile (REST)');
    equal(s.maxConcurrentJobs, 4, 'agent maxConcurrentJobs (REST)');
    equal(s.workspaceDir, '/workspace-31', 'agent workspaceDir (REST)');
    equal(s.kubeadpImage, 'ghcr.io/example/kubeadp-agent:spec31', 'agent kubeadpImage (REST)');
    equal(s.worker && s.worker.maxRuntime, '10m', 'agent worker.maxRuntime (REST)');
    equal(s.worker && s.worker.defaultEffort, 'high', 'agent worker.defaultEffort (REST)');
    equal(s.worker && s.worker.hindsight && s.worker.hindsight.tag, 'spec31', 'agent hindsight tag (REST)');
    deepEqual(s.sessions && s.sessions.preview, { portStart: 18100, portEnd: 18119 }, 'agent sessions.preview (REST)');
    equal(s.quota && s.quota.maxJobStarts, 12, 'agent quota.maxJobStarts (REST)');
    equal(s.compaction && s.compaction.thresholdTokens, 150000, 'agent compaction (REST)');
    equal(s.standby && s.standby.idleTimeout, '15m', 'agent standby.idleTimeout (REST)');
    deepEqual(s.credentials, [{ name: 'api-key', secretRef: { name: SECRET } }], 'agent credentials (REST)');
    deepEqual(s.config, { theme: 'system' }, 'agent config (REST)');
    deepEqual(s.persistence && s.persistence.workspace, { size: '20Gi', deletionPolicy: 'Retain' }, 'agent persistence.workspace (REST)');
    deepEqual(s.extraPorts, [{ name: 'metrics', port: 9464, protocol: 'TCP' }], 'agent extraPorts (REST)');
    equal(s.teamRef && s.teamRef.name, TEAM, 'agent teamRef (REST)');
    const agProj = (s.projects || []).map((x) => (typeof x === 'string' ? x : x.name));
    deepEqual(agProj, [PROJ], 'agent projects (REST)');
  });

  test('the form structure: main sections first, optionals closed and counted', async ({ runner }) => {
    const p = runner.page;
    try {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents/create');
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
      if (kinds.length < 2) fail('expected multiple form sections on the agent form');
      equal(kinds[0], 'main', 'the first section stands open');
      const firstOptional = kinds.indexOf('optional');
      if (firstOptional >= 0) {
        equal(kinds.slice(firstOptional).includes('main'), false, 'main sections come before the optional ones');
      }

      // an optional section starts closed, opens by keyboard, and counts its values
      const sec = p.locator('section#section-image > button[aria-expanded]').first();
      equal(await sec.count(), 1, 'the image and workspace section exists');
      equal(await sec.getAttribute('aria-expanded'), 'false', 'optional section closed at first');
      await sec.focus();
      await p.keyboard.press('Enter');
      equal(await sec.getAttribute('aria-expanded'), 'true', 'optional section opens by keyboard');
      const countOf = async () => Number((/(\d+)\s+Set/.exec((await sec.innerText()) || '') || [0, '0'])[1]);
      const before = await countOf();
      await p.locator('#workspaceDir').fill('/work-31-struct');
      equal(await countOf(), before + 1, 'the section counts the new value');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('collapsible sections: default state, collapse all and remembered state', async ({ runner }) => {
    const p = runner.page;
    try {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents/create');
      const toggles = p.locator('form section > button[aria-expanded]');
      if ((await toggles.count()) < 1) fail('expected collapsible sections on the agent form');
      equal(await toggles.first().getAttribute('aria-expanded'), 'false', 'optional sections collapsed by default');

      // expanding everything flips the control to Collapse All and remembers the state
      const expandAll = p.getByRole('button', { name: /^Expand All$/ }).first();
      if (await expandAll.isVisible().catch(() => false)) await expandAll.click();
      equal(await toggles.first().getAttribute('aria-expanded'), 'true', 'all sections expanded after Expand All');
      const collapseAll = p.getByRole('button', { name: /^Collapse All$/ }).first();
      if (!(await collapseAll.isVisible().catch(() => false))) {
        fail('expected the Collapse All control once all sections are open');
      }
      const saved = await p.evaluate(() => {
        try {
          const raw = localStorage.getItem('kubeadp:form-sections:agent');
          return raw ? JSON.parse(raw) : null;
        } catch (e) { return null; }
      });
      if (!saved || typeof saved !== 'object') fail('expected the section state to be remembered in localStorage');
      const closed = Object.values(saved).filter((v) => v === false).length;
      equal(closed, 0, 'every section is stored open after Expand All');
    } finally {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents');
    }
  });

  test('create and edit show the same first section', async ({ runner }) => {
    need('create/edit parity', ['agent']);
    const p = runner.page;
    try {
      await runner.goto('/agents/create');
      await p.locator('form').first().waitFor({ state: 'visible', timeout: 15000 });
      const createTitles = await p.locator('form section [data-section-title]').allInnerTexts();
      if (createTitles.length === 0) fail('no section titles on the create form');
      await runner.goto('/agents/' + NS + '/' + AGENT + '/edit');
      await p.getByRole('heading', { name: /Edit/ }).first().waitFor({ state: 'visible', timeout: 15000 });
      const editTitles = await p.locator('form section [data-section-title]').allInnerTexts();
      if (editTitles.length === 0) fail('no section titles on the edit form');
      equal(editTitles[0], createTitles[0], 'the first section title matches between create and edit');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('an error opens the section that holds it and closing needs the fix', async ({ runner }) => {
    const p = runner.page;
    try {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents/create');
      const sec = p.locator('section#section-image > button[aria-expanded]').first();
      await sec.waitFor({ state: 'visible', timeout: 15000 });
      equal(await sec.getAttribute('aria-expanded'), 'false', 'the section starts closed');
      await sec.click();
      await p.locator('#workspaceDir').fill('relative/path');
      await p.locator('section#section-image').getByText('An absolute path is required.')
        .first().waitFor({ state: 'visible', timeout: 15000 });
      // with the error present the section cannot stay closed
      await sec.click();
      await p.waitForFunction(() => {
        const b = document.querySelector('section#section-image > button[aria-expanded]');
        return b && b.getAttribute('aria-expanded') === 'true';
      }, undefined, { timeout: 5000 });
      equal(await sec.getAttribute('aria-expanded'), 'true', 'the error keeps the section open');
      // fixing the value lets the section close again
      await p.locator('#workspaceDir').fill('/work-31-fixed');
      await p.waitForFunction(() => {
        const s = document.querySelector('section#section-image');
        return s && !s.textContent.includes('An absolute path is required.');
      }, undefined, { timeout: 5000 });
      await sec.click();
      equal(await sec.getAttribute('aria-expanded'), 'false', 'without the error the section closes');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('the pickers are consistent and the choice lands in the trigger', async ({ runner }) => {
    const p = runner.page;
    try {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents/create');
      await p.locator('form').first().waitFor({ state: 'visible', timeout: 15000 });
      const expandAll = p.getByRole('button', { name: /^Expand All$/ }).first();
      if (await expandAll.isVisible().catch(() => false)) await expandAll.click();

      // every picker on the form has the same height
      const heights = await p.evaluate(() => {
        const els = [...document.querySelectorAll('form select, form [role="combobox"], form button[aria-haspopup="listbox"]')];
        return els.map((e) => Math.round(e.getBoundingClientRect().height)).filter((x) => x > 0);
      });
      if (heights.length > 1) {
        const first = heights[0];
        equal(heights.every((x) => Math.abs(x - first) <= 4), true, 'picker heights consistent');
      }

      // choosing the last option of a picker shows it in the trigger
      const trigger = p.locator('form button[aria-haspopup="listbox"]').first();
      if (!(await trigger.count())) fail('expected a picker on the agent form');
      await trigger.click();
      const listbox = p.locator('[role="listbox"]').first();
      await listbox.waitFor({ state: 'visible', timeout: 5000 });
      const options = listbox.locator('[role="option"]:not([disabled])');
      const count = await options.count();
      if (count === 0) fail('the picker offers no options');
      const lastLabel = (await options.nth(count - 1).innerText()).trim();
      await options.nth(count - 1).click();
      await listbox.waitFor({ state: 'hidden', timeout: 5000 });
      includes((await trigger.innerText()) || '', lastLabel, 'the chosen option is shown in the trigger');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('the form nav follows the scroll position', async ({ runner }) => {
    const p = runner.page;
    try {
      await p.evaluate(() => {
        try { localStorage.removeItem('kubeadp:form-sections:agent'); } catch (e) {}
      });
      await runner.goto('/agents/create');
      const expandAll = p.getByRole('button', { name: /^Expand All$/ }).first();
      if (await expandAll.isVisible().catch(() => false)) await expandAll.click();
      // the section nav is only rendered on wide viewports; on the phone
      // there is nothing to follow, so the check has nothing to compare
      const nav = p.locator('nav[aria-label="Form sections"]');
      if ((await nav.count()) === 0) return;
      const btns = nav.locator('button');
      const n = await btns.count();
      if (n < 2) fail('expected the form section nav');
      const main = p.locator('main.main-scroll');
      const useMain = (await main.count()) > 0;
      if (useMain) await main.evaluate((el) => { el.scrollTop = el.scrollHeight; });
      else await p.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      await p.waitForFunction(() => {
        const btns = document.querySelectorAll('nav[aria-label="Form sections"] button');
        const last = btns[btns.length - 1];
        return last && last.getAttribute('aria-current') === 'location';
      }, undefined, { timeout: 8000 });
      if (useMain) await main.evaluate((el) => { el.scrollTop = 0; });
      else await p.evaluate(() => window.scrollTo(0, 0));
      await p.waitForFunction(() => {
        const first = document.querySelector('nav[aria-label="Form sections"] button');
        return first && first.getAttribute('aria-current') === 'location';
      }, undefined, { timeout: 8000 });
      equal((await btns.first().getAttribute('aria-current')) || '', 'location', 'the nav marks the section in view');
    } finally {
      await runner.goto('/agents');
    }
  });

  test('teardown: agent, team and project deleted and gone from the API', async ({ runner }) => {
    const p = runner.page;
    await scopeNs(runner);
    const restore = patchAllows(runner, [{ status: 404, re: /uitest-31-/ }]);
    try {
      const agentPage = new AgentsPage(runner, p, NS);
      const teamPage = new TeamsPage(runner, p, NS);
      const projPage = new ProjectsPage(runner, p, NS);

      if (ctx.agent) {
        await agentPage.openDetail(AGENT);
        await agentPage.deleteAgent(AGENT);
      }
      const agRes = await consoleRest.get('/namespaces/' + NS + '/agents/' + AGENT);
      equal(agRes.status, 404, 'agent gone from the API after delete');

      if (ctx.team) {
        await teamPage.deleteTeam(TEAM);
      }
      const teamRes = await consoleRest.team(NS, TEAM);
      equal(teamRes.status, 404, 'team gone from the API after delete');

      if (ctx.proj) {
        await projPage.deleteProject(PROJ);
      }
      const projRes = await consoleRest.project(NS, PROJ);
      equal(projRes.status, 404, 'project gone from the API after delete');

      if (ctx.secret) deleteSecret();
    } finally {
      restore();
    }
  });
});
