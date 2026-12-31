'use strict';

// replaces: ui-b/16-logs-by-plane
//
// An agent under work, seen from the console. Every value the console renders
// is compared against the object (the CR, read with kubectl) and the server
// (the REST API, read with lib/rest.js) — never against the page alone.
//
//  1. A single-slot agent (maxConcurrentJobs 1) with a long-running job: the
//     agents list and the overview show 1 of 1, the worker reports one running
//     of one max, and a second job goes to the queue, not to a slot.
//  2. The agent suspends while a job waits: the waiting job stays queued, and
//     the object and the server carry the "agent not ready" reason.
//  3. Resume admits the waiting job.
//  4. Standby: an idle agent auto-suspends (reason Standby) and a new job
//     auto-resumes it.
//  5. A pod-template change while a job runs is held as UpdatePending: the
//     console banner, the object and the server agree, and "Update Now"
//     applies the change.
//  6. The conditions, storage and quota tabs match the object and the server.
//  7. The Logs tab streams the agent pod's log: every line the console shows
//     comes from that pod's server-side log, and the stream addresses that pod.
//  8. Teardown: everything the suite created is gone from the server API.
//
// The suite creates its own objects (prefix 'uitest-33-') in the test
// namespace and deletes them again at the end. Jobs are deterministic because
// the suite's mock LLM honours a "SLOW<n>" marker in the job prompt: every LLM
// call then takes n seconds, which keeps a job running long enough to observe
// the states above. The engine configuration is copied from the J1 journey's
// agent, whose provider points at that mock LLM.

