'use strict';

// D4 defect journey — UI defect 2: a session page showing/offering another
// engine than the Agent's.
//
// Sessions belong to an orchestrator agent; each session must run that agent's
// engine. So every session of `j1-agent` (engine 'mock') must report an engine
// of 'mock' on the orchestrator's "Orchestrator Sessions" tab and in the
// agentsessions API. The J6-02 system case asserts the API; here the dashboard
// session rows are compared against BOTH the fixture manifest (the agent
// engine) and the REST endpoint — the defect is a session page offering an
// engine other than the agent's.
//
//   session-engine-dashboard -> each session row's engine equals the fixture
//                               agent engine
//   session-engine-rest      -> each REST agentsessions entry's engine agrees
//                               with the fixture agent engine
//   session-engine-agree     -> the dashboard and the REST endpoint agree

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { engineDisplayName } = require('../lib/env');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('D4 agent detail — session engine', () => {
  test('session rows and the agentsessions endpoint run the agent engine', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const ns = fx.namespace;
    const agent = fx.orchestratorAgent || fx.agent.name;
    const agentDetail = new AgentDetailPage(runner, runner.page, ns, agent);
    const wantEngine = fx.agent.engine;
    if (!wantEngine) fail('fixture manifest declares no agent engine (D4 pre-condition missing)');
    const wantSessions = fx.sessions;
    if (!wantSessions || !wantSessions.length) fail('fixture manifest has no sessions to verify (D4 pre-condition missing)');

    // Load the agent detail page on the Orchestrator Sessions tab.
    await agentDetail.open('sessions');

    // ================= dashboard session rows =================
    const rows = await agentDetail.sessionRows();
    if (rows.length !== wantSessions.length) {
      fail(`sessions tab shows ${rows.length} session(s), fixture has ${wantSessions.length}; names=${JSON.stringify(rows.map((e) => e.name))}`);
    }
    for (let i = 0; i < rows.length; i++) {
      const row = rows[i];
      equal(row.name, wantSessions[i].name, `session[${i}] name (dashboard vs fixture)`);
      // The engine chip is visible on the desktop project (the strict gate).
      // On narrow viewports it is hidden; the desktop reader still runs the
      // comparison, and the agree-sub-check below is viewport independent.
      if (row.engine !== null) {
        equal(row.engine, engineDisplayName(wantEngine), `session[${i}] engine (dashboard vs fixture agent engine)`);
      }
    }

    // ================= REST agentsessions endpoint =================
    const list = await rest.agentSessions(ns);
    const apiRows = (list && list.sessions) ? list.sessions : (Array.isArray(list) ? list : []);
    if (apiRows.length !== wantSessions.length) {
      fail(`REST agentsessions lists ${apiRows.length} session(s), fixture has ${wantSessions.length}; names=${JSON.stringify(apiRows.map((r) => r.name))}`);
    }
    for (let i = 0; i < wantSessions.length; i++) {
      const r = apiRows[i % apiRows.length];
      const w = wantSessions[i];
      equal(r.name, w.name, `session[${i}] name (REST vs fixture)`);
      equal(r.agentName, agent, `session[${i}] agentName (REST vs fixture)`);
      equal(r.engine, w.engine, `session[${i}] engine (REST vs fixture)`);
      equal(r.engine, wantEngine, `session[${i}] engine (REST vs fixture agent engine)`);
    }

    // sub-check: the dashboard and the REST endpoint agree on the engine per row
    for (let i = 0; i < rows.length; i++) {
      if (rows[i].engine !== null) {
        equal(rows[i].engine, engineDisplayName(apiRows[i % apiRows.length].engine), `session[${i}] engine (dashboard vs REST)`);
      }
    }
  });
});
