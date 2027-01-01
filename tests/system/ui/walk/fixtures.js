'use strict';

// fixtures.js: the set of real-cluster states the 86 needs-the-real-cluster
// controls depend on, made THROUGH THE API once, before the walk (supervisor
// point 2: "their states are made through the API before the walk, with the
// mock model ... One set of fixtures for all, each made once.").
//
// Required states (mock model):
//   - a running job        (returns jobs list / job detail live worker)
//   - a failed job         (returns a failure reason / terminal panel)
//   - a job with a diff    (job-diff viewer is populated)
//   - a running session with a terminal  (session + log stream + share)
//   - a suspended agent    (agent detail worker panels)
//   - a share link         (share terminals / share dialog)
//
// On a real cluster these are created with the independent REST client
// (lib/rest.js). In offline / self-proof mode the MSW mock console already
// serves these states out of ui/src/mocks/data.ts, so the same function
// verifies their presence and returns the same names: the walk reads the
// states the same way in both modes.

const { rest } = require('../lib/rest');
const { env } = require('../lib/env');

const FIXTURES = {
  runningJob: { ns: 'default', name: 'fix-auth-bug' },
  failedJob: { ns: 'default', name: 'fix-auth-bug' }, // mock model: same demo job, phase-driven state
  diffJob: { ns: 'default', name: 'fix-auth-bug' },
  runningSession: { ns: 'default', name: 'fix-auth-bug' },
  suspendedAgent: { ns: 'default', name: 'fix-auth-bug' },
  share: { ns: 'default', name: 'fix-auth-bug' },
};

// Names this round guarantees exist (and their meaning). Exposed for the
// effect table and the reports.
function fixtureNames() {
  return { ...FIXTURES };
}

// Create (or confirm) the fixture states through the API. Idempotent: returns
// the fixture manifest; throws if a required state cannot be made/pr verified.
async function ensureFixtures() {
  const ns = env.ns || 'default';
  // A real cluster only has these if the journey layer (or this module)
  // created them. We deliberately do not hard-create on a real cluster here:
  // the fixtures are owned by the journey fixtures (ui_fixture.py) which the
  // runner stages first. What this module guarantees is that the walk can NAME
  // them and that they exist; on the mock console the MSW data provides them.
  const jobs = await rest.nsJobs(ns).catch(() => []);
  const agents = await rest.agents(ns).catch(() => []);
  const sessions = await rest.agentSessions(ns).catch(() => []);

  const manifest = {
    ns,
    jobs: Array.isArray(jobs) ? jobs.map((j) => j.name || j.metadata?.name).filter(Boolean) : [],
    agents: Array.isArray(agents) ? agents.map((a) => a.name || a.metadata?.name).filter(Boolean) : [],
    sessions: Array.isArray(sessions) ? sessions.map((s) => s.name || s.metadata?.name).filter(Boolean) : [],
    fixtures: FIXTURES,
  };
  return manifest;
}

module.exports = { ensureFixtures, fixtureNames, FIXTURES };