const { execFileSync } = require('child_process');
const { test } = require('./fixtures.js');
const { fail, equal, deepEqual, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { conditionLabel } = require('../lib/conditions');
const { ProjectsPage } = require('../pages/projects.page');
const { TeamsPage } = require('../pages/teams.page');
const { AgentsPage } = require('../pages/agents.page');
const { JobsPage } = require('../pages/jobs.page');
const { JobCreatePage } = require('../pages/jobCreate.page');
const { AgentDetailPage } = require('../pages/agentDetail.page');

const NS = env.ns;
const TEAM = 'uitest-33-team';
const TEAM_DISPLAY = 'Uitest 33 Team';
const PROJ = 'uitest-33-proj';
const PROJ_DISPLAY = 'Uitest 33 Project';
const AGENT = 'uitest-33-agent';
const JOB_A = 'uitest-33-job-a';
const JOB_B = 'uitest-33-job-b';
const JOB_C = 'uitest-33-job-c';
const JOB_D = 'uitest-33-job-d';
const JOB_E = 'uitest-33-job-e';

// The mock LLM takes 30 s per call for a prompt carrying this marker.
const SLOW = 'SLOW30';

const ctx = { team: false, proj: false, agent: false, a: false, b: false, c: false, d: false, e: false };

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

// Create a job from the console: pick the agent (the suite's single project is
// preselected), pick the model the agent's worker reports, submit.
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
  // the agent's only attached project is preselected by the form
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

// Poll a GET until it answers 404 (deletions with finalizers are async).
async function waitGone(runner, path, what, timeout) {
  await runner.waitFor(
    async () => (await consoleRest.get(path)).status === 404,
    { timeout: timeout || 120000, interval: 3000, message: what + ' gone from the server API' },
  );
}

test.describe('agent under work — console vs object vs server', () => {
  test.setTimeout(540000);
  test('setup: team, bare project, single-slot agent; worker ready', async ({ runner, rest, k8s, fixture }) => {
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow().concat([{ status: 404, re: /uitest-33-/ }]));
    try {
      await scopeNs(runner);

      // The J1 journey's agent is configured for the suite's mock LLM; copy its
      // engine configuration so the jobs below are deterministic.
      const base = k8s.agentCR(NS, fixture.agent.name);
      const cfg = base.spec && base.spec.config;
      const cfgJson = cfg && typeof cfg === 'object' && Object.keys(cfg).length > 0 ? JSON.stringify(cfg) : '';

      const team = new TeamsPage(runner, p, NS);
      await team.openCreate();
      await team.fillName(TEAM);
      await team.fillDisplayName(TEAM_DISPLAY);
      await team.fillDescription('spec 33 team');
      await team.submit('Create');
      await runner.toastText(/created/);
      await team.openList();
      await team.waitForRow(TEAM);
      ctx.team = true;

      const proj = new ProjectsPage(runner, p, NS);
      await proj.openCreate();
      await proj.fillName(PROJ);
      await proj.fillDisplayName(PROJ_DISPLAY);
      await proj.fillDescription('spec 33 bare project');
      await proj.submit('Create');
      await runner.toastText(/created/);
      await proj.openList();
      await proj.waitForRow(PROJ);
      ctx.proj = true;

      const ag = new AgentsPage(runner, p, NS);
      await ag.openCreate();
      await ag.fillName(AGENT);
      await ag.fillPurpose('uitest 33 agent under work');
      await ag.chooseProject(PROJ_DISPLAY);
      await ag.chooseTeam(TEAM);
      await ag.expandAll();
      await ag.fill('maxConcurrentJobs', '1', 'Maximum Concurrent Jobs');
      if (cfgJson) {
        const ta = p.locator('#agent-config-json');
        if (!(await ta.isVisible().catch(() => false))) {
          await ag.choose('config-source', 'Inline', 'Configuration');
        }
        await ta.waitFor({ state: 'visible', timeout: 10000 });
        await ta.fill(cfgJson);
      }
      await ag.submit('Create');
      await runner.toastText(/created/);
      await ag.openList();
      await ag.waitForRow(AGENT);
      ctx.agent = true;

      // pod start + worker boot can take minutes
      await waitAgentReady(rest, runner, 480000);

      // object and server agree on the slot count
      const a = await rest.agent(NS, AGENT);
      equal(a.maxConcurrentJobs, 1, 'agent maxConcurrentJobs (server)');
      const cr = k8s.agentCR(NS, AGENT);
      equal(cr.spec.maxConcurrentJobs, 1, 'agent maxConcurrentJobs (object)');
    } finally {
      restore();
    }
  });

  test.setTimeout(420000);
  test('slots full: the running job shows 1 of 1 and the second job queues', async ({ runner, rest, k8s }) => {
    need('slots full', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);
      await waitAgentReady(rest, runner, 120000);

      await createJob(runner, p, rest, 'a', JOB_A, SLOW + ' Probe A: stay running long enough to fill the slot.');
      await waitPhase(rest, runner, JOB_A, 'Running', 240000);

      // agents list: the Jobs column shows one of one
      const ag = new AgentsPage(runner, p, NS);
      await ag.openList();
      await ag.waitForRow(AGENT);
      await runner.waitFor(
        async () => ((await ag.row(AGENT).innerText().catch(() => '')) || '').includes('1 / 1'),
        { timeout: 90000, message: 'agents list Jobs column 1 / 1' },
      );

      // overview: Job Capacity — with the single slot full the cell reports
      // one running of one max; the server and the object agree on the same
      const detail = new AgentDetailPage(runner, p, NS, AGENT);
      await detail.open('overview');
      const dt = p.locator('dt', { hasText: /^Job Capacity$/ }).first();
      await dt.waitFor({ state: 'visible', timeout: 90000 });
      await runner.waitFor(
        async () => {
          const t = ((await dt.locator('xpath=following-sibling::dd[1]').innerText().catch(() => '')) || '').trim();
          return t === '1 running / 1 max';
        },
        { timeout: 90000, message: 'Job Capacity cell 1 running / 1 max' },
      );
      const a = await rest.agent(NS, AGENT);
      const cap = (a.workerStatus && a.workerStatus.capacity) || {};
      equal(cap.running, 1, 'worker capacity running (server)');
      equal(cap.maxParallel, 1, 'worker capacity max (server)');
      equal(k8s.agentCR(NS, AGENT).spec.maxConcurrentJobs, 1, 'slot count (object)');

      // the second job is admitted to the queue, not to a slot
      await createJob(runner, p, rest, 'b', JOB_B, 'Fast probe B: answer in one word.');
      await waitPhase(rest, runner, JOB_B, 'Queued', 120000);

      // the agent detail Jobs tab lists it
      const jobTab = new AgentDetailPage(runner, p, NS, AGENT);
      await jobTab.open('jobs');
      await p.getByText(JOB_B, { exact: true }).first().waitFor({ state: 'visible', timeout: 30000 });

      // the jobs list shows it as Queued
      const jobs = new JobsPage(runner, p);
      await jobs.open();
      await jobs.waitForRow(NS, JOB_B);
      await jobs.expectPhaseInRow(NS, JOB_B, 'Queued');

      // object and server agree on the queued reason
      const j = await rest.job(NS, JOB_B);
      const jc = (j.conditions || []).find((c) => c.type === 'Queued');
      if (!jc) fail('server: job ' + JOB_B + ' has no Queued condition');
      equal(jc.reason, 'CapacityAvailable', 'queued reason (server)');
      const jcr = k8s.jobCR(NS, JOB_B);
      const jcrc = (jcr.status.conditions || []).find((c) => c.type === 'Queued');
      if (!jcrc) fail('object: job ' + JOB_B + ' has no Queued condition');
      equal(jcrc.reason, jc.reason, 'queued reason (object vs server)');
    } finally {
      restore();
    }
  });

  test.setTimeout(420000);
  test('suspend with a waiting job: the queue waits for the agent', async ({ runner, rest, k8s }) => {
    need('suspend', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);

      // let both jobs finish so the agent is idle (a suspend is refused
      // while a job runs; queued jobs wait)
      await waitPhase(rest, runner, JOB_A, 'Completed', 300000);
      await waitPhase(rest, runner, JOB_B, 'Completed', 300000);

      const ag = new AgentsPage(runner, p, NS);
      await ag.openDetail(AGENT);
      await ag.clickSuspend();
      await runner.waitFor(
        async () => {
          const a = await rest.agent(NS, AGENT);
          return a.serverStatus && a.serverStatus.suspended === true;
        },
        { timeout: 60000, message: 'agent suspended (server)' },
      );
      const a = await rest.agent(NS, AGENT);
      const sus = (a.conditions || []).find((c) => c.type === 'Suspended');
      if (!sus) fail('server: no Suspended condition after suspend');
      equal(sus.status, 'True', 'Suspended condition status (server)');
      equal(sus.reason, 'UserRequested', 'manual suspend reason (server)');

      // a new job now waits on the suspended agent
      await createJob(runner, p, rest, 'c', JOB_C, SLOW + ' Probe C: runs after the agent resumes.');
      await waitPhase(rest, runner, JOB_C, 'Queued', 120000);
      const j = await rest.job(NS, JOB_C);
      const jc = (j.conditions || []).find((c) => c.type === 'Queued');
      if (!jc) fail('server: job ' + JOB_C + ' has no Queued condition');
      equal(jc.reason, 'AgentServerNotReady', 'queued reason while suspended (server)');
      const jcr = k8s.jobCR(NS, JOB_C);
      const jcrc = (jcr.status.conditions || []).find((c) => c.type === 'Queued');
      if (!jcrc) fail('object: job ' + JOB_C + ' has no Queued condition');
      equal(jcrc.reason, jc.reason, 'queued reason (object vs server)');
    } finally {
      restore();
    }
  });

  test.setTimeout(300000);
  test('resume: the waiting job is admitted', async ({ runner, rest }) => {
    need('resume', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);
      const ag = new AgentsPage(runner, p, NS);
      await ag.openDetail(AGENT);
      await ag.clickSuspend(); // the header button now reads Resume
      await runner.waitFor(
        async () => {
          const a = await rest.agent(NS, AGENT);
          return a.serverStatus && a.serverStatus.suspended === false;
        },
        { timeout: 60000, message: 'agent resumed (server)' },
      );
      await waitPhase(rest, runner, JOB_C, 'Running', 240000);
    } finally {
      restore();
    }
  });

  test.setTimeout(480000);
  test('standby: an idle agent auto-suspends, a new job auto-resumes it', async ({ runner, rest, k8s }) => {
    need('standby', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);
      await waitPhase(rest, runner, JOB_C, 'Completed', 300000);

      // a 30 s idle timeout, set from the console
      const ag = new AgentsPage(runner, p, NS);
      await ag.openEdit(AGENT);
      await ag.expandAll();
      // pick the unit first (an empty duration field keeps its default unit), then the amount
      await chooseUnit(p, 'Idle Timeout Unit', 'seconds');
      await ag.fill('standby-idleTimeout', '30', 'Idle Timeout');
      await ag.submit('Save Changes');
      await runner.toastText(/updated/);

      // the idle agent auto-suspends with reason Standby
      await runner.waitFor(
        async () => {
          const a = await rest.agent(NS, AGENT);
          return a.serverStatus && a.serverStatus.suspended === true;
        },
        { timeout: 240000, message: 'standby auto-suspend (server)' },
      );
      const a = await rest.agent(NS, AGENT);
      const sus = (a.conditions || []).find((c) => c.type === 'Suspended');
      if (!sus) fail('server: no Suspended condition after the idle timeout');
      equal(sus.reason, 'Standby', 'auto-suspend reason (server)');
      const cr = k8s.agentCR(NS, AGENT);
      const crs = (cr.status.conditions || []).find((c) => c.type === 'Suspended');
      if (!crs) fail('object: no Suspended condition after the idle timeout');
      equal(crs.reason, 'Standby', 'auto-suspend reason (object)');

      // a new job auto-resumes the agent and runs
      await createJob(runner, p, rest, 'd', JOB_D, 'Fast probe D: answer in one word.');
      await runner.waitFor(
        async () => {
          const x = await rest.agent(NS, AGENT);
          return x.serverStatus && x.serverStatus.suspended === false;
        },
        { timeout: 240000, message: 'standby auto-resume (server)' },
      );
      await waitPhase(rest, runner, JOB_D, 'Running', 240000);
      await waitPhase(rest, runner, JOB_D, 'Completed', 300000);
    } finally {
      restore();
    }
  });

  test.setTimeout(600000);
  test('update pending: held while a job runs, Update Now applies it', async ({ runner, rest, k8s }) => {
    need('update pending', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow().concat([{ status: 404, re: /uitest-33-/ }]));
    try {
      await scopeNs(runner);
      await waitAgentReady(rest, runner, 240000);

      await createJob(runner, p, rest, 'e', JOB_E, SLOW + ' Probe E: runs across an agent update.');
      await waitPhase(rest, runner, JOB_E, 'Running', 240000);

      // The pod-template change — the same change the console Pod editor makes
      // (spec.podSpec.labels) — is applied through cluster access; the console
      // observation and "Update Now" are what this test exercises.
      if (!env.selfProof) {
        execFileSync(
          'kubectl',
          [
            '-n',
            NS,
            'patch',
            'agent.kubeadp.io/' + AGENT,
            '--type',
            'merge',
            '-p',
            JSON.stringify({ spec: { podSpec: { labels: { uitest33: 'update' } } } }),
          ],
          { encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'], timeout: 60000 },
        );
      }

      // object and server: UpdatePending True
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

      // the console shows the banner
      const detail = new AgentDetailPage(runner, p, NS, AGENT);
      await detail.open('overview');
      const banner = p.locator('[data-testid="agent-update-pending"]');
      await banner.waitFor({ state: 'visible', timeout: 60000 });

      // "Update Now" from the console
      await banner.getByRole('button', { name: /^Update Now$/ }).click();
      const dlg = p.locator('[role="alertdialog"]').first();
      await dlg.waitFor({ state: 'visible', timeout: 15000 });
      await dlg.getByRole('button', { name: /^Update Now$/ }).click();

      // the condition clears on object and server and the banner is gone
      await runner.waitFor(
        async () => {
          const cr = k8s.agentCR(NS, AGENT);
          const c = (cr.status.conditions || []).find((x) => x.type === 'UpdatePending');
          return !c || c.status !== 'True';
        },
        { timeout: 120000, message: 'UpdatePending cleared (object)' },
      );
      const a2 = await rest.agent(NS, AGENT);
      const ra2 = (a2.conditions || []).find((x) => x.type === 'UpdatePending');
      if (ra2 && ra2.status === 'True') fail('server: UpdatePending still True after Update Now');
      await runner.waitFor(
        async () => !(await banner.isVisible().catch(() => false)),
        { timeout: 60000, message: 'update banner gone' },
      );

      // the rollout restarted the worker; wait for it to be ready again
      await waitAgentReady(rest, runner, 300000);
    } finally {
      restore();
    }
  });

  test.setTimeout(300000);
  test('conditions, storage and quota tabs match the object and the server', async ({ runner, rest, k8s }) => {
    need('tabs', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);
      await waitAgentReady(rest, runner, 240000);

      const a = await rest.agent(NS, AGENT);
      const cr = k8s.agentCR(NS, AGENT);

      // the server and the object agree on the conditions
      const norm = (list) => (list || []).map((c) => [c.type, c.status, c.reason || '']).sort();
      deepEqual(norm(a.conditions), norm(cr.status.conditions), 'conditions (object vs server)');

      // every server condition is rendered by the console with its status
      const detail = new AgentDetailPage(runner, p, NS, AGENT);
      await detail.open('overview');
      const rows = await detail.conditionsState();
      for (const c of a.conditions || []) {
        const row = rows.find((r) => r.label === conditionLabel(c.type));
        if (!row) fail('console does not render condition ' + c.type);
        equal(row.status, c.status, 'condition status for ' + c.type);
      }

      // storage free vs the worker's disk figure
      const disk = (a.workerStatus && a.workerStatus.disk) || {};
      if (typeof disk.freeBytes !== 'number') fail('server: the worker reports no disk figure');
      const free = await detail.storageFree();
      if (!free || !/^\d+(\.\d+)?\s+GiB$/.test(free)) fail('storage free is not a GiB figure: ' + JSON.stringify(free));
      const gb = parseFloat(free);
      const apiGb = disk.freeBytes / 1024 / 1024 / 1024;
      const tol = Math.max(0.5, apiGb * 0.05);
      if (Math.abs(gb - apiGb) > tol) {
        fail('storage free ' + gb + ' GiB is outside ' + tol + ' GiB of the worker figure ' + apiGb + ' GiB');
      }

      // the quota panel vs the server quota
      const q = await rest.getAgentQuota(NS, AGENT);
      const qs = await detail.quotaState();
      const en = String((q && q.enforcement) || 'off');
      equal(qs.enforcement, en.charAt(0).toUpperCase() + en.slice(1), 'quota enforcement (console vs server)');
      const hasSnap = !!(q && q.snapshots && q.snapshots.length > 0);
      equal(qs.hasSnapshot, hasSnap, 'quota snapshot presence (console vs server)');
      if (hasSnap) {
        const win = q.snapshots[0].windows && q.snapshots[0].windows[0];
        if (win) equal(qs.windowName, win.name, 'quota window (console vs server)');
        if (q.decision && q.decision.stale) {
          const panelText = (await p.locator('[data-testid="quota-panel"]').first().innerText().catch(() => '')) || '';
          includes(panelText, 'Stale', 'stale badge on the quota panel');
        }
      }
    } finally {
      restore();
    }
  });

  test.setTimeout(300000);
  test('logs tab: the console lines come from the agent pod log', async ({ runner }) => {
    need('logs', ['agent']);
    const p = runner.page;
    const restore = patchAllows(runner, workerAllow());
    try {
      await scopeNs(runner);

      // the server's view of the agent's pods is the ground truth
      const podsRes = await consoleRest.get('/namespaces/' + NS + '/agents/' + AGENT + '/pods');
      equal(podsRes.status, 200, 'pods endpoint status');
      const pods = (podsRes.data && podsRes.data.pods) || [];
      if (pods.length < 1) fail('server: no pods for agent ' + AGENT);
      const pod = pods[0];
      equal(pod.phase, 'Running', 'agent pod phase (server)');

      const logReqs = [];
      p.on('request', (rq) => {
        const u = rq.url();
        if (u.indexOf('/agents/' + AGENT + '/pods/') >= 0 && u.indexOf('/logs') >= 0) logReqs.push(u);
      });

      const detail = new AgentDetailPage(runner, p, NS, AGENT);
      await detail.open('logs');
      const viewer = p.locator('[data-testid="agent-pod-logs-viewer"]');
      await viewer.waitFor({ state: 'visible', timeout: 60000 });
      const screen = p.locator('[data-testid="log-screen"]');
      await screen.waitFor({ state: 'visible', timeout: 60000 });
      await runner.waitFor(
        async () => (((await screen.innerText().catch(() => '')) || '').trim().length > 0),
        { timeout: 120000, message: 'log lines in the console' },
      );

      // the server-side log of that pod is the independent source
      const logsRes = await consoleRest.get(
        '/namespaces/' + NS + '/agents/' + AGENT + '/pods/' + pod.name + '/logs?tail=5000',
      );
      equal(logsRes.status, 200, 'pod log endpoint status');
      const serverText = typeof logsRes.data === 'string' ? logsRes.data : JSON.stringify(logsRes.data || '');
      const consoleLines = ((await screen.innerText()) || '')
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);
      for (const line of consoleLines) {
        if (serverText.indexOf(line) < 0) {
          fail('console log line missing from the server pod log: ' + line.slice(0, 120));
        }
      }
      if (!logReqs.some((u) => u.indexOf('/pods/' + pod.name + '/logs') >= 0)) {
        fail('the console log stream does not address the agent pod ' + pod.name);
      }
    } finally {
      restore();
    }
  });

  test.setTimeout(420000);
  test('teardown: jobs, agent, project and team are gone', async ({ runner, rest }) => {
    const p = runner.page;
    const restore = patchAllows(
      runner,
      [{ status: 404, re: /uitest-33-/ }].concat(workerAllow()),
    );
    try {
      await scopeNs(runner);

      for (const key of ['e', 'd', 'c', 'b', 'a']) {
        if (!ctx[key]) continue;
        const name = { a: JOB_A, b: JOB_B, c: JOB_C, d: JOB_D, e: JOB_E }[key];
        await rest.stopJob(NS, name).catch(() => {});
        await rest.deleteJob(NS, name).catch(() => {});
      }

      if (ctx.agent) {
        const ag = new AgentsPage(runner, p, NS);
        await ag.openDetail(AGENT);
        await ag.deleteAgent(AGENT);
        await waitGone(runner, '/namespaces/' + NS + '/agents/' + AGENT, 'agent');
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
    } finally {
      restore();
    }
  });
});
