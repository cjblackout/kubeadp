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
// Offline mode: the suite runs against the stub with its value defects
// DISABLED (STUB_DEFECTS=0), so the stub answers correctly and the cases pass.
// It reuses the self-proof infrastructure (synthesized fixture, stub-backed
// k8s) but with CORRECT stand-ins, and writes coverage records for the console
// pages the passing cases visit.
const offline = process.env.OFFLINE === '1';

const env = {
  selfProof,
  offline,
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

// The console renders worker states with display names (its bundle map plus a
// capitalised fallback); the REST API and the CR carry the raw worker states.
const WORKER_STATUS_DISPLAY = {
  done: 'Completed',
  failed: 'Failed',
  incomplete: 'Incomplete',
  'self-terminated': 'Self-Terminated',
  'quota-exhausted': 'Quota Exhausted',
};

function workerStatusDisplay(status) {
  if (!status) return '';
  const key = String(status).toLowerCase();
  if (WORKER_STATUS_DISPLAY[key]) return WORKER_STATUS_DISPLAY[key];
  return String(status).charAt(0).toUpperCase() + String(status).slice(1);
}

// The state cell the jobs list renders for a job (mirrors the console's state
// function): the worker status wins over the phase (killed/lost/paused, and
// a running worker that is compacting), a Completed phase with a worker status
// maps through WORKER_STATUS_DISPLAY, otherwise the phase itself.
function uiJobState(job) {
  const t = String((job && job.worker && job.worker.status) || '').toLowerCase();
  if (t === 'killed') return 'Killed';
  if (t === 'lost') return 'Lost';
  if (t === 'paused') return 'Paused';
  if (t === 'running' && job && job.worker && job.worker.live && job.worker.live.compacting) {
    return 'Compacting';
  }
  if (job && job.phase === 'Completed' && t) return WORKER_STATUS_DISPLAY[t] || 'Completed';
  return (job && job.phase) || 'Pending';
}

module.exports = {
  env,
  assertEnv,
  newSuiteJobName,
  ENGINE_DISPLAY_NAMES,
  engineDisplayName,
  WORKER_STATUS_DISPLAY,
  workerStatusDisplay,
  uiJobState,
};
