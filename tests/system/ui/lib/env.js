'use strict';

// Central environment access. Every value the suite needs comes from here so
// there is exactly one place that knows the environment. Nothing is hardcoded
// elsewhere: the server URL, the browser URL, the token and the fixture path
// are all env-driven (see CONTRACT.md §6).

function read(name, fallback) {
  const v = process.env[name];
  if (v === undefined || v === '') return fallback;
  return v;
}

const selfProof = process.env.SELF_PROOF === '1';

const env = {
  selfProof,
  ns: read('TEST_NAMESPACE', 'kubeadp-ui-test'),
  // What the independent REST client (lib/rest.js) talks to.
  serverUrl: read('KUBADP_SERVER_URL', 'http://127.0.0.1:4173').replace(/\/+$/, ''),
  // What the browser points at (Playwright baseURL).
  baseUrl: read('BASE_URL', 'http://127.0.0.1:4173').replace(/\/+$/, ''),
  token: read('TOKEN', ''),
  fixtureFile: read('FIXTURE_FILE', '/work/fixture/j1.json'),
  jobName: read('J1_JOB_NAME', 'j1-job'),
  agentName: read('J1_AGENT_NAME', 'j1-agent'),
  worktree: read('J1_WORKTREE', '/workspace'),
  jobDescription: read('J1_JOB_DESCRIPTION', 'j1 journey job'),
};

function assertEnv() {
  const problems = [];
  if (!selfProof) {
    if (!env.serverUrl) problems.push('KUBADP_SERVER_URL');
    if (!env.token) problems.push('TOKEN');
    if (!env.baseUrl) problems.push('BASE_URL');
  }
  if (problems.length) {
    throw new Error('missing required env for ' + (selfProof ? 'self-proof' : 'real') + ' mode: ' + problems.join(', '));
  }
}

let counter = 0;
// Names for jobs the suite creates through the form. They are prefixed j1-ui-
// so the suite can (and must) only ever delete its own jobs (CONTRACT.md §4).
function newSuiteJobName() {
  counter += 1;
  const t = Date.now().toString(36);
  const r = Math.random().toString(36).slice(2, 6);
  return 'j1-ui-' + t + r + counter;
}

const ENGINE_DISPLAY_NAMES = {
  antigravity: 'Antigravity',
  'claude-code': 'Claude Code',
  opencode: 'OpenCode',
};

function engineDisplayName(id) {
  return ENGINE_DISPLAY_NAMES[id] || id;
}

module.exports = { env, assertEnv, newSuiteJobName, ENGINE_DISPLAY_NAMES, engineDisplayName };
