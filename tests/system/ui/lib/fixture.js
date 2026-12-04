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
};

function load() {
  if (env.selfProof) {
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
