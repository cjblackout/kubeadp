'use strict';

// Fixture manifest loader. In real mode the file is the independent ground
// truth written by the journey (CONTRACT.md §3). In self-proof mode there is no
// journey, so we synthesize a deterministic fixture that describes the values a
// *correct* dashboard would have to display — the stub serves empty/zero data,
// so every comparison against this fixture must fail.
//
// The synthesized fixture is intentionally realistic: if the stub ever served
// any of these values back, a test would pass and --self-proof would catch it.

const fs = require('fs');
const path = require('path');
const { env } = require('./env');

const DEFAULT_FIXTURE = {
  schema: 'kubeadp-j1-fixture/v1',
  namespace: 'kubeadp-ui-test',
  agent: { name: 'j1-agent', engine: 'mock', model: 'mock-j1' },
  job: { name: 'j1-job', description: 'j1 journey job' },
  phase: 'Completed',
  worker: {
    status: 'done',
    engine: 'mock',
    model: 'mock-j1',
    branch: 'j1/job-branch',
    commit: '0123456789abcdef',
    usage: { input: 120, output: 80, cache: 10, reasoning: 0 },
    cost: 0.0042,
    result: 'Done. Created hello.txt and edited app.txt.',
    commits: ['0123456789abcdef', 'abcdef0123456789'],
  },
  files: [
    { path: 'hello.txt', content: 'hello j1\n' },
    { path: 'app.txt', content: 'line one\nline two edited\n' },
  ],
  diff: {
    stat: { files: 2, additions: 3, deletions: 1 },
    text:
      'diff --git a/hello.txt b/hello.txt\n' +
      'new file mode 100644\n' +
      'index 0000000..1234567\n' +
      '--- /dev/null\n' +
      '+++ b/hello.txt\n' +
      '@@ -0,0 +1 @@\n' +
      '+hello j1\n' +
      'diff --git a/app.txt b/app.txt\n' +
      'index 1111111..2222222 100644\n' +
      '--- a/app.txt\n' +
      '+++ b/app.txt\n' +
      '@@ -1,2 +1,3 @@\n' +
      ' line one\n' +
      '-line two\n' +
      '+line two edited\n' +
      '+line three',
  },
  todos: [
    { content: 'create hello.txt', status: 'completed' },
    { content: 'edit app.txt', status: 'completed' },
  ],
  log: 'j1-log-start\nwrote hello.txt\nedited app.txt\nj1-log-end\n',
  // Defect case (UI-1): the agent's model list. A fresh worker must report the
  // model ids of its engine (ENGINE_MODELS analog); the dashboard Models tab
  // must list them. An empty list here is the J6-01 defect.
  models: [
    { id: 'mock-j1', provider: 'mock' },
    { id: 'mock-j1-fast', provider: 'mock' },
  ],
  // J3: worker projects the agent detail "projects" tab must list verbatim.
  projects: [
    {
      name: 'j1/proj-alpha',
      source: 'git@example.com:j1/alpha.git',
      path: '/workspace/alpha',
      branch: 'j1/job-branch',
      head: '0123456789abcdef',
      jobs_count: 3,
    },
    {
      name: 'j1/proj-beta',
      source: 'git@example.com:j1/beta.git',
      path: '/workspace/beta',
      branch: 'main',
      head: 'abcdef0123456789',
      jobs_count: 5,
    },
  ],
  // Defect case (UI-2): an orchestrator agent's sessions must run the agent's
  // own engine. The dashboard session row shows the engine of each session;
  // every session belongs to this agent, so its engine must equal the agent
  // engine. Showing any other engine for `j1-agent` (whose engine is 'mock')
  // is the J6-02 defect.
  sessions: [
    {
      name: 's1-debug',
      agentName: 'j1-agent',
      engine: 'mock',
      phase: 'Running',
      controlled: false,
    },
    {
      name: 's2-cleanup',
      agentName: 'j1-agent',
      engine: 'mock',
      phase: 'Stopped',
      controlled: false,
    },
  ],
  // Defect case (UI-3): starting a login flow must hand the user something to
  // act on. Every engine has a native login, so auth/start must return a link
  // (or a code) plus instructions — never a start that yields neither. The
  // dashboard Auth tab shows these after "Start OAuth Flow".
  auth: {
    engine: 'mock',
    authenticated: false,
    oauth_url: 'https://oauth.example.com/start?engine=mock',
    code: 'MOCK-CODE-1',
    prompt: 'Open the link below to authorize your engine.',
  },
  // Defect case (UI-4): the session terminal's error panel must fit on screen
  // (desktop AND phone). The fixture asserts the panel is rendered unclipped:
  // every visible action (Retry / View Log) and the error text must sit inside
  // the terminal container's viewport — a correct dashboard never clips it.
  terminalPanel: {
    errorText: 'Session is not running',
    clipped: false,
  },
  // Defect case (UI-5): the empty default workspace must NOT be listed as a
  // project. An agent with no named project has a plain workspace checkout it
  // can run jobs in, but that checkout is not a tracked project, so the Projects
  // tab and /worker/projects must not list it. Listing it (e.g. a phantom
  // project whose name is the default workspace) is the J6-04 defect.
  workspace: {
    name: 'workspace',
    path: '/workspace',
  },
  // Defect case (UI-6): a job's file listing is scoped to its own worktree. A
  // job must never surface files that belong to ANOTHER project (the J6-05
  // defect). `foreignPrefix` is the path prefix of a different project that
  // must not appear in this job's /files; the fixture models the J1 job as
  // touching only its own project's tree.
  fileScope: {
    foreignPrefix: 'projects/j1/proj-beta',
  },
  // Defect case (UI-7): the agent's reported storage must be shown as a
  // concrete free/total figure, never as a dash. A correct worker reports its
  // workspace disk (J6-06 mirrors this against `df`); the Worker Live State
  // "Storage Free" cell must therefore render "N.N GB", not "-". The fixture
  // is the ground-truth free/total bytes for the worker's workspace disk.
  workerDisk: {
    totalBytes: 50 * 1024 * 1024 * 1024,
    freeBytes: 12 * 1024 * 1024 * 1024,
  },
  // Defect case (UI-8): a job's checklist must reflect what the agent actually
  // tracked. A job that kept no to-do list reports an EMPTY checklist (the
  // J6-07 defect is a fabricated non-empty list). `emptyChecklistJob` is that
  // job: a plain completed run with nothing to show in the Todo tab.
  emptyChecklistJob: {
    name: 'j2-empty-todo',
    description: 'job with no to-do list',
  },
  // Defect case (UI-10): the Agent page must surface its health conditions,
  // specifically missing global instructions and invisible mounts (J6-13 /
  // J6-14). The overview "Conditions" section must show both with their real
  // outcome; hiding them (or flipping them to True) leaves the user blind to
  // an agent whose instructions did not load or whose mounts are hidden from
  // jobs. `conditions` is the ground truth the Agent page and API must report.
  conditions: [
    {
      type: 'InstructionsLoaded',
      status: 'False',
      reason: 'Missing',
      message: 'The global instructions file is configured but could not be read.',
    },
    {
      type: 'MountsVisible',
      status: 'False',
      reason: 'Invisible',
      message: 'Mounted files or environment variables are hidden from jobs.',
    },
  ],
  // Defect case (UI-11): the global Sessions page is gone, but old deep links
  // must still resolve. A link /sessions/<ns>/<name> must open the OWNING
  // Agent's page with that session expanded (J6 outcomes: sessions live on the
  // agent's Sessions tab). Landing on the agent page yet collapsing the target
  // session (or dropping the link entirely) is the defect. `sessionsRedirect`
  // is the ground truth for what a correct redirect must do.
  sessionsRedirect: {
    expandsSession: true,
  },
  // Defect case (UI-12): the orchestrator Sessions drawer keeps a single open
  // slot — opening one session's terminal collapses the previously-open
  // session (one terminal on screen at a time). Keeping more than one session
  // expanded at once is the defect.
  sessionCollapse: {
    collapseOthers: true,
  },
  // J4: provider quota the agent detail "quota" tab must show.
  agentQuota: {
    enforcement: 'Strict',
    snapshots: [
      {
        engine: 'mock',
        source: 'api',
        via: 'rest',
        windows: [
          {
            name: 'five_hour',
            used_percent: 40,
            remaining_percent: 60,
            resets_at: '2099-01-01T05:00:00.000Z',
          },
        ],
      },
    ],
    decision: { can_use_percent: 55 },
  },
  // Defect case (UI-9): refreshing the provider quota must return DATA. A
  // correct refresh keeps reporting the fresh snapshots (with the five_hour /
  // weekly windows), so the quota panel keeps showing the usage bars after
  // "Refresh"; a refresh that yields no snapshots is the defect. `quotaRefresh`
  // is the ground truth for the post-refresh quota (same five_hour window the
  // fixture's agentQuota asserts).
  quotaRefresh: {
    enforcement: 'Strict',
    snapshots: [
      {
        engine: 'mock',
        source: 'api',
        via: 'rest',
        windows: [
          {
            name: 'five_hour',
            used_percent: 40,
            remaining_percent: 60,
            resets_at: '2099-01-01T05:00:00.000Z',
          },
        ],
      },
    ],
    decision: { can_use_percent: 55 },
  },
};

function load() {
  if (env.selfProof || env.offline) {
    // Bind the namespace/job/agent names to the live env so page objects and
    // fixture agree even when run against the stub with custom names.
    return {
      ...DEFAULT_FIXTURE,
      namespace: env.ns,
      agent: { ...DEFAULT_FIXTURE.agent, name: env.agentName },
      job: { ...DEFAULT_FIXTURE.job, name: env.jobName, description: env.jobDescription },
    };
  }
  const p = path.resolve(env.fixtureFile);
  if (!fs.existsSync(p)) {
    throw new Error(`fixture manifest not found: ${p} (set FIXTURE_FILE)`);
  }
  const raw = JSON.parse(fs.readFileSync(p, 'utf8'));
  if (raw.schema !== 'kubeadp-j1-fixture/v1') {
    throw new Error(`fixture schema mismatch: ${raw.schema}`);
  }
  return raw;
}

module.exports = { loadFixture: load, DEFAULT_FIXTURE };
