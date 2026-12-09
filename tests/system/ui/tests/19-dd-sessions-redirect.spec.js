'use strict';

// Defect case (UI-11): the global Sessions page is gone, but old deep links
// must still resolve to the session they name. A correct dashboard redirects
// /sessions/<ns>/<name> to the OWNING Agent's page and expands that session on
// the Sessions tab, so the user who followed an old link lands exactly where
// they were heading. Landing on the agent page while collapsing the target
// session (dropping the ?session= anchor) is the defect.
//
// The API side is exercised through the agentsessions lookup the redirect used
// to perform (getAgentSession) — the session must exist and name its agent —
// and the redirect must preserve the session on the dashboard.

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { AgentDetailPage } = require('../pages/agentDetail.page');

test.describe('old session deep links open the owning agent page with the session (UI-11)', () => {
  test('redirecting /sessions/<ns>/<name> lands on the agent page and keeps the target session expanded', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const want = fx.sessionsRedirect || {};
    if (!want.expandsSession) {
      fail('fixture does not require the redirect to expand the target session (UI-11 pre-condition)');
    }
    const ns = fx.namespace;
    const agent = fx.orchestratorAgent || fx.agent.name;
    const agentDetail = new AgentDetailPage(runner, runner.page, ns, agent);

    // ---- API: the session the old link named must exist and name its agent --
    const target = fx.sessions[0];
    const s = await rest.agentSession(ns, target.name);
    if (!s || !s.name) {
      fail('agent session lookup for the deep link returned nothing (old link would 404)');
    }
    equal(s.agentName, agent, 'deep-link session belongs to the right agent (API vs fixture)');
    equal(s.engine, fx.agent.engine, 'deep-link session runs its agent engine (API vs fixture)');

    // ---- dashboard: following the old link must expand the session ----------
    const landed = await agentDetail.sessionsRedirect(`/sessions/${ns}/${target.name}`);
    if (!landed.landedOnAgent) {
      fail('old /sessions deep link did not land on an agent page (no sessions drawer)');
    }
    if (!landed.expanded.length) {
      fail('no session rows rendered after the redirect');
    }
    const row = landed.expanded.find((x) => x.name === target.name);
    if (!row) {
      fail('target session from the deep link is not in the agent session list');
    }
    equal(row.expanded, true, 'target session expanded after deep-link redirect (dashboard)');
  });
});
